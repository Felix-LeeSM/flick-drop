---
type: Architecture
title: Security Model
description: Client-side encryption, Model A/B access control, one-time request security, log masking, web response headers, sender management, and residual risk boundaries.
tags: [architecture, security, crypto, logs, csp]
status: stable
---

# Security Model

Flick is built around client-side encryption and short retention.

## Security Goal

```text
The server should never know the plaintext secret, passphrase, or derived key.
```

The client generates a fresh `age` identity per secret and encrypts payloads
before upload. Model A wraps that identity with a user-entered passphrase;
Model B carries it in the URL fragment. The API, worker, PostgreSQL, NATS,
Valkey, S3-compatible object storage, logs, and metrics handle ciphertext and
safe metadata only.

For Model A, the client also derives a separate access proof with distinct KDF
parameters. The API stores only a hash of that proof; it gates one-time open
and cannot decrypt the payload.

## Assets

Protected assets:

- Plaintext text secrets and file contents
- Passphrases and derived encryption keys
- Plaintext filenames
- Private deployment credentials and admin/internal tokens

## Trust Boundaries

```text
Browser / CLI
  owns plaintext, passphrase, and derived key

flick-web
  serves static UI and public client config only

flick-api
  stores ciphertext, metadata, and access proof hashes
  owns the flick_api database
  publishes outbox-backed jobs

flick-worker
  consumes jobs, owns flick_worker database, calls internal API endpoints

PostgreSQL
  stores ciphertext and metadata in flick_api and flick_worker under separate roles

NATS JetStream
  stores job IDs and small metadata only

Valkey
  non-persistent; stores hashed rate-limit keys and live-transfer
  rendezvous metadata (room state, public age recipients, poll leases),
  never ciphertext

S3-compatible object storage
  stores large ciphertext only
```

## Required Invariants

- **URL hygiene:** Share link paths and queries contain only secret IDs. Model
  B carries the age identity only in the URL fragment (`#key=AGE-SECRET-KEY-PQ-1...`),
  which browsers never send to the server.
- **No server-side secrets:** Passphrases and derived keys never reach the API.
  Filenames are encrypted client-side before upload.
- **Verified atomic open:** Ciphertext and the Model A wrapped identity are
  returned only by a verified open that deletes the secret and its management
  record in the same transaction. Metadata reads never return the wrapped
  identity (preventing offline scrypt guessing without lockout).
- **Lockout:** Five invalid access-proof attempts mark the secret consumed and
  remove its ciphertext.
- **Strict model separation:** Every secret is strictly Model A (both access
  proof hash and access KDF params) or Model B (neither); mixed requests are
  rejected.
- **Broker and Valkey boundaries:** NATS messages carry IDs and small metadata
  only, never ciphertext or keys. Valkey runs non-persistent
  (`--save "" --appendonly no`) and holds only HMAC-SHA-256 rate-limit keys
  (under `FLICK_RATELIMIT_KEY_SALT`, TTL at most 10 minutes) and live-transfer
  metadata, never ciphertext or raw client networks.
- **Observability boundaries:** Logs, metrics, and trace spans never carry
  plaintext, passphrases, keys, ciphertext, client IPs, or delivery IDs.
  Internal worker calls require `FLICK_INTERNAL_TOKEN`; `/metrics` on both API
  and worker (`FLICK_WORKER_METRICS_ADDR`, default `:9091`, ClusterIP-only)
  requires `FLICK_METRICS_TOKEN` and fails closed (`401`) when unset. Daily
  usage counters (`internal/usage`) have no HTTP reader; Grafana runs on a
  separate admin subdomain.
- **Public repo boundary:** Real credentials and production config stay out of
  this repository.

## Encryption

Secrets use standard `age` files ([age format v1](../../contracts/age-format-v1.md)):

- Fresh hybrid `ML-KEM-768` + `X25519` age identity generated per secret
  (`age-encryption` in the browser, `filippo.io/age` in the CLI).
- 64 KiB authenticated chunks for streaming encrypt/decrypt; clients display
  nothing until the final chunk authenticates.
- Model A wraps the identity in an age `scrypt` file (work factor 18; clients
  refuse above 20). Model B carries the identity in `#key=...`.
- Model A access proofs use `PBKDF2-HMAC-SHA256` (600,000 to 6,000,000
  iterations, random 128-bit salt), stored separately from the wrapped
  identity.

## Access Control Models

Both models keep plaintext off the server; they differ in how open is
authorized.

### Model A: Passphrase Required (Opt-In)

The client derives the access proof and wraps the identity using distinct salts
so a captured access proof cannot reproduce the encryption key.

- Server refuses ciphertext without a valid proof; 5 invalid attempts lock and
  purge the secret.
- The built-in generator (`web/src/lib/crypto/passphrase.ts`) produces 16
  Crockford base32 symbols (80 bits from `crypto.getRandomValues`) held in page
  memory only. User-chosen passphrases may be weaker and rely on PBKDF2 cost
  against offline guessing of a leaked proof hash.

### Model B: Link-Bearer (Default)

The client places the hybrid age identity (`AGE-SECRET-KEY-PQ-1…`,
`web/src/lib/crypto/fragment.ts`) in `#key=...` with no passphrase or KDF. The
API stores `NULL` for access KDF and proof hash; whoever holds the full link is
authorized.

- One-time open (`max_views = 1`) bounds release. Because the API does not see
  the fragment, possession of the secret ID alone can consume a Model B
  delivery without decrypting it.
- Before calling Open, the browser validates the fragment identity's bech32
  checksum and length (`web/src/lib/components/OpenSecretPage.svelte:isIntactKey`)
  so truncated messenger links fail without consuming the secret. After a
  consuming open, dropped connections (`watchTransport`) or decryption failures
  instruct the recipient to ask the sender to resend.
- Like Model A, browser users trust the server to serve untampered JavaScript
  (see Residual Risk). Never move the key into the path or query string.

## One-Time Requests

[Request links](request-links.md) use independent submission and retrieval
tokens (stored as SHA-256 hashes) and `age` files encrypted to a per-request
hybrid `ML-KEM-768` + `X25519` recipient:

- The submission link cannot retrieve or decrypt content. The private retrieval
  link carries the requester's age identity in its fragment with explicit
  custody and browser-history warnings.
- The API validates the canonical hybrid recipient, version 2 envelope, and age
  header magic, releasing ciphertext once via an atomic consuming open. Only
  requester decryption authenticates content inside the age file. Because
  request ID and `kind` are not bound into the ciphertext, a compromised server
  could relabel `text` vs. `file` (changing presentation only); per-request
  identities prevent moving ciphertext across requests.
- HTTP spans record only method, route template, and status (no bodies or
  `Authorization` headers). The browser verifies that its identity matches
  owner metadata before Open and keeps decrypted content and retry receipts in
  memory only.
- Large reservations bind one generation, attempt token, immutable envelope,
  size, and ciphertext SHA-256. Finalize streams into a server-only final key
  and accepts only matching length and checksum so a signed staging PUT can
  never overwrite accepted content. Object read failures return `503` without
  consuming; recurring `managed/requests/` scans clean up late writes even
  after metadata expires.
- Optional requester notes encrypt to a separate fresh hybrid age identity
  (`encrypted_note`, verified by age header magic and deleted on open, revoke,
  or expiry) placed only in `#mk=` inside the submission fragment.

## Live Relay (Live Transfer)

Live Transfer (`/api/pipe/*`, `internal/piperelay`) streams age-encrypted
payloads between devices through API memory with waiting-room metadata in
non-persistent Valkey, writing nothing to PostgreSQL or object storage. See
[live-relay.md](live-relay.md) for the full encryption model, Valkey boundary,
and residual risks.

## Rate Limiting (Shared Across API Replicas)

Secret open, sender management, request routes, and live relay `/init`,
`/join`, and `/status` are rate-limited by client network plus scope
(`internal/httpapi/ratelimit.go:rateLimiter.middleware`). Client network is
resolved via `FLICK_TRUSTED_PROXIES` with IPv6 collapsed to `/64`
(`clientNetwork`) so one IPv6 subscriber cannot rotate through $2^{64}$
buckets.

- **`perResourceID`:** One bucket per client network and secret ID, used by
  secret open (`openLimiter`) and management status/revoke (`managementLimiter`,
  shared per delivery).
- **`perNetwork`:** One bucket per client network across all routes on the
  limiter, used by secret/request creation, all `/api/requests/{id}` calls
  (`requestLimiter`), and live relay `/init`, `/join`, and `/status`.

When `FLICK_VALKEY_ADDR` is set, replicas share a Lua token bucket
(`tokenBucketScript`, Valkey server clock) keyed by `rl:` + hex HMAC-SHA-256 of
limiter name and bucket key under `FLICK_RATELIMIT_KEY_SALT` (`sharedBucketTTL`
= 2 minutes). On a Valkey error or 250 ms timeout, each replica falls back to
its in-process bucket for 5 seconds (`sharedBucketRetryAfter`) and increments
`flick_ratelimit_fallback_total`.

## Structured Credentials

Structured credentials are a client-side text encoding (`FLCR1:` + JSON
matching `contracts/credential-payload.schema.json`) encrypted through the
standard `kind: "text"` secret or request path. The API never sees labels,
values, notes, titles, or which fields are masked. The `secret` boolean is a UI
masking hint only; all fields share the same encryption, open, and TTL rules.

## Deletion and Residual Risk

Deleting a secret means Flick stops serving its ciphertext and no server
component knows the passphrase or derived key. Residual risks remain:

- **Storage and backups:** PostgreSQL dead tuples hold deleted rows until
  autovacuum, and backups may retain old ciphertext. Runbooks document vacuum
  and backup retention; Flick communicates ephemeral delivery, not guaranteed
  physical erasure.
- **Endpoints and sharing:** Clipboard managers, screenshots, chat history, or
  a compromised browser can expose plaintext or passphrases.
- **Actively malicious server (browser limit):** Browser users trust the server
  to deliver untampered JavaScript. An actively malicious operator could serve
  modified JS to exfiltrate passphrases or Model B keys during open. Browser
  encryption therefore protects against passive leakage (DB, log, backup
  compromise), not an actively malicious server.
- **CLI mitigation:** Installing `flick` (`cmd/flick`) from a verified
  `.github/workflows/release-cli.yml` release (`SHA256SUMS` checked) removes
  trust in server-delivered JS. `internal/clientcrypto` pins parity with the
  browser via `tests/fixtures/client-crypto-vectors.json`. By default,
  `flick open` saves to a `0600` file
  (`internal/flickcli/open.go:reserveAutoDestination`) and prints only the path
  so secrets stay out of scrollback and CI logs (`-reveal` opts into stdout;
  `-json` omits secret values unless paired with `-reveal`). A failed post-open
  write rescues the payload to a `0600` OS temp file
  (`cmd/flick/main.go:writeRescueFile`), and broken stdout writes exit `1`
  (`cmd/flick/main.go:printLine`).

## Logs

Logs record that an event occurred, never who triggered it or which delivery it
targeted. Client IPs and delivery IDs are always stripped with no configuration
toggle to keep them (unsalted IPv4 hashes are trivially reversible over $2^{32}$
addresses, and salted hashes still correlate a client across retention).

- **`flick-web` nginx (`web/nginx.conf`, `flick_private`):** Records time,
  method, masked path (`/s/`, `/m/`, `/r/` IDs rewritten to `<id>`), status,
  size, duration, and User-Agent. Omits client IP, referrer, and query string.
  nginx error lines still include client IPs, which Alloy masks.
- **Edge Traefik (ops bootstrap):** JSON access log dropping `ClientHost`,
  `ClientAddr`, `ClientPort`, and all request headers (`X-Flick-Pipe-*`).
  `RequestPath` keeps the ID at source; Alloy masks it.
- **API and worker:** No per-request logs. Error strings strip secret IDs and
  object keys (`internal/worker/cleanup.go:objectDeleteError`,
  `internal/secrets/reaper.go`, `internal/storage/object.go`).
- **Loki / Alloy (`deploy/base/monitoring/alloy.yaml`, `loki.process "private"`):**
  Masks delivery IDs in web, `/api/secrets/`, `/api/requests/`,
  `/internal/secrets/`, `/internal/pipe/stream/`, and object-key paths to
  `<id>` and masks IPv4/IPv6 addresses to `<ip>` before storage (7-day
  retention).

Abuse mitigation does not depend on logged IPs: rate limiters key by client
network in memory or HMAC-SHA-256 in Valkey, alongside edge/CDN blocking.

## Transport

Production requires HTTPS at the ingress. Clients enforce the browser
secure-context rule (`https://` everywhere; `http://` only for `localhost`,
`*.localhost`, and loopback IPs) because plain HTTP lets a network attacker
swap JS or intercept `access_proof` and request tokens:

- **Web:** Because pure-JS `age-encryption` hybrid keys would still run without
  `crypto.subtle`, `web/src/routes/+layout.svelte` replaces every screen with
  `web/src/lib/components/InsecureOriginPage.svelte` when
  `window.isSecureContext` is false (no API calls; links to `https://`).
- **CLI:** `internal/flickcli/link.go:RequireSecureTransport` rejects plain
  HTTP on `-server`, `FLICK_SERVER`, `-share-url`, parsed links, and redirects
  (`internal/flickcli/client.go:refuseInsecureRedirect`).

Both catch missing TLS on a deployment; only ingress TLS prevents an active
network attacker from serving altered code.

## Web Response Headers

`web/nginx.conf` sets security headers on HTML responses (`location /`); static
sub-resources re-assert `nosniff`.

| Header | Value | Purpose |
| --- | --- | --- |
| `X-Frame-Options` | `DENY` (with CSP `frame-ancestors 'none'`) | Prevents clickjacking on create/open screens. |
| `X-Content-Type-Options` | `nosniff` | Disables MIME sniffing (also on immutable assets). |
| `Referrer-Policy` | `no-referrer` | Prevents leaking `/s/{id}` on outbound navigation. |
| `Permissions-Policy` | `camera=(), microphone=(), geolocation=()` | Disables unused browser sensors. |

CSP directives:

| Directive | Value | Purpose |
| --- | --- | --- |
| `default-src` | `'self'` | Same-origin baseline. |
| `script-src` | `'self' 'unsafe-inline'` | Allows SvelteKit's build-varying inline hydration bootstrap and `app.html`'s offline browser check (see limitation below). |
| `style-src` | `'self' 'unsafe-inline'` | Allows Tailwind v4 runtime `<style>` and `app.html` inline styles. |
| `img-src` | `'self' data:` | Allows inline `data:` SVG CSS background. |
| `connect-src` | `'self' ${FLICK_CSP_CONNECT_SRC}` | Allows same-origin API plus runtime-injected object-store origins (empty when `FLICK_STORAGE_BACKENDS` is empty). |
| `frame-ancestors` | `'none'` | Anti-clickjacking. |
| `base-uri`, `form-action` | `'self'` | Blocks base-tag hijack and cross-origin form posts. |
| `object-src` | `'none'` | Disables plugins. |

`connect-src` is the primary exfiltration boundary: even an injected script can
reach only `'self'` and configured object-store origins, injected at container
start via `envsubst` from `FLICK_CSP_CONNECT_SRC` ([env contract](env-contract.md)).

**`script-src 'unsafe-inline'` trade-off:** Build-time script hashes cannot be
combined with runtime `connect-src` across `<meta>` and nginx CSP headers
because dual CSPs intersect rather than union. Because Flick renders no
untrusted HTML and `connect-src` bounds egress, this trade-off stands until
both inline scripts are externalized. `Strict-Transport-Security` is set at the
production TLS ingress, not on the `:8080` pod.

## Advertising Boundary

The app origin must never load third-party ad or analytics scripts, including
on public routes sharing the SvelteKit layout. Only an optional first-party
static sponsor is allowed on `/guides/`; see
[advertising-experiment.md](advertising-experiment.md).

## Sender Management

[Sender management v1](../../contracts/sender-management-v1.md) issues each
delivery an independent 32-byte random management bearer token (stored as a
SHA-256 hash). The `/m/{id}#manage={token}` fragment never carries the
encryption key, expires at the original content deadline, and never returns
content or decrypts it.

- **In-memory recipient handoff:** `ManageSecretPage.svelte` receives the
  recipient link in memory only; reloads or other devices show status and
  cancellation without reconstructing the link. Until the sender copies,
  shares, or opens QR, SvelteKit `beforeNavigate` warns before leaving.
- **Opened means forgotten:** A committed open deletes `secrets` and
  `secret_management` atomically, so later management status, cancellation
  (including a losing race), metadata, and repeated open all return the
  unknown-ID response byte for byte. Invalid-proof lockout and sender
  cancellation retain their outcomes until the original deadline.
- **Residual traces after open:**
  - `managed/secrets/{id}` remains in `secret_open_grace` for 35 minutes.
  - The `delete_oci_object` outbox row holds the key until pruned 1 hour after
    publish (or indefinitely if `failed`).
  - NATS JetStream holds the message until worker ack.
  - Worker errors and dead letters mask `object_key`
    (`internal/worker/cleanup.go:objectDeleteError`,
    `internal/worker/processor.go:deadLetterPayloadJSON`), though a `job_id`
    still links worker rows to an existing outbox row.
  - Edge Traefik node container logs hold unmasked paths until kubelet
    rotation (Loki stores only masked lines).
  - PostgreSQL dead tuples and backups may retain deleted rows until
    autovacuum or backup rotation.
- Keep raw management tokens strictly in the browser fragment, creation
  response, and `Authorization` header — never in persistent storage, logs,
  telemetry, or worker messages.

## Future Security Features

- Argon2id client-side KDF after WASM dependency review.
- Hash/nonce `script-src` once inline bootstrap scripts are externalized.
- Admin audit viewer without sensitive values.
- Optional notification without revealing secret contents.
- Reproducible or signed CLI release artifacts beyond `SHA256SUMS`.
