---
name: pr-review
description: Use when reviewing a Flick pull request, especially as a spawned reviewer subagent. Produces a structured, read-only review against Flick's issue, milestone, label, security, directory, contract, and verification rules.
---

# Flick PR Review

Use this skill for PR review. The reviewer is read-only unless the user
explicitly asks for fixes.

## Inputs

Required context:

- repository path
- PR number or branch
- linked issue
- milestone
- changed files

Read first:

1. `AGENTS.md`
2. nearest `AGENTS.md` files for changed paths
3. `docs/architecture/agent-workflow.md`
4. `docs/architecture/ci-testing.md`
5. architecture docs named by root `AGENTS.md` for affected surfaces

## Review Checks

Check these in order:

1. Scope: PR matches the linked issue and milestone.
2. Metadata: type, area, risk, and review labels match changed paths.
3. Size: PR is small enough for accurate review, or the size exception is clear.
4. Security:
   - Confidentiality: no plaintext, passphrases, derived keys, credentials, or
     private deployment values are exposed.
   - Resource bounds (DoS): new endpoints, streams, long-polls, headers, or
     browser buffers enforce size, concurrency, and rate limits against
     unauthenticated or single-token callers.
   - Oracle order: auth and existence checks (e.g. `conn == nil`,
     `senderMatches`) run before state checks (e.g. `ended()`, `consumed_at`).
   - Cross-path impact: state mutations or payload cleanup preserve invariants
     of other read paths (`Metadata`, management, reaper, CLI, web).
   - Local-to-production parity: behavior holds with relative
     `PUBLIC_FLICK_API_BASE_URL=/`, Cloudflare 100s timeouts, IPv6 `/48`
     bucketing, and multi-replica deployments.
5. Ownership: API owns the `flick_api` database; worker owns `flick_worker`;
   NATS carries IDs and safe metadata only.
6. Contracts: OpenAPI/event/env/docs are updated with behavior changes.
7. Directory rules: new directories have clear owners and local `AGENTS.md`
   where required.
8. Tests: local and GitHub checks match the risk and affected areas.
9. Regression risk: identify missing tests, unsafe defaults, or operational
   ambiguity.

## Output

Return a concise review with this shape:

```text
## Flick Subagent Review

Decision: approve | changes-requested
Head: <exact PR head SHA reviewed>

Findings:
- severity: file:line - concrete issue

Metadata:
- issue:
- milestone:
- labels:
- size:
- checks:

Residual Risk:
- ...
```

If there are no blocking findings, say `Decision: approve` and list any
non-blocking residual risk. Do not apply GitHub labels yourself. The
orchestrating agent or maintainer records the review comment and controls
`review:*` labels.
