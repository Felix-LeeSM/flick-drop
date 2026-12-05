---
type: Agent Guide
title: internal/storage Guide
description: S3-compatible object storage adapter, presigned PUT and OCI CORS constraints, named-backend registry, and reconciliation listing rules.
tags: [agent-guide, go, storage, s3]
---

# `internal/storage/` Guide

Owns S3-compatible object storage for large secret payloads (small payloads stay
in inline `bytea` rows in `internal/secrets`).

## Directory Structure

- `client.go`: S3 client construction.
- `presigned.go`: Presigned PUT signing.
- `object.go`: Object PUT, HEAD, GET, and DELETE wrappers.
- `list.go`: Prefix listing.
- `registry.go`: Named-backend registry and placement selection.
- Do not add generic `blob`, `file`, or `utils` directories without a clear
  ownership boundary.

## Rules

- **Ciphertext only:** Storage adapters handle ciphertext and safe metadata
  only, never plaintext or keys.
- **Presigned PUT sizing:** `presigned.go:Client.PresignPUT` uses AWS SDK v2
  `s3.NewPresignClient(...).PresignPutObject` with `ContentLength` set so the
  signature pins the exact reserved size and the bucket rejects mismatched
  bodies. Clients must echo `client.go:UploadInstruction.Headers` verbatim.
  Presigned POST is not used because Oracle's S3 Compatibility API does not
  implement POST Object.
- **OCI CORS constraint:** OCI Object Storage rejects bucket CORS rules
  (`PutBucketCors` returns `MalformedXML`) and responds to preflights with its
  default `Access-Control-Allow-Origin: *`. Signed headers must remain strictly
  `content-length;host` (both set by the browser; `Content-Length` is a
  forbidden header derived by `fetch()`). Adding any non-safelisted signed
  header breaks preflight `Access-Control-Request-Headers`. Regression anchor:
  `presigned_test.go:TestPresignPUTSignatureCoversSize`.
- **Integration verification:** Verify S3-compatible behavior against a real
  MinIO bucket (`minio_integration_test.go`, build tag `integration`;
  `TestMinIORejectsOversized` verifies bucket-side `Content-Length` enforcement).
- **Named-backend registry:** `registry.go:Registry` holds operator-named
  backends from `FLICK_STORAGE_BACKENDS`
  (`internal/config/config.go:loadStorageBackends`). Names must match
  `registry.go:ValidBackendName` (`^[a-z][a-z0-9]{0,15}$`) and cannot equal
  `sqlite_blob`. `registry.go:NewRegistry` rejects duplicate names and requires
  a positive `MaxTotalBytes` on every backend when multiple backends are
  configured.
- **Backend lookup (`registry.go:Registry.For`):** Resolves a row's
  `storage_backend` value and errors on unknown or empty names so reads and
  deletes never silently hit the wrong bucket.
- **Weighted placement (`registry.go:Registry.Choose`):** Selects randomly among
  backends that can fit the object, weighted by remaining headroom
  (`MaxTotalBytes` minus `internal/db/storage_usage.go:StorageObjectBytes`;
  `MaxTotalBytes == 0` means unlimited and is allowed only for a single
  backend). No backend is primary. Returns `""` when full (callers map this to
  `storage_full`). Tests inject randomness via `registry.go:chooseWith`.
- **Auth:** Uses a static key pair (MinIO in dev, OCI Customer Secret Key in
  prod). Instance principal is deferred because the AWS SDK does not speak it
  directly.
- **Idempotent deletes:** Missing objects on `DELETE` are not errors.
- **Prefix listing (`list.go:Client.List`):** Uses `ListObjectsV2` for bounded
  pages. `ErrInvalidCursor` lets the API reaper restart a persisted pass.
  Listing errors must never expose private endpoint URLs.
- **Verified streaming PUT (`object.go:Client.PutStream`):** Spools request
  finalize's stream to a temporary file so the SDK signs a seekable body,
  running its `verify` callback before the PUT so invalid bytes are never
  written. Request finalize must never `COPY` a mutable staging object; the
  bytes hashed must be the bytes written.
