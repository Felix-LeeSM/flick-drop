---
type: Architecture
title: CLI Input and Output Rules
description: How the flick CLI reads secrets, passphrases, and stdin, and where it writes opened payloads (stdout, 0600 files, -json, rescue).
tags: [architecture, cli, security]
status: stable
---

# CLI input and output rules

These rules govern `cmd/flick/main.go` and the `internal/flickcli` calls it
makes. Process and release rules for the CLI stay in `cmd/flick/AGENTS.md`.

- **A passphrase is never a flag value.** Command arguments are visible to every
  process through `ps` and land in shell history. Read it from the terminal
  without echo, or from `FLICK_PASSPHRASE` for scripted use. When stdin is a
  pipe, `cmd/flick/main.go:promptHidden` prompts on the controlling terminal
  (`/dev/tty`; on Windows `CONIN$` for input and `CONOUT$` for the prompt,
  opened by `cmd/flick/main.go:openTerminal`), so `cat .env | flick send -passphrase`
  works; with no terminal at all it fails naming `FLICK_PASSPHRASE` before
  any request (`cmd/flick/main.go:runSend` reads the passphrase before
  fetching `/api/config`).
  `TestMain` in `cmd/flick/main_test.go` replaces `openTerminal` so no test
  opens the real terminal of the developer running it.
- **Decrypted values never reach stdout by default.** `flick open` (share
  links and live codes) and `flick receive` save the payload to a reserved 0600 file
  (`internal/flickcli/open.go:reserveAutoDestination`) and print only its
  path, so secrets stay out of terminal scrollback, pipes, and agent or CI
  logs. `-reveal` opts into stdout — byte-exact text bytes, formatted
  credential values — and is what makes `flick open -reveal <link> >
  secret.txt` write the secret. A file secret is always saved to disk, also
  under `-reveal`, because stdout cannot be reserved for a streamed file.
  `cmd/flick/main.go:reportOpened` is the one renderer for every opened
  payload, and `cmd/flick/main.go:reportOpenedResult` is its `-json` form,
  which keeps stdout to exactly one JSON object.
- Under `-json` (`cmd/flick/main.go:reportOpenedResult`) stdout is exactly one
  object. A credential's `title`, `notes`, and non-secret field values are in
  it with or without `-reveal`; secret-field values and text are in it only
  together with `-reveal`.
- Prompts, status lines, and the masked credential summary
  (`internal/flickcli/credential.go:SummaryLines`) go to stderr.
- A consumed text or credential payload whose write failed is rescued to a
  fresh 0600 file in the OS temp directory
  (`cmd/flick/main.go:writeRescueFile`), never dropped. `flick open` (share
  links and live codes) and `flick receive` report an opened payload through
  `cmd/flick/main.go:finishOpened`, which calls `cmd/flick/main.go:rescue`
  when the error carries `internal/flickcli/open.go:ErrWriteAfterConsume`; a
  failed `-reveal` stdout write is marked that way too, because the consumed
  payload then exists only in this process. A streamed file secret has no
  second copy: a disk that fails mid-stream loses it
  (`internal/flickcli/AGENTS.md`).
- `cmd/flick/main.go:run` ignores `SIGPIPE` so a write to a pipe whose reader
  is gone returns an error instead of ending the process, and that error is
  returned: a share or request link, a saved path, or a live code that stdout
  could not take (`cmd/flick/main.go:printLine`) ends the command with exit 1
  instead of exit 0.
- Under `-reveal` piped text is byte-exact — no trailing newline is added
  unless stdout is a terminal. A credential prints as `Label: value` lines
  with one trailing newline (`internal/flickcli/credential.go:RevealText`).
- Text piped into `flick send`, `flick send -live`, and `flick submit` is
  sent byte-exact, trailing newlines included (`cmd/flick/main.go:readText`),
  so a `-reveal` round trip returns the same bytes. Piped text over the
  deployment's `PayloadInlineMaxBytes` on `flick send` is refused with an
  error naming `-file -` (and `-name`), never switched to a file on its own,
  so the recipient gets what the sender meant to send. Empty or whitespace-only
  stdin is refused, matching the emptiness check in
  `web/src/lib/components/CreateSecretPage.svelte` (`plaintext.trim()`).
- `-file -` on `flick send`, `flick send -live`, and `flick submit` reads the
  file bytes from stdin and is refused when stdin is a terminal
  (`cmd/flick/main.go:openFileInput`). `-name` sets the file name the
  recipient sees (default: the path's base name, or `stdin` for `-file -`)
  and is refused without `-file` (`cmd/flick/main.go:errNameWithoutFile`).
- `flick send -live` with piped stdin (`-file -`, `-credential -`, or piped
  text) cannot take the interactive receiver confirmation, which
  `cmd/flick/main.go:promptLivePick` reads from stdin. Without `-confirm auto`
  or `-confirm <nnn>`, `cmd/flick/main.go:sendLive` refuses before reading
  the input or making any request, because stdin is not a terminal.
- `flick send -generate-passphrase` protects the secret with
  `internal/clientcrypto/passphrase.go:GeneratePassphrase` (80 bits, the shape
  of `web/src/lib/crypto/passphrase.ts:generatePassphrase`) and prints it on
  stderr as `Passphrase: …`, never on stdout beside the link; under `-json`
  the one stdout object carries it as `"passphrase"`. It is refused together
  with `FLICK_PASSPHRASE` and with `-live`, and like a typed passphrase it is
  settled before any request (`cmd/flick/main.go:runSend`).
- `flick send -credential <path|->` sends a structured credential as JSON
  validated against `contracts/credential-payload.schema.json`
  (`internal/flickcli/credential.go:ParseCredentialInput`); an invalid payload
  fails before the create request (`internal/flickcli/send.go:Send`).
- `flick send` with nothing to send and a terminal on stdin asks for the parts
  the command line left out, one at a time. It asks only about those: a flag
  that was typed is never re-asked, and a pipe or an argument means the caller
  already decided, so nothing is asked there. The secret itself is read without
  echo for the same reason it is not a flag value.
