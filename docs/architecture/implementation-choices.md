---
type: Architecture
title: Implementation Choices
description: Implementation defaults for SvelteKit, i18n, Go HTTP/chi, PostgreSQL 17, Valkey, AWS SDK v2 S3-compatible storage, containers, IDs, and age/PBKDF2 crypto.
tags: [architecture, choices, stack]
status: stable
---

# Implementation Choices

Standard stack and implementation defaults shared across Flick services.

## Frontend

```text
Framework: SvelteKit
Adapter: @sveltejs/adapter-static
Package manager: pnpm
```

- Flick's UI is browser-crypto heavy and needs no production Node runtime;
  static output keeps `flick-web` small and easy to serve via nginx.
- Only `PUBLIC_` environment variables may enter browser builds.

### Supported Browsers

The frontend uses Tailwind CSS 4 (`web/package.json`), which depends on CSS
`@property` and `color-mix()`. Supported browsers are Safari 16.4+, Chrome
111+ (and Chromium-based Edge), and Firefox 128+.

`web/src/app.html` runs an inline ES5 check (`window.CSSPropertyRule` and
`CSS.supports('color', 'color-mix(in srgb, red, blue)')`) before app boot and
renders a `role="alert"` update notice on unsupported browsers without opening
or consuming any secret.

### Display Language (i18n)

The web UI supports English, Korean, and Japanese via typed message catalogs in
`web/src/lib/i18n/` (`messages/en/*.ts` is the source; `ko` and `ja` mirror its
types so missing keys fail `pnpm check`) and browser `Intl` APIs without a
third-party i18n library.

- **Locale resolution:** URLs never carry a locale so shared links open in the
  recipient's language. Manual selections from the header globe menu
  (`web/src/lib/components/LanguageRow.svelte` in `SiteHeader.svelte`) persist
  in `localStorage` (`flick-locale`); otherwise the first supported browser
  language wins, falling back to English.
- **Prerendering:** Pages prerender in English and apply the active locale
  after hydration (`web/src/routes/+layout.svelte`), so non-English cold loads
  briefly show English.
- **Fonts:** Korean and Japanese use Pretendard / Pretendard JP for body text.
  Serif headings use "Flick Title KR" for Korean (`web/src/lib/fonts/title-kr/`,
  a unicode-range subset of Naver MaruBuri SemiBold under SIL OFL, renamed per
  OFL Reserved Font Name rules; rebuilt via `subset.py`) and Kaisei Opti Medium
  for Japanese (`@fontsource/kaisei-opti`, SIL OFL). Fonts are self-hosted,
  selected by `<html lang>` in `web/src/routes/layout.css`, and split by
  `unicode-range` so English pages download none of them.
- **Server strings:** Server error messages are not shown; the web client maps
  error codes to its own catalog text (`web/src/lib/api/secrets.ts`). The API,
  worker, and CLI stay English; the
  one server-supplied display label ("Safari on iPhone" from
  `internal/httpapi/pipedevice.go:pipeDeviceLabel`) is localized by
  `web/src/lib/i18n/device.ts:deviceLabelText`.
- **Guides and tests:** `/guides/` uses per-language components
  (`web/src/routes/guides/Guide{En,Ko,Ja}.svelte`) sharing headings and TOC
  strings from `messages/*/guides.ts`. Feature tests assert by catalog key;
  only `web/src/lib/i18n/catalogs.test.ts` walks every language, checking that
  each has every `en` key with the same shape.

## Backend HTTP

```text
Language: Go
Router: net/http + chi
```

`net/http` stays close to the standard library, while `chi` adds lightweight
path parameters and middleware without framework overhead.

## PostgreSQL

```text
Driver: github.com/jackc/pgx/v5/stdlib (database/sql interface)
Dialect: PostgreSQL 17, single dialect
CGO: disabled
```

- A single PostgreSQL dialect avoids maintaining dual `?`/`$N` SQL paths.
- `pgx/v5/stdlib` preserves the `database/sql` interface with `CGO_ENABLED=0`,
  keeping local dev, CI, cross-compilation, and minimal Alpine images
  toolchain-free.
- Multi-replica coordination relies on session-level `pg_advisory_lock` around
  migrations, `RETURNING`, and `FOR UPDATE SKIP LOCKED` claims for the outbox,
  reaper, and request cleanup (`database-schema.md`).
- Legacy SQLite deployments migrate once via
  [postgres-cutover.md](../runbook/postgres-cutover.md) and
  `scripts/ops/migrate-sqlite-to-postgres.sh` (using the `sqlite3` CLI rather
  than bundling a Go SQLite driver).

## Valkey

```text
Client: github.com/redis/go-redis/v9 (pure Go; v9.24)
Persistence: none (--save "" --appendonly no)
```

- Multi-replica `flick-api` needs shared ephemeral state only for rate limiting
  and live-transfer rendezvous; non-persistent Valkey carries both without
  adding durable storage.
- Valkey stores hashed keys and small metadata only, never ciphertext
  (`security-model.md`). On Valkey outage, rate limiting falls back to
  per-process memory and `/api/pipe/*` returns `503` without failing `/readyz`.
- Live-transfer ciphertext streams pod-to-pod over HTTP on
  `FLICK_INTERNAL_HTTP_PORT` rather than through Valkey Streams (which would
  buffer 256 MiB transfers in a small Valkey instance) or a reverse proxy to
  one owning replica (which would tie the waiting room to that replica's
  lifetime).

## Object Storage

```text
Provider: S3-compatible (MinIO dev, OCI S3-compat prod, AWS S3, Cloudflare R2)
SDK: AWS SDK for Go v2
Local test double: MinIO (internal/storage/minio_integration_test.go)
```

- Using AWS SDK for Go v2 directly over the S3 API supports MinIO, OCI
  S3-compatibility mode, AWS S3, and Cloudflare R2 (`internal/storage/AGENTS.md`,
  `env-contract.md`).
- Named parallel backends (`FLICK_STORAGE_BACKENDS`, resolved via
  `storage.Registry`) pool free-tier capacity without migrating existing
  objects. Placement picks randomly among fitting backends weighted by
  remaining headroom (`storage.Registry.Choose`; see `storage-model.md`).
- Browser uploads use presigned PUT (`internal/storage/presigned.go:PresignPUT`)
  with signed `Content-Length` so buckets enforce exact declared age sizes.
  Presigned POST is not used because OCI's S3 Compatibility API does not
  implement POST Object.
- MinIO serves as the local integration test double verifying signed
  `Content-Length` enforcement.

## Containers

```text
api: Dockerfile.api (static Go binary on Alpine)
worker: Dockerfile.worker (static Go binary on Alpine)
web: web/Dockerfile (SvelteKit static output on nginx)
```

Go images build with `CGO_ENABLED=0`, install only CA certificates and timezone
data, and run as non-root `flick` with no data volume. The web image builds
with pinned `pnpm` via Corepack and serves static files on port `8080` as
unprivileged `nginx`. It defaults `PUBLIC_FLICK_API_BASE_URL=/` for same-origin
Kubernetes ingress routing (overridable at build time).

## IDs

Secret IDs and job IDs must be random, URL-safe, and unguessable: at least 128
bits of randomness in base62/base64url encoding, never sequential IDs for
public URLs. UUIDs are acceptable internally.

## Encryption and Passphrase KDF

Payload encryption uses `age` (`filippo.io/age` v1.3.2 in Go, `age-encryption`
0.3.1 in the browser, both BSD-3-Clause). `age` is chosen over a custom chunked
AES-GCM layout because it is a reviewed, versioned format with two maintained
implementations and shared test vectors
([age format v1](../../contracts/age-format-v1.md)), so Flick designs no
cryptography.

Passphrases are optional:

- **Model B (passphrase-free, default):** The decryption key travels only in
  the URL fragment (`#key=...`); no access KDF or proof hash is stored
  (`security-model.md`).
- **Model A (passphrase-protected):** The browser wraps the per-secret age
  identity with age's `scrypt` recipient (work factor 18) and derives a
  separate access proof using Web Crypto PBKDF2 (no WASM dependency):

```text
PBKDF2-HMAC-SHA256
iterations: 600,000 to 6,000,000 (upper cap bounds opener work)
salt: random >= 128 bits, stored with the secret
output: 256-bit proof (server stores only its hash)
```

In both models, URL paths and queries contain only the secret ID, and the
server never receives the passphrase or decryption key. For Model A,
`internal/httpapi/secrets.go:openAndCommit` verifies the proof hash and deletes
the `secrets` row, inline payload, and management record in one transaction.
Invalid proof attempts increment a server-side counter without storing
passphrases or decrypt keys; five failed attempts mark the secret consumed and
delete its ciphertext.
