---
type: Architecture
title: Service Topology
description: Runtime services (flick-web, flick-api, flick-worker, nats, postgres, valkey), live-relay pod-to-pod flow, and outbox reliability.
tags: [architecture, topology, services]
status: stable
---

# Service Topology

Flick runs as a small self-hosted multi-service deployment.

## Runtime Services

```text
Browser
  -> flick-web
  -> flick-api
  -> PostgreSQL (flick_api / flick_worker logical databases)
  -> NATS JetStream
  -> flick-worker
  -> Valkey (shared rate limiter + live-transfer rendezvous)
```

### `flick-web`

SvelteKit frontend handling browser-side encryption and decryption. Built with
`@sveltejs/adapter-static` (`web/vite.config.ts`, fallback `200.html`) and
served as static assets by nginx (`web/Dockerfile`) with no production Node
runtime.

### `flick-api`

Public HTTP/JSON API for secret creation, metadata lookup, verified one-time
opens, request links (`internal/requests`), and live transfer
(`internal/piperelay`). It is the sole direct writer of the `flick_api`
database and publishes async cleanup jobs through a transactional outbox to
NATS JetStream.

`flick-api` runs 2 replicas with no process-local durable state (databases and
NATS are external; rate limiting and live-transfer rendezvous live in Valkey).
`RollingUpdate` uses `maxSurge: 0, maxUnavailable: 1`. On `SIGTERM`, the API
wakes open waiting-room long polls (`/wait`, `/status`) so clients reconnect to
a surviving replica, and drains in-flight transfers inside
`terminationGracePeriodSeconds: 60` (`preStop: sleep 5`, server `Shutdown`
timeout `50s`).

#### Live Transfer Relay (`/api/pipe/*`)

Any API replica can serve any step of a live transfer. Waiting-room state lives
in non-persistent Valkey hashes (`pipe:room:{roomID}` with CAS Lua scripts and
`pipe:ev:{roomID}` Pub/Sub notifications), while the encrypted stream itself
goes pod-to-pod over direct HTTP on `FLICK_INTERNAL_HTTP_PORT`
(`internal/piperelay/stream.go`). Ciphertext never enters Valkey, PostgreSQL,
NATS, or object storage. Full protocol, Valkey schema, presence-lease, and
security details live in [live-relay.md](live-relay.md).

A waiting room survives the replica that created it: a rolling restart cuts
only a stream still running when the 50-second shutdown timeout ends.

High-level flow:

1. Sender calls `POST /api/pipe/init` to receive a 6-digit code and sender
   token.
2. Each receiver calls `POST /api/pipe/join` with the code and its
   browser-generated age recipient, receiving a connection ID and a random
   3-digit verification number.
3. Receivers long-poll `GET /api/pipe/status` (up to 10 s per poll, staying
   under 100 s proxy idle timeouts such as Cloudflare) until selected,
   declined, not selected, or ended. Closing the dialog calls
   `POST /api/pipe/leave` to drop out immediately; silent disconnects expire
   after the poll lease (`defaultPresenceTimeout`, 10 s). On `SIGTERM`, an open
   poll answers at once (`Coordinator.Drain`), and the browser re-polls through
   another replica (`web/src/lib/crypto/pipe.ts:fetchLongPoll` retries one 5xx
   or dropped socket).
4. Sender long-polls `GET /api/pipe/wait?since=N` (up to 25 s per poll) to
   observe waiting devices and their recipients.
5. Sender calls `POST /api/pipe/select` or `POST /api/pipe/decline` (or
   `POST /api/pipe/cancel` before streaming). Only the selected receiver then
   opens `GET /api/pipe/receive`; it must do so within 10 seconds or the
   session ends.
6. Sender calls `POST /api/pipe/send` to stream ciphertext encrypted to the
   chosen recipient; the sender's replica dials the receiver's replica on
   `FLICK_INTERNAL_HTTP_PORT` and pipes the bytes directly into the receiver's
   response.

When `FLICK_PIPE_RELAY_ENABLED=false` or `FLICK_VALKEY_ADDR` is empty, the API
starts without a coordinator or stream listener: `/api/config` reports
`pipe_relay_enabled: false` and `/api/pipe/*` returns `503 service_unavailable`.
A Valkey error at runtime answers the same `503` for that call only. The web UI
keeps the Live transfer tab visible and displays an unavailability message on
attempt (`web/src/lib/crypto/pipe.ts`).

An HTTP relay is used instead of WebRTC peer-to-peer because direct connections
frequently fail behind NAT and mobile carrier CGNAT unless a TURN relay is also
run, so a TURN server would carry the bytes anyway; an HTTP pipe through
`flick-api` works wherever the site itself loads and adds no extra service to
operate.

### `flick-worker`

Long-running worker Deployment that consumes NATS JetStream jobs for S3 object
deletion, retry bookkeeping, and cleanup. It owns the `flick_worker` database
and calls internal API endpoints on `flick-api` for any mutation belonging to
`flick_api`.

The worker stays a single replica collocated with the data tier (`flick-core`):
a second replica would add cross-region latency to NATS, PostgreSQL, and S3 for
no throughput gain at Flick's scale, and its job lease logic (`FOR UPDATE SKIP
LOCKED` claims, `ON CONFLICT` receipts) is what keeps even one replica
restart-safe.

### `nats`

NATS with JetStream file storage. Carries job IDs and safe metadata only; never
plaintext, passphrases, derived keys, or ciphertext.

### `postgres`

Single PostgreSQL 17 instance (`postgres:17-alpine`) owning both `flick_api`
and `flick_worker` under separate least-privilege roles (`database-schema.md`).
Multi-node HA is out of scope for the OCI Always Free memory budget, so
`/readyz` monitors PostgreSQL directly. Startup migrations serialize via
session-level `pg_advisory_lock`, so two API replicas booting concurrently
cannot corrupt catalog state.

### `valkey`

Valkey 8 (`valkey/valkey:8.1-alpine`) running non-persistent
(`--save "" --appendonly no`). Holds HMAC-hashed rate-limit buckets (TTL at
most 10 minutes) and live-transfer room metadata, Pub/Sub signals, and poll
leases, never ciphertext (`security-model.md`). Valkey outages degrade rate
limiting to per-process memory and return `503` on `/api/pipe/*` while
`/readyz` stays green (checking PostgreSQL and NATS only).

## Communication

- **Browser to web/API:** HTTP/HTTPS.
- **API to worker:** NATS JetStream jobs.
- **Worker to API:** Internal HTTP endpoints guarded by `FLICK_INTERNAL_TOKEN`.
- **API / worker to PostgreSQL:** `FLICK_DATABASE_URL` and
  `FLICK_WORKER_DATABASE_URL` (`pgx/v5/stdlib`).
- **API to Valkey and pod-to-pod streams:** `FLICK_VALKEY_ADDR` for rate
  limiting and rendezvous; direct HTTP between `FLICK_POD_IP` addresses on
  `FLICK_INTERNAL_HTTP_PORT` for live-transfer ciphertext.
- **API / worker to object storage:** AWS SDK for Go v2 over S3-compatible
  endpoints configured via `FLICK_STORAGE_BACKENDS` and
  `FLICK_STORAGE_<NAME>_*` ([env contract](env-contract.md)). API places new
  objects on a fitting backend chosen at random weighted by remaining headroom
  (`internal/storage/registry.go:Registry.Choose`) and records the backend name
  on the row; the worker deletes using the job event's `backend` field
  ([event contract](event-contract.md)). Both services must configure the same
  backend names.

gRPC is intentionally omitted; internal HTTP contracts keep the stack simple,
and gRPC remains a future option if those contracts become too wide or
streaming RPC becomes useful.

## Reliability

API-published jobs follow the transactional outbox pattern:

1. `flick-api` commits the domain change and an `outbox_events` row in
   `flick_api`.
2. The outbox publisher sends the event to NATS JetStream.
3. `flick-api` marks the outbox row published after the broker ack.
4. `flick-worker` consumes the job and executes idempotently, tolerating
   duplicate delivery and partial prior success.
