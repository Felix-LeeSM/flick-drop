---
type: Architecture
title: Public Guide
description: Structure, canonical URL, crawler directives, 301 redirects, and sponsor boundary for the /guides/ page.
tags: [architecture, web, guides]
status: stable
---

# Public Guide

`/guides/` is a single prerendered, first-party page in
`web/src/routes/guides/+page.svelte`. It progresses from user questions to
developer depth: sending and opening, what Flick cannot do, why the server
cannot read content, where the source lives, and how to self-host.

- The homepage stays the working create form and links to `/guides/` in a new
  tab so an in-progress form is preserved
  (`web/src/lib/components/CreateSecretPage.svelte`).
- `web/src/lib/components/SponsorSlot.svelte` renders after the article and
  outputs nothing while `SPONSOR` in `web/src/lib/components/sponsor.ts` is
  `null` (the shipped default).
- Legacy paths `/guides/password-sharing/` and `/guides/temporary-file-sharing/`
  return a relative `301` redirect to `/guides/#sending` in `web/nginx.conf` so
  existing links continue to work.

## Design and SEO Boundaries

- **Styling:** Reuses Flick's Inter body font, Instrument Serif headings, teal
  primary color, and theme toggle, with a narrow reading column, in-page table
  of contents, and numbered steps only for the sender sequence. Open Graph remains
  the brand-only preview from `app.html` with no user content or link IDs.
- **Canonical URL and sitemap:** The canonical path is `/guides/` (with
  trailing slash), resolved via SvelteKit's base path against the self-hosted
  origin without reading query strings or fragments or hardcoding a demo
  origin. No XML sitemap is shipped; operators adding one must list only `/`
  and `/guides/`, never `/s/`, `/m/`, `/r/`, or API paths.
- **Crawler directives:** `web/static/robots.txt` disallows private routes, and
  `web/nginx.conf` sends `X-Robots-Tag: noindex, nofollow` on every document
  outside the public allowlist (including the static SPA fallback). These are
  crawler hints, not authorization or a guarantee that other sites cannot
  publish a shared URL; keys and tokens must still stay out of paths and
  queries.
- **Advertising boundary:** Follows
  [advertising-experiment.md](advertising-experiment.md): no third-party
  scripts or guide analytics on the app origin, and only the optional
  first-party static sponsor slot (`SponsorSlot.svelte`). Any future network-ad
  site requires a separate origin and review.

## Verification

Run `pnpm --dir web test:guides` with `FLICK_WEB_URL` pointing to the built
nginx web app and a real same-origin API. The suite verifies two viewport widths,
the canonical URL, crawl headers, table-of-contents anchors, absence of remote
guide requests, `301` redirects from both retired guide paths, and a synthetic
create/open/reopen flow using inline text (no object store required).
