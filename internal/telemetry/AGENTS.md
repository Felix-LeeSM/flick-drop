---
type: Agent Guide
title: internal/telemetry Guide
description: Boundary, file layout, and privacy/cardinality invariants for structured logging, Prometheus metrics, and OpenTelemetry tracing in internal/telemetry.
tags: [agent-guide, go, telemetry]
---

# `internal/telemetry/` Guide

Owns structured logging (`logging.go`), Prometheus metrics (`metrics.go`,
`api_state.go`), and OpenTelemetry tracing (`tracing.go`). See
`docs/architecture/telemetry.md` for the full metric inventory, scrape-time DB
collector design, worker metrics listener, and W3C trace propagation details.

## Directory Structure

- Keep logging (`logging.go`), metrics (`metrics.go`, `api_state.go`), and
  tracing (`tracing.go`) in separate files.
- Do not add service-specific telemetry subdirectories unless the boundary is
  stable and documented.

## Key Implementation Rules

- **Logging:** `logging.go:NewLogger` reads `FLICK_LOG_LEVEL` and
  `FLICK_LOG_FORMAT` and wraps handlers in `stackHandler` (`NewStackHandler`),
  attaching goroutine stack frames (frames only, no payload data) to `Error`
  records. `SetStandardLogger` routes stdlib `log` through `slog`.
- **Metrics:** `metrics.go` registers process-global Prometheus instruments on
  `DefaultRegistry` in `init()`. `MetricsHandler()` serves `/metrics` on
  `flick-api` (`internal/httpapi/router.go`) and `flick-worker`
  (`FLICK_WORKER_METRICS_ADDR`, default `:9091`, via `NewMetricsServer`). Both
  require bearer auth with `FLICK_METRICS_TOKEN` and fail closed with `401` when
  unset.
- **API state collector:** `api_state.go:RegisterAPIStateCollector` (wired only
  in `cmd/flick-api/main.go`) scrapes `flick_active_uploads`,
  `flick_outbox_pending`, and `flick_storage_bytes_used` from the `flick_api`
  PostgreSQL database with a 2-second timeout (`apiStateScrapeTimeout`), never
  via `ListObjectsV2` bucket scans.
- **Tracing:** `tracing.go:SetupTracing` installs a global OTLP/HTTP tracer
  provider only when `FLICK_OTLP_ENDPOINT` is set (empty keeps OTel's zero-cost
  no-op provider). Traced operations call `EndSpan(span, err)` in a deferred
  named-return handler; API-to-worker propagation uses
  `events.JobEvent.TraceContext`, not NATS headers.

## Privacy and Cardinality Invariants

- Never record plaintext secret content, passphrases, derived keys, ciphertext
  bodies, real credentials, or private bucket names in logs, metrics, or spans.
- Use stable event names and bounded metric labels (`kind`, `storage`, `reason`,
  `outcome`, `limiter`). Never put secret, request, or object-storage IDs,
  ciphertext, or access proofs in labels or span attributes.
- Never expose failed access attempts as a Prometheus counter (it is an attack
  signal). Record them only in the daily aggregate `secret_open_failed` row of
  `usage_counters` (`internal/usage/usage.go:SecretOpenFailed`, written by
  `internal/secrets/store.go:Store.recordFailedAccessTx`), which has no HTTP
  reader.
- Trace span attributes may carry bounded request metadata (HTTP route template,
  content kind, storage backend, status) but, like logs and metrics, never
  ciphertext, passphrases, derived keys, KDF salts, or access proofs.
- Exclude client IP addresses and delivery IDs from logs
  (`internal/telemetry/logging.go:NewLogger`), metric labels
  (`internal/telemetry/metrics.go`), and span attributes
  (`internal/telemetry/tracing.go`) emitted by `internal/telemetry`, and never
  add a toggle to enable them. Components outside `internal/telemetry` still
  write some: `web/nginx.conf` `error_log` lines name the client address, and
  the edge proxy access log keeps delivery IDs in `RequestPath`; Loki masks both
  before storage (`deploy/base/monitoring/alloy.yaml`, `loki.process
  "private"`).
- `internal/httpapi/ratelimit.go` keeps raw client networks in process memory
  only; shared Valkey rate-limit buckets are keyed by HMAC-SHA-256 under
  `FLICK_RATELIMIT_KEY_SALT`. See `## Logs` in
  `docs/architecture/security-model.md` for the full log policy (including
  `web/nginx.conf` `flick_private` and `deploy/base/monitoring/alloy.yaml`).
