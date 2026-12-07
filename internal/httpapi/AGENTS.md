---
type: Agent Guide
title: internal/httpapi Guide
description: HTTP routing, middleware, DTO mapping, transaction boundary limits, and internal-token rules for public and internal API handlers.
tags: [agent-guide, go, httpapi]
---

# `internal/httpapi/` Guide

Owns HTTP routing, middleware, handlers, and request/response mapping for
public and internal API endpoints.

## Directory Structure

- Keep the package flat with separate files for router, middleware, handlers,
  DTO mapping, and error responses. Add a local `AGENTS.md` before introducing
  nested subdirectories.
- Handlers must never execute SQL directly, run migrations, configure NATS
  streams, or call object-storage SDK logic.
- `internal/httpapi/router.go:Server` holds the API `*sql.DB` for three narrow
  purposes only (two secret handlers own a transaction boundary that spans two
  packages):
  - `readyz` pings the database.
  - `internal/httpapi/secrets.go:Server.openAndCommit` opens a `BeginTx`
    transaction and passes `*sql.Tx` to `secrets.Store.OpenTx`.
  - `internal/httpapi/secrets.go:Server.enqueueOpenedObjectCleanup` opens a
    transaction for `events.OutboxStore.EnqueueTx`.
  - In both transaction handlers, the handler only begins, commits, and rolls
    back; all SQL runs inside the domain or outbox method.

## Rules

- `contracts/openapi.yaml` is the public HTTP contract.
- Translate HTTP requests into domain calls and map domain results to explicit
  responses.
- Require the internal token on all internal endpoints and never turn them into
  a general admin API.
- Never accept passphrases or derived keys in API requests.
