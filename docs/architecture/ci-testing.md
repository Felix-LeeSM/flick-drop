---
type: Architecture
title: CI and Testing
description: PR checks, local entry points, Go and Playwright browser test suites, synthetic canary, image publish, and CLI release workflows.
tags: [architecture, ci, testing, playwright]
status: stable
---

# CI and Testing

Flick separates fast PR checks from slower infrastructure smoke tests.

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

scheduled/manual checks
  k3d deploy smoke (weekly schedule or manual dispatch)
  synthetic canary against a live deployment (every 15 minutes or manual dispatch)

manual operator checks (no workflow runs them)
  OCI dev bucket smoke through the application UI

release checks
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

The `check` task runs `scripts/ci/all.sh`: shell, repo-structure, agent-docs
(`scripts/ci/agent-docs.sh`, enforcing OKF v0.2 frontmatter, `index.md`
coverage, internal Markdown links, and document size limits), Kubernetes
manifest structure, env-contract, TTL drift, contract, Go, MinIO storage
integration, web, and local container image checks. The TTL drift check
(`scripts/ci/ttl-drift.sh`) fails when the TTL defaults in
`internal/config/defaults.go` differ from the `PUBLIC_FLICK_*_TTL_SECONDS`
build arguments in `web/Dockerfile` and `.github/workflows/publish-images.yml`
or from the `ttl_seconds` bounds in `contracts/openapi.yaml`. The MinIO and image checks skip only when Docker is not available
locally; CI treats a missing Docker daemon as a failure.

The `Repo checks` job runs `postgres:17-alpine`
and `valkey/valkey:8.1-alpine` service containers and exports
`FLICK_TEST_POSTGRES_URL` (Postgres DSN) and `FLICK_TEST_VALKEY_ADDR`
(`host:port`). Go integration tests read these when set and skip gracefully
when unset, so a plain local `scripts/ci/go.sh` without the compose services
still passes. Locally, `docker compose up -d postgres valkey` provides the
same pair. The release-cli workflow deliberately tests only the DB-free CLI
packages (`./cmd/flick/... ./internal/flickcli/...
./internal/clientcrypto/...`) so its runner needs no Postgres service.

## GitHub Repository Policy

`main` is protected after initialization.

Required `main` policy:

- Pull request required before merge.
- Required approving reviews: 0 while the repository has a single maintainer.
- Required status checks:
  - `Repo checks`
  - `NATS smoke`
  - `Review gate`
- Require the branch to be up to date before merge.
- Require conversation resolution.
- Enforce rules for administrators.
- Disallow force pushes and branch deletion.

Merge strategy:

- Squash merge enabled.
- Merge commits disabled.
- Rebase merge disabled.
- Delete head branches after merge.

`k3d smoke` is not a required PR check because it is a slower infrastructure
check and requires Docker plus k3d on the runner; `.github/workflows/ci.yml`
runs it on the weekly schedule or on a manual dispatch with `run_k3d=true`. The k3d
smoke entrypoint uses the dedicated `deploy/k3d/` overlay so the generic public
base does not try to pull placeholder images. It runs a two-node cluster with
two API and two web replicas and checks what one replica cannot show: a secret
and a request link written on one API pod and read on the other, a live
transfer whose sender and receiver sit on different API pods, the
NetworkPolicies, and zero failed requests through the ingress during a rolling
restart (`docs/runbook/k3d-smoke.md`). The `scripts/ops/` cutover tool is not a
CI check: `scripts/ops/test-migrate-sqlite-to-postgres.sh` is its local
regression run.

`Review gate` is a metadata-only workflow. It triggers on `pull_request`
events (switched from `pull_request_target` after that pipeline began failing
at startup following a GitHub incident; see the header comment in
`.github/workflows/review-gate.yml`), checks out only the base commit, and
never executes PR head code. It publishes the required `Review gate` commit
status to the PR head SHA. It enforces linked issue, milestone, label families,
template completion, PR size, sensitive-path labels, exact-head subagent review
comments, and label-after-review ordering.

## Go Tests

Expected coverage:

- `internal/flickcli` and `cmd/flick`: the CLI send/open, request-link, and
  live-transfer flows against an in-memory fake of the public API, plus
  cassette replay tests (`internal/flickcli/cassette_test.go`) that run the
  flows against responses recorded from a real deployment — pinned identities
  in `internal/flickcli/testdata/cassettes/*.json` make the recorded open
  bodies decrypt on replay. Replay shows the API's past answers: it fails on a
  changed request sequence or a changed way of reading an answer, not on a
  live regression, which is the canary's job. The large-file paths are not
  recorded (their bodies are megabytes); `scripts/smoke/canary.sh file` covers
  the secret one against a live deployment. Recording is a manual,
  network-touching run:

  ```sh
  FLICK_CASSETTE_RECORD=https://flick.example go test ./internal/flickcli/ -run TestCassette -count=1 -timeout 600s
  ```

  Recording waits 15 seconds before each cassette, under the API's limit of
  5 creates per client network per minute
  (`internal/config/defaults.go:defaultCreateRatePerMinute`). It uses the
  5-minute minimum TTL and consumes every secret in the same run, so the
  committed tokens and management tokens are dead, and it rewrites a fixture
  only after its flow returned normally. The cassettes are committed with
  the tests, so a missing cassette file fails its test instead of skipping.

  Every test function in the three CLI packages starts with a `withTimeout`
  budget as its first statement (`timeout_test.go` in each of `cmd/flick`,
  `internal/flickcli`, and `internal/clientcrypto`): over budget the test
  binary panics with every goroutine's traceback, the way `go test -timeout`
  ends a run, so a wedged flow fails the run instead of holding CI.
  `TestEveryTestRunsUnderABudget` in each of those three files fails when a
  test's first statement is not that call.

- `internal/config`: env parsing and validation.
- `internal/secrets`: secret lifecycle and verified open invariants.
- `internal/storage`: inline payload threshold and large-payload S3 routing behavior.
- `internal/events`: NATS payload validation and outbox publish behavior.
- `internal/worker`: idempotent job execution and retry decisions.

Integration tests should use isolated databases and a real NATS instance
when testing worker delivery paths. The database-backed tests create and drop
an isolated Postgres schema from `FLICK_TEST_POSTGRES_URL` and skip when it is
unset. On slow CI runners,
`internal/requests` can occasionally hit the 2-minute timeout of the MinIO
storage integration run (`scripts/ci/storage-integration.sh`:
`go test -count=1 -timeout 2m -v -tags integration ./internal/storage/ ./internal/requests/`);
for Go-unchanged PRs, re-running failed jobs resolves the runner flake.

## Web Tests

Expected coverage:

- passphrase input and KDF parameter handling.
- age seal/open helpers and the PBKDF2 access proof.
- upload and verified open UI state.
- API client behavior with metadata lookup and proof-gated payload return.

Browser tests should prove:

1. text secret is created
2. share URL contains only the secret ID
3. recipient enters passphrase and first open decrypts
4. second open is blocked
5. expired secret is blocked
6. local file secret upload decrypts to a downloadable file

The focused recipient-page browser regression is `web/src/lib/components/OpenSecretPage.browser.mjs`.
It uses Playwright Chromium with mocked metadata/open responses and the shared
crypto vectors to exercise loading, retry after network/503/429 failures, both
access models, and terminal 404/410 responses. It also opens a credential
with 200-character unbroken title, label, value, and notes at 360px and 1280px
and checks that the page does not scroll sideways. Run it locally:

```sh
pnpm --dir web exec playwright install chromium
pnpm --dir web build && pnpm --dir web preview --host 127.0.0.1 --port 5173
# In another terminal, with the preview server running:
pnpm --dir web test:browser
```

`FLICK_WEB_URL` can point the browser check at another running web instance.

Mocked browser suites (`web/src/lib/components/*.browser.mjs`) take their API
responses from recorded cassettes where a real response sequence exists:
record the flow once against a local stack with
`scripts/dev/mock-api.mjs` into `tests/fixtures/cassettes/`, then replay it
with `routeCassette` from the same file (procedure in
`docs/runbook/local-dev.md`, "Mock API for Prototypes"). The first example is
the "recorded Model B cassette" test in `OpenSecretPage.browser.mjs`, replaying
`tests/fixtures/cassettes/model-b-text-open-once.json`. Hand-written
`route.fulfill` responses stay for states a real API cannot be made to produce
on demand (dropped connections, specific 503/429 retries). Cassettes replay
the API's past answers, so they do not catch a server regression; the real
API suites (`*.live.mjs`, `tests/e2e/pipe-relay.live.mjs`) keep that job.
This focused check is separate from the default Node unit suite; it does not
replace the complete create/open/file browser scenarios listed above.

The create-page upload regression additionally requires a live API with the
S3 backend, MinIO, and the default 1 MiB inline / 256 MiB maximum limits. Run it
against an isolated local stack using `http://localhost:5173` (not `127.0.0.1`,
because `scripts/dev/up.sh` sets `FLICK_PUBLIC_BASE_URL=http://localhost:5173`
as the sole CORS origin; `CreateSecretPage.live.mjs` defaults to `127.0.0.1`):

```sh
FLICK_WEB_URL=http://localhost:5173 pnpm --dir web test:storage-browser
```

The check round-trips an inline file and a 2 MiB encrypted file, compares the
downloaded bytes, observes real XHR upload events, holds the finalize request to
verify that 100 percent uploaded does not publish a link, and cancels a throttled
upload. Deterministic API-client tests cover unknown totals, transport failures,
late callbacks, and cancellation/failure around finalize.

`NativeShareButton.browser.mjs` runs through the create page with real browser
encryption and mocked API/Web Share responses. It checks both link models,
exact recipient URLs, unsupported browsers, cancellation, rejected shares,
copy/QR fallbacks, and narrow-screen keyboard/touch controls. These checks do not open a native OS share sheet;
verify the share sheet and selected target app on a real device separately.

`pnpm --dir web test:browser` runs every
`web/src/lib/components/*.browser.mjs` file with `node --test`
(`web/package.json`). No CI job runs it; run it locally against a running web
server. The current suites are:

| Suite | Covers |
| --- | --- |
| `CreateForms.browser.mjs` | Create forms: lifetime presets and custom bounds, pending state, type and delivery tabs, layout at narrow widths, picked file names and the request button at 150% text size, a picked folder's single row and `<folder>.zip` summary, a 200-character folder name at 360px, passphrase switch and generator. |
| `LiveRelay.browser.mjs` | "Live transfer" live relay UI with mocked pipe API: Receive dialog (including its fit on phone screens at 150% text size, its vertical centering, its Connect button inside the visible area left by an assumed 290px keypad at 100% text size, and `/leave` on close while waiting), `#code=` deep link, error and room-full states, sender waiting list and code card (including the QR dialog closing when a device joins, and the `Receive from a terminal` command `flick open '<origin>/#code=<code>'` with its copy value at 320px and 360px), Deny and Send, and full-page received Secret view. |
| `ManageSecretPage.browser.mjs` | Sender management page (described below). |
| `NativeShareButton.browser.mjs` | Web Share and copy/QR fallbacks (described above). |
| `OpenSecretPage.browser.mjs` | Recipient open page (described above). |
| `RequestPages.browser.mjs` | Request flow (see [Request browser flow](#request-browser-flow)). |
| `RequestUpload.browser.mjs` | Large request uploads (see [Large request uploads](#large-request-uploads)). |
| `UnsupportedBrowser.browser.mjs` | The update notice for browsers missing a required feature, and its absence in a current browser; the "Open this over https://." page that replaces every screen when `window.isSecureContext` is false and `crypto.subtle` is missing (including a `#code=` live link, which must not open the receive dialog), with no API call, its title, its `https://` link, and its fit at 320px with 150% text. |

### Local Web Check, Formatting, and 150% Layout Notes

- **Local `pnpm --dir web check` with prototype folders:** `svelte-check` inspects `.mjs` files reachable through imports even when `web/tsconfig.json` excludes `src/**/*.mjs`, so local git-excluded prototype folders can fail `pnpm check` without affecting CI. Filter real errors with `pnpm --dir web check 2>&1 | rg ERROR | rg -v prototype`. Local `pnpm --dir web lint` (`biome ci .`, biome 2.5.0) also reports git-excluded prototype folders even though `web/biome.jsonc` enables `vcs.useIgnoreFile: true`, so run `pnpm --dir web exec biome format --write <files>` and `biome ci <files>` on the changed files before committing.
- **Dialog and 150% text-scale layout limits:** `document.documentElement.scrollWidth <= innerWidth` does not detect overflow inside `position: fixed` dialogs or text spilling past a control's box; use `web/src/lib/components/dialog-fit.mjs:assertDialogFits` for dialog checks. Known 150% text-scale limits: an assumed 290 px virtual keypad overlaps the Connect button at 150% (keypad fit is checked at 100%); at 320 px and 150%, sender code caps are tight; and `ReceiveCodeModal.svelte`'s `done-file`/`done-text` branches are unreachable when `CreateSecretPage.svelte` passes `onCodeReceived` (if ever mounted without `onCodeReceived`, add `min-w-0` and `title` or remove those branches).

`pnpm --dir web test:pipe` runs `tests/e2e/pipe-relay.live.mjs`, a two-device
live relay E2E against a running dev stack (`scripts/dev/up.sh`). It opens the
web at `http://localhost:5173` by default (`FLICK_WEB_URL` overrides it) because
the API echoes CORS for exactly one origin, `FLICK_PUBLIC_BASE_URL`
(`cmd/flick-api/main.go`, `internal/httpapi/router.go`), which `scripts/dev/up.sh` sets to
`http://localhost:5173`. It covers
sender confirmation with one denied device and the `#code=` deep link joining
into waiting-room confirmation. After navigating, the test clicks only after the
page's `/api/config` response (`openHome`, `page.waitForResponse`; the call fires from `onMount`),
because a click before hydration is lost silently; keep that barrier when adding
steps.

`ManageSecretPage.browser.mjs` extends the mocked browser suite with both access
models, memory-only recipient handoff, separate copy/share/QR actions, reload,
invalid links, retryable errors, lockout, known expiry, an open/cancel race,
the QR and cancel dialogs fitting a 320px screen at 150% text size, and the
`Open from a terminal` command (`flick open '<link>'`, single-quoted) copying
without overflow at 360px and 320px/150% and ending the leave warning.
`pnpm --dir web test:management` runs `ManageSecretPage.live.mjs` against a real
API with sender management issuance, status, cancellation, metadata retention,
and object reconciliation implemented. The live suite creates synthetic Model A/B
text deliveries and verifies management followed by one-time open or cancellation.
Run the separate `test:storage-browser` suite for inline/S3 file round trips and
upload/finalize progress with the same management navigation. Mocked browser
tests do not replace the real API lifecycle checks.

### Request browser flow

`RequestPages.browser.mjs` joins `pnpm --dir web test:browser`. It uses real browser
crypto with mocked API responses for separate sharing/private custody, missing or
malformed keys, fingerprint pinning, exact retries after response loss, lost Open,
cancellation races, file decryption, credential templates sent as `FLCR1:` text,
known-expiry cleanup, 429, inline limits, and the submit page's
`Send from a terminal` command (`flick submit '<link>' -file secret.txt`, with
`&mk=` when the request has a note) that never carries the retrieval token or
identity.
The API-client and fragment/handoff checks run in `pnpm --dir web test` alongside
the Model A/B vectors and request crypto round trips (request material is
generated per run by `web/src/lib/components/request-vectors.mjs`).

`pnpm --dir web test:requests` runs `RequestPages.live.mjs` against a real API and
separate browser contexts. It covers text/file round trips, private-link refresh
and another device, cross-role denials, duplicate content rejection, concurrent
submit/Open winners, cancellation, and expiry. Use an isolated temporary API
database with a three-second test request enabled; never run against production:

```sh
# Terminal 1: local NATS plus a disposable API database (no S3/worker needed).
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
# After stopping this test API, drop only its temporary schema:
# docker compose exec -T postgres psql -U postgres -c "drop schema $request_test_schema cascade"

# Terminal 2: use the API above, preserving the normal browser TTL choices.
PUBLIC_FLICK_API_BASE_URL=http://127.0.0.1:8080 \
pnpm --dir web dev --host 127.0.0.1

# Terminal 3: Chromium must already be installed with Playwright.
FLICK_WEB_URL=http://127.0.0.1:5173 FLICK_API_URL=http://127.0.0.1:8080 \
pnpm --dir web test:requests
pnpm --dir web test:browser
```

The live suite captures dummy browser requests to check that private keys,
plaintext, and filenames never enter HTTP, and checks browser storage/navigation
state. Mocked tests do not prove real lifecycle behavior. Browser launch, a local
listener, and a running API/NATS are prerequisites; a build or unit-test pass is
not browser, mobile-device, OS share-sheet, or real-API evidence.

### Large request uploads

`RequestUpload.browser.mjs` also runs in `test:browser`. It covers inline/large/max
boundaries, disabled storage, verification before acceptance, owner uploading
status, lost reserve/finalize responses, exact ciphertext retries, and an aborted
PUT followed by a lost abandonment response. `request-upload.test.ts` exercises
the real client orchestration with a native XHR transport double, including 100%
progress, late callbacks, instruction expiry, and generation recovery. Existing
sender upload tests use the same exported `uploadToObjectStore` helper unchanged.

`pnpm --dir web test:request-storage` runs `RequestUpload.live.mjs` against a real
API and MinIO. It expects a deliberately small isolated configuration so maximum
boundary tests do not upload production-size files. Start the API as in the
inline request recipe, but use a dedicated local MinIO bucket and these overrides:

```sh
# With local NATS and MinIO running; provision a dedicated synthetic bucket.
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

# In another terminal, with the web server from the inline recipe still running.
FLICK_WEB_URL=http://127.0.0.1:5173 FLICK_API_URL=http://127.0.0.1:8080 \
pnpm --dir web test:request-storage
```

The suite round-trips files just below and above the inline threshold and at the
maximum, rejects above-maximum input before upload, and checks that a competing
inline submission cannot beat an existing reservation. It then aborts, confirms
a newer generation, deliberately performs the still-valid late PUT, and verifies
that the old finalize cannot revive the request. Another case loses the committed
finalize response and recovers acceptance through the attempt receipt without
another PUT. The object cleanup/reconciliation proof belongs to
`scripts/ci/storage-integration.sh`, which now runs the request and storage MinIO
integration packages together. The browser suite does not assert physical deletion.

Restart the same isolated API with an empty `FLICK_STORAGE_BACKENDS` and run
`FLICK_REQUEST_STORAGE_DISABLED=1 pnpm --dir web test:request-storage` to verify
the advertised inline ceiling and pre-upload rejection with real disabled config.
Run `test:requests` as well for the complete inline lifecycle. Remove only the
test API's temporary DB and the dedicated test bucket after stopping the test
processes; do not remove shared development or production storage.

## Contracts

Shared contracts live in `contracts/`.

- `openapi.yaml`: web to API.
- `contracts/events/*.schema.json`: NATS event payloads.

NATS payloads must contain IDs and small metadata only. They must not contain
ciphertext bodies, plaintext secrets, passphrases, or derived keys.

## Object Storage

PR CI must not require object storage credentials. S3 adapter behavior should be
tested with the MinIO integration test and fake clients in PR checks.

`scripts/ci/storage-integration.sh` runs inside the required `Repo checks` job
through `scripts/ci/all.sh`. It reuses the MinIO services in `compose.yaml` with
a unique Compose project and a dynamically allocated loopback port.
Because the official community registry images are unavailable, the script
builds `scripts/ci/Dockerfile.minio` from pinned official MinIO and mc source
commits with Go 1.26.11; the image override applies only to the test project.
The cold build is bounded by the `Repo checks` job's 30-minute timeout.
The script waits for readiness with a 60-second retry window, creates the test bucket, and runs
`go test -count=1 -timeout 2m -v -tags integration ./internal/storage/ ./internal/requests/`.
The script overrides inherited S3 settings with the local test bucket and
credentials and removes its own containers, network, volumes, and image tag on exit.
Run the script directly to check presigned uploads, size enforcement, and
HEAD/GET/DELETE against MinIO without starting the application or NATS.

No workflow runs a dedicated real OCI bucket check. The synthetic canary
(`.github/workflows/canary.yml`, "Synthetic Canary" below) exercises whatever
object storage backs the deployment named by `FLICK_CANARY_URL`, but only as a
round trip through the API. Verifying OCI Object Storage in
S3-compatibility mode is a manual operator step: the smoke test in
`docs/runbook/oci-free-tier.md` creates and opens a file above
`FLICK_PAYLOAD_INLINE_MAX_BYTES` through the application UI against the real
bucket.

## Synthetic Canary

`.github/workflows/canary.yml` checks a live Flick deployment from outside the
cluster. It runs every 15 minutes (`cron: "*/15 * * * *"`) and on manual
dispatch, and only when the repository variable `FLICK_CANARY_URL` holds the
deployment origin (for example `https://flick.example`). The workflow names no
domain itself, so forks and repositories without the variable skip the job.

The job builds the `flick` CLI from `cmd/flick` and runs
`scripts/smoke/canary.sh` three times, one workflow step per check, so a
failed run shows which path broke:

- `health`: `GET /healthz` on the public origin answers 2xx (behind
  `deploy/base/ingress.yaml` this hits the web pod), and
  `GET /api/secrets/canary-nonexistent-header-check` emits
  `Cache-Control: no-store` and `X-Content-Type-Options: nosniff` from the API.
  When `FLICK_CANARY_URL` uses `https://`, `health` also verifies that `/` emits
  `Strict-Transport-Security`, `X-Frame-Options: DENY`,
  `X-Content-Type-Options: nosniff`, and `Referrer-Policy: no-referrer`, and
  that a TLS 1.1 handshake (`curl --tlsv1.1 --tls-max 1.1`) is rejected,
  catching out-of-repo ingress or CDN transport regressions automatically.
- `text`: `flick send` a random 64-character text with the 5-minute minimum
  TTL, `flick open` the link at once, and compare the bytes. This covers the
  inline create/open path.
- `file`: read `payload_inline_max_bytes` and `max_file_bytes` from
  `GET /api/config`, send a random file of `payload_inline_max_bytes` + 64 KiB
  (about 1.06 MiB at the default limits), open it, and compare sha256. A file
  above the inline threshold goes through the presigned object-storage upload
  (`internal/flickcli/send.go`), so this covers the object-storage upload and
  API-proxied download.

The Web health step runs before Go setup and the build, so a failed build
still reports whether the web origin is up.

Opening consumes each one-time secret, so a passing run leaves nothing behind;
a failed attempt leaves at most a secret that expires in 5 minutes. The share
link carries the decryption key in its URL fragment, so the script keeps it in
a mode-600 temp file, registers it with `::add-mask::`, and never prints it.
CLI error output passes through a URL redaction before it is logged, because a
failed presigned PUT names the signed object-storage URL in its error.

The CLI's own HTTP timeout is 30 minutes (`internal/flickcli/client.go`
`NewClient`), so the script caps every CLI call at 90 seconds with coreutils
`timeout` (`CANARY_CLI_TIMEOUT_SECONDS`). Each round-trip step has an 8-minute
timeout, enough for two capped attempts plus the retry delay, and the job has
20 minutes.

Each run creates exactly two secrets. The API limits creates to 5 per minute
per client network (`internal/config/defaults.go:defaultCreateRatePerMinute`),
and GitHub-hosted runners can share egress addresses, so the canary stays well
under that limit. A failed `text` or `file` check retries once after 65
seconds, after the 5-per-minute bucket refills, to absorb runner network flakes; a
run therefore creates at most four secrets and never retries in a tight loop.
`CANARY_RETRY_DELAY_SECONDS` overrides the delay for local runs.

Alerting is GitHub's failed-run notification: when a scheduled run fails,
GitHub emails the user who last changed the `cron` line in
`.github/workflows/canary.yml`. No ntfy, Telegram, or other push channel is
wired up yet. GitHub also disables scheduled workflows after 60 days without
repository activity, and scheduled runs can start several minutes late under
load, so the canary is a coarse outage signal, not a latency SLO.

Run the same checks by hand:

```sh
go build -o /tmp/flick ./cmd/flick
FLICK_CANARY_URL=https://flick.example FLICK_BIN=/tmp/flick \
  scripts/smoke/canary.sh text
```

## Live Relay Smoke

`scripts/smoke/live.sh` runs one live-transfer round trip by hand against a
deployment with the relay enabled: the sender starts with `-confirm auto`,
the script joins with the 6-digit code as the only receiver, and the script
compares the received bytes. The room lives 3 minutes and the relay stores
nothing (`docs/architecture/live-relay.md`), so a failed run leaves nothing
behind. The sender's exit status is the completion signal, so the script
does not depend on the CLI's English output; on any failure its exit trap
stops a sender that is still running, because a running sender would hand
the payload to whoever joins with its code. It is not a scheduled workflow;
run it when changing `internal/flickcli/pipe.go` or the relay endpoints.
It reads `FLICK_LIVE_URL` (the deployment origin), `FLICK_BIN` (the `flick`
binary, `flick` on `PATH` by default), `LIVE_CODE_WAIT_SECONDS` (how long
to wait for the sender's code, 30 by default), and `LIVE_CLI_TIMEOUT_SECONDS`
(a cap on each CLI call through coreutils `timeout`, 90 by default; a
macOS host without `timeout` runs uncapped):

```sh
go build -o /tmp/flick ./cmd/flick
FLICK_LIVE_URL=https://flick.example FLICK_BIN=/tmp/flick scripts/smoke/live.sh
```

## Image Publish

`.github/workflows/publish-images.yml` publishes `flick-api`, `flick-worker`,
and `flick-web` images to Docker Hub. It is not a PR check and must not deploy
to OCI directly.

Each image is published as a `linux/amd64` + `linux/arm64` manifest list.

The workflow requires:

```text
DOCKERHUB_USERNAME
DOCKERHUB_NAMESPACE
DOCKERHUB_TOKEN
```

Production overlays should consume immutable `sha-*` tags or explicit `v*`
release tags, not `latest`.

The publish workflow validates the source and image tags before logging in to
Docker Hub:

- manual publishes must run from the repository default branch
- tag publishes must use a `v*` tag whose commit is already reachable from the
  repository default branch
- `DOCKERHUB_NAMESPACE` must be one lowercase Docker Hub namespace component
- manual custom tags must match `v<release>`, or `sha-<12-hex>` only when it is
  the checked-out commit SHA tag

## CLI Release

`.github/workflows/release-cli.yml` cross-compiles the `flick` command for
macOS, Linux, and Windows and attaches the archives, plus a `SHA256SUMS` file,
to a GitHub release. It needs no registry credentials; `GITHUB_TOKEN` with
`contents: write` is the only permission it uses.

It triggers on `cli/v*` tags, deliberately a different namespace from the `v*`
tags that publish images. Actions ref globs do not cross `/`, so a CLI release
never republishes `flick-api`, `flick-worker`, and `flick-web`, and a server
release never rebuilds the CLI.

The workflow applies the same trust checks as the image publish, because a
release asset is something users download and execute:

- the ref must be a `cli/v*` tag, and a manual dispatch must name a tag that
  already exists rather than a branch
- the tagged commit must already be reachable from the repository default
  branch, so binaries are only ever built from code that passed `review-gate`
- scoped Go checks run before anything is built: `go vet` and `go test` over
  the DB-free CLI packages only (`./cmd/flick/... ./internal/flickcli/...
  ./internal/clientcrypto/...`), so the release runner needs no Postgres
  service

A `cli/v*` tag is not a Go module version, so `go install ...@cli/v0.1.0` does
not resolve. Go users install with `@latest` or pin to the release commit SHA.
