---
type: Agent Guide
title: contracts Guide
description: Ownership and security rules for shared HTTP OpenAPI, age format, credential payload, NATS event, and internal API contracts.
tags: [agent-guide, contracts]
---

# `contracts/` Guide

Shared service and wire contracts for Flick.

## Files

- `openapi.yaml`: Browser and CLI to API HTTP contract (updated only alongside
  runtime implementation).
- `sender-management-v1.md`: Sender management API, capability, and lifecycle
  contract.
- `age-format-v1.md`: Client-side age encryption format (identity, Model A
  wrapping, objects, size arithmetic, interop vectors).
- `credential-payload.schema.json`: Browser/CLI structured credential JSON
  schema after the `FLCR1:` prefix and before text-secret encryption.
- `events/*.schema.json`: NATS job and event payload schemas.
- `internal-api.md`: Worker cleanup and job-ID-fenced object reconciliation
  acknowledgements routed in `internal/httpapi/router.go`.

## Rules

- Never place real IDs, credentials, production domains, plaintext secrets,
  derived keys, or private bucket names in contract files.
- Prefer stable, explicit, additive, versionable payloads over implicit
  coupling or overloaded strings.
- Credential payloads are serialized and parsed client-side only and encrypted
  as text secrets before upload, so the API sees `kind: "text"` with ciphertext
  and safe metadata only.
- Public secret URL paths and queries expose only secret IDs; Model B keys
  travel only in the `#key=...` fragment (`docs/architecture/security-model.md`).
  Contract fields must never imply a server-known decryption secret.
- NATS and worker contracts carry IDs, job metadata, reasons, and retry state,
  never encrypted payload bodies.
- Update docs, server mapping, frontend/CLI expectations, and tests in the same
  change whenever a contract moves.
