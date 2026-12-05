---
type: Reference
title: Web i18n Guide
description: English, Korean, and Japanese catalog structure, English-skeleton wording rules, and user-perspective terminology under web/src/lib/i18n/.
tags: [reference, web, i18n]
status: stable
---

# `web/src/lib/i18n/`

Display languages for the web app: English (`en`), Korean (`ko`), and Japanese (`ja`).

## Architecture

- `locale.svelte.ts`: Tracks the active language. `initializeLocale` checks for a
  stored manual choice (`localStorage` key `flick-locale`), falls back to the
  first supported browser language, and defaults to `en`. `chooseLocale` backs
  the header language menu (`LanguageRow.svelte` in `SiteHeader.svelte`, next to
  `ThemeToggle`). URLs never carry a locale prefix or parameter.
- `index.ts`: `t()` returns the catalog for the active language. Read it inside
  markup or `$derived` so UI text updates immediately on language switch.
- `web/src/routes/+layout.svelte`: Calls `initializeLocale` during layout
  creation, before any page `onMount`, so text captured at mount already uses
  the active locale. Strings stored in `$state` (such as an error or notice)
  keep the language they were written in until replaced, while markup and
  `$derived` values switch immediately.
- `messages/en/*.ts`: Source catalogs, one file per screen area. `messages/ko/*.ts`
  and `messages/ja/*.ts` type each area as `typeof <en area>` so missing or
  extra keys fail `pnpm check`.

## Wording Rules

- **Full UI localization with natural CJK titles:** Page headings (`h1` such as
  `링크로 보내기`, `코드로 보내기`, `링크 열어보기`, `링크로 요청하기` in Korean
  and `リンクで送る`, `コードで送る`, `リンクを開く`, `リンクでリクエスト` in
  Japanese), delivery tabs, primary action buttons, and header navigation actions
  are localized alongside status headings, descriptions, form labels,
  placeholders, errors, and accessible names.
- **User perspective over system jargon:** Name concepts the way senders,
  recipients, and requesters think of them: "열다" rather than "복호화",
  "보내다·도착" rather than "제출·접수", "내용" rather than "비밀" for sent
  items, and "상대에게 줄 링크 / 내 받기 링크" rather than "제출 링크 / 비공개
  받기 링크". Omit implementation terms (session, reservation, memory, key,
  format names, API paths), and never use "request" for an HTTP call because
  Request is a product feature name. Call the passphrase "passphrase",
  "비밀번호", or "パスワード" — never "additional".
- **Language register:** Korean UI copy uses **비밀번호** for passphrase and
  해요체 for sentences. Japanese UI copy uses **パスワード** and です・ます.
- **Glossary:** See `docs/work/active/2026-11-12-i18n-glossary.md`.

## Tests

- Feature tests check wording by catalog key rather than duplicating translated
  strings (`ko.create.titleLink`, `en.errors.rateLimited`). Verifying one
  non-English language is sufficient to prove a screen reacts to locale changes.
  Browser tests running on `vite dev` import a catalog via
  `await import('/src/lib/i18n/messages/ko/index.ts')` inside `page.evaluate`.
- `catalogs.test.ts` is the only place every language is checked. It validates
  every catalog against `en`: every key must exist with matching shape (string,
  array length, or phrase-function arity) and no empty strings. Keep one
  catalog object per language; splitting it into separately loaded scopes would
  mean loading every scope before this comparison.
