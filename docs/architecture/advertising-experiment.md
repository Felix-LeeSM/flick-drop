---
type: Architecture
title: Advertising Experiment
description: Trust boundaries, static sponsor slot contract, publisher policy checks, and aggregate measurement rules.
tags: [architecture, advertising, sponsor]
status: stable
---

# Advertising Experiment

Flick is a free, ephemeral delivery tool. Any sponsorship or advertising must
preserve the encryption boundary and never require an extra click before
creating or opening a link.

The public guides (`/guides/`) and static sponsor slot (`SponsorSlot.svelte`)
are shipped with the sponsor disabled by default (`SPONSOR = null` in
`web/src/lib/components/sponsor.ts`). No advertiser agreement, ad-network
approval, or measurement trial is active.

## Surfaces and Trust Boundary

| Surface | Static sponsor | Third-party ad or analytics code |
| --- | --- | --- |
| Public password and file-sharing guides | Optional, reviewed, disabled by default | Prohibited on the app origin |
| Create, open, management, request submission/retrieval | None | Prohibited |
| Success, expired, unavailable, error screens | None | Prohibited |
| Future separate public-content origin | Separately reviewed | Requires a separate implementation and provider review |

`web/src/routes/+layout.svelte` is a shared SvelteKit SPA layout: a script
loaded on one route survives client-side navigation into sensitive routes and
can read browser-held secrets. Conditional rendering or removing the script
element does not revoke code that has already executed.

- Never add ad-network or analytics scripts to `+layout.svelte` or any
  app-origin route.
- Never add ad hosts to or weaken `web/nginx-templates/csp.conf.template`.
- See OWASP's
  [Third Party JavaScript Management Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Third_Party_Javascript_Management_Cheat_Sheet.html)
  for third-party script risks.
- Any future ad-network content site must use a separate origin with no shared
  service worker, shared storage, credentialed CORS, or secret handoff. Its CTA
  must open the app origin via a plain navigation with no user-specific path,
  query, fragment, or referrer.

## Static Sponsor Contract

Only one optional text sponsor is allowed on public guides.

- **Configuration:** Defined in repository-owned
  `web/src/lib/components/sponsor.ts` (`SPONSOR`, shipped as `null`). Enabling
  a reviewed agreement requires setting literal `name`, `description`, and
  `url` strings, rebuilding, and redeploying the web image. Setting `SPONSOR`
  back to `null` and redeploying disables it. No environment variable or remote
  service supplies creative data.
- **URL and content rules:** `url` must be an absolute canonical HTTPS URL
  (including a trailing slash for a bare origin) with no credentials, query, or
  fragment. Invalid or missing fields render nothing. `name` and `description`
  render as escaped text, never raw HTML. No injected HTML, JavaScript,
  tracking pixel, iframe, impression beacon, redirect service, or remote image
  fetch is allowed (any future image must be a reviewed local static asset).
- **Placement and behavior:** `SponsorSlot.svelte` renders only after the
  article in `web/src/routes/guides/+page.svelte`, separated from tool CTAs and
  navigation. It is labeled `Sponsored`, reserves space on initial render to
  avoid layout shift, opens in a new tab with
  `rel="sponsored noopener noreferrer"` and `referrerpolicy="no-referrer"`, and
  runs no click handler that reads app state. No impression or click counter is
  implemented.

This direct sponsorship contract is independent of Google ad placement rules.

## Publisher Policy Constraints

Verify current provider policies before any future ad-network submission:

- Google excludes low-value, navigation, alert, and empty screens (including
  thank-you and error pages), so completion and expiry screens are not valid
  inventory ([screens without publisher content](https://support.google.com/publisherpolicies/answer/11112688?hl=en)).
- Google restricts private-communication placements and layouts that cause
  accidental clicks. Keep any future network ad on substantive public content,
  well away from copy, open, and download controls ([ad placement policies](https://support.google.com/adsense/answer/1346295?hl=en)).
- Never give a provider real secret links, decrypted examples, or access
  credentials; use synthetic examples on public guides.

## Measurement Plan

When a trial runs, record daily aggregate totals only, with no per-person
attribution. Retain daily rows for at most 90 days alongside a final aggregate
decision record, using a single currency and billing period for revenue and
costs.

| Measure | Source and boundary |
| --- | --- |
| Eligible guide page views | First-party daily counts keyed only by a fixed allowlist of guide names; report unmeasured until implemented |
| App creations | Daily sum of `flick_secret_created_total` (S3 counts include staged uploads, so this is not upload completion, unique users, or guide conversions) |
| Request and upload errors | Daily counts by fixed route template and status class; unmeasured until a privacy-safe counter is verified |
| Actual revenue | Sponsor invoice/payment or provider report; separate estimated from settled revenue |
| Transfer, storage, hosting spend | Provider aggregate billing, listing free-tier credits separately |
| Support time and friction | Operator minutes and report category counts, never user messages or shared links |

### Privacy Rules

- Never collect IDs, full URLs, query strings, fragments, tokens, passphrases,
  plaintext, filenames, IP addresses, referrers, fingerprints, or browser
  storage IDs.
- `flick-web`'s nginx access log (`flick_private` in `web/nginx.conf`, 7-day
  Loki retention per `## Logs` in [security-model.md](security-model.md)) is
  operational logging, not a page-view dataset; never export it to advertisers
  or reconstruct user journeys from it.
- Do not add a browser analytics SDK. Any future aggregate counter must discard
  request details before incrementing an allowlisted bucket.

### Trial Window and Stop Rules

Run 14 calendar days of baseline followed by at most 28 calendar days with the
reviewed sponsor enabled. Start the sponsor window only after the creative,
destination, agreement, deployment, and aggregate counters are ready.

Review weekly and at day 28:

- **Continue** only if net contribution is positive after hosting, storage,
  transfer, and support time (at an operator-declared hourly rate), with zero
  security regressions and no unresolved accidental-click or obstructed-flow
  reports.
- **Revise** one placement or copy choice if views are below 1,000 or economics
  are negative; run any revision as a new bounded window.
- **Disable immediately** on key/token exposure, unexpected remote requests,
  policy failure, misleading clicks, or obstructed controls. Pause and
  investigate if daily app 5xx rate exceeds both `2x` baseline and
  `baseline + 1 percentage point` on at least 100 requests.
- **Day 28 default:** Disable any unprofitable or unmeasurable placement unless
  a concrete revision and new end date are recorded.

Page RPM is `(revenue / ad-bearing page views) * 1000`
([Google definition](https://support.google.com/adsense/answer/112030?hl=en)).
App creations, private-link opens, and ad-free guide views are excluded from
the denominator. Flat sponsor payments can be reported directly without RPM.
For illustration only: 10,000 eligible views at $2 RPM yield $20 gross; $15 in
service spend leaves $5 before support, fees, and tax.

## Verification

Run `pnpm --dir web test:sponsor` against a built site (`FLICK_WEB_URL`) with
the default disabled config. To verify an enabled fixture locally:

1. Temporarily set `SPONSOR` to
   `{ name: 'Synthetic sponsor', description: 'Test placement only.', url: 'https://sponsor.example.test/' }`.
2. Rebuild the isolated site and run `FLICK_SPONSOR_TEST_ENABLED=1 pnpm --dir web test:sponsor`.
3. Confirm no remote creative or tracking requests fire, outgoing links send no
   referrer or opener, sensitive routes render no sponsor, and CSP is
   unchanged.
4. Restore `SPONSOR = null` before committing.
