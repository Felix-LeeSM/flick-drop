---
type: Architecture
title: Flick Service Concept
description: Original product concept kept for orientation; docs/architecture/* is the source of truth.
status: deprecated
---

# Flick Service Concept

> **Deprecated concept document.** Kept for product orientation only. Current
> architecture, storage (PostgreSQL 17), and protocol specifications live in
> `docs/architecture/*` (start with
> [security model](docs/architecture/security-model.md),
> [storage model](docs/architecture/storage-model.md),
> [database schema](docs/architecture/database-schema.md), and
> [service topology](docs/architecture/service-topology.md)) and `contracts/`.
> Where this document differs from those files, those files are authoritative.

Flick is a self-hosted, open-source service for sharing short-lived secrets and
files through one-time links. It is sized to run on modest infrastructure such
as an OCI Always Free cluster while keeping separate web, API, worker, broker,
storage, and deployment boundaries.

## Purpose

Flick exists for temporary handoff, not long-term storage.

Core goals:

- Keep secrets only as long as needed.
- Never store plaintext secrets or plaintext filenames on the server.
- Never send passphrases or derived keys to the API, worker, NATS, OCI, logs,
  or metrics.
- Default to one-time open or one-time download.
- Purge consumed and expired data automatically.
- Keep credentials and private deployment settings outside the public
  repository.

Flick is not a password manager, team vault, permanent file drive, or Dropbox
replacement.

## Product Flows

Users create a text or file secret in the web UI or CLI and share the generated
`/s/{id}` link:

```text
https://drop.example.com/s/abc123
https://drop.example.com/s/abc123#key=AGE-SECRET-KEY-PQ-1...
```

- **Passphrase-free (Model B, default):** The decryption key travels only in
  the URL fragment (`#key=...`), which browsers do not send to the server.
- **Passphrase-protected (Model A, opt-in):** The URL carries only the secret
  ID. The browser wraps the key with age `scrypt` and sends a separate PBKDF2
  access proof so the server never sees the passphrase or key.

Either way, the API, ingress logs, NATS messages, the databases, and object
storage never receive the passphrase, the derived key, or the decryption
identity.

Additional flows documented in detail under `docs/architecture/`:

- **Request links (`/request`, `/r/{id}`):** See
  [request links](docs/architecture/request-links.md).
- **Live transfer (send with code):** In-memory ciphertext relay with no
  persistence. See [live relay](docs/architecture/live-relay.md) and
  [security model](docs/architecture/security-model.md).

## Security Principle

```text
The server should never know the plaintext secret, passphrase, or derived key.
```

Clients encrypt payloads locally in 64 KiB chunks using the
[age format v1](contracts/age-format-v1.md) contract and display nothing until
the final chunk authenticates. The API deletes an opened secret's row in the
open transaction, and the `flick-api` reaper hard-deletes expired rows. The
worker receives object-delete jobs through NATS JetStream and deletes the
object-storage bodies of opened, revoked, or expired secrets. See [security model](docs/architecture/security-model.md)
for the full threat model and residual risk.

## Runtime and Storage Overview

Flick separates four core components:

- `flick-web`: SvelteKit UI served by nginx.
- `flick-api`: Go HTTP/JSON API, database owner, and NATS JetStream outbox
  publisher.
- `flick-worker`: Go consumer that executes cleanup and async jobs via NATS
  JetStream and calls internal API endpoints when API-owned state must change.
- `nats`: Durable file-backed NATS JetStream broker.

Small encrypted payloads (text and files up to 1 MiB) are stored inline in the
database. Larger encrypted files (up to 256 MiB) upload directly to
S3-compatible object storage via presigned PUT URLs. TTL presets are 10 minutes,
1 hour (default), 24 hours, and 7 days, with custom TTLs allowed from 5 minutes
to 7 days (`FLICK_MIN_TTL_SECONDS` / `FLICK_MAX_TTL_SECONDS`).

See [service topology](docs/architecture/service-topology.md),
[storage model](docs/architecture/storage-model.md), and
[database schema](docs/architecture/database-schema.md) for current details.

## Deployment Target and Repository Boundary

Flick targets small Kubernetes deployments (including OCI Always Free nodes)
without requiring a managed database. OCI quotas and Free Tier policies change,
so operators must verify current tenancy limits before production use. See
[deployment target](docs/architecture/deployment-target.md).

This public repository contains application code, Dockerfiles, local
development setup, example environment files, generic `deploy/base` manifests,
and documentation. Credentials, private keys, kubeconfig, `.env.local`, admin
tokens, production domains, real bucket names, database dumps, and backups must
live in a private ops repository or local overlay.

## Scope and Non-Goals

Core scope covers one-time text/file/credential delivery, client-side age
encryption, TTL expiration, inline and S3-compatible object storage, NATS
JetStream async cleanup, health/metrics endpoints (`/healthz`, `/readyz`,
`/metrics`), and generic Kubernetes manifests.

Non-goals:

- User accounts and organizations
- Long-term file storage or public file drive behavior
- Server-side plaintext preview or content inspection
- Complex admin dashboards

See [roadmap](docs/ROADMAP.md) for current milestones.
