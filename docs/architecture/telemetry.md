---
type: Architecture
title: Telemetry Architecture
description: Structured logging, Prometheus metrics, scrape-time database collectors, worker metrics listener, and OpenTelemetry tracing design for internal/telemetry.
tags: [architecture, telemetry, metrics, tracing, logging]
status: stable
---

# Telemetry Architecture

`internal/telemetry` owns structured logging (`logging.go`), Prometheus metrics
(`metrics.go`, `api_state.go`), and OpenTelemetry distributed tracing
(`tracing.go`).

## Structured Logging (`internal/telemetry/logging.go`)

- `NewLogger` reads `FLICK_LOG_LEVEL` and `FLICK_LOG_FORMAT` and wraps the JSON
  or text handler in `stackHandler`, attaching a `stack` attribute containing
  goroutine stack frames only (no secret content) to every record at or above
  `Error` level.
- `NewStackHandler(h)` exposes that wrapper for callers building custom handler
  chains.
- `internal/worker/processor.go:finishFailed` is the production `slog.Error`
  caller: failed or dead-lettered job attempts log `"worker job failed"` with
  `kind`, `attempt`, `dead_letter`, and `err`.
- `SetStandardLogger` routes Go's standard `log` package through `slog` so
  `log.Printf` callers (NATS `Logf`, `net/http`) emit structured output.

## Prometheus Metrics (`internal/telemetry/metrics.go`, `api_state.go`)

Process-global counters are declared in `metrics.go` and registered on
`DefaultRegistry` in `init()`:

- `flick_secret_created_total` (labels `kind`, `storage`): Incremented in
  `secrets.Store.Create` (`storage="sqlite_blob"` for inline `bytea` rows) and
  `CreateLarge` (`storage` = backend name from `FLICK_STORAGE_BACKENDS` via
  `internal/storage/registry.go:Registry.Choose`).
  `internal/secrets/store.go:registerCreatedSeries` pre-registers `sqlite_blob`
  and every configured backend at startup so each series starts at `0`.
- `flick_secret_opened_total`: Incremented in
  `internal/httpapi/secrets.go:Server.openAndCommit` after `OpenTx` commits.
- `flick_secret_reaped_total` (label `reason`: `expired` | `orphan`):
  Incremented in `secrets.Reaper.ClaimOnce` after the reaper transaction
  commits.
- `flick_jobs_processed_total` (labels `kind`, `outcome`: `succeeded` |
  `failed` | `dead`): Incremented in `worker.Processor.Process` and
  `finishFailed`.
- `flick_request_created_total`, `flick_request_submitted_total`, and
  `flick_request_consumed_total`: Incremented right after commit in
  `requests.Store.Create`, `Submit`, `requests/large.go:finalizeAttempt`, and
  `Store.Open` / `consumeObject` so idempotent replays do not double-count.
  They provide the scraped live view mirroring `usage_counters`
  (`internal/usage`).
- `flick_outbox_published_total` (label `outcome`: `published` | `failed`):
  Incremented in `events.OutboxPublisher.PublishDue` after each batch commits.
- `flick_ratelimit_fallback_total` (label `limiter`: one of the eight limiter
  names in `internal/httpapi/router.go:NewRouter`): Incremented in
  `internal/httpapi/ratelimit.go:rateLimiter.allowRequest` when Valkey fails or
  is cooling down and the request falls back to in-process memory.

### Scrape-Time Database Gauges (`api_state.go`)

`flick_active_uploads`, `flick_outbox_pending`, and `flick_storage_bytes_used`
(label `storage`, bounded by `FLICK_STORAGE_BACKENDS`) are queried live rather
than cached in process memory:

- `api_state.go:RegisterAPIStateCollector` (wired only in
  `cmd/flick-api/main.go`) queries `flick_api` on every scrape with a 2-second
  timeout (`apiStateScrapeTimeout`) via `secrets.Store.CountPendingUploads`,
  `events.OutboxStore.CountPending`, and `db.StorageObjectBytes`.
- Using the database aggregate avoids expensive `ListObjectsV2` bucket scans on
  every metrics scrape.
- Each API replica reports the same cluster-wide values; dashboards aggregate
  them with `max(...)` (`deploy/base/monitoring/grafana.yaml`).
- A failed query drops only that series and logs a warning.

### Metrics Exposition and Auth

- `MetricsHandler()` serves Prometheus text format on `/metrics` in
  `flick-api` (`internal/httpapi/router.go`) and on `flick-worker`'s dedicated
  listener (`FLICK_WORKER_METRICS_ADDR`, default `:9091`, via
  `telemetry.NewMetricsServer`).
- Both listeners require bearer auth with `FLICK_METRICS_TOKEN` and fail closed
  (`401`) when unset.
- In Kubernetes, `deploy/base/worker.yaml` exposes the worker listener via
  `Service/flick-worker-metrics` and `Service/flick-worker-metrics-headless`
  for VictoriaMetrics scraping. Because no `NetworkPolicy` restricts port
  `9091`, `FLICK_METRICS_TOKEN` is the in-cluster guard.

## OpenTelemetry Tracing (`internal/telemetry/tracing.go`)

- `SetupTracing` installs a global OTLP/HTTP tracer provider only when
  `FLICK_OTLP_ENDPOINT` is set. When empty, OTel's no-op provider stays active
  with zero overhead and no collector dependency.
- Each instrumented package holds `var tracer = otel.Tracer(<import path>)`,
  delegating to the global provider installed during startup.
- Traced operations use a named-return `err` with
  `defer func() { telemetry.EndSpan(span, err) }()`.
- Spans cover the HTTP server (`httpapi` middleware), secret store (`Create`,
  `CreateLarge`, `Finalize`, `OpenTx`), reaper (`ClaimOnce`), and worker
  (`worker.Process`, `CONSUMER` span).
- **Cross-process propagation:** W3C trace context and baggage travel in
  `events.JobEvent.TraceContext` (injected during outbox enqueue while the
  producer span is active and extracted in `worker.Process`) rather than NATS
  headers, keeping the events interface and outbox schema unchanged.

## Security and Cardinality Invariants

- Never record plaintext secret content, passphrases, derived keys, ciphertext
  bodies, real credentials, or private bucket names in logs, metrics, or spans.
- Keep metric labels strictly bounded (`kind`, `storage`, `reason`, `outcome`,
  `limiter`). Never use secret, request, or object IDs, ciphertext, or access
  proofs as labels or span attributes.
- Never add a Prometheus counter for failed access attempts (a live counter is
  an attack signal). Record them only in the daily aggregate
  `secret_open_failed` row of `usage_counters`
  (`internal/usage/usage.go:SecretOpenFailed`, written by
  `internal/secrets/store.go:Store.recordFailedAccessTx`), which has no HTTP
  reader.
- Trace span attributes may carry bounded request metadata (HTTP route
  template, content kind, storage backend, status), never ciphertext,
  passphrases, derived keys, KDF salts, or access proofs.
- API and worker logs (`internal/telemetry/logging.go:NewLogger`), `flick-web`
  nginx access logs (`web/nginx.conf`, `flick_private` format), metric labels
  (`internal/telemetry/metrics.go`), and span attributes
  (`internal/telemetry/tracing.go`) exclude client IPs and delivery IDs; never
  add a toggle to enable them. Remaining client addresses in nginx error logs
  (`web/nginx.conf`, `error_log`) and delivery IDs in edge proxy logs are masked
  by Loki (`deploy/base/monitoring/alloy.yaml`, `loki.process "private"`) before
  storage. See `## Logs` in [security-model.md](security-model.md#logs).
