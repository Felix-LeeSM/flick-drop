---
type: Agent Guide
title: internal/events Guide
description: NATS JetStream subjects, outbox publishing and retention pruning, idempotent consumers, and W3C trace propagation rules.
tags: [agent-guide, go, nats, events]
---

# `internal/events/` Guide

Owns NATS JetStream publishing, consuming, subject names, outbox integration,
and event payload mapping.

## Directory Structure

- Keep subjects, payload types, publisher code, consumer setup, and outbox
  bridge code in flat, named files.
- Do not create broad `messages/` or `utils/` subdirectories.
- Keep contract schemas in `contracts/events/*.schema.json`.

## Rules

- Keep NATS payloads to IDs and safe metadata only. Never publish ciphertext
  bodies, plaintext, passphrases, derived keys, OCI credentials, or private
  bucket names.
- Publish from API-owned state through the transactional outbox pattern.
- `outbox.go:PurgePublishedTx` deletes `published` rows older than
  `PublishedRetention` (1 hour) on each tick of the API reaper
  (`internal/secrets/reaper.go:ClaimOnce`) so object keys and secret IDs do not
  linger. `pending` and `failed` rows are never pruned.
- Keep consumers idempotent and safe to replay after partial success.
- **Trace propagation:** `JobEvent.TraceContext` carries W3C trace context
  (`traceparent`/`baggage`, never secret content) injected by
  `OutboxStore.EnqueueTx` while the enqueuing span is still active and restored
  by `ContextWithTrace` so `worker.Process` continues the producer's trace. It
  is omitted when tracing is disabled and rides the JSON payload rather than
  NATS headers.
