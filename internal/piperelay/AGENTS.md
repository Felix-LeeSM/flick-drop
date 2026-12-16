---
type: Agent Guide
title: internal/piperelay Guide
description: Boundary, hard security invariants, Valkey/streaming rules, and test prerequisites for the Live Transfer (/api/pipe/*) coordinator package.
tags: [agent-guide, go, live-relay]
---

# `internal/piperelay/` Guide

Coordinates Live Transfer (`/api/pipe/*`): real-time HTTP pipe transfers across
any number of API replicas without writing to PostgreSQL or object storage. Full
protocol, Valkey schema, presence-lease, and pod-to-pod stream details live in
`docs/architecture/live-relay.md`.

## Package Layout

- `internal/piperelay/coordinator.go`: `Coordinator` public API (`Init`, `Join`,
  `Status`, `Wait`, `Select`, `Decline`, `Leave`, `Cancel`, `ActiveSessions`,
  `Drain`, `Close`) plus the unexported cleanup tick `cleanOnce`.
- `internal/piperelay/room.go`: Valkey room hash (`{Namespace}room:{roomID}`),
  CAS and Pub/Sub Lua scripts (`casRoomScript`, `createRoomScript`,
  `acquireLeaseScript`, `releaseLeaseScript`), `roomHub`, `settle`, and
  `pruneIdle`.
- `internal/piperelay/stream.go`: `Receive`, `Send`, and
  `Coordinator.InternalHandler` (pod-to-pod stream listener mounted by
  `cmd/flick-api/main.go` on `FLICK_INTERNAL_HTTP_PORT`, kept here because it is
  relay transport).

## Hard Boundaries

- **No plaintext or key material:** Never accept, generate, or inspect
  plaintexts, passphrases, or derived keys. `Init` issues no salt or key
  material.
- **Valkey hygiene:** Valkey never receives ciphertext, encrypted filenames,
  6-digit codes, sender tokens, stream secrets, or raw client hashes
  (`internal/piperelay/stream_test.go:TestStream_ValkeyHoldsNoCiphertextCodeOrToken`).
  `roomID` is the hex HMAC-SHA-256 of the 6-digit code under
  `FLICK_RATELIMIT_KEY_SALT`; `Send` stores only `sha256Hex(secret)` of the
  one-time stream secret.
- **Pod-to-pod stream auth and transport:** `Coordinator.serveStream` requires
  `FLICK_INTERNAL_TOKEN`, a valid room ID, a waiting local `streamSlot`, a
  streaming room, and the matching stream secret, copying via a pooled, cleared
  64 KiB buffer (`copyWithPool`). The stream client dials only IP literals
  parsed with `netip.ParseAddr` on `FLICK_INTERNAL_HTTP_PORT`, refuses redirects
  (`http.ErrUseLastResponse`), and disables HTTP proxies (`newStreamTransport`).
- **Sender auth and state checks:** `Wait`, `Select`, `Decline`, `Cancel`, and
  `Send` require the sender token from `Init` (wrong token returns
  `ErrNotFound`). `Select` and `Decline` return `ErrNotPending` for unknown or
  non-pending connection IDs. `Cancel` on an ended session returns `ErrNotFound`
  (`internal/piperelay/coordinator.go:Coordinator.Cancel`). `Join` and `Select`
  return `ErrExpired` after the 3-minute `defaultTTL`.
- **Presence leases:** A waiting connection is present while
  `{Namespace}poll:{roomID}:{SHA-256(connectionID)}` exists. `Join` creates it;
  `Status` raises its TTL to at least `hold + PresenceTimeout` on start
  (`acquireLeaseScript`) and at least `PresenceTimeout` on exit
  (`releaseLeaseScript`). Neither step ever shortens an existing TTL, so a
  shorter poll never truncates a concurrent longer poll and `PresenceTimeout`
  may be shorter than the Status hold.
- **Idle pruning and explicit leave:** `Coordinator.pruneIdle` drops waiting
  connections whose lease expired without declining or burning the room.
  `Coordinator.Leave` (`POST /api/pipe/leave`, authorized by connection ID)
  drops a waiting connection immediately on receiver exit, blocks nothing,
  returns `ErrNotFound` for unknown connection IDs (identical to unknown codes
  so calls reveal no live or recently ended codes), and returns `ErrNotPending` if
  already declined, chosen, not chosen, or receiving.
- **Residual risk:** A holder of the 6-digit code who keeps polling `Status`
  retains slots up to `MaxPendingPerNetwork` per network; the sender can
  `Decline` them. A replica killed without `SIGTERM` leaves open `Status` calls
  counted for up to `pipeStatusMaxHold` (10 s, `internal/httpapi/piperelay.go`)
  plus `PresenceTimeout` (10 s), during which the same connection may receive
  `ErrPollInProgress`.
- **Recipient privacy and logging:** Never return a connection's `age1pq1…`
  recipient (`JoinClient.Recipient`, shape-checked by
  `internal/httpapi/piperelay.go:joinPipe`) to any receiver. Only sender-token
  calls expose it (`PendingConnection.Recipient` and `WaitSnapshot.Recipient`
  when `ReceiverReady` is true). Never log verification numbers, 6-digit codes,
  room IDs, sender tokens, connection IDs, client keys, recipients, or
  User-Agents.
- **Session lifecycle:** Rendezvous ends on transfer completion, sender
  `Cancel`, the chosen receiver disconnecting before stream start (or missing
  `Receive` within `defaultPresenceTimeout`, 10 s), or the 3-minute
  `defaultTTL`. Late, extra, declined, idle, room-full (`MaxPendingConnections`,
  10), or network-full (`MaxPendingPerNetwork`, 3) receivers never end or burn
  a room.
- **Active streams:** Once streaming starts, `Cancel` (`ErrStreaming`) and
  `defaultTTL` never cut it. Only stream failure, peer disconnect,
  `MaxTransferDuration` (10 min), or a replica shutdown exceeding
  `cmd/flick-api/main.go:shutdownTimeout` (50 s) ends it
  (`TestCoordinator_CancelRacingSendNeverCutsAStream`).
- **Shutdown and Valkey resync:** `Coordinator.Drain` wakes open `Status`/`Wait`
  calls on `SIGTERM`; `Coordinator.Close` stops local goroutines without
  deleting rooms from Valkey. `Receive` (pre-stream) and `waitForReceiver` in
  `Send` treat single Valkey read errors as transient and re-read every
  `resyncInterval` (2 s), since the shared Valkey client
  (`internal/httpapi/ratelimit.go`) times out at 250 ms without retries.

## Tests

- Coordinator tests require Valkey at `FLICK_TEST_VALKEY_ADDR` and skip when
  unset. Each test isolates itself with a unique `Namespace`. `podNetwork` in
  `internal/piperelay/coordinator_test.go` simulates multiple replicas
  advertising `192.0.2.N` over local listeners via
  `CoordinatorOptions.StreamTransport`.
