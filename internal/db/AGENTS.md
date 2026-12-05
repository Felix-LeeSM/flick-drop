---
type: Agent Guide
title: internal/db Guide
description: PostgreSQL connection setup, advisory-locked idempotent migrations, UTC timestamptz scanning, and read-only storage usage aggregation.
tags: [agent-guide, go, postgres, db]
---

# `internal/db/` Guide

Owns PostgreSQL connection setup, migrations, and low-level database helpers
for both `flick_api` and `flick_worker`.

## Connection and Migrations

- **Driver and pool:** `postgres.go:OpenPostgres` opens a `pgx/v5/stdlib` pool
  (`CGO_ENABLED=0`, no SQLite driver in the binary).
- **UTC `timestamptz` scanning:** `postgres.go:OpenPostgres` registers a
  `timestamptz` codec with `ScanLocation: time.UTC` on every connection so
  scanned timestamps never inherit the host's `time.Local` before entering UTC
  JSON and headers
  (`internal/db/postgres_test.go:TestOpenPostgresScansTimestamptzAsUTC`).
- **Startup retry:** `postgres.go:OpenPostgres` retries its initial ping once
  per second for up to 30 seconds (`postgresStartupWait`) to tolerate
  Kubernetes `NetworkPolicy` admission lag (`deploy/base/postgres.yaml`). A
  wrong DSN still fails with the last error
  (`internal/db/postgres_test.go:TestOpenPostgresWaitsForAPostgresThatIsNotReachableYet`,
  `internal/db/postgres_test.go:TestOpenPostgresFailsOnceTheStartupWaitIsOver`).
- **Advisory-locked migrations:** `migrations.go:MigrateAPI` owns `flick_api`
  and `migrations_worker.go:MigrateWorker` owns `flick_worker`. Each acquires a
  session-level `pg_advisory_lock($1)` and calls `pg_advisory_unlock` on the
  same pinned `*sql.Conn` using distinct keys (`migrations.go:apiMigrateLockKey`,
  `migrations_worker.go:workerMigrateLockKey`) so concurrent replica boots do
  not race DDL.

## Directory Structure

- Keep connection setup, migration execution, and transaction helpers in
  separate files.
- If embedded migrations outgrow these files and move to `migrations/`, add a
  local `AGENTS.md` there first.
- Do not add domain-specific repositories here unless the boundary is
  explicitly documented.

## Rules

- Preserve `flick_api` and `flick_worker` database separation; each service
  connects with its own least-privilege role.
- Keep every statement in `MigrateAPI` and `MigrateWorker` idempotent; both run
  on every replica boot behind the advisory lock.
- Use Postgres dialect SQL only: `$n` placeholders, native `timestamptz`
  comparisons, `bytea` payloads, and `FOR UPDATE SKIP LOCKED` for multi-replica
  claims. Never use SQLite syntax (`?`, `datetime()`, `julianday()`,
  `zeroblob`, `insert or ignore`, `LastInsertId`).
- Never store plaintext secret content, passphrases, derived keys, real
  credentials, or production identifiers in migrations or fixtures.

## Read-Only Domain Aggregation

`storage_usage.go:StorageObjectBytes` is the sole exception to the no-domain-repository
rule. It aggregates `size_bytes` across `secrets` and `requests` for each
configured backend name in `backends`
(`internal/storage/registry.go:Registry.Names`; the returned map has those
exact keys) to enforce per-backend placement ceilings in
`requests.Store.Reserve` and `secrets.Store.CreateLarge`
(`docs/architecture/storage-model.md`).

`StorageObjectBytes` is read-only; the secrets and requests stores remain the
sole writers of their tables. `RowQueryer` accepts `*sql.DB` or `*sql.Tx` so
`requests.Store.Reserve` can read inside its reservation transaction while
`secrets.Store.CreateLarge` passes `*sql.DB` before its transaction. Under
`READ COMMITTED`, concurrent placements can still overshoot, so the per-backend
ceiling is a soft cap.

## Legacy-Schema Boundary

`MigrateAPI` intentionally omits SQLite-era repair passes (AES-GCM/RSA table
drops, CHECK-widening rebuilds, opened-secret backlog purges). Databases arrive
either fresh or via the SQLite cutover runbook already at the current schema.
Do not add historical repair passes here; add new idempotent steps for new
schema changes.
