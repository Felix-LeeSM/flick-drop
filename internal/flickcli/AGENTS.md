---
type: Agent Guide
title: internal/flickcli Guide
description: CLI HTTP client, share-link parsing, send/open parity with web, and destructive-open ordering rules.
tags: [agent-guide, go, cli]
---

# `internal/flickcli/` Guide

Implements the `flick` CLI's API calls, link parsing, and send/open/request/live
flows. `cmd/flick` handles flags and terminal I/O, then dispatches here.

## Package Layout

- `client.go`: HTTP client for `contracts/openapi.yaml`.
  `internal/flickcli/client.go:Client.SetUserAgent` sets the `User-Agent` header
  on every request built by `internal/flickcli/client.go:Client.newRequest`
  (`cmd/flick/main.go:newClient` sets `flick-cli/<version>`).
- `link.go`: Share-URL parsing and formatting, including fragment keys.
  `internal/flickcli/link.go:parseLinkURL` is the single scheme/host validator
  for share, live, and request links (accepts only `https://` and `http://`).
  Errors omit the `#` fragment on share/request links because it carries keys;
  live links are quoted whole only when the fragment is `code=<digits>`
  (`internal/flickcli/pipe.go:liveLinkShown`).
- `requestlink.go`: Request-link URL parsing and formatting
  (`/r/{id}#submit=…&fp=…`, `/r/{id}/receive#receive=…&key=…`), mirroring
  `web/src/lib/state/request-links.ts`.
- `send.go`: Local encryption, secret creation, and inline or presigned upload.
- `open.go`: Metadata probe, access-proof derivation, consume, decrypt, and
  atomic file write.
- `request.go`: Request-link flows: create (fresh identity plus optional memo
  identity), submit (fingerprint-pinned recipient encryption, inline or
  presigned, frozen attempt body), and destructive retrieval open reusing
  `open.go`'s reservation, staging, and rescue logic.
- `pipe.go`: Live transfer (`/api/pipe/*`) client:
  - `LiveSend`: Creates room, long-polls `/wait`, confirms via 3-digit pick or
    `-confirm`, streams encrypted payload to the chosen recipient, and cancels
    the room on any non-completing exit.
  - `LiveJoin`: Generates a fresh identity per attempt, reserves text
    destination before polling `/status` (reclaiming it unless decryption
    succeeds), and decrypts under `open.go`'s destination rules.
  - `ParseLiveLink`: Recognizes bare 6-digit codes and `<origin>/#code=<code>`,
    delegating everything else to `internal/flickcli/link.go:ParseShareLink`.
  - `pipeLongPoll`: Retries one 5xx or dropped connection (mirroring
    `web/src/lib/crypto/pipe.ts:fetchLongPoll`). `pipeRequest` never follows
    redirects so pipe credentials stay on the configured origin.
- `credential.go`: Parses, validates, and serializes `FLCR1:` credential
  payloads (mirroring `web/src/lib/credentials/serialize.ts`), plus masked
  stderr summaries and `-reveal` formatting.
- `cassette_test.go` and `testdata/cassettes/*.json`: `TestCassette*` replays
  recorded responses offline. Manual recording uses
  `FLICK_CASSETTE_RECORD=<deployment url>` with fake payloads and consumes every
  created secret so committed cassettes hold only dead tokens.
- `SendOptions.Identity` and `RequestOptions.Identity`/`MemoIdentity`
  (`internal/flickcli/send.go`, `internal/flickcli/request.go`) exist solely to pin keys during cassette recording.
  `cmd/flick` never sets them; callers must generate a fresh key per delivery
  (`docs/architecture/security-model.md`).

## Boundaries

- This package is an **outside caller** (peer of `web/src/lib/api`) that speaks
  only the public HTTP contract.
- Never import `internal/secrets`, `internal/db`, `internal/storage`, or
  `internal/httpapi`. Missing capabilities belong in the HTTP contract, not
  server-internal shortcuts.
- Route all encryption through `internal/clientcrypto`; never call age, scrypt,
  or PBKDF2 directly here.
- Maintain parity with `web/src/lib/api/secrets.ts` on inline vs. object-storage
  thresholds, create/upload/finalize ordering, and Model A/Model B field pairing
  (`access` and `wrapped_identity` appear together or not at all).

## Destructive Open Ordering

`POST /api/secrets/{id}/open` consumes the secret. Keep the sequence in
`open.go`:

1. Fetch metadata (non-destructive) to check whether a passphrase is required.
2. Prompt for the passphrase, validate that the link carries a key, and reserve
   the output destination.
3. Only then call open.

Anything that can fail must fail before step 3. Once consumed, the payload
exists only in this process and a later failure loses it permanently.

- **Text secrets:** Decrypted into memory after checking reported size against
  the inline limit before open. Failed writes can be rescued to a file by the
  caller (`cmd/flick/main.go:writeRescueFile`); values never fall back to
  stdout.
- **File secrets:** Stream-decrypted into a `.flick-partial-*` staging file in
  the destination directory and moved into place (rename onto reserved
  `-output`, hard link to unused name, or exclusive-create copy) only after the
  final chunk authenticates. Failed authentication leaves nothing behind. An
  unmovable staging file is reported via `OpenResult.RescuedPath`. Mid-stream
  disk failure loses the file permanently.
- **Sending files:** Encrypts into a temporary ciphertext file before upload so
  neither direction buffers whole files in memory.

Never overwrite an existing file on write. Reduce the sender-controlled
decrypted filename to a basename before joining it to the output directory.
