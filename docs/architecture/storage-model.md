---
type: Architecture
title: Storage Model
description: PostgreSQL vs. named S3-compatible object storage thresholds, capacity-weighted placement, request storage, deletion semantics, and late-upload reconciliation.
tags: [architecture, storage, s3, postgres]
status: stable
---

# Storage Model

Flick stores only ciphertext and metadata on the server side.

## Databases

```text
flick_api database (PostgreSQL)
  owner: flick-api (flick_api role)
  contains: secrets, secret_payloads (small ciphertext blobs),
            secret_management, secret_open_grace, requests, request_payloads,
            per-backend reconciliation cursors and pending claims,
            usage_counters, outbox_events
            (internal/db/migrations.go:MigrateAPI, internal/db/requests.go)

flick_worker database (PostgreSQL)
  owner: flick-worker (flick_worker role)
  contains: job receipts, attempts, dead-letter metadata, worker-local state

NATS JetStream filestore
  owner: nats
  contains: durable job messages with IDs and small metadata
```

The API and worker never share write ownership: each connects to PostgreSQL
with its own least-privilege role against its own logical database
(`database-schema.md`). Legacy SQLite deployments migrate once via
[postgres-cutover.md](../runbook/postgres-cutover.md) and
`scripts/ops/migrate-sqlite-to-postgres.sh`.

## Payload Storage

Thresholds:

```text
text secret:    flick_api bytea row
file <= 1 MiB:  flick_api bytea row
file > 1 MiB:   S3-compatible object storage when enabled
max file size:  256 MiB
```

When object storage is disabled, `/api/config` advertises the inline threshold
as the maximum file size (`internal/config/config.go:EffectiveMaxFileBytes`), so
both the local web flow and the CLI reject larger files before upload. A larger
CLI file hits the missing-presigned-upload error only if `/api/config` could not
be fetched or advertised no limit and the CLI fell back to its 256 MiB default
(`internal/flickcli/client.go:Config`, `internal/flickcli/send.go`,
`internal/flickcli/request.go`).

No API path buffers a large body in memory, and both browser and CLI stream
encryption and decryption. The 256 MiB ceiling is therefore bounded by transfer
timeouts:

- A secret's presigned PUT must start within 5 minutes (`presignTTL`) and
  complete within the 15-minute pending-upload window.
- A request upload's PUT and server finalize copy together must complete within
  `requests.ReservationTTL` (15 minutes).
- An open must complete within the 30-minute stream limit
  (`secrets.OpenStreamTimeout`, `requests.OpenStreamTimeout`; the CLI HTTP
  timeout matches at 30 minutes).
- For a 256 MiB file, this requires at least about 300 KB/s upload and 150 KB/s
  download throughput.

Request finalize downloads, hashes, and re-uploads inside one HTTP call, so
upstream idle timeouts (such as Cloudflare's 100 seconds) bound usable request
file sizes by API-to-bucket bandwidth. Each running finalize spools one object
to `/tmp` (`emptyDir` capped at 600 MiB) with at most two concurrent spools
(`maxCopies` in `internal/requests`). A third finalize waits for a slot, and
its wait counts against the proxy timeout.

Local filesystem storage is never a persistent backend; it is used only for
temporary upload spools, local scratch, and test fixtures.

## Large-Object Storage

Large payloads use the S3 API via AWS SDK for Go v2 (`internal/storage`),
supporting MinIO (dev and integration test double in
`minio_integration_test.go`), OCI S3-compatibility mode, AWS S3, and Cloudflare
R2.

### Named Backends and Placement

- **Configuration:** `FLICK_STORAGE_BACKENDS` lists comma-separated backend
  names (for example `oci,r2`); each `<name>` reads `FLICK_STORAGE_<NAME>_*`
  (`internal/config/config.go:loadStorageBackends`, `env-contract.md`). An
  empty list disables object storage and keeps every payload inline. Multiple
  backends run in parallel via `storage.Registry` (for example to pool provider
  free tiers) with no primary backend.
- **Stable naming:** Names must match `storage.ValidBackendName`
  (`^[a-z][a-z0-9]{0,15}$`). Each row's `storage_backend` column stores that
  name (or `sqlite_blob` for inline rows, `db.StorageInline`) and records the
  placement, so opens, finalize copies, deletes, and reconciliation all resolve
  the same bucket. Existing objects never move, so a backend name must remain
  configured while rows, pending claims, or queued delete jobs reference it.
  Missing names cause `Registry.For` to fail rather than hit another bucket.
- **Capacity-weighted placement:** Each backend has a ceiling
  (`FLICK_STORAGE_<NAME>_MAX_TOTAL_BYTES`). `0` (unlimited) is allowed only for
  a single backend; multi-backend configs require positive ceilings because
  placement weighs remaining space. `storage.Registry.Choose` reads
  `db.StorageObjectBytes` from `flick_api`, filters backends that can fit the
  object, and picks one at random weighted by remaining headroom, so fuller
  buckets receive proportionally fewer new objects. When no backend fits,
  creation fails with `503 storage_full`.
- **Soft cap:** Usage checks are check-then-act, so concurrent placements can
  transiently overshoot (`requests.Reserve` reads and writes inside one
  transaction; `secrets.CreateLarge` reads before its transaction), and
  asynchronous deletes let the aggregate drift from true bucket usage. Set
  ceilings below provider hard caps (for example 90% of a free tier) so the
  margin absorbs the drift and the delete sweep's lag. Deletion jobs record the
  backend in the event `backend` field, and per-backend reconciliation cursors
  (`*_reconciliation_cursor_v2`, created on a backend's first reconciliation
  pass) and pending claims (`*_reconciliation_pending_v2`) keep the buckets
  independent.
- **Legacy migration:** Startup migration refuses to start while any row or
  unpublished delete event still carries pre-registry identifiers (`s3_object`,
  `r2_object`); rename them first via
  [storage-backend-rename.md](../runbook/storage-backend-rename.md). Legacy
  cursors and pending claims are dropped by migration so reconciliation
  re-discovers surviving orphans under the new names.

### Upload and Download Mechanics

- Object storage receives client-encrypted age files only. Uploads use
  presigned PUTs signed at the exact age file length.
- Downloads never use presigned GETs. Open streams the object through the API,
  starting the bucket read before the open commits and enqueueing the delete
  job after streaming completes.
- Because the open transaction deletes the `secrets` row, it inserts a
  `secret_open_grace` row (`object_key`, deadline 35 minutes later, past the
  30-minute stream limit) to keep reconciliation away from the in-flight body.
  After the deadline, reconciliation deletes any lingering object and the
  reaper drops the grace row
  ([age format v1](../../contracts/age-format-v1.md#api-mapping)). Because the
  grace row carries no size, a streaming body stops counting toward the
  placement ceiling—the same small under-count consumed requests already have.
- Never commit bucket names, credentials, presigned URLs, or production domains
  to the public repository.
- In the browser, ZIP preparation and encryption report indeterminate progress;
  large uploads report `XMLHttpRequest` upload bytes (remaining indeterminate
  when the transport cannot measure a total). Reaching 100% upload means only
  that the bytes were sent; the link is ready only after `/finalize` succeeds.
  Cancelling a PUT stops that browser attempt and prevents a later finalize or
  share result; any staged object still follows the pending-upload expiry and
  orphan cleanup policy.

## Request Storage

[Request links](request-links.md) use separate API-owned metadata and
inline/object storage bounded by the original request deadline:

- **Inline:** `internal/requests/store.go` stores one inline `bytea` payload,
  removes payload and encrypted metadata transactionally on open or revoke, and
  retains only owner metadata and the bounded acceptance receipt until the
  deadline. `internal/secrets/reaper.go:ClaimOnce` runs the bounded request
  purge, cascading payload deletion with no NATS job needed.
- **Large objects:** Reservations allocate unique staging and final keys under
  `managed/requests/`. `internal/requests/large.go` verifies the bounded actual
  GET length and SHA-256, then PUTs those exact bytes to the stable server-only
  final key before the accepting transaction (never copying a mutable source
  after verification). Active reservations protect both keys; submitted requests
  protect only the final key. A failed/lost PUT or losing finalizer never
  deletes the final key. Open loads and verifies the object before consuming;
  a failed read returns `503` without consuming.
- **Reconciliation:** Revoke, open, expiry, and abandon enqueue key-only
  cleanup transactionally. `internal/requests/cleanup.go` maintains an
  independent per-backend cursor and pending-claim table, scanning one bounded
  page of `managed/requests/` every reaper tick even if expiry or sender scans
  fail. Terminal worker acks fence claims by job ID, and repeated listing
  continues after request metadata expires, so late PUTs receive new cleanup
  jobs indefinitely. Request objects are never swept using sender-secret
  live-row checks.

## Deletion Semantics

Deleting a secret means Flick stops serving its ciphertext and no server
component knows the passphrase or derived key.

### Opened Means Forgotten

A successful open deletes the `secrets` row, its inline payload, and its
`secret_management` row in the open transaction
(`internal/secrets/store.go:OpenTx`). Afterwards, the API holds no record that a
delivery existed under that ID: management status, cancellation, recipient
metadata, and any repeated open all return the unknown-ID response.

- Inline opens enqueue no cleanup job.
- Object-backed opens keep only `secret_open_grace` (`object_key`, 35-minute
  deadline) and enqueue one `delete_oci_object` job after streaming. Because
  managed keys use `managed/secrets/{id}`, the grace row and outbox job
  reference the ID until the reaper prunes the published outbox row 1 hour
  after publish (`internal/events/outbox.go:PublishedRetention`,
  [event contract](event-contract.md#outbox)). A `failed` outbox row is kept
  for diagnosis and can hold the key until it publishes.
- Aggregate `usage_counters` record opens without IDs. Locked, cancelled, and
  unavailable deliveries follow their documented retention.

**Residual risk:** Deleted ciphertext bytes may remain on disk in PostgreSQL
dead tuples until autovacuum reclaims them, or in backups. Runbooks must
document this residual risk.

Cleanup jobs are idempotent: missing secrets, missing inline payloads, missing
objects, and already consumed/expired rows all succeed.

## Management Retention and Late-Upload Reconciliation

[Sender management v1](../../contracts/sender-management-v1.md) defines the
management lifecycle. Management token hashes and terminal outcomes (`locked`,
`cancelled`, `unavailable`) expire at the original secret deadline. Early
payload cleanup preserves that outcome until expiry, and expiry sweeps purge
management records and consumed secret metadata after lockout, while an open
deletes the management record immediately (see Opened Means Forgotten above).
Cancellation removes the live secret and inline payload in the same transaction
as any object-delete job. No account history or content-retention extension is
introduced.

Managed S3 payloads live under the exclusive, never-reused
`managed/secrets/{id}` prefix:

- **Two deletion paths:** Immediate transactional outbox jobs handle normal
  cleanup; recurring API-owned `ListObjectsV2` scans of `managed/secrets/`
  catch late or orphaned uploads by checking live-row protection and enqueueing
  deletes via the outbox.
- **State and fencing:** The API stores one generation-fenced cursor per
  backend (`object_reconciliation_cursor_v2`) and one pending job ID per
  backend and key (`object_reconciliation_pending_v2`), both read and written
  by `internal/secrets/reconciliation.go`. Persisted pagination and pending
  claims survive restarts. Invalid provider cursors restart a pass; other
  listing failures retain the cursor and claims for retry. Expiry and listing
  run in separate bounded batches per tick, so a failed expiry batch does not
  prevent listing.
- **Acknowledgements and scope:** Workers acknowledge terminal receipts via the
  [internal API](../../contracts/internal-api.md), allowing a fresh job ID if a
  late PUT reappears. No finite PUT completion deadline or permanently
  retained secret tombstone is assumed. Legacy keys and objects outside
  `managed/secrets/` are excluded. Reconciliation removes current objects only;
  provider versions, replicas, backups, and retention locks remain
  operator-owned residual risks. Failed listing or blocked deletion must stay
  visible and retryable and never counts as erasure.
- **Permissions and bucket settings:** Managed storage adds prefix listing to
  the existing Get/Head/Put/Delete permissions (see "Backend Naming and
  Permissions" in [env contract](env-contract.md)). No new bucket-setting
  startup gate or automatic policy change is introduced. Provider lifecycle is
  an optional backstop, not an assumed configuration or deletion SLA.
