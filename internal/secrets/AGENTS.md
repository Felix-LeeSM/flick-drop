---
type: Agent Guide
title: internal/secrets Guide
description: Secret lifecycle states, expiration reaper, atomic access-attempt lockout, sender management revocation, and object reconciliation rules.
tags: [agent-guide, go, secrets]
---

# `internal/secrets/` Guide

Owns the secret lifecycle domain: creation (inline and large), metadata lookup,
consumption, expiration, and cleanup decisions.

## Lifecycle

A secret moves through these states:

- `active`: Ciphertext is present and openable until `expires_at`.
- `pending_upload`: Large secret staged by `store.go:Store.CreateLarge` while
  awaiting `store.go:Store.Finalize`. The browser uploads to object storage via
  a presigned PUT whose signature pins `Content-Length`
  (`internal/storage/presigned.go:Client.PresignPUT`). `/finalize` HEADs the
  object, checks that its size matches `store.go:CreateLargeInput.SizeBytes`
  (the exact age file length the client announced at create), and activates the row (`store.go:Store.activateSecretTx`).
- **Reaped:** Hard-deleted by `reaper.go:Reaper`, described in the
  `## Expiration Reaper` section of `internal/secrets/AGENTS.md`.
- **Opened:** Forgotten on read. `store.go:Store.OpenTx` deletes the `secrets`
  row, its inline payload (cascade), and its `secret_management` row inside the
  open transaction, so every later request for the ID gets the unknown-ID
  response (`ErrNotFound`, `ErrManagementUnavailable`). An object-storage body
  that may still be streaming gets a `secret_open_grace` row holding only
  `object_key` and `grace_until` (`age.go:openObjectGrace`).
  `reconciliation.go:protectObjectTx` reads that row and keeps the object while
  `grace_until` is in the future; `management.go:purgeManagementTx` deletes the
  row after the deadline.

Small payloads (at or below the inline threshold) store inline `bytea` rows in
`secret_payloads.ciphertext` (`store.go:Store.Create`, backend
`store.go:StorageSQLite` = `sqlite_blob`). Large payloads use object storage
(`store.go:Store.CreateLarge`, backend chosen from `FLICK_STORAGE_BACKENDS` by
`internal/storage/registry.go:Registry.Choose`). Both share the `secrets` table
and differ only in `storage_backend`. Core types (`KDFParams`, `CreateInput`,
`CreateLargeInput`, `CreateLargeResult`, `Secret`, `Metadata`) live in
`store.go`.

## Expiration Reaper

`reaper.go:Reaper` runs on an interval (`reaper.go:RunReaper`) and claims
reclaimable rows atomically per batch via `reaper.go:claimReclaimableSQL`:

- `active` rows past `expires_at` (active expiry).
- `pending_upload` rows past the earlier of `expires_at` and
  `created_at + PendingTTL` (`store.go:Store.PendingTTL`; abandoned uploads
  that never called `/finalize`).

Claims use `FOR UPDATE SKIP LOCKED` and set `reclaim_enqueued_at` so concurrent
API replicas process disjoint batches without double-claiming. Ordering by a
unified reclaimable-since timestamp prevents active-expiry backlogs from
starving abandoned uploads. Reaped secrets are hard-deleted (ciphertext and
metadata); non-`sqlite_blob` rows enqueue an outbox event for object-storage
deletion.

## Access Attempts

Invalid access-proof attempts increment a server-side counter without storing
passphrases or keys. `store.go:recordFailedAccessTx` runs the increment and
lockout in a single atomic `UPDATE ... RETURNING`, preventing concurrent final
attempts from double-recording the lockout or usage counter.

When that update matches 0 rows, `recordFailedAccessTx` returns `ErrNotFound`
if a concurrent open or revoke deleted the row, or `ErrConsumed` if a
concurrent final attempt locked it. After `store.go:maxFailedAccessAttempts`
(5), the secret is marked consumed and its payload is removed.

## Directory Structure

- Keep lifecycle flows readable and close together.
- `store.go`: Create, open, consume, and large-secret SQL and types.
- `reaper.go`: Expiry and orphan reclaim.
- `errors.go`: Sentinel errors.
- `management.go`: Independent random capabilities (stored as SHA-256 hashes),
  authenticated status reads without loading payloads, and bounded metadata
  purges at the original expiry. `reaper.go:ClaimOnce` runs the bounded purge
  even for locked managed secrets (legacy locked-row retention is unchanged).
  Opened secrets keep no outcome; the management row is deleted at open and
  `opened` is never written.
- `management.go:Revoke`: Authenticates and commits cancellation with payload
  deletion and the required object-delete outbox record. A failed `COMMIT`
  aborts server-side and `database/sql` returns the connection to the pool, so
  no manual rollback runs. If
  a concurrent open, lockout, or revoke commits first (no row or 0 deleted
  rows), `Revoke` re-reads via `management.go:Store.management` and responds as
  if the winner committed first: opened returns
  `management.go:ErrManagementUnavailable` (the unknown-ID 404), locked returns
  `management.go:ErrNotCancellable`, and cancelled returns idempotent cancelled
  status (`contracts/sender-management-v1.md`).
- `reconciliation.go:Reaper.ReconcileOnce`: Scans only `managed/secrets/`
  (`management.go:managedObjectPrefix`) per configured backend with a
  per-backend cursor, protects live rows, and commits the generation-fenced
  cursor with per-key pending jobs. `Store.AcknowledgeObjectCleanup` clears
  only the matching key/job-ID claim.
- Do not add generic utility folders.

## Rules

- Assume the server never knows plaintext, passphrases, or derived keys.
- Share links expose only secret IDs.
- `Finalize` must guard the pending-to-active flip against reaper races:
  require `reclaim_enqueued_at is null`. 0 affected rows means the row was
  reaped or claimed for reclaim, or another replica already finalized it, so
  `store.go:Store.activateSecretTx` re-reads the row and treats already-active
  as idempotent success (no byte recount) and any other row (missing, or
  claimed for reclaim) as `errors.go:ErrNotFound`. Neither `OpenTx` nor
  `Finalize` holds a row lock (`FOR UPDATE`) while object `Open`/`Head` runs.
- Deletion semantics must match the documented residual-risk model.
- Inject storage, event, and DB dependencies explicitly (`store.go:Store` holds
  `*sql.DB`, `*storage.Registry`, and `outboxEnqueuer`; `reaper.go:NewReaper`
  takes `outboxEnqueuer` declared in `reaper.go`). Never use hidden globals.
