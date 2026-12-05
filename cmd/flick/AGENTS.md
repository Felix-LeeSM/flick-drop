---
type: Agent Guide
title: cmd/flick Guide
description: Entrypoint rules, default host policy, a pointer to docs/architecture/cli-input.md for input and passphrase rules, and release workflow for the flick CLI client.
tags: [agent-guide, go, cli]
---

# `cmd/flick/` Guide

This directory is the `flick` command-line client entrypoint.

Directory structure:

- `main.go`: parse flags, read terminal input, dispatch into `internal/flickcli`,
  format output.
- `AGENTS.md`: local process rules.
- Do not add subdirectories here.

Unlike `flick-api` and `flick-worker`, this is a short-lived user-facing
process, not a service. It has no config file, no database, and no telemetry.

## What belongs here

- Flag and subcommand parsing (`flag`, not a CLI framework — the surface is
  `send`, `open`, `request`, `submit`, `receive`, and `version`).
- `flick live` and `flick join` are the cli/v0.3.0 names of `flick send -live`
  and `flick open <code>`. `cmd/flick/main.go:run` keeps both working and
  prints one stderr line naming the new form; the main usage text lists them
  only once, at the bottom.
- `flick send -live` (`cmd/flick/main.go:sendLive`) streams a live transfer
  and refuses `-ttl`, `-passphrase`, `-generate-passphrase`, and
  `-share-url`, which only a stored link uses; `-confirm` without `-live` is
  refused too. The sender confirms the receiver by its 3-digit number:
  interactive on a terminal,
  `-confirm auto` (first waiting row) or `-confirm <nnn>` (that number) for
  scripts, and a refusal before `/init` when there is neither a terminal nor
  `-confirm`, so no room is burned. Its stdout is exactly the 6-digit code
  line; stderr names the browser link `<server>/#code=<code>` and the
  terminal command `flick open '<server>/#code=<code>'`.
- `flick open` (`cmd/flick/main.go:runOpen`) takes a share link, a secret ID,
  a 6-digit live code (`305817` or `305-817`), or a `<server>/#code=<code>`
  link; `internal/flickcli/pipe.go:ParseLiveLink` decides, and a code goes to
  `cmd/flick/main.go:joinLive`. A 128-bit secret ID is never six digits
  (`docs/architecture/implementation-choices.md`), so the two never collide.
- Terminal interaction: passphrase prompts, TTY detection, exit codes.
- Rendering results for humans and for `-json`.

Request-link commands (`cmd/flick/main.go` `runRequest`, `runSubmit`,
`runReceive`) print the two links a request produces with labels on stderr and
the bare links on stdout, and `flick receive -` (or a pipe) reads the
retrieval link from stdin so the identity in its fragment stays out of shell
history.

Encryption, HTTP calls, and share-link handling belong in
`internal/clientcrypto` and `internal/flickcli`.

## Default host

- `cmd/flick/main.go:defaultAPIURL` stays `http://localhost:8080` (matching
  `DEFAULT_API_BASE_URL` in `web/src/lib/api/secrets.ts`). Never hardcode a
  remote deployment host in source so third-party `go install` users do not
  accidentally send secrets to someone else's server. Operators and users set
  `FLICK_SERVER` in their shell or pass `-server` (the public demo
  `https://flick.makana.cc/` in `README.md` is the only named domain exception).
- `-url` and `FLICK_URL` are the cli/v0.3.0 names of `-server` and
  `FLICK_SERVER` and keep working: `cmd/flick/main.go:defaultServer` reads
  `FLICK_URL` only when `FLICK_SERVER` is unset, and
  `cmd/flick/main.go:serverFlag.given` refuses `-server` and `-url` together.
- `cmd/flick/main.go:normalizeServer` gives a value without a scheme
  (`flick.example`, `flick.example:8443`) `https://`, so a typed host never
  sends a secret over plain HTTP; `http://` must be written out.
- `internal/flickcli/link.go:RequireSecureTransport` refuses `http://` to any
  host other than `localhost`, `*.localhost`, or a loopback IP, the hosts a
  browser treats as a secure context. It runs on `-server`, `FLICK_SERVER`,
  `-share-url` (`cmd/flick/main.go:checkShareURL`), every link
  `internal/flickcli/link.go:parseLinkURL` reads, and every redirect
  (`internal/flickcli/client.go:refuseInsecureRedirect`).
- `flick open`, `flick submit`, and `flick receive` take the server from the
  link's origin when `-server` is absent, and that includes a
  `<server>/#code=<code>` link.
- `cmd/flick/main.go:newClient` sends `User-Agent: flick-cli/<version>`
  (`cmd/flick/main.go:clientVersion`), which
  `internal/httpapi/pipedevice.go:pipeDeviceLabel` shows the live sender as
  `Flick CLI`.
- Tests never reach a real server: `cmd/flick/main_test.go:TestMain` sets
  `FLICK_SERVER=http://127.0.0.1:1` (a closed port) and unsets `FLICK_URL`, so
  a test that omits `-server` fails locally; a test that needs a server passes
  an `httptest` URL with `-server` or `t.Setenv("FLICK_SERVER", ...)`.

## Input rules

`docs/architecture/cli-input.md` holds every rule for how `flick` reads
secrets, passphrases, and stdin and where it writes opened payloads (stdout,
0600 files, `-json`, rescue). Read it before changing `cmd/flick/main.go`
input or output handling, and add new input rules there.

## Releases

Binaries are built by `.github/workflows/release-cli.yml` on a `cli/v*` tag.
Server images publish on `v*` tags and are deliberately a separate namespace, so
a CLI release does not republish `flick-api`, `flick-worker`, and `flick-web`.

`version` is stamped with `-ldflags "-X main.version=..."` at release time; a
`go install` build falls back to the module version from the build info.
