---
type: Architecture
title: Agent Workflow
description: GitHub issue/PR workflow, label-based review gate rules, OKF v0.2 document format conventions, and document size limits enforced in CI.
tags: [architecture, workflow, okf, review-gate]
status: stable
---

# Agent Workflow

Flick uses directory-local `AGENTS.md` files, OKF v0.2 metadata and indexes,
and temporary work notes instead of a project-wide `memory/` tree. Every
implementation request follows a repeatable GitHub issue-and-PR workflow before
code changes begin.

## Entry Rule

1. Read root `AGENTS.md`.
2. Read the nearest `AGENTS.md` for the files being changed.
3. Use root `index.md` (and subdirectory `index.md` files) to locate relevant
   architecture docs, runbooks, and active work notes.
4. Read matching `docs/work/active/*.md` when one exists.
5. Read the architecture document named by root `AGENTS.md` for the affected
   surface.

## Default Work Path

```text
user request
  -> inspect current repository and GitHub state
  -> find or create milestone
  -> find or create issue
  -> define acceptance criteria
  -> create branch from latest main
  -> implement within issue scope
  -> run local checks
  -> open PR
  -> pass GitHub checks
  -> pass label-based review gate
  -> squash merge
```

Never start implementation on `main` or commit directly to local `main`. When
`main` is checked out, create a topic branch first. Open one PR per work unit;
if no tracking issue exists, create one so the PR satisfies
`Closes/Fixes/Resolves #number`.

## Milestones

Milestones represent release-sized product slices, not individual PRs.

Foundational GitHub milestone titles:

- `M0: Repository Foundation`
- `M1: Local Secret MVP`
- `M2: Worker and Cleanup`
- `M3: OCI Object Storage`
- `M4: k3s Deployment`

Product milestones from M8 onward live in [ROADMAP.md](../ROADMAP.md). List
every milestone with `gh api 'repos/Felix-LeeSM/flick-drop/milestones?state=all'`.
Each milestone defines its goal, scope, non-goals, and verification level.

## Issues

Issues are the default unit of work, sized for a single PR with goal, scope,
acceptance criteria, affected areas, required reading, test plan, and out of
scope. Draft or create an issue before implementing unmapped requests, and
record permanent decisions in `docs/architecture/` rather than leaving them in
issue threads.

## Branches

Include the issue number in branch names: `feature/<issue-number>-<slug>`,
`fix/<issue-number>-<slug>`, `docs/<issue-number>-<slug>`, or
`chore/<issue-number>-<slug>`.

## Pull Requests

Every PR must:

- Target `main` as base (`scripts/ci/review-gate.sh` rejects non-`main` bases).
- Link an issue via `Closes #number`, `Fixes #number`, or `Resolves #number`.
- Belong to a milestone.
- Include all PR template sections (`## Summary`, `## Linked Issue`,
  `## Acceptance Criteria`, `## PR Size`, `## Test Plan`, `## Review Notes`).
- Have zero unchecked `- [ ]` items before merge.
- Stay within the default size target (at most 10 changed files and 500 changed
  lines) unless a size exception is documented.
- Carry exactly one `type:*` label, at least one `area:*` label, and exactly
  one `risk:*` label.
- Pass `Repo checks`, `NATS smoke`, and `Review gate`.

Put acceptance criteria and verification evidence in the PR body; put durable
decisions in `docs/architecture/` or `docs/runbook/`.

Hard size threshold: more than 20 changed files or 1,000 changed lines requires
`risk:high` and a non-empty `Size exception:` entry in `## PR Size`. Prefer
splitting PRs first; valid exceptions include initial scaffolds, lockfile
churn, or mechanical renames.

## Labels

Label families: `type:*`, `area:*`, `risk:*`, `review:*`.

`scripts/ci/review-gate.sh` derives required `area:*` and `risk:*` labels from
changed paths. Pre-compute them from `gh pr diff --name-only` when opening a PR:

- `.github/*` → `area:github`
- `.github/workflows/*`, `scripts/ci/*` → `area:ci` + `risk:medium` or `risk:high`
- `.github/workflows/review-gate.yml`, `scripts/ci/review-gate.sh`, `.agents/skills/pr-review/SKILL.md` → `risk:high`
- `docs/architecture/security-model.md`, `contracts/age-format-v1.md`, `internal/clientcrypto/*`, `internal/secrets/*`, `web/src/lib/crypto/*` → `area:security` + `risk:medium` or `risk:high`
- `internal/storage/*` → `area:storage` + `risk:medium` or `risk:high`
- `contracts/*` → `area:contracts` + `risk:medium` or `risk:high`
- `deploy/*` → `area:deploy` + `risk:medium` or `risk:high`
- `cmd/flick-api/*`, `internal/httpapi/*` → `area:api`
- `cmd/flick-worker/*`, `internal/worker/*` → `area:worker`
- `web/*` → `area:web`
- `docs/*` → `area:docs`

## Review Gate

Flick uses label-based review because a single GitHub account cannot approve
its own PR under native required reviews.

1. Spawn a separate read-only reviewer subagent using
   `.agents/skills/pr-review/SKILL.md`.
2. Post the review as a PR comment containing `## Flick Subagent Review`,
   `Decision: approve`, and `Head: <current PR head SHA>` (authored by an
   owner, member, or collaborator).
3. Apply `review:approved` **after** posting the approving comment
   (`review:changes-requested` blocks merge).

The main agent may orchestrate review and update PR metadata, but must never
treat its own implementation pass as the review. Any new commit invalidates the
prior `Head: <sha>` comment: re-review the new head, post a new comment, then
remove and re-apply `review:approved`.

### Gate Mechanics

- Implemented by `.github/workflows/review-gate.yml` and
  `scripts/ci/review-gate.sh`.
- Triggers on `pull_request` (rather than `pull_request_target`, which began
  failing at startup after a GitHub incident) while checking out only the base
  commit so untrusted PR head code is never built or executed.
- Validates only GitHub metadata (draft state, base branch, body, milestone,
  labels, changed paths, PR size, label event timestamp, review comment
  timestamp) and
  publishes the required `Review gate` commit status to the PR head SHA.
- Branch protection requires the `Review gate` status context, not the job
  name. Once a second maintainer or bot account exists, the repo can switch to
  native required reviews.

### Operational Notes for PR Merges and Races

- **Head SHA changes and stacked PRs:** Because `main` enforces strict
  up-to-date branches, rebasing changes the head SHA and invalidates prior
  `Head: <sha>` comments. For stacked PRs targeting `main`, after merging the
  lower PR, rebase with `git rebase --onto origin/main <old-base-tip>`, verify
  with `git range-diff`, post a new approving comment, then remove and re-apply
  `review:approved` (wait 30+ seconds between remove and add, or use REST
  `DELETE`/`POST` on `/issues/{n}/labels` to avoid label-event races).
- **Missing PR checks (`workflow_dispatch` caveat):** Runs started with
  `gh workflow run CI --ref <branch>` attach to commit check-runs rather than
  the PR's `statusCheckRollup`. Retrigger PR-context CI without changing the
  head SHA via `gh pr close <n> && gh pr reopen <n>`.
- **Merging from a git worktree:** Omit `--delete-branch` when running
  `gh pr merge --squash` in a linked worktree (`main` is checked out in the
  primary worktree; GitHub auto-deletes remote head branches). Auto-merge is
  disabled (`gh pr merge --auto` is rejected); wait for checks and merge
  directly.
- **Silent label no-ops:** `gh pr label` and `gh pr remove-label` occasionally
  no-op (indicated by `gh pr view`-style output). Use REST
  `DELETE /repos/{owner}/{repo}/issues/{n}/labels/{label}`, wait 30+ seconds,
  then `POST /repos/{owner}/{repo}/issues/{n}/labels`, and verify the returned
  label list.
- **Reading gate failures:** The job summary shows only script errors. Inspect
  the actual failing check with `gh run view <run> --log | rg review-gate` to
  tell a real validation failure from a label/comment timing race.
- **Stacked PR auto-closed as "merged":** A PR targeting a feature branch is
  marked merged by GitHub if its head commit is pushed directly into that base
  branch, leaving nothing on `main`. Check remote branch names with
  `git branch -r` before pushing.
- **Manual gate bypass:** Never post a manual `Review gate` commit status
  without explicit user approval for that specific incident.

## Work Notes

Use `docs/work/active/<date>-<slug>.md` only for tasks requiring durable
side-channel context (multi-step implementation, decision comparisons,
cross-service contract changes, security/storage/env changes, or verification
evidence). When finished, move durable conclusions to `docs/architecture/` or
`docs/runbook/`, archive useful history in `docs/work/done/`, and remove
disposable scratch from `docs/work/tmp/`.

## Memory Tree Deferral

Do not add a project-wide `memory/` tree. Durable project facts belong in
`AGENTS.md`, `docs/architecture/`, and `docs/runbook/`, indexed from root
`index.md`. Harness-local agent memory (such as Claude Code's auto-memory) may
store only harness facts, never project rules; move any project fact found
there into the owning repo doc.

## OKF v0.2 Format and Document Size Limits

Agent-facing Markdown documents follow Open Knowledge Format (OKF) v0.2:

- Every governed document begins on line 1 with a YAML frontmatter block in key
  order `type`, `title`, `description`, and optional `tags` and `status`
  (`draft`, `stable`, or `deprecated`).
- Root `index.md` carries only `okf_version: "0.2"`; subdirectory `index.md`
  files have no frontmatter. Every governed document appears in its nearest
  ancestor `index.md` as `* [Title](relative/path.md) - Description`.
- `log.md` files record dated history under `## YYYY-MM-DD` headings in reverse
  chronological order so `AGENTS.md` stays free of dated changelogs.

### Type Vocabulary

| `type` | Used for |
| --- | --- |
| `Agent Guide` | Directory-local and root `AGENTS.md` guides |
| `Architecture` | Durable design and contract docs in `docs/architecture/*.md` |
| `Contract` | Protocol and interface specifications in `contracts/*.md` |
| `Runbook` | Operational procedures in `docs/runbook/*.md` |
| `Roadmap` | Product scope and milestones (`docs/ROADMAP.md`) |
| `Reference` | Technical reference READMEs and historical orientation docs (`deploy/base/monitoring/README.md`, `web/src/lib/i18n/README.md`, `flick-service-concept.md`) |
| `Work Guide` | Work-note directory guide (`docs/work/README.md`) |
| `Work Note` | Active multi-step notes (`docs/work/active/*.md`) |
| `Ops Note` | Draft notes staged outside git for the private ops repo |
| `Memory` | Harness-only Claude Code memory files |

### Exempt Paths

Excluded from OKF frontmatter and `index.md` checks (`scripts/ci/agent-docs.sh`
is the enforcement twin of this table):

| Path | Reason |
| --- | --- |
| `README.md` | Public product introduction for humans and GitHub visitors |
| `.github/pull_request_template.md` | GitHub copies the file into every PR body, and `scripts/ci/review-gate.sh` parses that body |
| `.agents/skills/*/SKILL.md` | Codex skill validator rejects unknown frontmatter keys |
| `web/**` (except `web/AGENTS.md` and `web/src/lib/i18n/README.md`) | Frontend application sources and local prototype files |
| `docs/work/done/**` | Archived historical records preserved byte-for-byte |

### Document Size Limits

`scripts/ci/agent-docs.sh` (run by `scripts/ci/all.sh`) enforces the repository
rows. The two `.agent-memory/` rows cover a git-excluded local directory
checked manually. Never delete rules or rationale to fit a limit; split the
document and link to the detail doc instead.

| Target | Limit | Reason |
| --- | --- | --- |
| Sum of `AGENTS.md` chain from root to deepest directory | 24 KiB (24,576 B) | Leaves headroom under Codex's default 32 KiB `project_doc_max_bytes` truncation ceiling |
| Root `AGENTS.md` | 10 KiB (10,240 B) | Loaded at the start of every session |
| Single subdirectory `AGENTS.md` | 8 KiB (8,192 B) | Move detailed specs to `docs/architecture/` and link from the local guide |
| Single `docs/**/*.md` document | 32 KiB (32,768 B) | Split oversized specs into topic-focused documents |
| `.agent-memory/MEMORY.md` (local harness) | 150 lines, 8 KiB | Claude Code auto-loads only the first 200 lines of `MEMORY.md` |
| Single `.agent-memory/*.md` file (local harness) | 2 KiB | Larger files indicate multiple facts that should be split or moved into repo docs |
