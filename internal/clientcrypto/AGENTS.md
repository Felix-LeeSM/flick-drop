---
type: Agent Guide
title: internal/clientcrypto Guide
description: Go client-side age encryption, Model A PBKDF2 access proof, fragment parity with web/src/lib/crypto, and golden vector contract rules.
tags: [agent-guide, go, crypto]
---

# `internal/clientcrypto/` Guide

Client-side encryption for non-browser clients. This package is the Go mirror of
`web/src/lib/crypto/` and nothing else.

## Package Layout

- `age.go`: Secret format (`contracts/age-format-v1.md`) covering hybrid
  identities, passphrase-wrapped identities, and streaming encrypt/decrypt.
  Interop files in `tests/fixtures/age/` are verified by both this package and
  `web/src/lib/crypto/age.test.ts`.
- `access.go`: Model A PBKDF2 access proof, verified against the `access_proof`
  vector in `tests/fixtures/client-crypto-vectors.json`.
- `fragment.go`: Model B identity encoding for share URL fragments (`#key=...`).
- `passphrase.go`: `GeneratePassphrase`, mirroring
  `web/src/lib/crypto/passphrase.ts:generatePassphrase` (Crockford base32, four
  hyphen-joined groups of four, 80 bits); used by
  `flick send -generate-passphrase`.
- `requests.go`: Request-link recipient handling, mirroring
  `web/src/lib/crypto/requests.ts`: canonical `age1pq1…` recipient parsing
  (`ParseRecipient`), SHA-256 recipient fingerprint (`RecipientFingerprint`),
  encrypt-to-recipient without an identity (`EncryptToRecipient`), and 43-char
  attempt tokens (`NewAttemptToken`).

## Cross-Client Parity Rules

This package is a second client of the wire format alongside
`web/src/lib/crypto/` (`age.ts`, `access.ts`, `fragment.ts`):

- Use `filippo.io/age` directly; never hand-roll a cipher, KDF, or chunk layout.
- Match browser parameters: `WrapWorkFactor` (18), `MaxWrapWorkFactor` (20),
  `KDFIterations` (600,000, server-enforced minimum), `KDFMaxIterations`
  (6,000,000), `KeyLengthBits`, `SaltBytes`, `AccessVerifierPurpose`, and
  `purpose\0passphrase` input material.
- Use base64 on the wire and uppercase identity strings in URL fragments.
- Change one parameter on either side and links created by one client stop
  opening in the other: change both Go and TypeScript sides in the same commit,
  or change neither.
- Treat vectors and interop files as wire contracts, not snapshots. A failing
  vector means the format moved and every link already in flight is affected;
  never regenerate a fixture to make a failing test pass. Adding a vector is
  fine; editing an existing vector requires an explicit rationale in the PR
  body.

## Boundaries

- Keep HTTP, file I/O, and flag parsing out of this package; callers own them.
- Never import `internal/secrets`, `internal/storage`, or `internal/db`; this is
  client-side code and must not gain access the browser does not have.
- Treat KDF parameters from the server as untrusted input and validate them
  with `ValidateKDF` before deriving (prevents downgrade or stall attacks).
- Keep both the scrypt work-factor cap and unwrapped size cap in
  `UnwrapIdentity`.
