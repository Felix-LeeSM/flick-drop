---
type: Architecture
title: One-Time Request Links
description: Authority model, key custody, age encryption format, HTTP contract, large-upload reservations, and cleanup semantics for request links.
tags: [architecture, requests, crypto, storage]
status: stable
---

# One-Time Request Links

A requester creates a short-lived request and receives two separate links: a
shareable **submission link** and a private **retrieval link**. The first
accepted submission wins, and the requester can open its ciphertext once and
decrypt locally. There are no accounts, repeat submissions, permanent inboxes,
or recovery mechanisms.

## Product and Authority

Before creation, the requester client generates a fresh `age` identity and
sends only its public recipient to the API. The API issues independent 32-byte
random submission and retrieval tokens (unpadded base64url) and stores only
their SHA-256 hashes. Tokens are unrelated to key material and the request ID.

| Capability | Read submission instructions | Submit | Read owner status/revoke | Release ciphertext | Decrypt |
| --- | --- | --- | --- | --- | --- |
| ID alone | No | No | No | No | No |
| Submission token + recipient fingerprint | Yes | Once | No | No | No |
| Retrieval token | No | No | Yes | Once | No |
| age identity alone | No | No | No | No | Only with ciphertext |
| Private retrieval link (token + identity) | No | No | Yes | Once | Yes |

- **Submission URL:** `/r/{id}#submit=<token>&fp=<fingerprint>` (with optional
  `&mk=<memo-identity>` when an encrypted requester note is attached).
- **Private retrieval URL:** `/r/{id}/receive#receive=<token>&key=<identity>`.
- Fragments never enter HTTP requests. Tokens travel only in
  `Authorization: Bearer <token>`, never in paths or queries. Cross-role tokens
  fail authorization.
- All request API responses set `Cache-Control: no-store`, restrict
  `Authorization` CORS to the configured web origin, and exclude headers,
  bodies, URLs, tokens, and keys from logs and telemetry.
- The submission fragment's fingerprint pins the recipient against server-side
  substitution when client code is honest. Anyone who can replace the shared
  link can replace its fingerprint, and browser users share the standard
  honest-server JS trust assumption. Neither requester nor submitter identity
  is authenticated.

## Key Custody

Only the requester client generates the hybrid `ML-KEM-768` + `X25519` age
identity (`AGE-SECRET-KEY-PQ-1…`, 77 characters). It travels only in the
private retrieval fragment and stays in memory (never `localStorage`,
`sessionStorage`, IndexedDB, analytics, or Svelte `history.state`).

- Unlike sender management links, the private retrieval URL intentionally
  carries the identity so saving or reopening it works across reloads, browser
  restarts, and devices until expiry.
- The UI must warn that clipboard managers, browser history/sync, screenshots,
  and anyone holding the link hold full retrieval authority, and that losing
  the full link makes recovery impossible.
- Before enabling Open, the retrieval page derives the recipient from its
  fragment identity and verifies it matches `public_key` from owner status.
  Status reads never consume; after consumption, refreshes cannot re-open, and
  clients never auto-open or retry an unknown open response.

## Encryption Format

Submissions use standard `age` files ([age format v1](../../contracts/age-format-v1.md)):

- **`public_key`:** Canonical lowercase Bech32 hybrid recipient (`age1pq1…`,
  ~1,960 chars, max 2,400 chars), validated via `age.ParseHybridRecipient` and
  round-trip re-encoding. Other recipient types are rejected.
- **Fingerprint:** Unpadded base64url SHA-256 of the exact `public_key` string.
- **Body and filename:** Body is one age file to `public_key`. For files, the
  filename (UTF-8, 1–1,024 bytes plaintext) is a second age file to the same
  recipient. Unknown MIME types download as `application/octet-stream`; no
  plaintext filename or MIME type is sent.
- **`size_bytes`:** Exact age file byte length. Inline submissions send
  canonical standard base64 in `ciphertext`; large uploads PUT raw age bytes to
  object storage.

Envelope alongside the body (max 8,192 bytes serialized JSON):

```text
version: 2
encrypted_filename: absent for text; for file, canonical standard base64 of an
                    age file of at most 4,096 bytes
```

Before any DB write, the API rejects unknown versions/fields, duplicate or
case-alias keys, nulls, noncanonical base64, bodies or filenames missing the
`age-encryption.org/v1\n` header line, invalid lengths/sizes, and kind/filename
mismatches. Only requester decryption authenticates contents inside the age
file. Per-request identities prevent moving ciphertext across requests; request
ID and `kind` are not bound into the ciphertext, so a malicious server could
relabel `text` vs. `file` (affecting presentation only).

## Browser Crypto and Flow

### Crypto Module (`web/src/lib/crypto/age.ts`)

- Requester creates the identity with `generateSecretIdentity` and derives
  `public_key`.
- Submitter stream-encrypts in 64 KiB chunks into a `Blob` and computes
  `ciphertext_sha256` for large uploads.
- Requester stream-decrypts with `decryptWith`, authenticating every chunk and
  rejecting truncated bodies before displaying anything.
- Both sides enforce `/api/config` plaintext limits (`payloadInlineMaxBytes`,
  1,044,208 B default, and `maxFileBytes`); fragment identity validation reuses
  `web/src/lib/crypto/fragment.ts`.

### Routes and UI Behavior

- `/request` creates requests; `/r/{id}` submits text, one file, or a
  structured credential (`FLCR1:` text); `/r/{id}/receive` shows owner status,
  cancels, or opens once.
- `web/src/lib/api/requests.ts` sends only the active role token in
  `Authorization`, uses empty bodies for open/revoke, and snapshots each
  encrypted attempt with its `generation` and `attempt_token` for exact retries.
- `web/src/lib/state/request-links.ts` parses fragments and holds one transient
  submission-link handoff. Only submission links get native Share/QR controls;
  retrieval links have a dedicated copy action with custody warnings. A
  retrieval link missing `#key=` still allows status/cancel but blocks Open.
- **Owner polling and safety:** Polls every 10 s while visible, backs off up to
  120 s on errors, and stops on terminal state or expiry. Cancellation
  refreshes status before confirmation and reads status after a `409` race.
  Requester verifies `/api/config` before enabling Open (never falling back to
  smaller defaults). Unknown Open outcomes never auto-retry; explicit `429` or
  `503` responses remain retryable by the user. Plaintext and blob URLs clear
  on navigation or expiry, and persisted `pageshow` reloads cleanly without
  replaying submit or open.
- **Large submit retries:** Reaching 100% PUT is not acceptance; only a
  successful submit/finalize or matching accepted receipt confirms it. After an
  unknown outcome, the user queries `/attempt` and retries the exact frozen
  ciphertext. Cancellation abandons the reservation and confirms a new
  generation before starting a fresh attempt (resolving lost reserve responses
  before abandoning). Leaving or reloading discards the in-memory retry
  receipt.

## CLI Flow

`cmd/flick/main.go` (`runRequest`, `runSubmit`, `runReceive` over
`internal/flickcli/request.go`) implements the same contract:

- `flick request -ttl 24h [-note "..."]` creates a request with a fresh
  identity (and optional memo identity), printing bare links on stdout and
  labels on stderr.
- `flick submit <submission-link> [text|-file|-credential]` pins `public_key`
  against `fp` before encrypting and freezes one attempt body (resolving
  uncertain outcomes via `POST /{id}/attempt`, never re-encrypting). The
  decrypted requester note appears with the receipt.
- `flick receive <retrieval-link|->` checks status non-destructively, verifies
  `key=` and its fingerprint against `GET /{id}/owner`, and reserves its output
  destination before `POST /{id}/open`. `-status` never consumes, `-revoke`
  cancels, and stdin (`-`) keeps keys out of shell history.
- Fragment parsing in `internal/flickcli/requestlink.go` mirrors
  `web/src/lib/state/request-links.ts`; tokens travel only in `Authorization`.

## Lifetime, Generations, and Transitions

Requests use the configured TTL bounds (default 300 / 3,600 / 604,800 s),
inline age limit (`FLICK_PAYLOAD_INLINE_MAX_BYTES`, 1,048,576 B), and file
limit (`FLICK_MAX_FILE_BYTES`, S3 cap `secrets.MaxCiphertextBytes`). The
original deadline (`created_at + ttl`) never extends on submission, and the API
reaper purges owner metadata and token hashes at that deadline.

| Current state | Operation | Result |
| --- | --- | --- |
| `waiting` | Valid inline submit | `submitted`, stores envelope and payload atomically |
| `waiting` | Large reservation | `uploading`, reserves one attempt and object keys |
| `uploading` | Matching finalize, verified object | `submitted` |
| `uploading` | Reservation deadline | `waiting` (generation + 1) if request valid; old attempt invalid |
| `submitted` | Owner open | `consumed`; inline deleted atomically, object delete queued after stream |
| `waiting` / `uploading` / `submitted` | Owner revoke | `cancelled`; inline deleted and object cleanup queued atomically |
| Any live state | Request deadline | `unavailable`, never reopens |
| `consumed` / `cancelled` | Repeated revoke | `consumed` → `409` conflict; `cancelled` → idempotent success |

- **Generations (1..16):** Every request starts at `generation = 1`. All
  submit, reserve, finalize, abandon, and attempt-status bodies carry
  `generation`. Expired or abandoned reservations increment `generation`
  atomically; ending generation 16 sets internal state `unavailable` (HTTP
  `404`) rather than wrapping.
- **Attempt tokens and idempotency:** Each attempt uses a client-generated
  32-byte `attempt_token`. The API stores its hash and a digest over canonical
  envelope, kind, size, and inline ciphertext (or expected `ciphertext_sha256`).
  Exact retries return the prior outcome; conflicting bodies return `409`.
  Lost create or open responses are unrecoverable by design and never
  auto-retried.

## HTTP Contract

All paths live under `/api/requests` (`contracts/openapi.yaml`). Auth failures,
unknown IDs, and expired requests all return `404 request_unavailable`.
Malformed input returns `400 invalid_request`, oversized input
`413 payload_too_large`, state/attempt conflicts `409 request_conflict`,
transient storage errors `503 storage_unavailable`, and full storage ceilings
`503 storage_full` (`internal/requests/large.go`,
`internal/httpapi/requests.go:writeRequestError`).

| Method and path | Authorization | Request / response |
| --- | --- | --- |
| `POST /` | None (create rate limit) | `public_key`, `ttl_seconds`, optional `encrypted_note` → `id`, `expires_at`, `submission_token`, `retrieval_token` |
| `GET /{id}` | Submission token | `public_key`, `fingerprint`, `expires_at`, `generation`, `can_submit`, optional `encrypted_note` |
| `POST /{id}/submit` | Submission token | `generation`, `attempt_token`, `kind`, `size_bytes`, `envelope`, `ciphertext` → `{generation, state: "submitted"}` |
| `POST /{id}/attempt` | Submission token | `generation`, `attempt_token` → `{generation, state: "waiting"\|"uploading"\|"accepted"\|"unavailable"}` |
| `GET /{id}/owner` | Retrieval token | `public_key`, `fingerprint`, `expires_at`, `state` |
| `POST /{id}/open` | Retrieval token | Empty body → raw age file (`application/octet-stream`), consuming |
| `POST /{id}/revoke` | Retrieval token | Empty body → `{state: "cancelled"}` (`409` if consumed) |
| `POST /{id}/upload` | Submission token | `generation`, `attempt_token`, file metadata, `ciphertext_sha256` → `{generation, state: "uploading", upload, reservation_expires_at}` |
| `POST /{id}/finalize` | Submission token | `generation`, `attempt_token` → `{generation, state: "submitted"}` |
| `POST /{id}/abandon` | Submission token | `generation`, `attempt_token` → `{generation: <next>, state: "waiting"}` |

- Omitted `ttl_seconds` uses the configured default; explicit `0` is invalid.
  Query params, duplicate/case-alias JSON keys, unknown fields, and nulls are
  rejected.
- Open mirrors secret open: raw age body, exact `Content-Length`, `Flick-Kind`,
  and `Flick-Encrypted-Filename` (for files). Object bodies open before the
  consuming transaction (bucket failures leave the request openable); streams
  cap at 30 minutes (`requests.OpenStreamTimeout`).
- **Rate limits:** `POST /` uses `FLICK_CREATE_RATE_PER_MIN`. All routes under
  `/{id}` share one `perNetwork` bucket (`requestLimiter`,
  `internal/httpapi/router.go`) at `FLICK_OPEN_RATE_PER_MIN` so rotating IDs
  cannot bypass limits.

## Large Upload and Cleanup

### Reservation and Finalize

- `POST /{id}/upload` (max 16,384-byte JSON body) accepts `kind: "file"`,
  `size_bytes` (from 22-byte age header up to max age file length), `envelope`,
  and canonical base64 `ciphertext_sha256`. Any file size may use this path;
  disabled S3 returns `503 storage_unavailable`.
- Reservations last at most 15 minutes (`ReservationTTL`) and never past
  request expiry. Only one reservation is active at a time; same-attempt
  retries recover the upload instruction without extending deadlines.
- `POST /{id}/finalize` and `POST /{id}/abandon` cap JSON bodies at 1,024
  bytes. Abandoning generation 16 returns `404 request_unavailable`.
- **Immutable final key:** Staging and final keys are unique and live under
  `managed/requests/`. Finalize spools the staging GET to a temp file in `/tmp`
  (`internal/storage/object.go`), verifies exact length, SHA-256, age header
  magic, and active reservation status before PUTting those exact bytes to the
  server-only final key (no client PUT ever targets a final key).
- **Safe failure handling:** Losing finalizers, timeouts, or failed PUT
  responses never delete or enqueue deletion of the final key. Only API-owned
  cleanup/reconciliation schedules deletion once no active or accepted
  reference can exist.

### Streaming Grace and Reconciliation

- Opened object requests retain `final_key` and `consumed_at` while streaming.
  `Store.FinishOpen` clears `final_key` and enqueues deletion when the stream
  ends; if the API crashes mid-stream, purge and reconciliation protect the
  object for 35 minutes after `consumed_at` (past the 30-minute stream limit)
  before reclaiming it.
- Revoke, open, expiry, reservation expiry, and abandon enqueue key-only
  outbox cleanup jobs. Independent `managed/requests/` reconciliation repeats
  indefinitely to catch late PUTs even after metadata expires. Sender cleanup
  under `managed/secrets/` never inspects request objects.

## Ownership and Verification

- `flick-api` alone owns `requests`, `request_payloads`, and request
  reconciliation tables (`internal/db/migrations.go`, `internal/db/requests.go`);
  `flick-worker` processes object cleanup through standard internal APIs.
  Migration drops any legacy pre-age `requests` table lacking `consumed_at` and
  lets reconciliation reclaim its objects.
- Test coverage includes missing/cross-role tokens, substituted recipients,
  modified envelopes, duplicate/conflicting submits, parallel opens/revokes,
  expired requests, stale-generation reservation replay, generation cap (16),
  concurrent finalize, final PUT response loss + retry, and open-stream grace
  protection.
