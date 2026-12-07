---
type: Architecture
title: Database Schema
description: PostgreSQL schema, ownership split between flick_api and flick_worker databases, request and reconciliation tables, and dialect rules.
tags: [architecture, postgres, database, schema]
status: stable
---

# Database Schema

Flick splits ownership across two PostgreSQL logical databases on one
PostgreSQL 17 instance, each owned by a least-privilege role.

## Ownership

```text
flick_api database
  owner role: flick_api
  owner service: flick-api

flick_worker database
  owner role: flick_worker
  owner service: flick-worker
```

The worker must not mutate the `flick_api` database directly. It calls internal
API endpoints for API-owned mutations.

Both stores run on Postgres (with `modernc.org/sqlite` removed). An existing
self-hosted deployment migrating from SQLite reaches this schema through the
SQLite cutover runbook (`docs/runbook/postgres-cutover.md`): `flick-api
migrate` and `flick-worker migrate` create the empty schema, then
`scripts/ops/migrate-sqlite-to-postgres.sh` loads a current-release database.
The migration code intentionally carries no SQLite-era repair passes.

## `flick_api` database

`MigrateAPI` (`internal/db/migrations.go`) creates every table below on each
API start, idempotently, holding one session-level `pg_advisory_lock`.

```sql
create table secrets (
  id text primary key,
  kind text not null check (kind in ('text', 'file')),
  -- 'sqlite_blob' = inline payload; otherwise a FLICK_STORAGE_BACKENDS name.
  storage_backend text not null constraint secrets_storage_backend_name
    check (storage_backend = 'sqlite_blob' or storage_backend ~ '^[a-z][a-z0-9]{0,15}$'),
  storage_key text not null,
  access_kdf_params_json text,
  access_proof_hash text,
  wrapped_identity text,
  encrypted_filename text,
  content_type text,
  size_bytes bigint not null check (size_bytes >= 0),
  max_views integer not null default 1 check (max_views > 0),
  view_count integer not null default 0 check (view_count >= 0),
  failed_access_count integer not null default 0 check (failed_access_count >= 0),
  state text not null default 'active' check (state in ('active', 'pending_upload')),
  expires_at timestamptz not null,
  consumed_at timestamptz,
  created_at timestamptz not null,
  updated_at timestamptz not null,
  reclaim_enqueued_at timestamptz,
  check ((access_kdf_params_json is null) = (access_proof_hash is null)
    and (access_proof_hash is null) = (wrapped_identity is null))
);

create index idx_secrets_expires_at on secrets(expires_at);
create index idx_secrets_consumed_at on secrets(consumed_at);
create index idx_secrets_storage_key on secrets(storage_key);
-- Covers both reaper conditions (active expiry and pending_upload orphan).
create index idx_secrets_reclaim_pending on secrets(state, expires_at, created_at)
  where reclaim_enqueued_at is null and consumed_at is null;

create table secret_payloads (
  secret_id text primary key,
  ciphertext bytea not null,
  created_at timestamptz not null,
  foreign key (secret_id) references secrets(id) on delete cascade
);

create table secret_management (
  secret_id text primary key,
  token_hash bytea not null check (length(token_hash) = 32),
  expires_at timestamptz not null,
  outcome text check (outcome in ('opened', 'locked', 'cancelled', 'unavailable'))
);

create index idx_secret_management_expires_at
  on secret_management(expires_at, secret_id);

-- Streaming protection for an opened bucket body whose secret row is gone.
-- No secret ID column, kind, or size.
create table secret_open_grace (
  object_key text primary key,
  grace_until timestamptz not null
);

create index idx_secret_open_grace_until on secret_open_grace(grace_until);

-- Per-backend reconciliation state; the reconciler inserts a configured
-- backend's row on its first pass.
create table object_reconciliation_cursor_v2 (
  backend text primary key constraint object_reconciliation_cursor_v2_backend_name
    check (backend ~ '^[a-z][a-z0-9]{0,15}$'),
  continuation_token text not null default '',
  generation integer not null default 0
);

create table object_reconciliation_pending_v2 (
  backend text not null,
  object_key text not null,
  job_id text not null unique,
  primary key (backend, object_key)
);

create table outbox_events (
  id text primary key,
  subject text not null,
  payload_json text not null,
  state text not null default 'pending'
    check (state in ('pending', 'published', 'failed')),
  attempts integer not null default 0 check (attempts >= 0),
  next_attempt_at timestamptz not null,
  published_at timestamptz,
  last_error text,
  created_at timestamptz not null,
  updated_at timestamptz not null
);

create index idx_outbox_events_state_next_attempt
  on outbox_events(state, next_attempt_at);

create table usage_counters (
  day text not null,
  metric text not null,
  count bigint not null default 0 check (count >= 0),
  primary key (day, metric)
);
```

`usage_counters` (`internal/usage`) records committed usage events as daily
aggregate counts, so usage history survives the hard deletion that expiry and
reclamation apply to `secrets` and `requests` rows. The secrets and requests
stores increment one row per event inside the same transaction as the state
change it describes (`internal/usage.Increment` upserts `count`); deletion and
cancellation are never subtracted. Rows carry counts only — no IDs, IPs, user
agents, or content metadata — and are never purged, which keeps the table at
one row per UTC day per metric. There is no HTTP reader: the table is the
durable record, inspected through ops-side DB access, while the live scraped
view rides the Prometheus counters (`flick_secret_created_total`,
`flick_request_submitted_total`, …) served on `/metrics`.

Bodies (`secret_payloads.ciphertext` or the bucket object), `encrypted_filename`,
and `wrapped_identity` are age files ([age format v1](../../contracts/age-format-v1.md));
the last two are stored base64. `size_bytes` is the exact body age file length.
`wrapped_identity` is the Model A identity wrapped by an age scrypt passphrase
file; only the verified open returns it. Model B rows leave it, the access KDF,
and the proof hash NULL, which the table CHECK enforces.

`access_kdf_params_json` stores separate browser-side derivation parameters for
the one-time open proof. `access_proof_hash` stores a server-side hash of that
proof. The proof is not an encryption key and cannot directly decrypt the
payload.

## Request schema

M9 [request links](request-links.md) use separate API-owned metadata and inline/object storage.
`internal/db/requests.go:requestsTableSchema` and
`internal/db/requests.go:normalizeRequestsSchema`, both run by
`internal/db/migrations.go:MigrateAPI`, create the following tables and indexes
idempotently, without changing existing send secrets or worker tables:

```sql
create table requests (
  id text primary key,
  public_key text not null,
  fingerprint text not null,
  encrypted_note text,
  submission_token_hash bytea not null check (length(submission_token_hash) = 32),
  retrieval_token_hash bytea not null check (length(retrieval_token_hash) = 32),
  state text not null default 'waiting' check (state in ('waiting', 'uploading', 'submitted', 'consumed', 'cancelled', 'unavailable')),
  generation integer not null default 1 check (generation between 1 and 16),
  attempt_token_hash bytea check (length(attempt_token_hash) = 32),
  attempt_body_hash bytea check (length(attempt_body_hash) = 32),
  kind text check (kind in ('text', 'file')),
  size_bytes bigint check (size_bytes >= 0),
  envelope_json text,
  storage_backend text not null default 'sqlite_blob' constraint requests_storage_backend_name
    check (storage_backend = 'sqlite_blob' or storage_backend ~ '^[a-z][a-z0-9]{0,15}$'),
  upload_key text,
  final_key text,
  ciphertext_sha256 bytea check (length(ciphertext_sha256) = 32),
  reservation_expires_at timestamptz,
  consumed_at timestamptz,
  expires_at timestamptz not null,
  check ((attempt_token_hash is null) = (attempt_body_hash is null)),
  constraint requests_uploading_object check (state != 'uploading' or (storage_backend <> 'sqlite_blob' and upload_key is not null and final_key is not null and ciphertext_sha256 is not null and reservation_expires_at is not null and kind = 'file' and size_bytes is not null and envelope_json is not null and attempt_token_hash is not null)),
  constraint requests_submitted_object_keys check (state != 'submitted' or storage_backend = 'sqlite_blob' or (final_key is not null and ciphertext_sha256 is not null)),
  check (state != 'submitted' or (kind is not null and size_bytes is not null and envelope_json is not null and attempt_token_hash is not null))
);

create index idx_requests_expires_at on requests(expires_at, id);
create index idx_requests_reservations on requests(reservation_expires_at, id)
  where state = 'uploading';
create unique index idx_requests_upload_key on requests(upload_key)
  where upload_key is not null;
create unique index idx_requests_final_key on requests(final_key)
  where final_key is not null;

create table request_payloads (
  request_id text primary key,
  ciphertext bytea not null,
  foreign key (request_id) references requests(id) on delete cascade
);
```

Request table invariants:

- **Timestamps and hashes:** Timestamps are native `timestamptz` columns
  compared with `$n` parameter values, so the SQLite-era fixed-width text
  format and `julianday` arithmetic have no equivalent here. Only SHA-256 token
  hashes are stored. The immutable submission hash covers canonical envelope,
  kind, size, and ciphertext; duplicate attempts cannot overwrite content or
  extend the deadline. For object reservations the hash covers the expected
  ciphertext SHA-256 instead of inline ciphertext.
- **Generations and cancellation:** An expired/abandoned reservation atomically
  advances generation; ending generation 16 stores internal state
  `unavailable`, exposed as HTTP 404 for both capabilities. A cancelled pending
  reservation clears its attempt hashes; only accepted receipts survive
  open/revoke. Open/revoke clear payloads, envelope, `encrypted_note`, kind,
  and size in the same transaction.
- **Encrypted note and stream grace:** `encrypted_note` holds optional
  canonical base64 of an age-encrypted requester memo whose decryption identity
  stays solely in the submission URL fragment. An opened object-store request
  keeps `final_key` and records `consumed_at` while its body streams; the API
  clears the key when the stream ends, and the purge and reconciliation leave
  the row and object alone for 35 minutes after `consumed_at` in case that step
  never runs.
- **Expiry purge and ownership:** Public key, token hashes, minimal owner
  state, and attempt receipt expire at the original deadline; the API reaper
  purges them even after early consumption or cancellation. The worker never
  reads or writes request tables.

`normalizeRequestsSchema` adds the indexes, which cover expiry, pending
reservation deadlines, and unique non-null staging/final keys.

Request reconciliation has independent API-owned progress, never shared with
sender-secret cursors or claims:

```sql
create table request_reconciliation_cursor_v2 (
  backend text primary key constraint request_reconciliation_cursor_v2_backend_name
    check (backend ~ '^[a-z][a-z0-9]{0,15}$'),
  continuation_token text not null default '',
  generation integer not null default 0
);
create table request_reconciliation_pending_v2 (
  backend text not null,
  object_key text not null,
  job_id text not null unique,
  primary key (backend, object_key)
);
```

No cursor row is seeded by migration: `internal/requests/cleanup.go` inserts a
configured backend's cursor row (`on conflict do nothing`) on that backend's
first reconciliation pass, so adding a name to `FLICK_STORAGE_BACKENDS` needs no
schema change. `internal/requests/cleanup.go` scans each backend
separately and commits that backend's cursor generation, claims, and outbox
rows together. A worker terminal ACK removes only the matching
backend/key/job-ID claim, so later PUTs can receive a new cleanup job after
metadata is gone.

### Object backend names

The `storage_backend` and cursor `backend` checks accept any configured backend
name (`storage.ValidBackendName`, `^[a-z][a-z0-9]{0,15}$`) rather than a fixed
list, so operators add backends through `FLICK_STORAGE_BACKENDS` without a
migration. The checks are named (`secrets_storage_backend_name`,
`requests_storage_backend_name`, `requests_uploading_object`,
`requests_submitted_object_keys`,
`object_reconciliation_cursor_v2_backend_name`,
`request_reconciliation_cursor_v2_backend_name`) so later migrations can
address them directly.

Databases created before `FLICK_STORAGE_BACKENDS` enumerated the fixed
identifiers `s3_object` and `r2_object` in unnamed checks. After
`normalizeRequestsSchema`, `MigrateAPI` runs
`internal/db/storage_backends.go:retireLegacyStorageBackendChecks`:

1. It refuses to migrate, and the API fails startup, while any `secrets` or
   `requests` row or unpublished `outbox_events` delete job still names
   `s3_object` or `r2_object`, or an unpublished `delete_oci_object` job has no
   `backend`. The error points to the
   [storage backend rename runbook](../runbook/storage-backend-rename.md),
   which renames them to configured backend names
   (`docs/runbook/storage-backend-rename.sql`).
2. Otherwise, in one transaction, it deletes legacy cursor rows (scan positions
   only; the reconciler reseeds them under the new names) and legacy
   `*_reconciliation_pending_v2` claims, drops every check whose definition
   still mentions `s3_object`, and adds the named checks that are missing. A
   claim is removed only by an acknowledgement matching its backend, so a
   renamed claim could block reconciliation of its key forever; a dropped one
   lets the next pass re-find a surviving orphan under its new name, while a
   key any live row holds stays protected.

A fresh or already-upgraded database passes through as a no-op.

## `flick_worker` database

`MigrateWorker` (`internal/db/migrations_worker.go`) creates every table below,
idempotently, holding one session-level `pg_advisory_lock` distinct from the
API migration's key.

```sql
create table job_receipts (
  job_id text primary key,
  kind text not null,
  state text not null
    check (state in ('processing', 'succeeded', 'failed', 'dead')),
  attempts integer not null default 0 check (attempts >= 0),
  last_error text,
  first_seen_at timestamptz not null,
  updated_at timestamptz not null,
  completed_at timestamptz
);

create index idx_job_receipts_state_updated_at
  on job_receipts(state, updated_at);

create table job_attempts (
  id bigint generated always as identity primary key,
  job_id text not null references job_receipts(job_id),
  attempt integer not null,
  started_at timestamptz not null,
  finished_at timestamptz,
  result text not null check (result in ('running', 'succeeded', 'failed')),
  error text
);

create index idx_job_attempts_job_id on job_attempts(job_id);

create table dead_letters (
  job_id text primary key,
  kind text not null,
  payload_json text not null,
  error text not null,
  created_at timestamptz not null
);
```

`job_receipts.updated_at` also starts the one-minute processing lease.
`job_attempts` rows with `result = 'failed'` and `error IS NULL` record an
interrupted attempt whose outcome is unknown, not a handler failure. The worker
counts only failed attempts with a non-NULL error toward its three-failure limit.
The final failed attempt, `job_receipts.state = 'dead'`, and `dead_letters` row
are committed atomically. Recovery also honors failed attempts already stored
by earlier workers, without a schema migration. A dead-lettered
`delete_oci_object` stores its payload without `object_key`, and worker error
text names the job ID, reason, and backend instead of the key.
See [event contract](event-contract.md) for recovery and acknowledgement rules.

## PostgreSQL Dialect

Every store follows these PostgreSQL rules:

- `MigrateAPI` and `MigrateWorker` take a session-level `pg_advisory_lock`
  before running DDL, so concurrent replica boot cannot race `pg_type`
  catalog updates. The two services use different lock keys.
- Insert identity uses `INSERT ... RETURNING id`; `LastInsertId` is never
  used (`internal/worker/store.go:ReceiptStore.Start`).
- Worker job-lease acquisition is one conditional upsert
  (`internal/worker/store.go:Start`): `INSERT ... ON CONFLICT (job_id) DO
  UPDATE ... WHERE` that matches kind, excludes terminal states, requires an
  expired lease, and counts the failure budget — refused claims re-read the
  row to classify (`succeeded`/`dead`/live-lease/over-budget). Under
  `READ COMMITTED` Postgres re-evaluates the `WHERE` after row-lock waits, so
  concurrent starts can never both pass a stale snapshot check.
- Multi-replica claims use `FOR UPDATE SKIP LOCKED`: the outbox publisher
  (`internal/events/outbox.go:ClaimDueTx`), the secret reaper
  (`internal/secrets/reaper.go:claimReclaimableSQL`), and the request purge
  (`internal/requests/cleanup.go:PurgeExpiredTx`).
- The outbox publish batch is one transaction: `ClaimDueTx` takes SKIP LOCKED
  row locks, the NATS publish happens while the locks are held, and the marks
  commit atomically (`internal/events/publisher.go:PublishDue`).
- Timestamps compare natively as `timestamptz`; the SQLite fixed-width text
  RFC3339 comparisons and `julianday` arithmetic do not survive the port.
- Boolean arithmetic like `((a is not null) + (b is not null))` becomes
  `CASE WHEN ... THEN 1 ELSE 0 END` (`internal/db/storage_usage.go:StorageObjectBytes`).
- Failed-access counting uses
  `UPDATE ... SET failed_access_count = failed_access_count + 1 ... RETURNING`
  so concurrent attempts cannot double-lockout or double-count
  (`internal/secrets/store.go:recordFailedAccessTx`).
- Every service pool sets the same explicit `MaxOpenConns`/`MaxIdleConns`/
  `ConnMaxLifetime` (`internal/db/postgres.go:PostgresMaxOpenConns`, 8/4/30m);
  the SQLite `SetMaxOpenConns(1)` single-writer limit is gone.

Vacuum and connection-policy tuning belong in the operations runbook because
they affect disk usage and residual ciphertext retention.

## M8 Management Metadata

`secret_management` has no cascading foreign key: orphan/payload reclamation
must not erase an authenticated outcome before the original expiry. SHA-256
hashes are 32-byte `bytea` values; raw management tokens are never persisted.
Expiry compares native `timestamptz` values. Existing secrets receive no
retroactive credential.

Outcome, grace, and reconciliation table rules:

- **Outcomes and open deletion:** `internal/secrets/store.go` records `locked`
  with the lockout transition; the reaper records orphan `unavailable` before
  deleting its secret row. A successful open deletes the `secrets` row (payload
  by cascade) and the `secret_management` row in the open transaction and
  writes no outcome; the CHECK still admits the retired `opened` value so rows
  carried over from a SQLite cutover database stay valid without a repair pass.
- **Open stream grace:** For an object-storage body (any `storage_backend`
  other than `sqlite_blob`) the open transaction inserts `secret_open_grace`
  (`object_key`, `grace_until` = open time + 35 minutes);
  `internal/secrets/reconciliation.go` protects that key until `grace_until`,
  and the reaper sweep deletes expired grace rows.
- **Expiry purge and cancellation:** Bounded reaper sweeps purge expired
  management rows and their consumed (locked) secret metadata, without changing
  locked-row retention. Public management reads enforce the deadline even while
  cleanup is delayed. Cancellation deletes its live row and inline payload
  after committing the `cancelled` outcome and required object-delete outbox
  record in the same transaction.
- **Reconciliation cursor and pending claims:**
  `object_reconciliation_cursor_v2` has one row per configured backend name,
  inserted by `internal/secrets/reconciliation.go` on that backend's first
  reconciliation pass; each row's generation fences concurrent listing results
  for that bucket, and its continuation token advances only with the page's
  outbox jobs (`internal/secrets/reconciliation.go`).
  `object_reconciliation_pending_v2` permits one outstanding job per backend
  and object key. A terminal worker acknowledgement deletes only the matching
  backend/key/job-ID triple. These tables have no foreign key to delivery or
  management rows, so late-object cleanup survives their expiry; completed
  claims leave no tombstone.
