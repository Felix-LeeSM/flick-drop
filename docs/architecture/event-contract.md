---
type: Architecture
title: Event Contract
description: NATS JetStream stream/consumer settings, job payload schema, outbox publishing and retention, worker lease/retry semantics, and reconciliation acks.
tags: [architecture, nats, events, worker]
status: stable
---

# Event Contract

Flick uses NATS JetStream for asynchronous API-to-worker jobs.

## Stream

```text
stream: FLICK_JOBS
subject: flick.jobs
storage: file
retention: work queue
```

Configured via `FLICK_NATS_URL`, `FLICK_NATS_STREAM`, and
`FLICK_NATS_JOB_SUBJECT`.

## Payload

Schema: `contracts/events/job.schema.json`.

Payloads carry IDs and small explicit metadata fields only (no arbitrary
extension objects). Never include plaintext secret contents, passphrases, derived
keys, ciphertext bodies, or production credentials.

```json
{
  "job_id": "job_01hxy",
  "kind": "delete_oci_object",
  "object_key": "managed/secrets/sec_01hxx",
  "reason": "consumed",
  "backend": "oci",
  "requested_at": "2026-06-16T03:00:00Z",
  "trace_context": {
    "traceparent": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
  }
}
```

- **`trace_context`:** Optional W3C trace context (`traceparent`, optional
  `tracestate`) injected at outbox enqueue time so the worker continues the
  producer's trace (`internal/events/job.go:JobEvent.TraceContext`). Telemetry
  IDs only; omitted when tracing is disabled.
- **`backend`:** Operator-chosen backend name from `FLICK_STORAGE_BACKENDS`
  matching `^[a-z][a-z0-9]{0,15}$` (`storage.ValidBackendName`), never a
  private bucket name. Required for `delete_oci_object`
  (`internal/events/job.go:JobEvent.Validate`). Workers resolve delete targets
  by this field (`internal/worker/cleanup.go:CleanupHandler`) and permanently
  fail jobs naming an unconfigured backend rather than deleting against another
  bucket. API and worker must share the same `FLICK_STORAGE_BACKENDS` list.
- **Legacy jobs:** Pre-registry jobs carrying `s3_object`, `r2_object`, or an
  empty `backend` are rejected. See
  [storage-backend-rename.md](../runbook/storage-backend-rename.md); the
  upgrade drops legacy pending claims
  (`internal/db/storage_backends.go:retireLegacyStorageBackendChecks`) so
  reconciliation re-queues surviving managed objects under their new backend
  names.

## Outbox

The API publishes through the `outbox_events` table:

1. Commit the domain change and `outbox_events` row in one `flick_api`
   transaction.
2. The publisher loop reads pending rows and sends `payload_json` to
   `FLICK_NATS_JOB_SUBJECT`.
3. On broker ack, mark the row `published`; on failure, record `last_error` and
   schedule backoff retry.

**Pruning published rows:** Because payloads reference object keys
(`managed/secrets/{id}`) and secret IDs while JetStream's work-queue drops
acked messages, each API reaper tick (`internal/secrets/reaper.go:ClaimOnce`)
calls `internal/events/outbox.go:PurgePublishedTx` to delete up to one reaper
batch of `published` rows older than `PublishedRetention` (1 hour).
`internal/db/migrations.go:MigrateAPI` also prunes any backlog older than 1
hour. `pending` and `failed` rows are never pruned until they publish and age
out.

## Consumer

Durable pull consumer defaults:

```text
durable: flick-worker
ack policy: explicit
max deliver: unlimited (-1)
batch size: 8
retry delay: 5 seconds
```

Message disposition:

- Valid job succeeded or already completed: `ack`
- Duplicate delivery while job is actively leased: delayed `nak`
- Transient processing error below retry limit: delayed `nak`
- Invalid payload: `term`
- Terminal dead-letter result: `term`

Invalid payloads are terminated immediately because they cannot become valid
without a new producer write; dead-lettered jobs are terminated once recorded
in `flick_worker`.

## Worker Semantics

Jobs are at-least-once and every handler must be idempotent:

- Duplicate `job_id`: skip side effects after prior success.
- Missing secret or missing object: treat cleanup as success.
- Transient API, storage, or NATS error: retry.
- Repeated failure: dead-letter with sanitized error summary.

**Error sanitization:** Worker error text and dead letters never carry an
object key. Failed `delete_oci_object` jobs record only job ID, reason, and
backend (`internal/worker/cleanup.go:objectDeleteError` masks keys in SDK
errors), and `dead_letters.payload_json` omits `object_key`
(`internal/worker/processor.go:deadLetterPayloadJSON`). Dead letters are not
replayed; after dead-letter ack releases the API claim, reconciliation re-lists
any surviving managed object and queues a fresh job. Dead-lettered
`delete_secret` jobs retain `secret_id`.

**Leases and failure budget:**

- `flick-worker` owns `flick_worker` (`internal/db/migrations_worker.go:MigrateWorker`)
  and calls internal API endpoints for `flick_api` mutations.
- `internal/worker/store.go` holds a 1-minute lease per attempt from
  `job_receipts.updated_at`. Redeliveries during an active lease retry without
  running the handler or acking. Once expired, the next delivery closes the
  interrupted attempt (`failed` with `NULL` error) and starts a new attempt in
  one transaction. Workers sharing a database must share synchronized clocks.
- `internal/worker/processor.go` gives handlers a 30-second context deadline so
  cancellation and receipt persistence finish inside the 1-minute lease.
- Three recorded handler failures (non-`NULL` errors) dead-letter a job
  atomically with attempt fencing; interruptions, active duplicates, and
  receipt-DB errors do not consume this budget. Because JetStream `max deliver`
  is unlimited, a permanent worker-DB outage requires operator intervention
  rather than silently dropping cleanup.
- For stranded receipts or messages, see
  [worker-recovery.md](../runbook/worker-recovery.md).

**Request-link cleanup:** Inline [request links](request-links.md) emit no
worker events (open, revoke, and reaper expiry delete payloads directly in
`flick_api`). Large requests reuse `delete_oci_object` with existing reasons
(scans use `orphan`) and maintain separate per-backend
`request_reconciliation_cursor_v2` and `request_reconciliation_pending_v2`
tables (`internal/requests/cleanup.go`).

## Cancellation and Reconciliation

[Sender management v1](../../contracts/sender-management-v1.md) cancellation
commits its outcome, API access block, inline removal, and object-delete outbox
rows atomically using reason `manual`. Recurring reconciliation scans use
`delete_oci_object` with reason `orphan`.

- **Per-tick scans:** Each reaper tick scans one bounded page of
  `managed/secrets/` (`internal/secrets/reconciliation.go`) and one independent
  bounded page of `managed/requests/` (`internal/requests/cleanup.go`) per
  configured backend, keeping per-backend generation-fenced cursors and
  per-key pending claims with no lease timeout. Live active, pending, reserved,
  and accepted-final objects are protected, and failures in one scan never
  block the other.
- **Worker acknowledgements:** For every `delete_oci_object` under
  `managed/secrets/` or `managed/requests/`, the worker persists its terminal
  receipt (`succeeded` or `dead`) first, then calls
  `POST /internal/object-reconciliation/ack` with backend, object key, and job
  ID before NATS Ack/Term ([internal-api.md](../../contracts/internal-api.md)).
  Immediate cleanup jobs also ack (unmatched IDs are no-ops).
- **Ack retries and fencing:** Ack failures retry independently of the handler
  failure budget without repeating `DELETE`. Both success and dead-letter acks
  release the matching claim so later scans can queue a fresh job if an object
  remains or reappears; stale acks cannot clear newer claims.
- **Upgrade order:** Deploy acknowledgement-capable workers supporting both
  `managed/secrets/` and `managed/requests/` (and wait for all old worker
  pods, including terminating ones, to exit) before enabling new API scanners.
  During worker-first rollout, an older API returns `404` or `400` on ack and
  the worker retries until the API upgrades. Never roll back workers to a
  non-acknowledging version while reconciliation claims exist. See
  [k3s-base.md](../runbook/k3s-base.md#apply).
- A worker with object storage disabled fails managed deletions rather than
  reporting success. Cleanup is eventual with no finite deletion SLA.
