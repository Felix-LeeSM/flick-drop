---
type: Architecture
title: Environment Contract
description: Public contract for all runtime, build-time, CLI, PostgreSQL, Valkey, NATS, and named S3-compatible storage environment variables.
tags: [architecture, env, config]
status: stable
---

# Environment Contract

All runtime configuration is supplied through environment variables.

Local development setup:

- `.mise.toml` pins tool versions and provides safe defaults.
- `.envrc` loads `mise` output followed by `.env.local`.
- `.env.local` is private and untracked.
- `.env.example` is the public contract.

## Common

| Variable | Purpose |
| --- | --- |
| `FLICK_ENV` | `development`, `test`, or `production`. |
| `FLICK_LOG_LEVEL` | Log verbosity (`debug`, `info`, `warn`, or `error`; default `info`). |
| `FLICK_LOG_FORMAT` | Log format (`json` default, `text` for local dev). |
| `FLICK_OTLP_ENDPOINT` | OpenTelemetry OTLP/HTTP collector URL with scheme (e.g. `http://otel-collector:4318`). A URL without a path exports to `/v1/traces`; an explicit path (including `/`) is preserved. Empty (default) disables tracing with zero overhead. Applies to both API and worker. |
| `FLICK_PUBLIC_BASE_URL` | Public web origin. Must use `https://` outside `localhost`; the web app refuses other `http://` origins (`web/src/lib/components/InsecureOriginPage.svelte`). |
| `PUBLIC_FLICK_API_BASE_URL` | Browser-safe API base URL baked into the web build. |
| `PUBLIC_FLICK_MIN_TTL_SECONDS` | Browser-safe mirror of `FLICK_MIN_TTL_SECONDS` for client validation. Must match the Go default (`scripts/ci/ttl-drift.sh`). |
| `PUBLIC_FLICK_MAX_TTL_SECONDS` | Browser-safe mirror of `FLICK_MAX_TTL_SECONDS` for client validation. Must match the Go default (`scripts/ci/ttl-drift.sh`). |
| `PUBLIC_FLICK_DEFAULT_TTL_SECONDS` | Browser-safe mirror of `FLICK_DEFAULT_TTL_SECONDS` (initial lifetime preset). Must match the Go default (`scripts/ci/ttl-drift.sh`). |
| `FLICK_API_BASE_URL` | API origin used only by local scripts (`scripts/dev/up.sh` polls `/healthz`; `scripts/smoke/local-secret-flow.sh` sends requests there). Go services do not read it; browsers use `PUBLIC_FLICK_API_BASE_URL`. |
| `FLICK_INTERNAL_TOKEN` | Shared token for worker-to-API internal calls and API-to-API live-transfer stream hops (`internal/piperelay/stream.go:InternalTokenHeader`). |

## API

| Variable | Purpose |
| --- | --- |
| `FLICK_API_ADDR` | API listen address. |
| `FLICK_METRICS_TOKEN` | Bearer token guarding `/metrics` on both the API and the worker's dedicated metrics listener. Separate from `FLICK_INTERNAL_TOKEN` for least privilege. Empty fails closed (`401`). |
| `FLICK_DATABASE_URL` | Required PostgreSQL DSN for the API-owned `flick_api` database as the least-privilege `flick_api` role (`pgx/v5/stdlib`, `CGO_ENABLED=0`). API fails fast if unset and has no local file fallback. Local defaults match `compose.yaml` + `scripts/dev/postgres-init.sql`, and `scripts/dev/up.sh` exports them. Kubernetes `deploy/base/api.yaml` builds it from `Secret/flick-db-api` `password`, which must be URL-safe, so the API pod never holds the worker's credentials. |
| `FLICK_VALKEY_ADDR` | Valkey `host:port` for the shared rate limiter and live-transfer rendezvous (`internal/httpapi/ratelimit.go`, `internal/piperelay/`). Empty falls back to per-process rate limiting and makes `/api/pipe/*` return `503`. |
| `FLICK_RATELIMIT_KEY_SALT` | Secret salt mixed (HMAC-SHA-256) into Valkey rate-limit keys, live-transfer room keys, and client hashes so Valkey never stores raw client networks or 6-digit codes. Required when `FLICK_VALKEY_ADDR` is set and shared across all replicas; rotating it resets active buckets and orphans in-flight live rooms (up to 3 minutes). |
| `FLICK_INTERNAL_HTTP_PORT` | Port for the API live-transfer stream listener (`/internal/pipe/stream/{roomID}`, `internal/piperelay/stream.go`), identical across replicas: a sender's replica dials the receiver's replica on it. Default `8081` (`1..65535`). Runs whenever live transfer is enabled, binds only `FLICK_POD_IP` (`127.0.0.1` outside k8s), requires `FLICK_INTERNAL_TOKEN` and the stream's one-time secret, and must stay unreachable from outside the cluster or host. |
| `FLICK_POD_IP` | IP literal advertised in Valkey for this replica's stream listener, injected from Kubernetes Downward API (`status.podIP`). Empty advertises `127.0.0.1`; hostnames fail startup. |
| `FLICK_PAYLOAD_INLINE_MAX_BYTES` | Maximum age file size stored inline in `secret_payloads.ciphertext` (`bytea`). Minimum is an empty age file (`4128` bytes, `secrets.MaxCiphertextBytes(0)`); smaller values fail startup. `/api/config` and client fallbacks advertise the largest plaintext that fits (`secrets.MaxPlaintextBytes`, `1044208` for the 1 MiB default). |
| `FLICK_MAX_FILE_BYTES` | Pre-encryption upload hard limit in bytes (S3 cap adds age overhead via `secrets.MaxCiphertextBytes`). When `FLICK_STORAGE_BACKENDS` is empty, `/api/config` advertises the inline plaintext limit instead. Raising this also requires keeping `deploy/base/api.yaml`'s `/tmp` `emptyDir` `sizeLimit` at least twice the age size, or a full spool evicts the pod. |
| `FLICK_DEFAULT_TTL_SECONDS` | Default secret TTL in seconds. |
| `FLICK_MIN_TTL_SECONDS` | Minimum secret TTL in seconds. |
| `FLICK_MAX_TTL_SECONDS` | Maximum secret TTL in seconds. |
| `FLICK_STORAGE_BACKENDS` | Comma-separated object backend names (e.g. `oci,r2`). Empty (default) disables object storage so all payloads stay inline. Names must match `storage.ValidBackendName` (`^[a-z][a-z0-9]{0,15}$`) and are configured via `FLICK_STORAGE_<NAME>_*` in [Object storage backends](#object-storage-backends). |
| `FLICK_OPEN_RATE_PER_MIN` | Per-minute limit per client network (IPv4 or IPv6 `/64`) for `/api/secrets/{id}/open` and sender management (per secret ID), post-create request-link calls (shared across IDs), and `/api/pipe/join` (shared with `/api/v1/pipe/join`). |
| `FLICK_CREATE_RATE_PER_MIN` | Per-minute limit per client network (IPv4 or IPv6 `/64`) for `POST /api/secrets` (including presigned uploads), `POST /api/requests`, and `/api/pipe/init`, each in its own bucket. |
| `FLICK_REAPER_INTERVAL_SECONDS` | Seconds between expiration-reaper sweeps of expired and orphan secrets in `flick_api`. |
| `FLICK_REAPER_BATCH_SIZE` | Maximum secrets reclaimed per reaper tick. |
| `FLICK_PIPE_RELAY_ENABLED` | Enables live pipe relay endpoints (`true`/`false`, default `true`). Also requires `FLICK_VALKEY_ADDR` (and therefore `FLICK_RATELIMIT_KEY_SALT`, which keys its Valkey rooms) and a non-empty `FLICK_INTERNAL_TOKEN`; without Valkey, the API logs that live transfer is disabled and `/api/pipe/*` returns `503`. |
| `FLICK_PIPE_MAX_CONCURRENT` | Maximum concurrent live pipe rendezvous sessions across all API replicas in Valkey (default `100`). |
| `FLICK_TRUSTED_PROXIES` | Comma-separated CIDRs trusted to set `X-Forwarded-For`. Empty uses direct peer IP only. |

## NATS

| Variable | Purpose |
| --- | --- |
| `FLICK_NATS_URL` | NATS connection URL. |
| `FLICK_NATS_STREAM` | JetStream stream name. |
| `FLICK_NATS_JOB_SUBJECT` | Job publish subject. |

## PostgreSQL

Flick runs a single PostgreSQL 17 instance (`postgres:17-alpine`) split into
two logical databases with separate least-privilege roles to preserve API and
worker ownership (`docs/architecture/database-schema.md`):

```text
flick_api database    owner role flick_api    <- FLICK_DATABASE_URL
flick_worker database owner role flick_worker <- FLICK_WORKER_DATABASE_URL
```

Local development uses `compose.yaml` and `scripts/dev/postgres-init.sql`.
Integration tests (`scripts/ci/go.sh`) read `FLICK_TEST_POSTGRES_URL` and
create/drop temporary schemas per run.

## Valkey

Valkey (`valkey/valkey:8.1-alpine`) is the non-persistent shared state tier,
always run with `--save "" --appendonly no` so nothing writes to disk. It
stores only HMAC-SHA-256 rate-limit buckets (TTL at most 10 minutes) and
live-transfer rendezvous metadata (room state, Pub/Sub signals, poll leases);
ciphertext never enters Valkey (`security-model.md`).

A Valkey outage never fails `/readyz` (which checks PostgreSQL and NATS only):
rate limiting falls back to per-process memory and only `/api/pipe/*` returns
`503`. CI reads `FLICK_TEST_VALKEY_ADDR` (`host:port`) for integration tests.

## Worker

| Variable | Purpose |
| --- | --- |
| `FLICK_WORKER_DB_PATH` | Retired. No code reads it; superseded by `FLICK_WORKER_DATABASE_URL`. |
| `FLICK_WORKER_DATABASE_URL` | Required PostgreSQL DSN for the worker-owned `flick_worker` database as the least-privilege `flick_worker` role. Worker fails fast if unset. Local defaults match `compose.yaml` + `scripts/dev/postgres-init.sql`, and `scripts/dev/up.sh` exports them. Kubernetes `deploy/base/worker.yaml` builds it from `Secret/flick-db-worker` `password`, which must be URL-safe. |
| `FLICK_INTERNAL_API_BASE_URL` | Internal API base URL. |
| `FLICK_WORKER_METRICS_ADDR` | Worker `/metrics` listen address (`internal/config/config.go:Load`). Default `:9091`; an empty value falls back to `:9091` (`internal/config/config.go:getenv`), so this variable cannot disable the listener (only `flick-worker migrate` skips it, `cmd/flick-worker/main.go:main`). Uses `FLICK_METRICS_TOKEN`. |

## Web

The optional public-guide sponsor is build-time repository config in
`web/src/lib/components/sponsor.ts` (`SPONSOR = null` disables it), not an
environment variable or remote configuration endpoint. See
[advertising-experiment.md](advertising-experiment.md).

Container-start runtime environment for the nginx web container (distinct from
build-time `PUBLIC_FLICK_*` vars):

| Variable | Purpose |
| --- | --- |
| `FLICK_CSP_CONNECT_SRC` | Extra space-separated origins appended to CSP `connect-src` (beyond `'self'`). Empty by default — correct when `FLICK_STORAGE_BACKENDS` is empty. When object storage is enabled, list every backend's `FLICK_STORAGE_<NAME>_ENDPOINT` origin (`scheme://host[:port]`) so direct browser presigned uploads pass CSP. Rendered into nginx by `envsubst`. |

## CLI

Read by the `flick` CLI (`cmd/flick/main.go`) on the user's machine, not by
server processes:

| Variable | Purpose |
| --- | --- |
| `FLICK_SERVER` | Server URL for `flick send` (including `-live`) and `flick request`, plus fallback when `flick open` receives a bare ID or 6-digit code. `flick open`, `flick submit`, and `flick receive` with a full link (including `<server>/#code=<code>`) use the link's own origin (`cmd/flick/main.go` `runOpen`, `runSubmit`, `runReceive`). A value without a scheme gets `https://`; `http://` must be written out and is accepted only for `localhost`, `*.localhost`, and loopback IPs (`cmd/flick/main.go:normalizeServer`, `internal/flickcli/link.go:RequireSecureTransport`). `-server` (legacy `-url`) overrides it; default is `http://localhost:8080`. |
| `FLICK_URL` | Legacy alias for `FLICK_SERVER`, read only when `FLICK_SERVER` is unset (`cmd/flick/main.go:defaultServer`). |
| `FLICK_PASSPHRASE` | Non-interactive passphrase replacing the terminal prompt. Set-but-empty is an error. Never sent to the API. |

## Object storage backends

Active when `FLICK_STORAGE_BACKENDS` lists one or more backends. Flick speaks
the S3 API directly via AWS SDK v2 (supporting MinIO, OCI S3-compat, AWS S3,
and Cloudflare R2) using static key pairs (OCI Customer Secret Key or R2 API
token; OCI instance principal is unsupported by the AWS SDK).

For each `<name>` in `FLICK_STORAGE_BACKENDS`, `internal/config/config.go:loadStorageBackends`
reads the uppercase `<NAME>` variables below and fails startup if any required
value is missing:

| Variable | Purpose |
| --- | --- |
| `FLICK_STORAGE_<NAME>_ENDPOINT` | S3-compatible endpoint (empty uses AWS default). Examples: MinIO `http://localhost:9000`; OCI `https://<namespace>.compat.objectstorage.<region>.oraclecloud.com`; R2 `https://<account>.r2.cloudflarestorage.com`. |
| `FLICK_STORAGE_<NAME>_REGION` | Region (`us-east-1` default for MinIO, real region for OCI/AWS, `auto` for R2). |
| `FLICK_STORAGE_<NAME>_BUCKET` | Bucket name (required). |
| `FLICK_STORAGE_<NAME>_ACCESS_KEY_ID` | Static access key ID (local dev MinIO default `minioadmin` in `compose.yaml` / `scripts/dev/up.sh`; OCI Customer Secret Key; R2 API token). Required (`internal/config/config.go:loadStorageBackends`). |
| `FLICK_STORAGE_<NAME>_SECRET_ACCESS_KEY` | Static secret access key (required). |
| `FLICK_STORAGE_<NAME>_PATH_STYLE` | `true` (default) for path-style addressing (MinIO, OCI, R2); `false` for virtual-host style. |
| `FLICK_STORAGE_<NAME>_MAX_TOTAL_BYTES` | Soft per-backend byte ceiling aggregated from `flick_api` (`db.StorageObjectBytes`). Default `0` (unlimited) is valid only for a single backend; multi-backend configs require positive ceilings. New objects go to a fitting backend chosen at random weighted by remaining headroom (`storage.Registry.Choose`), returning `503 storage_full` when none fits. The check is check-then-act, so concurrent placements can transiently overshoot (see `storage-model.md`). Set below provider hard caps (for example `18000000000`, 90 percent of OCI Always Free 20 GB, or `9000000000`, 90 percent of R2 free 10 GB). |

### Backend Naming and Permissions

- **Stable names:** Each backend name is stored in `storage_backend` rows and
  delete job payloads (`event-contract.md`). Never remove or rename a backend
  name while objects remain on it; missing names cause opens, cleanup, and
  reconciliation to fail rather than hit the wrong bucket.
- **Rejected legacy variables:** `flick-api` and `flick-worker` fail startup if
  any legacy variable (`FLICK_STORAGE_LARGE_BACKEND`, `FLICK_S3_*`,
  `FLICK_R2_*`) is non-empty (`internal/config/config.go:legacyStorageEnv`).
  See [storage backend rename runbook](../runbook/storage-backend-rename.md).
- **Required IAM permissions:** Every backend's credentials need the same
  permissions (`internal/storage/registry.go:Registry.Each`,
  `internal/storage/registry.go:Registry.For`):
  - `flick-api`: Presigned PUT signing
    (`internal/storage/presigned.go:Client.PresignPUT`), `HeadObject`
    (`internal/storage/object.go:Client.Head`, secret finalize), `GetObject`
    (`internal/storage/object.go:Client.Open`, opens and staging copy),
    `PutObject` (`internal/storage/object.go:Client.PutStream`, server-only
    verified request finalize), and `ListObjectsV2`
    (`internal/storage/list.go:Client.List`) on the exclusive
    `managed/secrets/` and `managed/requests/` prefixes for reconciliation.
  - `flick-worker`: `DeleteObject` (`internal/storage/object.go:Client.Delete`)
    on every configured backend, so it receives every backend's credentials
    (`cmd/flick-worker/main.go:main`).
- No startup permission probe runs; listing failures are logged and retried by
  the reaper without blocking uploads or opens. Versioning, retention locks,
  replication, and backups are operator-owned; listing only reconciles current
  objects. For providers without a hard spend cap (R2 budget alerts are
  notification-only), `FLICK_STORAGE_<NAME>_MAX_TOTAL_BYTES` is the primary
  enforcement ceiling.
