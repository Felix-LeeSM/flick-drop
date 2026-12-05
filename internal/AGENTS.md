---
type: Agent Guide
title: internal Guide
description: Go internal package map, API vs. worker database ownership rules, and package boundary principles.
tags: [agent-guide, go, internal]
---

# `internal/` Guide

Packages under `internal/` are code boundaries, not service boundaries.

## Package Map

- `config`: Environment parsing and validation.
- `db`: PostgreSQL connection setup (`db.OpenPostgres`), migrations, and
  transaction helpers.
- `httpapi`: HTTP routing, handlers, and request/response mapping.
- `secrets`: Secret lifecycle domain logic.
- `requests`: API-owned request lifecycle, envelope validation, immutable large
  uploads, and request object reconciliation (`internal/requests/store.go`,
  `internal/requests/validation.go`, `internal/requests/large.go`,
  `internal/requests/cleanup.go`).
- `storage`: S3-compatible object storage for large payloads.
  `internal/storage/registry.go:Registry` manages operator-named backends from
  `FLICK_STORAGE_BACKENDS` (such as `oci`, `r2`, or `minio`) and places new
  objects among them (inline ciphertext rows live in `internal/secrets`).
- `piperelay`: Live transfer (`/api/pipe/*`) coordinator using non-persistent
  Valkey waiting rooms (`internal/piperelay/room.go`) and replica-to-replica
  HTTP ciphertext streaming (`internal/piperelay/stream.go`,
  `internal/piperelay/coordinator.go:Coordinator`) with no persistence.
- `events`: NATS JetStream publishing and consuming contracts.
- `worker`: Worker job execution, retry, and idempotency logic.
- `clientcrypto`: Client-side encryption for non-browser clients, mirroring
  `web/src/lib/crypto/`.
- `usage`: Daily aggregate usage counters in `flick_api`'s `usage_counters`
  table, written inside secrets and requests state-change transactions
  (`internal/usage/usage.go:Increment`).
- `flickcli`: `flick` CLI API calls, share links, and send/open flows.
- `telemetry`: Structured logging (`log/slog`), Prometheus metrics (`/metrics`,
  guarded by `FLICK_METRICS_TOKEN`), and OpenTelemetry tracing
  (`internal/telemetry/tracing.go:SetupTracing`, active only when
  `FLICK_OTLP_ENDPOINT` is set).

## Service Ownership Rules

- `flick-api` owns the `flick_api` PostgreSQL database.
- `flick-worker` owns the `flick_worker` PostgreSQL database.
- `flick-worker` must call internal API endpoints for any mutation belonging to
  `flick_api`.
- Cross-service actions must be idempotent so replaying a job after partial
  success is safe.

## Directory and Architecture Principles

- Keep `internal/` one level deep by default. Add nested directories only for
  stable subdomains and add a local `AGENTS.md` defining the boundary.
- Never create `internal/common`, `internal/utils`, or `internal/shared`; name
  packages after the owned behavior and durable concepts from
  `docs/architecture/*`, not temporary implementation tactics.
- A package may expose interfaces for dependencies it owns, but must not use
  interfaces to blur data ownership between API and worker. Data ownership is
  stricter than package sharing: do not add shared writer paths for
  convenience.
- Use the transactional outbox plus NATS JetStream with small ID-based messages
  for API-to-worker reliability. NATS payloads carry IDs and safe metadata
  only; keep ciphertext in Postgres rows or object storage.
- Prefer direct, readable domain flows over helper indirection in security,
  storage, cleanup, and consume paths.
- Treat `internal/` packages as implementation modules behind documented
  contracts, not as a second service graph.
