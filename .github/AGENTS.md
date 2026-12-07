---
type: Agent Guide
title: .github Guide
description: GitHub Actions workflow boundaries, branch protection, synthetic canary budget, and metadata-only review gate policy.
tags: [agent-guide, github, ci]
---

# `.github/` Guide

GitHub Actions workflows must delegate check logic to `scripts/ci/*` rather
than duplicating scripts inline. CI is the required quality gate; do not rely
on local git hooks.

## PR Checks

Keep PR checks fast and deterministic:

- Shell and static structure checks
- Go unit and integration checks when `go.mod` exists
- Web checks when `web/package.json` exists
- Contract and environment checks
- NATS compose smoke

Run k3d and real OCI smoke tests only on schedule, manual dispatch, or a
dedicated workflow.

## Synthetic Canary

`.github/workflows/canary.yml` runs `scripts/smoke/canary.sh` (`health`,
`text`, `file`) every 15 minutes against `FLICK_CANARY_URL` and skips when
unset. It creates 2 secrets per run (at most 4 with its single 65-second retry)
to stay below `internal/config/defaults.go:defaultCreateRatePerMinute`. Keep
any new check within that budget. See `docs/architecture/ci-testing.md`
("Synthetic Canary").

## Repository Policy

- `main` is protected with squash merge as the default strategy.
- Require PRs, `Repo checks`, `NATS smoke`, and `Review gate` before merging.
- Do not require `k3d smoke` for PR merge.

## Review Gate Policy

- Trigger on `pull_request` for metadata checks only, keeping checkout pinned
  to the base commit so PR head code is never built, tested, or executed. The
  gate switched from `pull_request_target` on 2026-11-16, after that pipeline
  began failing at startup for this repository following a GitHub incident.
- Keep workflow `permissions` least-privilege.
- Require a PR comment from a trusted author (`OWNER`, `MEMBER`, or
  `COLLABORATOR`) containing `## Flick Subagent Review`, `Decision: approve`,
  and `Head: <PR head SHA>` (`scripts/ci/review-gate.sh`); matching the exact
  head SHA binds the approval to the latest commit without comparing commit
  timestamps.
- Publish the required `Review gate` commit status against the PR head SHA.
- Apply `review:approved` only after the latest approving subagent review
  comment (`scripts/ci/review-gate.sh`); `review:changes-requested` blocks
  merge.
