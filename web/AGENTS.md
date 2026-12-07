---
type: Agent Guide
title: web Guide
description: Directory structure, security invariants, request-link rules, design/prototyping gotchas, and i18n testing policy for the SvelteKit frontend.
tags: [agent-guide, web, sveltekit, security]
---

# `web/` Guide

Frontend application built with SvelteKit.

## Directory Structure

- Keep the SvelteKit app under `web/`; do not create a sibling frontend app.
- Layout:
  - `src/routes/`: Pages and route-level load/actions.
  - `src/lib/api/`: Typed API client and response mapping.
  - `src/lib/crypto/`: Age (`age-encryption`) sealing for secrets and request
    links, plus PBKDF2 access proofs. `src/lib/crypto/pipe.ts` owns the live
    relay client (`/api/pipe/*`, receiver key `createPipeReceiverKey`, and
    filename encryption).
  - `src/lib/credentials/`: Browser-only credential envelope templates, schema,
    build/parse/serialize.
  - `src/lib/components/`: Reusable UI components.
  - `src/lib/state/`: Browser-only state (never persists passphrases or keys).
  - `src/lib/fonts/`: Generated font subsets rebuilt by
    `src/lib/fonts/title-kr/subset.py`.
  - `static/`: Public static assets safe to ship unchanged.
- Do not add `src/lib/utils/`. Only `src/lib/utils.ts` holding shadcn-svelte's
  `cn()` helper is allowed; put other logic in named modules.
- Keep browser crypto isolated so e2e tests can run the full product flow
  without mocking the API contract.

## Product and Design Principles

- The first screen is the working create/open flow, not a marketing page. Keep
  the UI focused on short-lived one-time delivery with no account, inbox,
  collaboration, or long-term storage concepts.
- State failure and expiry plainly without implying guaranteed physical erasure.
- **Design ownership:** The main agent drafts visual and UI/UX design (layout,
  tokens, interaction, mockups). Subagents may review architecture or logic but
  do not produce visual designs.
- **Design system:** Keep and refine the current teal-and-serif design system;
  full redesigns were rejected on 2026-11-16 (`docs/log.md`). When the user
  selects a UI candidate, build it as a prototype without re-asking about
  conflicts with older UI rules or tests; update conflicting tests and list
  them in the report. Stop and ask only for security or data-loss issues.
- **Wording:** Use user-perspective terms, never call a passphrase "additional"
  (`web/src/lib/i18n/README.md`), and never append "(optional)" to fields
  revealed by a toggle.

## Styling and Prototyping Gotchas

- `web/src/routes/layout.css` uses `@theme inline`, which does not emit
  `--font-serif` or `--font-sans` custom properties; reference font families
  directly in custom CSS.
- Use `color-mix(in srgb, …)` when mixing an achromatic token (hue 0, such as
  `--card: oklch(1 0 0)`) or distant hues; `in oklch` drifts pink or purple.
  Near-hue `oklch` mixes (`layout.css` `body` glow) are fine.
- Use `rem` font sizes (`web/src/app.html` sets
  `<meta name="text-scale" content="scale">`) and match placeholder and input
  text sizes. Pair `text-[…]` with line-height in one token
  (`text-[0.8125rem]/[1]`) because `cn()` (`web/src/lib/utils.ts`,
  `tailwind-merge`) drops an earlier `leading-none` when `text-[…]` follows.
- `Button` `size="cta"` (`web/src/lib/components/ui/button/button.svelte`)
  includes `w-full`; add `w-auto` for inline toolbar buttons.
- Tailwind v4 (`@tailwindcss/oxide` 4.3.1) skips paths in `.git/info/exclude`,
  so classes used only in git-excluded prototype folders emit no CSS. See
  `docs/runbook/local-dev.md` ("Prototype Folders") for the `@source` fix and
  prototype tips. Avoid scoped `<style>` names that collide with utilities
  (`.ring`, `.outline`, `.border`, `.shadow`), and restart `vite dev` after
  adding classes in a new `.svelte` file.

## i18n Testing

- Assert translated UI copy by catalog key (e.g. `ko.create.titleLink`) with one
  non-English locale instead of repeating checks across all languages.
- `web/src/lib/i18n/catalogs.test.ts` is the sole cross-language check: every
  catalog must match every `en` key's shape with no empty strings. Keep one
  catalog object per language (no per-screen split scopes).

## Security Invariants

- **Age sealing:** `contracts/age-format-v1.md` defines the wire format. Generate
  a fresh age identity per secret in `web/src/lib/crypto/age.ts`. Model A wraps
  it with the user-entered passphrase (age scrypt in
  `web/src/lib/crypto/scrypt.worker.ts`) and sends a
  separate PBKDF2 access proof (`web/src/lib/crypto/access.ts`); Model B puts
  the identity in `#key=...`. Always use the library; never hand-roll
  encryption or chunking.
- **URL and payload hygiene:** `web/src/lib/api/secrets.ts:createShareUrl` puts
  only the secret ID in the path and Model B keys only in `#key=...`
  (`docs/architecture/security-model.md`). Never put keys in paths/queries, and
  never send passphrases, derived keys, plaintext content, or plaintext
  filenames to the API.
- **Authenticated decryption:** Encrypt text and files before upload
  (`web/src/lib/crypto/secret.ts`). Reveal decrypted content only after age
  authenticates the final chunk; never allow partial downloads. Treat API
  responses as untrusted ciphertext plus metadata until decryption succeeds.
- **No persistence of secrets:** Keep passphrases and keys out of
  `localStorage`, `sessionStorage`, IndexedDB, `history.state`, telemetry, and
  error reports. Key-bearing fragments are permitted only for Model B
  (`web/src/lib/crypto/fragment.ts`) and requester retrieval
  (`docs/architecture/request-links.md`). Passphrases never enter URLs.
- **Management handoff:** `contracts/sender-management-v1.md` defines
  `/m/{id}#manage={token}` without an encryption key. Pass the recipient URL
  from create to management only via in-memory
  `src/lib/state/created-delivery.ts`, consumed by
  `src/lib/components/ManageSecretPage.svelte` (never browser storage or
  `goto()` state). A refreshed or new-device visit shows status and
  cancellation without reconstructing the recipient URL.
  `src/routes/m/[id]/+page.svelte` remounts on ID or fragment change.
- **Leave-page warning and link separation:** Until the recipient link is
  handed off (`UrlField` `oncopied`, `NativeShareButton` `onshared`, QR open,
  or manual copy), `src/lib/components/ManageSecretPage.svelte` warns via
  SvelteKit `beforeNavigate`; keep that warning, which
  `contracts/sender-management-v1.md` requires. Keep recipient-sharing and
  management-link actions separate, as the same contract requires; never share
  the management URL as the recipient URL or send a management token to
  recipient `/open`.
- **Live relay receiver key:** `src/lib/crypto/pipe.ts:createPipeReceiverKey`
  stays in that receive attempt's memory only
  (`src/lib/components/ReceiveCodeModal.svelte:joinAndReceive`). Never put it in
  storage, URLs, requests, logs, or telemetry. `POST /api/pipe/join` sends only
  its `age1pq1…` recipient.
- **Public env vars:** Use `PUBLIC_` env vars only for browser-safe values.
  Never expose internal tokens, OCI settings, NATS URLs, or server-only config.

## Request-Link Boundary

- `docs/architecture/request-links.md` defines age-based request links
  (`src/lib/crypto/requests.ts`, `src/lib/crypto/age.ts`). The requester-only
  `AGE-SECRET-KEY-PQ-1…` identity is allowed only in
  `/r/{id}/receive#receive=...&key=...`, never in HTTP, path/query, storage,
  telemetry, `history.state`, or submission links.
- `src/lib/components/ReceiveRequestPage.svelte` validates the identity against
  owner metadata and requires verified config via
  `src/lib/api/config.ts:getVerifiedConfig` before consuming Open (rejecting
  failed or malformed responses instead of substituting advisory limits).
- `src/lib/api/requests.ts` retains exact encrypted attempt bytes in memory;
  `src/lib/components/SubmitRequestPage.svelte` confirms a matching acceptance
  receipt or abandoned generation before changing attempts.
