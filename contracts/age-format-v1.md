---
type: Contract
title: age Format v1
description: Client-side hybrid age encryption format, Model A passphrase wrapping, Model B fragment keys, interop vectors, and API/live-relay wire mapping.
tags: [contract, crypto, age]
status: stable
---

# age Format v1

Flick encrypts all send links, request links, and live transfers using standard
[age](https://c2sp.org/age) files. Client implementations live in
`internal/clientcrypto/age.go` (Go CLI) and `web/src/lib/crypto/age.ts`
(browser). The API stores and streams age files without inspecting their
contents (see [API Mapping](#api-mapping)).

## Why age

`age` splits payloads into 64 KiB ChaCha20-Poly1305 chunks and authenticates
each chunk before releasing it, enabling streaming encryption and decryption
without buffering whole files in memory. Truncated or reordered files fail
instead of producing partial plaintext.

Flick defines no custom cipher, KDF, nonce scheme, or chunk layout:

| Client | Library | Version | License |
| --- | --- | --- | --- |
| Go (CLI) | `filippo.io/age` | v1.3.2 | BSD-3-Clause |
| Browser | `age-encryption` | 0.3.1 | BSD-3-Clause |

Both libraries are tested against the shared CCTV vectors
([c2sp.org/CCTV/age](https://c2sp.org/CCTV/age)).

## Per-Secret Identity

Sending clients generate one fresh hybrid identity per secret:

```text
AGE-SECRET-KEY-PQ-1...   77 characters, ML-KEM-768 + X25519
```

The hybrid recipient (`age1pq1...`, ~1.9 KB) is used only client-side during
encryption and is never stored. Each age file header is ~1.6 KB. Clients accept
only this identity type (`IdentityPrefix` / `IDENTITY_PREFIX`) and reject any
other before decryption.

## Encrypted Objects

Each object is a binary (non-armored) age file encrypted to the secret's
recipient, with its own random age file key:

| Object | Plaintext | Carried as |
| --- | --- | --- |
| body | text secret (UTF-8) or file bytes | inline `bytea` or object storage, raw bytes |
| filename | UTF-8 filename (file secrets only) | API field, base64 |

The plaintext size ceiling is `FLICK_MAX_FILE_BYTES` (default `268,435,456`
bytes = 256 MiB, `internal/config/defaults.go`), advertised via
`GET /api/config` (`max_file_bytes`). Browser (`web/src/lib/api/config.ts`) and
CLI (`internal/flickcli/client.go`) fall back to 256 MiB only when
`/api/config` is unreachable; deployments without object storage advertise a
smaller effective cap (`internal/config/config.go:EffectiveMaxFileBytes`).

Exact ciphertext size from header length `H` and plaintext length `n`:

```text
size = H + 16 + n + 16 * max(1, ceil(n / 65536))
```

The 16 bytes after the header are the payload nonce, and each 64 KiB chunk adds
a 16-byte tag (empty plaintext still has one chunk). The browser library
exposes this via `ReadableStreamWithSize.size()`.

## Model B: Identity in the Fragment

```text
https://<host>/s/<id>#key=AGE-SECRET-KEY-PQ-1...
```

The fragment carries the identity string verbatim and is never transmitted to
the API (`docs/architecture/security-model.md`). Legacy raw base64url AES-GCM
fragments are rejected.

## Model A: Identity Wrapped by the Passphrase

The client encrypts the identity string with an age passphrase recipient
(`scrypt` stanza) and uploads it as `wrapped_identity`. The API returns it only
from a verified open alongside the body.

- **Work factor:** `18` ($\log_2 N$, ~256 MiB scrypt memory). Clients reject
  wrapped identities with work factor above `20` (built into the browser library;
  set via `MaxWrapWorkFactor` in Go) to prevent server-triggered DoS.
- **Wrong passphrase:** Returns `ErrDecrypt` in Go and a rejected Promise in
  the browser.
- **Efficiency:** Wrapping the identity runs scrypt once per open for both body
  and filename while keeping the body format identical to Model B.
- **Access proof:** `PBKDF2-SHA-256` (600,000 iterations, separate salt,
  `internal/clientcrypto/access.go:DeriveAccessProof`). Because the server
  stores the proof hash, a DB attacker can guess passphrases at PBKDF2 cost
  regardless of scrypt; passphrase strength remains the primary defense.

## Untrusted Input

Treat all server responses and URLs as untrusted:

- Parse identities with `ParseIdentity` / `parseSecretIdentity`.
- Reject unwrapped identities larger than 1 KiB.
- Never display plaintext until the final chunk authenticates without error.

## Interop Vectors

`tests/fixtures/age/vectors.json` contains one block produced by each client
(identity, wrapped identity, text, filename, and 150,001-byte three-chunk files
`go-file.age` and `web-file.age` of `i % 251`). Both
`internal/clientcrypto/age_test.go` and `web/src/lib/crypto/age.test.ts` verify
both blocks and the size formula.

Because age output is randomized, never regenerate existing blocks; add new
blocks for new cases. A failing block indicates a wire-format break.

## API Mapping

Mapping in `contracts/openapi.yaml`:

| Object | Create (`POST /api/secrets`) | Open (`POST /api/secrets/{id}/open`) |
| --- | --- | --- |
| body | `ciphertext` (base64, inline) or presigned PUT (raw) | response body, raw bytes |
| body length | `size_bytes`, exact age file length | `Content-Length` |
| filename | `encrypted_filename` (base64) | `Flick-Encrypted-Filename` header |
| Model A wrapped identity | `wrapped_identity` (base64) | `Flick-Wrapped-Identity` header |

- The server verifies only lengths and the age header magic line.
- Downloads never use presigned GETs. The API opens the bucket stream before
  committing the open (deleting the secret row), so bucket errors leave the
  secret openable. Mid-stream disconnects lose the secret and fail final-chunk
  authentication on the client.
- Streams cap at 30 minutes (`secrets.OpenStreamTimeout`). The open transaction
  inserts `secret_open_grace` for 35 minutes so reconciliation never deletes an
  in-flight object; the API queues bucket deletion once streaming ends. Opened
  request links keep `consumed_at` for the same 35 minutes
  (`docs/architecture/database-schema.md`).
- `/api/config` advertises plaintext limits; server ciphertext caps add
  `AgeHeaderAllowanceBytes` (4,096), the 16-byte nonce, and 16 bytes per 64 KiB
  chunk (`internal/secrets/age.go`).

## Request Links

Request links use the same age files encrypted to a per-request hybrid
recipient (`public_key`, `docs/architecture/request-links.md`), with the
identity carried only in `/r/{id}/receive#receive=…&key=…` (no passphrase or
wrapped identity). `size_bytes` is the exact age file length, filenames travel
in `envelope.encrypted_filename`, and open returns raw bytes with `Flick-Kind`
and `Flick-Encrypted-Filename`.

## Live Relay (Live Transfer)

Live Transfer (`/api/pipe/*`, `internal/piperelay`) streams one age file
through API memory with no database or object storage persistence. The 6-digit
code only routes requests; see `docs/architecture/live-relay.md` for the full
threat model.

- **Receiver identity:** Generated fresh per attempt via
  `web/src/lib/crypto/pipe.ts:createPipeReceiverKey` (`AGE-SECRET-KEY-PQ-1...`),
  kept strictly in memory.
- **Recipient on join:** `POST /api/pipe/join` sends only
  `{"recipient":"age1pq1..."}`, validated by
  `internal/httpapi/piperelay.go:validPipeRecipient` (`400 invalid_recipient`
  otherwise) and disclosed only to the sender via `GET /api/pipe/wait`.
- **Sender encryption and wire mapping:** Sender encrypts the stream and
  optional filename to that recipient in
  `web/src/lib/state/pipe-relay.svelte.ts:streamPayload`, using
  `web/src/lib/crypto/age.ts:encryptToRecipient` and
  `web/src/lib/crypto/pipe.ts:encryptPipeFilename`, and sends raw age bytes to `POST /api/pipe/send` (`Content-Type:
  application/octet-stream`, `Flick-Kind`, `Flick-Encrypted-Filename`).
  `GET /api/pipe/receive` returns the same raw stream and headers.
- **Known limit:** Recipient exchange is not authenticated against an actively
  malicious server, which could substitute its own recipient on `/wait`; the
  server-drawn 3-digit verification number does not detect this.
