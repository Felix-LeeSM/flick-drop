---
type: Agent Guide
title: cmd/flick Guide
description: Entrypoint rules, default host policy, a pointer to docs/architecture/cli-input.md for input and passphrase rules, and release workflow for the flick CLI client.
tags: [agent-guide, go, cli]
---

# `cmd/flick/` Guide

Entrypoint for the `flick` CLI client. Unlike `flick-api` and `flick-worker`,
`flick` is a short-lived user process with no config file, database, or
telemetry.

- `main.go`: Flag parsing, terminal I/O (passphrase prompts, TTY detection,
  exit codes), dispatch into `internal/flickcli`, and output rendering for
  humans and `-json`. Do not add subdirectories here.
- Keep encryption, HTTP calls, and share-link handling in `internal/clientcrypto`
  and `internal/flickcli`.

## Subcommands and Dispatch

- Use stdlib `flag` (no CLI framework). Commands: `send`, `open`, `request`,
  `submit`, `receive`, and `version`.
- **Legacy aliases:** `flick live` and `flick join` are the `cli/v0.3.0` names
  for `flick send -live` and `flick open <code>`. `cmd/flick/main.go:run` keeps
  both working, prints one stderr deprecation line naming the new form, and
  lists them once at the bottom of usage text.
- **Live send (`cmd/flick/main.go:runSend`, `cmd/flick/main.go:sendLive`,
  `internal/flickcli/pipe.go:LiveSend`):** `cmd/flick/main.go:runSend` refuses
  `-ttl`, `-passphrase`, `-generate-passphrase`, and `-share-url` with `-live`
  (which only a stored link uses) and refuses `-confirm` without `-live`.
  `cmd/flick/main.go:sendLive` validates confirmation (interactive TTY via
  `cmd/flick/main.go:promptLivePick`, `-confirm auto` for the first waiting
  row, or `-confirm <nnn>`), fails before `/init` when neither a terminal nor
  `-confirm` is given so no room is burned, prints the code once the room
  opens, and delegates to
  `internal/flickcli/pipe.go:LiveSend`, which refuses oversized text, oversized
  files, and directories before `/init` and streams the transfer. Without
  `-json`, stdout carries only the 6-digit code and stderr carries
  `<server>/#code=<code>` and `flick open '<server>/#code=<code>'`; under
  `-json`, stderr carries the code and `<server>/#code=<code>` so stdout stays
  one JSON object.
- **Open (`cmd/flick/main.go:runOpen`):** Accepts a share link, secret ID,
  6-digit live code (`305817` or `305-817`), or `<server>/#code=<code>`.
  `internal/flickcli/pipe.go:ParseLiveLink` routes live codes to
  `cmd/flick/main.go:joinLive`. A 128-bit secret ID is never 6 digits
  (`docs/architecture/implementation-choices.md`), so formats never collide.
- **Request links (`cmd/flick/main.go` `runRequest`, `runSubmit`,
  `runReceive`):** Print labeled
  descriptions on stderr and bare links on stdout. `flick receive -` (or piped
  stdin) reads the retrieval link from stdin to keep its fragment key out of
  shell history.

## Default Host and Transport

- `cmd/flick/main.go:defaultAPIURL` stays `http://localhost:8080` (matching
  `DEFAULT_API_BASE_URL` in `web/src/lib/api/secrets.ts`). Never hardcode a
  remote deployment host in source so third-party `go install` users do not
  accidentally send secrets to someone else's server; users set `FLICK_SERVER`
  or `-server` (the public demo `https://flick.makana.cc/` in `README.md` is
  the only named domain exception).
- **Legacy env/flag:** `-url` and `FLICK_URL` are the `cli/v0.3.0` names for
  `-server` and `FLICK_SERVER` and keep working:
  `cmd/flick/main.go:defaultServer` falls back to `FLICK_URL` only when
  `FLICK_SERVER` is unset, and `cmd/flick/main.go:serverFlag.given` refuses
  `-server` and `-url` together.
- `cmd/flick/main.go:normalizeServer` prepends `https://` when no scheme is
  given (`flick.example`, `flick.example:8443`), so a typed host never sends a
  secret over plain HTTP; plain `http://` must be explicit.
- `internal/flickcli/link.go:RequireSecureTransport` rejects `http://` to any
  host other than `localhost`, `*.localhost`, or a loopback IP, the hosts a
  browser treats as a secure context. It guards
  `-server`, `FLICK_SERVER`, `-share-url` (`cmd/flick/main.go:checkShareURL`),
  parsed links (`internal/flickcli/link.go:parseLinkURL`), and redirects
  (`internal/flickcli/client.go:refuseInsecureRedirect`).
- `flick open`, `flick submit`, and `flick receive` derive the server from the
  link origin (including `<server>/#code=<code>`) when `-server` is omitted.
- `cmd/flick/main.go:newClient` sends `User-Agent: flick-cli/<version>`
  (`cmd/flick/main.go:clientVersion`), displayed as `Flick CLI` by
  `internal/httpapi/pipedevice.go:pipeDeviceLabel`.
- **Test server isolation:** `cmd/flick/main_test.go:TestMain` sets
  `FLICK_SERVER=http://127.0.0.1:1` (a closed port) and unsets `FLICK_URL`, so
  tests omitting `-server` fail locally; tests needing a server pass an
  `httptest` URL via `-server` or `t.Setenv("FLICK_SERVER", ...)`.

## Input Rules

`docs/architecture/cli-input.md` owns all rules for how `flick` reads secrets,
passphrases, and stdin, and how it writes opened payloads (stdout, `0600` files,
`-json`, rescue). Read it before changing `cmd/flick/main.go` input/output
handling, and add new input rules there.

## Releases

`.github/workflows/release-cli.yml` builds binaries on `cli/v*` tags (separate
from server `v*` image tags so a CLI release never republishes `flick-api`,
`flick-worker`, and `flick-web`). Releases stamp `version` via
`-ldflags "-X main.version=..."`; `go install` falls back to module build info.
