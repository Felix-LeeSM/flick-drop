---
type: Agent Guide
title: Flick Agent Guide
description: Root guide for Flick project shape, directory principles, required reading, hard security rules, and development standards.
tags: [agent-guide, root]
---

# Flick Agent Guide

Read this file first, then read the nearest `AGENTS.md` for the directory you
will change.

## Project Shape

Flick is a self-hosted service with four runtime components:

- `flick-web`: SvelteKit UI.
- `flick-api`: HTTP API and owner of the `flick_api` PostgreSQL database
  (`FLICK_DATABASE_URL`).
- `flick-worker`: NATS JetStream consumer and owner of the `flick_worker`
  PostgreSQL database (`FLICK_WORKER_DATABASE_URL`).
- `nats`: Broker for async job delivery.

Go packages under `internal/` are library boundaries used by commands in `cmd/`,
not standalone services.

## Directory Structure Principles

- Split directories by ownership and reason to change, not by broad technical
  labels.
- Keep runtime service entrypoints in `cmd/flick-api`, `cmd/flick-worker`, and
  `web`. Do not introduce a top-level `services/` tree unless the architecture
  changes explicitly.
- Place shared Go code in named `internal/*` packages. Avoid vague `common/`,
  `utils/`, `shared/`, or `lib/` directories.
- Place public contracts in `contracts/`. Do not hide service-to-service payload
  shapes inside implementation-only packages.
- Keep component-local tests beside the component; put cross-process integration
  and browser e2e tests in `tests/`.
- Give any new persistent directory a clear owner from this guide or a local
  `AGENTS.md` explaining its boundary.

## Product Principles

- Flick is an ephemeral delivery service, not a password manager or long-term
  vault.
- Core workflow: create, share, open once, cleanup.
- Prefer a small product surface that preserves one-time, short-lived behavior
  over broad sharing or collaboration features.
- Write public-facing docs and code as a production open-source self-hosted
  product.

## Required Reading

- Storage or data lifecycle: `docs/architecture/storage-model.md`.
- Security, encryption, tokens, logs, or sensitive data boundaries:
  `docs/architecture/security-model.md`.
- Database schema or migrations: `docs/architecture/database-schema.md`.
- NATS messages, outbox, worker retries, or events:
  `docs/architecture/event-contract.md`.
- Kubernetes, images, resource budgets, or OCI deployment:
  `docs/architecture/deployment-target.md`.
- Frontend adapter, Go router, database driver, object storage SDK, container
  base, or ID format: `docs/architecture/implementation-choices.md`.
- Services, broker, or internal communication:
  `docs/architecture/service-topology.md`.
- Env vars, secrets, deploy config, or local setup:
  `docs/architecture/env-contract.md`.
- Live transfer (`/api/pipe/*`) or Valkey rendezvous:
  `docs/architecture/live-relay.md`.
- Logging, Prometheus metrics, or OpenTelemetry tracing:
  `docs/architecture/telemetry.md`.
- `flick` CLI input, passphrase, stdin, or opened-payload output:
  `docs/architecture/cli-input.md`.
- CI, tests, smokes, or GitHub Actions: `docs/architecture/ci-testing.md`.
- Agent workflow, OKF format, or planning notes:
  `docs/architecture/agent-workflow.md` (browse governed docs from root
  `index.md` via `docs/index.md`, `docs/architecture/index.md`, and
  `docs/runbook/index.md`).
- Scope or milestones: `docs/ROADMAP.md`.

If a matching file exists in `docs/work/active/*.md`, read it before editing.
Create an active work note only when work needs a side-channel contract, open
decision log, or multi-step verification record.

## Hard Rules

- Never log plaintext secret content, passphrases, or derived keys.
- Never send passphrases or derived keys to the API, worker, NATS, OCI, logs, or
  metrics.
- Keep NATS messages to IDs and small metadata only, never ciphertext bodies.
- Keep real OCI credentials, kubeconfig, admin tokens, production domains,
  database files, PVC dumps, and backup archives out of the repository. The sole
  named exception is the public demo URL in `README.md`, `README.ko.md`, and
  `README.ja.md`, which is deliberately advertised.
- Keep public manifests generic. Real production overlays belong outside this
  public repository until a private ops repository exists.

## Development Principles

- Required quality gates live in CI and `scripts/ci/all.sh`, not mandatory local
  git hooks.
- Keep source comments minimal and one line long. Comment only what code cannot
  express (security invariant, reason for a bound, external-system workaround,
  ordering requirement, or cross-file twin). Skip godoc/JSDoc that restates a
  name, step narration, section dividers, and history notes.
- Keep early implementation explicit and readable; add abstractions only when
  they remove real duplication or stabilize a contract.
- Update docs, contracts, and env examples alongside behavior changes. Do not
  let implementation drift away from the documented service boundaries.
- Make every `AGENTS.md` statement explicit and self-contained. Name the exact
  file, symbol, env var, command, or value with its path (e.g.
  `internal/config/config.go:Load`, `FLICK_TRUSTED_PROXIES`,
  `web/src/lib/crypto/access.ts:KDF_ITERATIONS`). Name every referent
  explicitly; replace implied context, "as mentioned above" or "the above", and
  bare cross-section pronouns ("this", "it", "that") with the exact file or
  symbol, and back every asserted fact with a code or doc reference. A reader
  landing in any directory must understand a statement without reading another
  file.

## Web UI Accessibility and Layout Rules

- **Accessible names:** Every interactive element needs an accessible name.
  Icon-only buttons and links (such as a single `<...Icon>` child) require
  `aria-label` (see `web/src/lib/components/ThemeToggle.svelte` and
  `web/src/lib/components/UrlField.svelte`). Text inputs, selects, and textareas
  need `<Label for="…">` or `aria-label` (see `<Label for="secret-text">` in
  `web/src/lib/components/CreateSecretPage.svelte`). Do not duplicate visible
  text in `aria-label`. Mark decorative icons next to visible text with
  `aria-hidden="true"`.
- **User-controlled text overflow (360px+ floor):** User-controlled strings
  (file names, decrypted text, credential title, label, value, and notes in
  `web/src/lib/components/CredentialView.svelte`, and typed input values) must
  never widen the page or push controls off-screen at 360px or wider.
  - Wrap unbroken strings with `[overflow-wrap:anywhere]` or `break-all`.
    Tailwind `break-words` (`overflow-wrap: break-word`) does not shrink a
    grid or flex item's minimum width, so a 200-character word still widens
    the page.
  - Truncate single-line values with `w-full truncate` (plus `min-w-0` on flex
    children) and put the full value in `title` (see `<input>` in
    `web/src/lib/components/UrlField.svelte`).
  - Set `grid-cols-[minmax(0,1fr)]` on page-level grids (see
    `web/src/lib/components/DeliveryFrame.svelte` and
    `web/src/lib/components/OpenSecretPage.svelte`).
  - Cover components rendering user text with a browser test using a
    200-character unbroken value asserting
    `document.documentElement.scrollWidth <= innerWidth` (see "long unbroken
    credential text" in `web/src/lib/components/OpenSecretPage.browser.mjs`).
- **Enlarged text scaling (150% text size at 320px+ floor):** Layouts must hold
  at 150% text size at 320px or wider (`web/src/app.html` sets
  `<meta name="text-scale" content="scale">`, so `rem` sizes follow the OS
  text-size setting; browser tests simulate this with
  `document.documentElement.style.fontSize = '150%'`). The 200-character
  user-text rule keeps its own 360px floor.
  - Give `rem`-sized blocks inside narrow rows `min-w-0` or `max-w-full`. Use
    `aspect-square w-*` instead of `size-*` for squares so height shrinks with
    width (see `<QrCode>` in `web/src/lib/components/QrModal.svelte` and `lg`
    caps in `web/src/lib/components/VerifyDigits.svelte`).
  - Use `whitespace-normal` and `min-h-*` instead of fixed `h-*` on buttons
    whose labels can wrap (see `cta` in
    `web/src/lib/components/ui/button/button.svelte`).
  - Set `grid-cols-[minmax(0,1fr)]`, `max-h-[calc(100dvh-1.5rem)]`, and
    `overflow-y-auto` on dialogs (see
    `web/src/lib/components/ConfirmDialog.svelte`). Because `scrollWidth` ignores
    `position: fixed` dialogs, dialog browser tests must call `assertDialogFits`
    from `web/src/lib/components/dialog-fit.mjs`.
