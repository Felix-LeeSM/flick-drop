---
type: Architecture
title: CI and Testing
description: PR checks, local entry points, Go and Playwright browser test suites, synthetic canary, image publish, and CLI release workflows.
tags: [architecture, ci, testing, playwright]
status: stable
---

# CI and Testing

Flick separates fast, deterministic PR checks from slower infrastructure smoke
tests.

## Layers

```text
PR checks
  shell
  repo structure
  agent docs (OKF format, index, links, size limits)
  Kubernetes manifest structure
  env contract
  TTL drift
  contracts
  Go checks
  MinIO storage integration tests
  web checks
  container image builds
  NATS compose smoke

PR service containers (Repo checks job)
  postgres:17-alpine  -> FLICK_TEST_POSTGRES_URL
  valkey 8            -> FLICK_TEST_VALKEY_ADDR

Scheduled / manual checks
  k3d deploy smoke (weekly schedule or manual dispatch)
  synthetic canary against a live deployment (every 15 minutes or manual dispatch)

Manual operator checks (no workflow)
  OCI dev bucket smoke through the application UI

Release checks
  Docker Hub image publish on manual dispatch or v* tag push
  flick CLI binary release on manual dispatch or cli/v* tag push
```

## Local Entry Points

```sh
mise run check
mise run manifests
mise run images
mise run smoke-nats
mise run smoke-k3d
```

`mise run check` runs `scripts/ci/all.sh`: shell, repo-structure, agent-docs
(`scripts/ci/agent-docs.sh`, enforcing OKF v0.2 frontmatter, `index.md`
coverage, internal Markdown links, and size limits), Kubernetes manifest
structure, env-contract, TTL drift, contract, Go, MinIO storage integration,
web, and local container image checks.

- **TTL drift (`scripts/ci/ttl-drift.sh`):** Fails if defaults in
  `internal/config/defaults.go` diverge from `PUBLIC_FLICK_*_TTL_SECONDS` build
  args in `web/Dockerfile` and `.github/workflows/publish-images.yml` or from
  `ttl_seconds` bounds in `contracts/openapi.yaml`.
- **Docker dependency:** MinIO and image checks skip locally when Docker is
  absent; CI treats a missing Docker daemon as a failure.
- **Service containers:** `Repo checks` runs `postgres:17-alpine`
  (`FLICK_TEST_POSTGRES_URL`) and `valkey/valkey:8.1-alpine`
  (`FLICK_TEST_VALKEY_ADDR`). Go integration tests skip gracefully when unset,
  so local `scripts/ci/go.sh` passes without Compose (run
  `docker compose up -d postgres valkey` locally to enable them).
  `release-cli.yml` tests only DB-free CLI packages (`./cmd/flick/...
  ./internal/flickcli/... ./internal/clientcrypto/...`).

## GitHub Repository Policy

`main` is protected:

- Pull request required before merge; squash merge only (merge commits and
  rebase merge disabled; head branches auto-deleted).
- Required approving reviews: `0` (single-maintainer repo using label-based
  review gate).
- Required status checks: `Repo checks`, `NATS smoke`, `Review gate`.
- Branches must be up to date, conversations resolved, rules enforced for
  administrators, and force pushes / branch deletion blocked.

**Infrastructure checks:** `k3d smoke` is not required for PR merge;
`.github/workflows/ci.yml` runs it weekly or on manual dispatch
(`run_k3d=true`). It applies `deploy/k3d/` on a two-node cluster with two API
and two web replicas to verify cross-pod secret/request reads, cross-pod live
transfers, NetworkPolicies, and zero failed ingress requests during a rolling
restart (`docs/runbook/k3d-smoke.md`). `scripts/ops/test-migrate-sqlite-to-postgres.sh`
is the local regression check for the cutover script.

**Review gate:** Metadata-only workflow triggering on `pull_request` while
checking out only the base commit (never executing PR head code). It publishes
the `Review gate` commit status and checks linked issue, milestone, labels,
PR template, PR size, sensitive-path labels, exact-head subagent review
comments, and label-after-review ordering.

## Go Tests

- **CLI (`cmd/flick`, `internal/flickcli`, `internal/clientcrypto`):** Tests
  send/open, request-link, and live-transfer flows against an in-memory fake
  API, plus offline cassette replays (`internal/flickcli/cassette_test.go`,
  `testdata/cassettes/*.json`). Large-file paths are not recorded;
  `scripts/smoke/canary.sh file` covers them live.
  - Record cassettes manually with:
    ```sh
    FLICK_CASSETTE_RECORD=https://flick.example go test ./internal/flickcli/ -run TestCassette -count=1 -timeout 600s
    ```
    Recording waits 15 seconds between cassettes (under the 5/min
    `defaultCreateRatePerMinute` limit), uses the 5-minute minimum TTL, and
    consumes every secret so committed tokens are dead. Missing cassettes fail
    rather than skip.
  - Every test in the three CLI packages starts with `withTimeout`
    (`timeout_test.go`), enforced by `TestEveryTestRunsUnderABudget` so wedged
    flows panic with goroutine tracebacks rather than hanging CI.
- **Core server packages:** `internal/config` (env parsing/validation),
  `internal/secrets` (lifecycle and verified open), `internal/storage` (inline
  vs. S3 routing), `internal/events` (NATS payload validation and outbox), and
  `internal/worker` (idempotent execution and retries).
- **Database integration tests:** Create and drop isolated PostgreSQL schemas
  from `FLICK_TEST_POSTGRES_URL` and skip when unset. On slow CI runners,
  `scripts/ci/storage-integration.sh` (`-timeout 2m`) can occasionally time out
  in `internal/requests`; re-running resolves the runner flake.

## Web Tests

Unit tests cover passphrase/KDF handling, age seal/open helpers, PBKDF2 access
proofs, upload/open UI state, and API client behavior.

Browser tests verify end-to-end flows:

1. Text secret creation with only the secret ID in the URL path.
2. First open with passphrase decrypts; second open is blocked.
3. Expired secret is blocked.
4. File secret upload decrypts to a downloadable file.

### Mocked Browser Suites (`pnpm --dir web test:browser`)

Runs all `web/src/lib/components/*.browser.mjs` suites with `node --test`
against a local preview server (not run in CI):

```sh
pnpm --dir web exec playwright install chromium
pnpm --dir web build && pnpm --dir web preview --host 127.0.0.1 --port 5173
# In another terminal:
pnpm --dir web test:browser
```

Set `FLICK_WEB_URL` to target another running web server.

Where a real API response sequence exists, mocked suites replay recorded
cassettes from `tests/fixtures/cassettes/` via `routeCassette` in
`scripts/dev/mock-api.mjs` (see `docs/runbook/local-dev.md`, "Mock API for
Prototypes"; first example: `model-b-text-open-once.json` in
`OpenSecretPage.browser.mjs`). Hand-written `route.fulfill` stubs remain for
transport failures and specific `503`/`429` retry paths. Cassettes do not catch
live server regressions; `*.live.mjs` suites cover real API behavior.

| Suite | Covers |
| --- | --- |
| `CreateForms.browser.mjs` | Lifetime presets/bounds, pending state, delivery tabs, narrow widths, file names and request button at 150% text size, folder `<folder>.zip` summary, 200-char folder name at 360px, passphrase switch/generator. |
| `LiveRelay.browser.mjs` | Receive dialog (150% phone fit, vertical centering, Connect button above 290px keypad at 100%, `/leave` on close), `#code=` deep link, errors/room-full, waiting list, QR auto-close, `flick open '<origin>/#code=<code>'` copy at 320px/360px, Deny/Send, received view. |
| `ManageSecretPage.browser.mjs` | Model A/B management, memory-only handoff, copy/share/QR actions, reload, invalid links, retries, lockout, expiry, open/cancel race, 320px/150% dialogs, single-quoted `flick open '<link>'` copy ending leave warning. |
| `NativeShareButton.browser.mjs` | Model A/B share URLs, Web Share / unsupported / cancelled / rejected flows, copy/QR fallbacks, narrow touch/keyboard controls (does not open native OS share sheets). |
| `OpenSecretPage.browser.mjs` | Loading, network/`503`/`429` retries, Model A/B, `404`/`410`, and 200-char unbroken credential fields at 360px/1280px with zero horizontal overflow. |
| `RequestPages.browser.mjs` | Request flow (see [Request browser flow](#request-browser-flow)). |
| `RequestUpload.browser.mjs` | Large request uploads (see [Large request uploads](#large-request-uploads)). |
| `UnsupportedBrowser.browser.mjs` | Outdated-browser alert and non-secure-context "Open this over https://." page (including `#code=` links), no API calls, `https://` link, and 320px/150% fit. |

### Local Web Check, Formatting, and 150% Layout Notes

- **`svelte-check` and `biome` with prototype folders:** `svelte-check`
  inspects `.mjs` files reachable via imports even when `web/tsconfig.json`
  excludes `src/**/*.mjs`, and `biome ci .` (2.5.0) also checks git-excluded
  prototype folders. Filter local errors with
  `pnpm --dir web check 2>&1 | rg ERROR | rg -v prototype`, and format/lint
  changed files directly with
  `pnpm --dir web exec biome format --write <files>` and `biome ci <files>`.
- **Dialog and 150% text-scale limits:** `document.documentElement.scrollWidth
  <= innerWidth` ignores `position: fixed` dialogs; use
  `web/src/lib/components/dialog-fit.mjs:assertDialogFits`. Known 150% limits:
  an assumed 290 px virtual keypad overlaps the Connect button at 150% (keypad
  fit is verified at 100%); at 320 px / 150%, sender code caps are tight; and
  `ReceiveCodeModal.svelte`'s `done-file`/`done-text` branches are unreachable
  when `CreateSecretPage.svelte` passes `onCodeReceived`.

### Live Browser E2E Suites

- **Storage upload (`test:storage-browser`):** Requires a live API with S3,
  MinIO, and 1 MiB / 256 MiB limits. Use `http://localhost:5173` (not
  `127.0.0.1`, matching `FLICK_PUBLIC_BASE_URL` CORS in `scripts/dev/up.sh`):
  ```sh
  FLICK_WEB_URL=http://localhost:5173 pnpm --dir web test:storage-browser
  ```
  Round-trips inline and 2 MiB encrypted files, inspects XHR progress, holds
  finalize to prove 100% upload does not publish a link, and cancels a
  throttled upload.
- **Live relay (`test:pipe`):** Runs `tests/e2e/pipe-relay.live.mjs` against a
  dev stack at `http://localhost:5173` (`FLICK_WEB_URL` overrides), testing
  waiting-room confirmation, denial, and `#code=` deep links. Waits for
  `/api/config` (`openHome`, `page.waitForResponse`) before clicking so clicks
  never fire pre-hydration.
- **Management (`test:management`):** Runs `ManageSecretPage.live.mjs` against
  a real API for Model A/B text deliveries, status, one-time open, and
  cancellation.

### Request browser flow

`RequestPages.browser.mjs` tests browser crypto with mocked API responses:
separate sharing/custody, missing/malformed keys, fingerprint pinning, exact
retries, lost Open, cancel races, file decryption, `FLCR1:` credentials,
known-expiry cleanup, `429`, inline limits, and the submit page's
`flick submit '<link>' -file secret.txt` command (with `&mk=` when noted,
never carrying retrieval credentials). Unit tests (`pnpm --dir web test`) cover
API client, fragments, and per-run crypto vectors (`request-vectors.mjs`).

`pnpm --dir web test:requests` runs `RequestPages.live.mjs` against a real API
and separate browser contexts (text/file round trips, refresh/other device,
cross-role denials, duplicate rejection, concurrent submit/open, cancel,
expiry). Always use a disposable schema, never production:

```sh
# Terminal 1: local NATS + disposable Postgres schema
docker compose up -d nats postgres
request_test_schema="request_test_$(date +%s)"
docker compose exec -T postgres psql -U postgres -c "create schema $request_test_schema"
FLICK_DATABASE_URL="postgres://postgres:flick@127.0.0.1:5432/postgres?sslmode=disable&search_path=$request_test_schema" \
FLICK_API_ADDR=127.0.0.1:8080 \
FLICK_PUBLIC_BASE_URL=http://127.0.0.1:5173 \
FLICK_STORAGE_BACKENDS= \
FLICK_MIN_TTL_SECONDS=1 \
FLICK_CREATE_RATE_PER_MIN=1000 FLICK_OPEN_RATE_PER_MIN=1000 \
go run ./cmd/flick-api
# Cleanup after stopping:
# docker compose exec -T postgres psql -U postgres -c "drop schema $request_test_schema cascade"

# Terminal 2:
PUBLIC_FLICK_API_BASE_URL=http://127.0.0.1:8080 \
pnpm --dir web dev --host 127.0.0.1

# Terminal 3:
FLICK_WEB_URL=http://127.0.0.1:5173 FLICK_API_URL=http://127.0.0.1:8080 \
pnpm --dir web test:requests
pnpm --dir web test:browser
```

### Large request uploads

`RequestUpload.browser.mjs` covers inline/large/max boundaries, disabled
storage, verification before acceptance, owner `uploading` status, lost
reserve/finalize responses, exact ciphertext retries, and aborted PUT + lost
abandon. `request-upload.test.ts` tests client orchestration against an XHR
double.

`pnpm --dir web test:request-storage` runs `RequestUpload.live.mjs` against a
real API and a dedicated MinIO bucket with small test limits:

```sh
mc alias set flick-request-tests http://127.0.0.1:9000 minioadmin minioadmin
mc mb --ignore-existing flick-request-tests/flick-request-tests
request_storage_schema="request_storage_$(date +%s)"
docker compose exec -T postgres psql -U postgres -c "create schema $request_storage_schema"
FLICK_DATABASE_URL="postgres://postgres:flick@127.0.0.1:5432/postgres?sslmode=disable&search_path=$request_storage_schema" \
FLICK_API_ADDR=127.0.0.1:8080 \
FLICK_PUBLIC_BASE_URL=http://127.0.0.1:5173 \
FLICK_MIN_TTL_SECONDS=1 \
FLICK_CREATE_RATE_PER_MIN=1000 FLICK_OPEN_RATE_PER_MIN=1000 \
FLICK_STORAGE_BACKENDS=minio \
FLICK_PAYLOAD_INLINE_MAX_BYTES=65536 FLICK_MAX_FILE_BYTES=131072 \
FLICK_STORAGE_MINIO_ENDPOINT=http://127.0.0.1:9000 FLICK_STORAGE_MINIO_REGION=us-east-1 \
FLICK_STORAGE_MINIO_BUCKET=flick-request-tests FLICK_STORAGE_MINIO_PATH_STYLE=true \
FLICK_STORAGE_MINIO_ACCESS_KEY_ID=minioadmin FLICK_STORAGE_MINIO_SECRET_ACCESS_KEY=minioadmin \
go run ./cmd/flick-api

# In another terminal:
FLICK_WEB_URL=http://127.0.0.1:5173 FLICK_API_URL=http://127.0.0.1:8080 \
pnpm --dir web test:request-storage
```

To verify disabled object storage, restart with empty `FLICK_STORAGE_BACKENDS`
and run `FLICK_REQUEST_STORAGE_DISABLED=1 pnpm --dir web test:request-storage`.
Remove only the temporary schema and test bucket afterward.

## Contracts and Object Storage CI

- `contracts/openapi.yaml` and `contracts/events/*.schema.json` define HTTP and
  NATS contracts (IDs and safe metadata only in NATS).
- `scripts/ci/storage-integration.sh` runs in `Repo checks` via
  `scripts/ci/all.sh` with no cloud credentials. It builds
  `scripts/ci/Dockerfile.minio` from pinned official MinIO/`mc` commits with Go
  1.26.11 (bounded by the job's 30-minute timeout), starts an isolated Compose
  project on a dynamic loopback port, waits up to 60 seconds, runs
  `go test -count=1 -timeout 2m -v -tags integration ./internal/storage/ ./internal/requests/`,
  and tears down its containers, network, volumes, and image tag on exit.
- Real OCI S3-compatibility verification is a manual operator step in
  `docs/runbook/oci-free-tier.md`.

## Synthetic Canary

`.github/workflows/canary.yml` runs every 15 minutes (`cron: "*/15 * * * *"`)
and on manual dispatch when repository variable `FLICK_CANARY_URL` is set
(skipped on forks without it).

It builds `cmd/flick` and runs `scripts/smoke/canary.sh` in three separate
steps:

- `health`: `GET /healthz` on the public origin (runs before Go setup/build).
- `text`: Sends a random 64-character secret (5-minute TTL), opens it
  immediately, and compares bytes (inline path).
- `file`: Reads `payload_inline_max_bytes` from `GET /api/config`, sends a
  random file of `payload_inline_max_bytes + 64 KiB`, opens it, and compares
  SHA-256 (presigned object-storage path).

Key safeguards:

- Share links stay in a `0600` temp file masked with `::add-mask::`; CLI errors
  redact signed object-storage URLs before logging.
- Each CLI call is capped at `CANARY_CLI_TIMEOUT_SECONDS` (90 s; step timeout
  8 min, job timeout 20 min).
- Creates 2 secrets per run (at most 4 with one retry after
  `CANARY_RETRY_DELAY_SECONDS`, default 65 s), staying under
  `defaultCreateRatePerMinute` (5/min).
- Alerts via GitHub failed-run email notifications (scheduled workflows pause
  after 60 days of repo inactivity; treat as a coarse outage signal, not a
  latency SLO).

Manual run:

```sh
go build -o /tmp/flick ./cmd/flick
FLICK_CANARY_URL=https://flick.example FLICK_BIN=/tmp/flick \
  scripts/smoke/canary.sh text
```

## Live Relay Smoke

`scripts/smoke/live.sh` runs a manual live-transfer round trip (`-confirm auto`
sender + joining receiver, comparing bytes). On failure, its exit trap stops
the sender so an open room cannot hand the payload to another joiner. Not
scheduled; run when modifying `internal/flickcli/pipe.go` or `/api/pipe/*`.

Env vars: `FLICK_LIVE_URL`, `FLICK_BIN` (default `flick`),
`LIVE_CODE_WAIT_SECONDS` (default 30), `LIVE_CLI_TIMEOUT_SECONDS` (default 90;
uncapped on macOS without GNU `timeout`):

```sh
go build -o /tmp/flick ./cmd/flick
FLICK_LIVE_URL=https://flick.example FLICK_BIN=/tmp/flick scripts/smoke/live.sh
```

## Image Publish and CLI Release

### Server Images (`.github/workflows/publish-images.yml`)

Publishes `linux/amd64` + `linux/arm64` manifest lists for `flick-api`,
`flick-worker`, and `flick-web` to Docker Hub using `DOCKERHUB_USERNAME`,
`DOCKERHUB_NAMESPACE`, and `DOCKERHUB_TOKEN` (never deploys to OCI directly;
production overlays pin `sha-*` or `v*`, never `latest`).

Validation gates before login:

- Manual runs must target the default branch; `v*` tag commits must be
  reachable from the default branch.
- `DOCKERHUB_NAMESPACE` must be one lowercase namespace component.
- Custom tags must match `v<release>` or `sha-<12-hex>` matching the checked-out
  commit.

### CLI Releases (`.github/workflows/release-cli.yml`)

Triggers on `cli/v*` tags (separate namespace from server `v*` tags) using only
`GITHUB_TOKEN` (`contents: write`). Cross-compiles `flick` for macOS, Linux,
and Windows and attaches archives plus `SHA256SUMS` to the GitHub release.

Validation gates:

- Ref must be an existing `cli/v*` tag whose commit is reachable from the
  default branch.
- Runs `go vet` and `go test` on the DB-free CLI packages
  (`./cmd/flick/... ./internal/flickcli/... ./internal/clientcrypto/...`)
  before building.
- Because `cli/v*` is not a Go module version, `go install` users use `@latest`
  or pin the release commit SHA.
