---
type: Contract
title: Worker Cleanup Internal API
description: Internal token-authenticated HTTP endpoints for inline payload cleanup and job-ID-fenced object reconciliation acknowledgements.
tags: [contract, internal-api, worker]
status: stable
---

# Worker Cleanup Internal API

Both endpoints are mounted in `internal/httpapi/router.go`, accept JSON, and
require `X-Flick-Internal-Token: <FLICK_INTERNAL_TOKEN>` (missing or invalid
tokens return `401`). `flick-worker` never writes to `flick_api` directly.

## Payload Cleanup

`POST /internal/secrets/{id}/cleanup` accepts:

```json
{"job_id":"<job-id>","reason":"consumed"}
```

Allowed reasons: `consumed`, `expired`, `orphan`, `manual`, and `retry`.

- Returns `200 {"id":"<id>","cleaned":true}` when an inline payload was
  deleted, or `cleaned:false` idempotently when already absent.
- Never extends management authority or erases an unexpired terminal management
  outcome.

## Terminal Object Acknowledgement

`POST /internal/object-reconciliation/ack`
(`internal/httpapi/secrets.go:acknowledgeObjectCleanup`) accepts a JSON body
capped at 64 KiB with exact fields:

```json
{"backend":"oci","job_id":"<job-id>","object_key":"managed/secrets/<opaque-id>"}
```

- **`backend`:** Required configured backend name from `FLICK_STORAGE_BACKENDS`
  (copied from the job event by `internal/worker/cleanup.go:AcknowledgeObjectCleanup`).
  An absent or empty `backend` returns `400`
  (`internal/secrets/reconciliation.go:AcknowledgeObjectCleanup`,
  `internal/requests/cleanup.go:AcknowledgeObjectCleanup`). The API does not
  check the value against its configured names; an unknown backend matches no
  claim and returns the same `204` as a missing claim.
- **Validation:** `job_id` must be nonblank, and `object_key` must sit under
  `managed/secrets/` or `managed/requests/` with a nonempty suffix. Unknown
  fields, malformed JSON, or other namespaces return `400`. Database errors
  return `503`, never an acknowledgement.
- **Idempotent fencing:** Returns `204` with no body and deletes only the
  matching `(backend, object_key, job_id)` row in
  `object_reconciliation_pending_v2` (sender) or
  `request_reconciliation_pending_v2` (request). One namespace never clears the
  other, because the key prefix selects the owner. Missing claims, duplicate
  acks, and stale job IDs return `204` without clearing a newer claim for the
  key. The request never removes objects or alters delivery state.

### Worker Ordering and Upgrade Rules

- The worker calls this endpoint only after persisting its terminal receipt
  (`succeeded` or `dead`), including on redelivery of a terminal receipt, and
  before NATS Ack/Term.
- Ack failures retry without repeating `DELETE` or consuming the handler
  failure budget. Acknowledging a `dead` receipt releases the pending claim for
  a future scan; the dead letter stays a failure record, not proof of deletion.
- Upgrade all workers to acknowledge both `managed/secrets/` and
  `managed/requests/` before enabling the request scanner; an older worker that
  supports only the sender prefix can acknowledge sender keys while still
  dropping request cleanup deliveries without acknowledging them to the API.
  During worker-first rollout, an older API can return `400` for the new prefix
  (or `404` for the endpoint) and the worker retains the delivery for retry.
  Never roll workers back to a version missing either active namespace while
  reconciliation jobs or claims can exist.
