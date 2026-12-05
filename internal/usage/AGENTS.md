---
type: Agent Guide
title: internal/usage Guide
description: Transactional daily aggregate usage_counters writer rules and privacy boundaries in the flick_api database.
tags: [agent-guide, go, usage]
---

# `internal/usage/` Guide

Owns the `usage_counters` table in `flick_api`: daily aggregate usage counters
written inside secrets and requests state-change transactions. There is no HTTP
reader; ops queries the table directly for durable totals, while live metrics
are served on `/metrics` (`internal/telemetry`).

## Boundary

- `internal/usage/usage.go:Increment` is the sole writer of `usage_counters`. `internal/secrets`
  and `internal/requests` call it inside their state-change transactions,
  passing `*sql.Tx` as the `Counter` handle so counter updates commit or roll
  back with the row they describe (matching `internal/db/storage_usage.go`).
- Schema creation lives in `internal/db/migrations.go:MigrateAPI`.

## Rules

- Store counts only: never add secret or request IDs, IPs, user agents, or
  content metadata to counter rows.
- Never decrement counters on deletion or cancellation; they record committed
  usage events, whereas live inventory comes from `secrets` and `requests`.
- Never import `internal/secrets` or `internal/requests` from `internal/usage`
  (dependency flows the other way). Shared kind strings (`'text'`, `'file'`)
  are pinned by a comment at `internal/usage/usage.go:secretKindFile`.
