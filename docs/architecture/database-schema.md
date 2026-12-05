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

`flick-worker` never mutates `flick_api` directly; it calls internal API
endpoints for API-owned mutations. Legacy SQLite deployments migrate once via
[postgres-cutover.md](../runbook/postgres-cutover.md) (`flick-api migrate`,
`flick-worker migrate`, then `scripts/ops/migrate-sqlite-to-postgres.sh`).
Migrations intentionally carry no SQLite-era repair passes.

## `flick_api` Database

`MigrateAPI` (`internal/db/migrations.go`) creates every table below
idempotently on each API start while holding a session-level
`pg_advisory_lock`.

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

### Column Notes

- **`usage_counters` (`internal/usage`):** Records committed usage events as
  daily aggregate counts inside the state-change transaction (`usage.Increment`)
  so totals survive hard deletion of `secrets` and `requests`. Deletions and
  cancellations are never subtracted. Rows hold counts only (no IDs, IPs, user
  agents, or metadata) and are never purged. There is no HTTP reader; ops
  queries the table directly, while `/metrics` serves live Prometheus counters.
- **Age payloads and Model A fields:** Bodies (`secret_payloads.ciphertext` or
  object-storage files), `encrypted_filename`, and `wrapped_identity` are age
  files ([age format v1](../../contracts/age-format-v1.md); the latter two are
  base64-encoded). `size_bytes` is the exact body age file length.
  `wrapped_identity`, `access_kdf_params_json`, and `access_proof_hash` are set
  together for Model A and all `NULL` for Model B (enforced by CHECK). The
  access proof cannot decrypt the payload.

## Request Schema

[Request links](request-links.md) use separate API-owned tables created
idempotently by `internal/db/requests.go:requestsTableSchema` and
`normalizeRequestsSchema` (called from `MigrateAPI`):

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

Key invariants:

- Only SHA-256 token hashes are stored. `attempt_body_hash` covers canonical
  envelope, kind, size, and ciphertext (or expected `ciphertext_sha256` for
  object reservations), preventing overwrites or deadline extensions.
- Expired or abandoned reservations advance `generation` atomically; ending
  generation 16 moves the row to internal state `unavailable` (exposed as HTTP
  `404` for both capabilities).
- Cancelled pending reservations clear attempt hashes; only accepted receipts
  survive open or revoke. Open and revoke clear payloads, `envelope_json`,
  `encrypted_note`, `kind`, and `size_bytes` transactionally.
- `encrypted_note` holds optional base64 age ciphertext for the requester memo,
  whose decryption key lives only in the submission URL fragment.
- Opened object-backed requests retain `final_key` and `consumed_at` while
  streaming; the API clears `final_key` when streaming ends, and purge/reconcile
  protect the row and object for 35 minutes after `consumed_at` if that step
  never runs.
- Owner metadata and attempt receipts expire at `expires_at` and are purged by
  the API reaper. `flick-worker` never accesses request tables.

Request reconciliation uses independent per-backend tables:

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

`internal/requests/cleanup.go` inserts each configured backend's cursor row on
its first pass (`on conflict do nothing`), so adding a backend requires no
migration. Worker terminal acks delete only the matching backend/key/job-ID
claim.

### Object Backend Names

Named CHECK constraints (`secrets_storage_backend_name`,
`requests_storage_backend_name`, `requests_uploading_object`,
`requests_submitted_object_keys`,
`object_reconciliation_cursor_v2_backend_name`,
`request_reconciliation_cursor_v2_backend_name`) accept any
`storage.ValidBackendName` (`^[a-z][a-z0-9]{0,15}$`).

After `normalizeRequestsSchema`, `MigrateAPI` runs
`internal/db/storage_backends.go:retireLegacyStorageBackendChecks`:

1. Fails startup if any `secrets` or `requests` row or unpublished
   `outbox_events` delete job still references legacy `s3_object`/`r2_object`
   or omits `backend`, directing operators to
   [storage-backend-rename.md](../runbook/storage-backend-rename.md) and
   `docs/runbook/storage-backend-rename.sql`.
2. Otherwise, in one transaction, clears legacy cursor and pending-claim rows,
   drops unnamed checks mentioning `s3_object`, and adds any missing named
   checks. Fresh or upgraded databases pass through as a no-op.

## `flick_worker` Database

`MigrateWorker` (`internal/db/migrations_worker.go`) creates these tables
idempotently under its own session-level `pg_advisory_lock`:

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

`job_receipts.updated_at` anchors the 1-minute processing lease. Interrupted
attempts store `result = 'failed'` with `error IS NULL` and do not count toward
the 3-failure dead-letter budget. The final failure, `state = 'dead'`, and
`dead_letters` row commit atomically. Dead-lettered `delete_oci_object` rows
omit `object_key` from `payload_json` and error text ([event contract](event-contract.md)).

## PostgreSQL Dialect Rules

- **Advisory-locked DDL:** `MigrateAPI` and `MigrateWorker` take distinct
  session-level `pg_advisory_lock` keys before DDL so concurrent replica boots
  never race `pg_type`.
- **Insert identity:** Use `INSERT ... RETURNING id`; never `LastInsertId`
  (`internal/worker/store.go:ReceiptStore.Start`).
- **Atomic lease claims:** `internal/worker/store.go:Start` uses a single
  conditional upsert (`INSERT ... ON CONFLICT (job_id) DO UPDATE ... WHERE`)
  checking kind, non-terminal state, expired lease, and failure budget. Under
  `READ COMMITTED`, PostgreSQL re-evaluates `WHERE` after row-lock waits so
  concurrent claims cannot pass on stale snapshots.
- **Multi-replica batch claims:** Use `FOR UPDATE SKIP LOCKED` in
  `internal/events/outbox.go:ClaimDueTx`,
  `internal/secrets/reaper.go:claimReclaimableSQL`, and
  `internal/requests/cleanup.go:PurgeExpiredTx`.
- **Transactional outbox publish:** `internal/events/publisher.go:PublishDue`
  holds `SKIP LOCKED` row locks across the NATS publish and commits the
  published marks in one transaction.
- **Native types and expressions:** Compare timestamps as native `timestamptz`
  with `$n` parameters; use `CASE WHEN ... THEN 1 ELSE 0 END` instead of
  boolean addition (`internal/db/storage_usage.go:StorageObjectBytes`).
- **Atomic lockout counting:** `internal/secrets/store.go:recordFailedAccessTx`
  uses `UPDATE ... SET failed_access_count = failed_access_count + 1 ... RETURNING`
  so concurrent attempts cannot double-lockout.
- **Connection pool defaults:** `internal/db/postgres.go:PostgresMaxOpenConns`
  sets explicit pool bounds (`MaxOpenConns: 8`, `MaxIdleConns: 4`,
  `ConnMaxLifetime: 30m`). Vacuum and maintenance tuning live in
  [postgres-maintenance.md](../runbook/postgres-maintenance.md).

## Management Metadata

- `secret_management` has no cascading foreign key so payload reclamation does
  not erase terminal outcomes (`locked`, `cancelled`, `unavailable`) before
  `expires_at`. `token_hash` is a 32-byte SHA-256 `bytea` digest; raw tokens
  are never stored.
- `internal/secrets/store.go` writes `locked` on lockout; the reaper writes
  `unavailable` on orphan reclaim. A successful open deletes `secrets`, its
  inline payload, and `secret_management` atomically without writing `opened`
  (the CHECK still permits `opened` for rows imported from legacy SQLite
  cutovers).
- Object-backed opens insert `secret_open_grace` (`object_key`, `grace_until =
  open_time + 35 minutes`), protecting the streaming object until the reaper
  sweeps expired grace rows.
- Cancellation commits `cancelled`, removes the live secret and inline payload,
  and enqueues any object-delete outbox job in one transaction. Public
  management reads enforce `expires_at` even when cleanup lags.
- `object_reconciliation_cursor_v2` and `object_reconciliation_pending_v2` hold
  no foreign keys to delivery or management rows, allowing late-object cleanup
  to outlive metadata expiry without leaving tombstones.
