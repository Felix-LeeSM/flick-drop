---
type: Architecture
title: Live Relay Architecture and Security
description: Valkey-backed rendezvous coordinator, pod-to-pod encrypted streaming, waiting-room confirmation, rate limiting, and security boundaries for Live Transfer (/api/pipe/*).
tags: [architecture, live-relay, security, valkey]
status: stable
---

# Live Relay Architecture and Security

Live Transfer (`/api/pipe/*`, `internal/piperelay`) streams an age-encrypted
payload from one device to another through API memory, hopping from the
sender's API replica to the receiver's (`service-topology.md`). It writes
nothing to PostgreSQL or object storage; waiting-room metadata lives in
non-persistent Valkey.

## Coordinator and Valkey Rendezvous (`internal/piperelay`)

- **Public coordinator API:** `internal/piperelay/coordinator.go` implements
  `Coordinator` (`Init`, `Join`, `Status`, `Wait`, `Select`, `Decline`,
  `Leave`, `Cancel`, `ActiveSessions`, `Drain`, `Close`).
- **Room state and CAS:** `internal/piperelay/room.go` stores one Valkey hash
  per session at `{Namespace}room:{roomID}` with fields `rev` and `state` (JSON
  of `room`). `roomID` is the hex HMAC-SHA-256 of the 6-digit code under
  `CoordinatorOptions.KeySalt` (`FLICK_RATELIMIT_KEY_SALT`). Every write uses
  compare-and-set (`casRoomScript`) and publishes on `{Namespace}ev:{roomID}`
  in the same Lua call; `Coordinator.update` re-reads and retries on conflict.
- **Event fan-out and resync:** Each API replica holds one pattern subscription
  (`{Namespace}ev:*`) and fans notifications out to local waiters via `roomHub`
  (`internal/piperelay/room.go`). Waiters register before reading the room and
  re-read every `resyncInterval` (2 seconds), so a dropped Pub/Sub message only
  delays wake-up.
- **Expiration and settlement:** `Coordinator.settle` applies end rules on
  every read:
  - 3-minute rendezvous window closing ends the room with `ErrExpired`.
  - A chosen connection that fails to open `Receive` within
    `CoordinatorOptions.PresenceTimeout` (`defaultPresenceTimeout`, 10 seconds)
    ends the room with `ErrSessionClosed`.
  - A streaming room ends only after `MaxTransferDuration`
    (`defaultMaxTransferDuration`, 10 minutes).
  - `Coordinator.cleanOnce` enforces the same rules every `CleanInterval`
    (30 seconds) on each replica.
- **Concurrency cap:** `{Namespace}rooms` (sorted set scored by deadline) caps
  concurrent sessions across replicas at `FLICK_PIPE_MAX_CONCURRENT` (default
  100) inside `createRoomScript`.
- **Graceful shutdown:** On `SIGTERM`, `cmd/flick-api/main.go` calls
  `Coordinator.Drain` before the 50-second `shutdownTimeout`, waking open
  `Status` and `Wait` calls so browsers re-poll another replica.
  `Coordinator.Close` stops local goroutines while leaving Valkey rooms
  untouched so other replicas keep serving them.
- **Transient Valkey failures:** Valkey errors surface as `ErrUnavailable`
  (`internal/httpapi/piperelay.go:writePipeError` returns `503
  service_unavailable`). Because the shared Valkey client
  (`internal/httpapi/ratelimit.go`) times out after 250 ms without retries,
  `Receive` (pre-stream) and `waitForReceiver` in `Send` treat single read
  errors as transient and re-read at `resyncInterval` until the window closes
  (`TestStream_SenderSurvivesOneFailedReadWhileWaiting`,
  `TestStream_ReceiverSurvivesOneFailedReadWhileWaiting`).

## Pod-to-Pod Stream Path (`internal/piperelay/stream.go`)

- **Receiver registration:** `Receive` registers a local `streamSlot`, marks
  the connection attached with `CoordinatorOptions.AdvertiseIP`
  (`FLICK_POD_IP`, or `127.0.0.1` outside Kubernetes), and waits for the stream.
- **Sender handoff:** `Send` claims the sender side once (`room.SenderClaimed`;
  a second call returns `ErrAlreadyConnected`), so later failures end the
  session (`causeClosed`) instead of stranding the receiver. It waits via
  `waitForReceiver`, generates a one-time stream secret, stores only its
  SHA-256 and stream start time in Valkey, and POSTs the body to
  `http://{room.ReceiverIP}:{CoordinatorOptions.InternalPort}` +
  `StreamPathPrefix` + `roomID` with `InternalTokenHeader` and
  `StreamSecretHeader`. Kind and encrypted filename travel only as request
  headers.
- **Internal stream handler:** `Coordinator.serveStream` (mounted by
  `cmd/flick-api/main.go` on `FLICK_INTERNAL_HTTP_PORT`, kept in
  `internal/piperelay` as relay transport) verifies `FLICK_INTERNAL_TOKEN`, a
  valid room ID, a waiting local slot, a streaming room, and the matching
  secret. It copies bytes into an `io.Pipe` for the receiver using a pooled,
  cleared 64 KiB buffer (`copyWithPool`), answering `200` only after the
  receiver finishes reading.
- **Error mapping:** `Send` (`Coordinator.stream`) returns read errors as
  `502 transfer_failed`, `ErrExpired` past `MaxTransferDuration` as `410`, and
  any non-`200` peer response as `io.ErrClosedPipe` (`502
  receiver_disconnected`).
- **Transport isolation:** The stream client dials only IP literals parsed with
  `netip.ParseAddr` on the configured internal port, refuses redirects
  (`http.ErrUseLastResponse`), and disables HTTP proxies (`newStreamTransport`)
  so a tampered room cannot aim it at another host or port. In Kubernetes,
  `NetworkPolicy/flick-api` (`deploy/base/api.yaml`) admits only other
  `flick-api` pods to `FLICK_INTERNAL_HTTP_PORT`. The intra-cluster hop uses
  plain HTTP carrying the browsers' age ciphertext.

## End-to-End Encryption and Valkey Boundary

Live transfers are end-to-end encrypted against a passive server:

- **Ephemeral receiver key:** The receiving browser generates a fresh hybrid
  `ML-KEM-768` + `X25519` age identity per attempt
  (`web/src/lib/crypto/pipe.ts:createPipeReceiverKey` over
  `web/src/lib/crypto/age.ts:generateSecretIdentity`). The identity stays in
  that attempt's memory (`web/src/lib/components/ReceiveCodeModal.svelte:joinAndReceive`)
  and never enters storage, URLs, requests, or logs.
- **Public recipient upload:** `POST /api/pipe/join` sends only
  `{"recipient":"age1pq1..."}`. `internal/httpapi/piperelay.go:joinPipe`
  validates it via `validPipeRecipient` (prefix `age1pq1`, lowercase bech32,
  at most `pipeRecipientMaxChars` 4,096 chars, canonical `ML-KEM-768` +
  `X25519` parse; otherwise `400 invalid_recipient`) and stores it in the
  Valkey room.
- **Sender-only disclosure:** `GET /api/pipe/wait` returns recipients only to
  the sender token holder (each waiting row's recipient, and the top-level
  `recipient` when `status` is `ready`). `/join`, `/status`, and `/receive`
  never return recipients.
- **Ciphertext and filename sealing:** The sender encrypts the stream and
  filename to that recipient (`web/src/lib/state/pipe-relay.svelte.ts:streamPayload`
  via `encryptToRecipient` and `encryptPipeFilename`); the receiver decrypts
  with its identity (`decryptWith`, `decryptPipeFilename`).
- **Zero server key material:** The server issues no salt or passphrase, and
  the 6-digit code only routes requests. A passive server, its logs, memory
  dumps, or Valkey snapshots therefore hold recipients and (memory only)
  ciphertext, but nothing that decrypts the stream. Live transfers never use a
  passphrase on either side, and the link tab's passphrase never reaches them.

### Valkey Data Boundary

Valkey runs with `--save "" --appendonly no` so nothing writes to disk.

- **Stored fields:** Each room hash is keyed by HMAC-SHA-256 of the 6-digit
  code under `FLICK_RATELIMIT_KEY_SALT` (preventing bare SHA-256 brute-forcing
  of 900,000 codes). Its JSON holds the sender token's SHA-256, connection IDs,
  verification numbers, coarse device labels, public age recipients, HMAC'd
  client keys and networks, the decline block list, the receiver replica IP,
  the stream secret's SHA-256, and timestamps.
- **Excluded fields:** Valkey never holds ciphertext, encrypted filenames,
  6-digit codes, sender tokens, stream secrets, or raw client hashes.
  `internal/piperelay/stream_test.go:TestStream_ValkeyHoldsNoCiphertextCodeOrToken`
  dumps every Valkey key mid-stream and checks the values for the ciphertext,
  the encrypted filename, the sender token, and the raw client hashes, and the
  key names for the code. The stream secret is excluded by construction: it
  exists only inside `Send` and its outgoing request, so Valkey holds no more
  than the SHA-256 that `Send` writes.
- **Retention and network isolation:** Rooms expire 1 minute after their
  deadline (3-minute window or `maxTransferDuration`), and ended rooms remain
  for 1 minute as tombstones so waiting devices see the outcome. Because anyone
  reading Valkey sees live connection IDs and recipients,
  `NetworkPolicy/valkey` (`deploy/base/valkey.yaml`) limits Valkey access to
  `flick-api` pods only, with no persistent volume.

### Known Limit (Active Server)

The key exchange is not authenticated against an actively malicious server,
which could substitute its own recipient on `/wait`, decrypt, and re-encrypt to
the real receiver. The 3-digit verification number does not detect this because
the server generates it independently of the keys. Defending against an active
server would require out-of-band recipient verification, which is not
implemented.

## Credentials, Waiting-Room Confirmation, and Presence Leases

### Authorization and Rate Limits

- `POST /api/pipe/init` returns the 6-digit code and a random sender token.
  Only that token authorizes `/wait`, `/select`, `/decline`, `/cancel`, and
  `/send`. A wrong token returns `404` like an unknown code (no code oracle).
  `/select` and `/decline` return `409 not_pending` for a connection that is no
  longer pending (already decided, left, or never existed); `Cancel` on an
  ended session returns `ErrNotFound` (`404`,
  `internal/piperelay/coordinator.go:Coordinator.Cancel`).
- `POST /api/pipe/join` is the sole endpoint accepting a bare 6-digit code. It
  is rate-limited by `FLICK_OPEN_RATE_PER_MIN` per client network (IPv6
  collapsed to `/64`, `internal/httpapi/ratelimit.go:clientNetwork`;
  `/api/pipe/join` and `/api/v1/pipe/join` share a bucket) and returns a
  `crypto/rand` connection ID required by `/status` and `/receive`.
- Each room holds up to `MaxPendingConnections` (10) waiting devices and at
  most `MaxPendingPerNetwork` (3) per client network (excess receives
  `409 network_full`). Each waiting device gets a `crypto/rand` 3-digit
  verification number that is unique among waiting connections and independent
  of the 6-digit code.

### Waiting-Room Selection

- The receiver reads its 3-digit number to the sender out of band (voice or
  chat). The sender sees each waiting device's number, coarse device label
  (such as "Safari on iPhone"), and wait time, then calls `Select`. Every other
  waiting connection ends with `ErrNotSelected` ("The sender chose another
  device") and receives nothing.
- There is no receiver-side typing or mutual confirmation: this check confirms
  only that the stream goes to the device displaying that number, and it does
  not protect against a compromised server.
- Waiting receivers long-poll `Coordinator.Status` (up to
  `internal/httpapi/piperelay.go:pipeStatusMaxHold`, 10 seconds, staying well
  below 100-second proxy idle timeouts such as Cloudflare) and call `Receive`
  only after selection (`Receive` while waiting returns `409 awaiting_decision`).

### Presence Leases, Leave, and Poll Caps

- **Presence leases:** A waiting connection is present while
  `{Namespace}poll:{roomID}:{SHA-256(connectionID)}` exists. `Join` creates it;
  each `Status` poll raises its TTL to at least `hold + PresenceTimeout` (10 s)
  on start (`acquireLeaseScript`, keeping the row alive when an open poll
  outlasts `PresenceTimeout`,
  `TestCoordinator_OpenStatusPollLongerThanThePresenceTimeoutKeepsTheRow`) and
  at least `PresenceTimeout` on exit (`releaseLeaseScript`). Neither step ever
  shortens an existing TTL, so a shorter poll never truncates a concurrent
  longer poll
  (`TestCoordinator_ShortPollEndingDoesNotCutAnOverlappingPollsLease`). A
  disconnected receiver drops within ~20 seconds via `Coordinator.pruneIdle`,
  freeing the slot without declining or burning the room.
- **Explicit leave (`POST /api/pipe/leave`):** When a waiting receiver closes
  the dialog, resets, or hides the page,
  `web/src/lib/components/ReceiveCodeModal.svelte:leaveWaitingRoom` sends a
  `keepalive` fetch (so it outlives a closing tab) with code and connection ID.
  `Coordinator.Leave` removes the row and bumps the room version so the
  sender's `Wait` drops the row at once instead of after `PresenceTimeout`,
  without blocking future joins. Unknown connection IDs return `ErrNotFound`
  (`404`, matching unknown codes so `/leave`, `/status`, and `/receive` do not
  reveal live or recently ended codes); already-decided or receiving connections
  return `ErrNotPending` (`409`).
- **Concurrent poll caps:** One connection may hold at most
  `MaxStatusPollsPerConnection` (2) open `Status` calls (`409 poll_in_progress`),
  tracked in `{Namespace}polls:{roomID}:{SHA-256(connectionID)}` scored by
  `hold + PresenceTimeout` so crashed replicas' polls expire
  (`TestCoordinator_DeadReplicaPollStopsCounting`). One room may hold at most
  `MaxWaitPollsPerRoom` (2) open `Wait` calls (`409 poll_in_progress`), tracked
  in `{Namespace}wpolls:{roomID}`. `/status` and the remaining pipe action
  routes (`/wait`, `/receive`, `/leave`, `/select`, `/decline`, `/cancel`,
  `/send`) are rate-limited to 120 calls/min per client network
  (`internal/httpapi/piperelay.go:pipeStatusRatePerMinute`), so a single client
  cannot pile up server goroutines, sockets, or Valkey reads.

### Decline, No-Burn Policy, and Active Streams

- **Decline:** `Decline` ends the target connection (`ErrDeclined`), frees its
  slot, keeps the room alive, and blocks that client key (HMAC under
  `FLICK_RATELIMIT_KEY_SALT` of `SHA-256(client network + User-Agent)`,
  `internal/httpapi/piperelay.go:pipeJoinClient`) for the room's lifetime. This
  coarse block can also affect another device sharing the same NAT or IPv6
  `/64` and browser string, and can be bypassed by changing network or
  User-Agent (the sender can decline again).
- **Declined-code memory:** The declined browser stores an entry keyed by the
  SHA-256 of the code alone, with `sessionExpiresAt` (computed once when
  `/join` answered) as its value, in `sessionStorage`
  (`web/src/lib/state/pipe-declined.ts:codeKey`), so a reload does not ask
  again and the entry lapses with that session. The entry never holds the code
  itself or any key. A 6-digit code's hash is brute-forceable, so the entry is
  treated as no more secret than the code the user already typed on that
  device.
- **No burn on rejected receivers:** Wrong 6-digit codes never reach a room
  (the code is the lookup key), so a per-session failed-attempt counter could
  only ever count people who held the right code. Late, extra, declined, idle,
  room-full (`409 room_full`, including `MaxTotalJoinsPerRoom` = 30 lifetime
  joins per room), or network-full receivers therefore never end or burn a
  session. Online guessing is bounded by the `/join` rate limits (per client
  network `/64`, an aggregate IPv6 `/48` prefix cap at 5× `FLICK_OPEN_RATE_PER_MIN`,
  and a 300/min global `/join` budget) plus the 3-minute window; `/join` and
  `/select` return `410 expired` once the window closes, even before cleanup
  removes the session.
- **Stream size and header validation:** `POST /api/pipe/send` caps the relayed
  request body at `secrets.MaxCiphertextBytes(s.maxFileBytes)` via
  `http.MaxBytesReader` (returning `413 payload_too_large` on overflow),
  validates `Flick-Kind` (`text` or `file`, defaulting empty to `text`,
  returning `400 bad_request` on unknown values), and rejects
  `Flick-Encrypted-Filename` headers over 8,192 bytes (`400 bad_request`) so
  oversized headers cannot fail on the internal pod-to-pod hop.
- **Session creation ceilings:** Active concurrent sessions are capped at
  `FLICK_PIPE_MAX_CONCURRENT` (default `100`, `429 capacity_exceeded`), and
  `POST /api/pipe/init` is bounded per client network (`FLICK_CREATE_RATE_PER_MIN`,
  default `5/min`), per IPv6 `/48` prefix (`5×`), and globally (`120/min`).
- **Active streams are never burned:** Once streaming begins, `Cancel` returns
  `409 streaming` and `settle` skips the room until `MaxTransferDuration`
  (10 minutes). `Cancel`, TTL settlement, and stream start all use Valkey CAS,
  so a cancel racing a starting stream either ends the session before any byte
  flows or loses with `409 streaming`
  (`TestCoordinator_CancelRacingSendNeverCutsAStream`). Only stream failure,
  peer disconnect, or replica shutdown exceeding
  `cmd/flick-api/main.go:shutdownTimeout` (50 s) ends an active stream.

### Residual Risks and Logging

- A holder of the valid 6-digit code can hold up to `MaxPendingPerNetwork`
  slots per network for the 3-minute window by polling `/status` or re-joining
  every ~10 s (spending only `/join` rate-limit tokens). Filling all 10 slots
  requires at least 4 networks (or an IPv6 `/48`, bounded by the `/48`
  aggregate cap at 5× `FLICK_OPEN_RATE_PER_MIN` and the 300/min global `/join`
  budget). The sender can decline unwanted rows, and `MaxTotalJoinsPerRoom`
  (30) caps lifetime joins per room so repeated churn cannot grow room metadata
  indefinitely; under a distributed flood, the global `/join` budget can
  briefly rate-limit legitimate joiners for up to 60 seconds.
- A replica killed without `SIGTERM` leaves its open `Status` polls counted for
  up to 20 seconds (`10 s + 10 s`), potentially causing `ErrPollInProgress` for
  that connection until expiry.
- The API never logs 6-digit codes, verification numbers, room IDs, sender
  tokens, connection IDs, client keys, recipients, or User-Agents. Device
  labels exist only in Valkey for the room's lifetime plus the 1-minute
  tombstone.

## CLI Flow

The `flick` CLI (`cmd/flick/main.go:sendLive`, `joinLive`, over
`internal/flickcli/pipe.go`) implements the same protocol, sending
`User-Agent: flick-cli/<version>` so the waiting row shows `Flick CLI`
(`internal/httpapi/pipedevice.go:pipeDeviceLabel`). Legacy aliases `flick live`
and `flick join` remain supported with a one-line stderr deprecation notice.

### Sending (`flick send -live`)

- Mints a room, prints the 6-digit code on stdout (or stderr under `-json` so
  stdout stays a single JSON object), and prints the browser URL
  `<server>/#code=<code>` and shell-quoted command
  `flick open '<server>/#code=<code>'` (quoting avoids zsh `extendedglob`
  treating `#` as a glob) on stderr.
- Refuses `-ttl`, `-passphrase`, `-generate-passphrase`, and `-share-url`
  because a live transfer is never stored. Also refuses text above the inline
  limit, files above `max_file_bytes`, and directories before `/init` (a web
  sender accepts any text length and zips folders, but also caps picked files
  at `max_file_bytes`).
- **Confirmation:** Interactive TTY reads the 3-digit number (`d<nnn>`
  declines, Enter keeps waiting). Scripts pass `-confirm auto` (lowest-index
  row) or `-confirm <nnn>`. Without a TTY or `-confirm`, the command exits
  before `/init` so no room is wasted.
- **Streaming and cleanup:** After `select` and `status: ready`, the CLI
  encrypts to the chosen recipient (`clientcrypto.EncryptToRecipient`; files
  spool through a temporary ciphertext file) and POSTs raw age bytes to `/send`
  with `Flick-Kind` and `Flick-Encrypted-Filename`. Any non-completing exit
  (Ctrl-C, encryption error, failed `/send`, dropped poll) sends best-effort
  `/cancel` so a chosen receiver is released at once, without re-encrypting or
  re-selecting. A `409 not_pending` on select/decline keeps polling. Both long
  polls retry one 5xx or dropped connection and never an abort or a 4xx,
  matching `web/src/lib/crypto/pipe.ts:fetchLongPoll`.

### Receiving (`flick open <code>`)

- Accepts `305817`, `305-817`, or `<server>/#code=<code>` (deriving the server
  from the link origin), fetches deployment limits, generates a fresh hybrid
  identity, joins with only the recipient string, and prints the 3-digit
  verification number on stderr.
- Reserves its output destination before long-polling `/status` and calling
  `/receive`. The relay answers that stream only once the sender's bytes
  arrive, and chosen connections have 10 seconds to attach after selection, so
  nothing slow runs in between. Text destinations use `-output` or
  `flick-live-<code>.txt` in `-output-dir`; file replies reuse `-output` or use
  the decrypted basename. A join that ends before the stream opens removes the
  reserved file.
- Decryption follows `flick open` rules: writes to a `0600` file and prints
  only the path unless `-reveal` is set. Cancelling while waiting sends
  best-effort `/leave`.
- The CLI never logs codes, tokens, connection IDs, or recipients. Tokens
  travel only in `X-Flick-Pipe-Sender` and `X-Flick-Pipe-Connection`, and
  `internal/flickcli/pipe.go:pipeRequest` refuses all redirects
  (`redirect_refused`) so credentials never leave the configured origin.
