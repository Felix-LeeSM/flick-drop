---
type: Contract
title: Sender Management Contract v1
description: Accountless sender management capability tokens, status/revocation HTTP surface, opened-means-forgotten semantics, and late-PUT object reconciliation.
tags: [contract, management, security]
status: stable
---

# Sender Management Contract v1

Defines accountless sender management capabilities, status and cancellation
endpoints (`contracts/openapi.yaml`), opened-means-forgotten semantics, and
late-PUT object reconciliation (worker acks in [internal-api.md](internal-api.md)).

## Capability and Browser Custody

For each new secret, the API generates 32 random bytes (`crypto/rand`) and
returns their unpadded base64url encoding once as `management_token` in the
create response. The API stores only the SHA-256 of the decoded bytes, rejects
noncanonical encodings, and compares hashes in constant time. Tokens are
independent of secret IDs, access proofs, and encryption keys; failed creations
never issue a token.

- **Browser URL and transport:** `/m/{id}#manage={management_token}`. The
  browser sends the token only via `Authorization: Bearer <token>` over HTTPS,
  never in paths, queries, recipient URLs, NATS events, logs, metrics, traces,
  or error reports. Token-bearing create and management responses set
  `Cache-Control: no-store`, pages set `Referrer-Policy: no-referrer`, and CORS
  permits `Authorization` only for the configured web origin.
- **Authority boundary:** The management URL holds no encryption key or access
  proof and cannot decrypt content or recover a lost Model B fragment key.
  Anyone holding the link can read status and cancel an unopened delivery until
  expiry; there is no rotation, recovery, account, or history endpoint.
- **In-memory recipient handoff:** After creation (including PUT + `/finalize`
  for large files), the browser navigates to `/m/{id}#manage=...` and passes
  the complete recipient URL through browser memory only, clearing it on exit
  and never writing it to `history.state`, `localStorage`, `sessionStorage`,
  IndexedDB, the URL, or the server.
- **Separate actions and leave warning:** The initial view offers copy, share,
  and QR for the recipient link separately from copying the private management
  link (never sharing `window.location.href` as the recipient link). Until the
  recipient link is handed off (`UrlField` `oncopied`, `NativeShareButton`
  `onshared`, QR open, or manual copy),
  `web/src/lib/components/ManageSecretPage.svelte` warns via SvelteKit
  `beforeNavigate` (browser unload prompt on reload/close; `window.confirm` on
  in-app navigation).
- **Reload or other device:** Shows status and cancellation only for both
  models without reconstructing even a Model A link: *"The recipient link is
  available only in the original creation session. Use the copy you saved or
  create a new delivery."* Management pages never call `/open`.

## HTTP Surface and Cancellation

Create responses (inline and staged-S3) include two additive fields alongside
`id`, `expires_at`, and optional `upload`:

```json
{
  "management_token": "<one-time-returned-base64url-token>",
  "management_expires_at": "<the-original-expires_at>"
}
```

`web/src/lib/api/secrets.ts:createLargeFileSecret` preserves these fields
across PUT and `/finalize`. CLI decoding (`internal/flickcli/client.go:Client.do`)
ignores unknown fields.

| Request | Success | Purpose |
| --- | --- | --- |
| `GET /api/secrets/{id}/management` | `200` status snapshot | Read status without consuming |
| `POST /api/secrets/{id}/revoke` with `{}` | `200` cancelled snapshot | Cancel active or pending delivery |

Snapshots contain only `id`, `status`, `expires_at`, `management_expires_at`
(equal to `expires_at`, never extended), and `can_cancel`.

Error and rate-limit behavior:

- Missing, malformed, wrong, expired, unknown, or already-opened tokens all
  return the identical `404` response with `Cache-Control: no-store`:
  `{"error":{"code":"management_unavailable","message":"management link is unavailable"}}`.
- Authenticated cancellation of `locked` or `unavailable` returns `409`
  `not_cancellable` with the safe status snapshot:
  `{"error":{"code":"not_cancellable","message":"Delivery cannot be cancelled"},"status":{...}}`.
- Repeated cancellation of `cancelled` returns `200` idempotently without
  enqueueing duplicate jobs.
- Malformed JSON returns `400`; rate limits return `429` (using a dedicated
  `managementLimiter` at `FLICK_OPEN_RATE_PER_MIN`, separate from proof-attempt
  lockouts); transient failures return `503`.
- Public recipient metadata keeps its own error behavior: opened secrets return
  unknown-ID `404 not_found` byte for byte, while `410` remains for locked and
  expired secrets.

## States, Expiry, and Minimum Metadata

Management authority ends at `expires_at` (checked in UTC with
`now < expires_at`) or immediately upon open.

| Status before expiry | Meaning | `can_cancel` |
| --- | --- | --- |
| `pending_upload` | Staged object awaiting `/finalize` before pending deadline | `true` |
| `active` | Available for one-time open | `true` |
| `locked` | Exhausted 5 invalid access-proof attempts | `false` |
| `cancelled` | Cancelled by sender before opening | `false` |
| `unavailable` | Pending upload reclaimed without activation | `false` |

There is no `opened` status (`internal/db/migrations.go:forgetOpenedSecrets`
removes any legacy ones).

### Opened Means Forgotten

When `OpenTx` commits, it deletes `secrets`, its inline payload, and
`secret_management` in one transaction. Every subsequent request for that ID
(status, revoke, metadata, repeated open) receives the unknown-ID response byte
for byte. A committed open is a release decision, not proof of human delivery.

Residual traces after an object-backed open:

- `secret_open_grace` holds only `object_key` (`managed/secrets/{id}`) and a
  35-minute deadline (30-minute stream cap + 5 minutes) until the reaper drops
  it.
- The `delete_oci_object` outbox row holds the key until pruned 1 hour after
  publish (or until published if `failed`). Inline opens enqueue no job.
- `usage_counters` counts opens without IDs.

### Metadata Storage and Polling

- `secret_management` (`secret_id`, `token_hash`, `expires_at`, nullable
  `outcome`) is created in the same transaction as `secrets` with no cascade
  from secret-row deletion, so early payload cleanup preserves `locked`,
  `cancelled`, and `unavailable` until `expires_at`.
- An elapsed pending-upload deadline (`min(created_at + PendingTTL, expires_at)`)
  reads as `unavailable` immediately even before the reaper runs.
- The API reaper purges expired management rows and consumed secret metadata in
  bounded sweeps even when `consumed_at` is set.
- Browser pages with an active snapshot count down locally to `expires_at`
  ("Management link expired"), clear details, and stop polling. Foreground
  polling runs at most once every 30 seconds, pauses when hidden, resumes on
  focus, and preserves an explicit retry state on network errors.

## Cancellation Transaction and Races

Revocation authenticates first, then conditionally mutates unexpired,
unconsumed `active` or `pending_upload` rows, committing the `cancelled`
outcome, blocking recipient access, deleting inline payloads, and enqueueing
any `delete_secret`/`delete_oci_object` outbox jobs (reason `manual`) in one
`flick_api` transaction. A failed commit rolls everything back.

`OpenTx`, lockout, cancellation, expiry, and `Finalize` use compatible
conditional mutations so exactly one terminal transition wins:

- A completed open wins over cancellation (losing cancel returns `404`).
- A completed cancellation blocks all later open and `Finalize` attempts
  (including a `Finalize` mid-HEAD).
- Worker object deletion is asynchronous and idempotent and does not revoke
  already-released ciphertext or guarantee physical erasure from backups.

## Late-PUT Cleanup Without a Completion Deadline

Presigned PUT expiry bounds request start authorization, not completion of
already-accepted uploads. Managed outbound S3 deliveries therefore use the
exclusive, never-reused `managed/secrets/{id}` prefix (request objects use
`managed/requests/`). Upload instructions are issued only after the secret and
management rows commit.

Recurring API reconciliation extends the expiration reaper:

1. **Paginated listing:** Runs `ListObjectsV2` on `managed/secrets/` up to the
   reaper batch size per tick, persisting a generation-fenced cursor that
   advances only on commit, restarts after a full pass, and resets safely on
   invalid cursors.
2. **Live-row protection:** Before enqueueing deletion, checks for a live
   unconsumed secret row (or `secret_open_grace` row) for that key. DB errors
   never count as absent rows.
3. **Fenced pending claims:** Enqueues `delete_oci_object` via the outbox with
   at most one pending claim per key. After committing a terminal receipt
   (`succeeded` or `dead`), the worker calls
   `POST /internal/object-reconciliation/ack` before NATS Ack/Term so only the
   matching job ID clears its claim. Ack failures retry without repeating
   `DELETE`.
4. **Reappearance handling:** Completed or dead-lettered jobs leave no
   permanent tombstone; if a late PUT reappears on a later scan, a fresh job ID
   is queued.

Reconciliation runs on reaper ticks (never on `/metrics`), requires
`ListObjectsV2` alongside Get/Put/Delete, and removes current objects only
(versioning, replicas, backups, and retention locks remain operator-owned
residual risks; see
[S3 presigned URL docs](https://docs.aws.amazon.com/AmazonS3/latest/userguide/using-presigned-url.html)
and [Oracle S3 SDK example](https://docs.oracle.com/en/learn/ocios-s3-api-cpp/)).

## Verification Scope

- Hash-only token storage, malformed/wrong/expired tokens, separate proof
  authority, CORS, `no-store`, and zero secrets in telemetry.
- All states across inline/S3 and Model A/B, exact expiry/pending boundaries,
  and consumed-row purging.
- Races between open, lockout, finalize, expiry, and revoke; rollback on outbox
  failure; idempotent retries.
- MinIO late-PUT tests: delete cancelled object, finish late PUT after metadata
  purge, resume mid-pagination, and verify a fresh job deletes the object.
- Failure injection on listing, DB lookup, enqueue, delete, and ack; live-row
  and non-`managed/secrets/` protection.
- Browser tests: initial recipient sharing, leave warning before/after handoff,
  Model B fragment preservation, reload/new-device isolation, opened-as-unavailable,
  lockout copy, and cancellation races.
