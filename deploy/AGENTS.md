---
type: Agent Guide
title: deploy Guide
description: Generic k3s manifests, multi-replica rollout rules, opt-in monitoring, resource budgets, and public-safe deployment boundaries.
tags: [agent-guide, deploy, k3s]
---

# `deploy/` Guide

Generic k3s-compatible Kubernetes manifests for self-hosting Flick.

## Runtime Resources (`deploy/base/kustomization.yaml`)

- **Core workloads:** `Deployment/flick-web`, `Deployment/flick-api`,
  `Deployment/flick-worker`, `Service/flick-web`, and `Service/flick-api`.
- **Metrics services:** `Service/flick-worker-metrics` (`deploy/base/worker.yaml`,
  ClusterIP port `9091`, bearer-guarded `/metrics`), plus headless twins
  `Service/flick-api-headless` (`deploy/base/api.yaml`, port `8080`) and
  `Service/flick-worker-metrics-headless` (`deploy/base/worker.yaml`, port
  `9091`) so `deploy/base/monitoring/vmsingle.yaml` discovers every replica via
  `dns_sd_configs`.
- **NATS JetStream (`deploy/base/nats.yaml`):** `StatefulSet/nats` with file
  storage, `Service/nats` for clients, and governing `Service/nats-headless`.
- **PostgreSQL 17 (`deploy/base/postgres.yaml`):** `Deployment/postgres`,
  `Service/postgres`, `ConfigMap/postgres-init`, and `NetworkPolicy/postgres`.
  Holds `flick_api` and `flick_worker` databases under separate roles; only
  `flick-api` and `flick-worker` pods can reach port `5432`.
- **Valkey (`deploy/base/valkey.yaml`):** `Deployment/valkey`, `Service/valkey`,
  and `NetworkPolicy/valkey`. Runs memory-only (`--save "" --appendonly no`,
  enforced by `scripts/ci/repo-structure.sh`) and accepts traffic from
  `flick-api` pods only.
- **API internal stream policy (`deploy/base/api.yaml`):**
  `NetworkPolicy/flick-api` restricts `FLICK_INTERNAL_HTTP_PORT` (`8081`) to
  other `flick-api` pods while leaving port `8080` open to ingress and metrics
  scraping.
- **Storage claims (`deploy/base/pvc.yaml`):** `PersistentVolumeClaim/postgres-data`
  and `PersistentVolumeClaim/nats-data`. `flick-api` and `flick-worker` mount no
  data volumes (`scripts/ci/repo-structure.sh` rejects `flick-api-data` or
  `flick-worker-data` claims).
- **Config and secrets:** `ConfigMap/flick-config`, `Secret/flick-secrets`
  (internal token, metrics token, Valkey key salt), `Secret/flick-db-api` and
  `Secret/flick-db-worker` (one role password each; `deploy/base/api.yaml` and
  `deploy/base/worker.yaml` assemble `FLICK_DATABASE_URL` and `FLICK_WORKER_DATABASE_URL` from their own
  role secret only), and `Secret/flick-db-admin` (postgres superuser).
- **Ingress and Traefik:** `Ingress/flick` (`deploy/base/ingress.yaml`), plus
  `ServersTransport/flick-backends` and `Middleware/flick-retry`
  (`deploy/base/traefik.yaml`; `traefik.io/v1alpha1` CRDs bundled with k3s).
  Traefik opens a fresh connection per request to the `Service/flick-api` and
  `Service/flick-web` pods with a 2 s dial timeout and retries a request that
  never reached a pod on the other replica. The annotation
  `traefik.ingress.kubernetes.io/service.serverstransport` on both
  `Service/flick-api` and `Service/flick-web` and the annotation
  `traefik.ingress.kubernetes.io/router.middlewares` on `Ingress/flick`
  reference them as `flick-<name>@kubernetescrd`, so they assume namespace
  `flick`.

## Replicas and Rollout

In `deploy/base/api.yaml` and `deploy/base/web.yaml`, `flick-api` and
`flick-web` run 2 replicas with `RollingUpdate` (`maxSurge: 0`,
`maxUnavailable: 1`), a 5-second `preStop` sleep, and a soft
`topologySpreadConstraints` on `kubernetes.io/hostname`. `flick-api` also sets
`terminationGracePeriodSeconds: 60` and injects `FLICK_POD_IP` from the Downward
API (`status.podIP`). Base manifests stay node-agnostic; pin workloads to
specific nodes in a private overlay.

## Subdirectories

- `base/`: Public-safe generic k3s manifests with placeholder images and
  secrets.
- `base/monitoring/`: Opt-in observability stack (`kube-state-metrics`,
  `node-exporter`, VictoriaMetrics single, Loki, Alloy, Grafana). Apply
  separately with `kubectl apply -k deploy/base/monitoring` (excluded from
  `deploy/base/kustomization.yaml`). See `deploy/base/monitoring/README.md`.
- `k3d/`: Disposable local smoke-test overlay; must never contain production
  values.

## Rules and Operations Principles

- Never commit real secrets, kubeconfig, production bucket names, production
  domains, private overlays, or PVC/database dumps.
- Keep resource requests and limits aligned with
  `docs/architecture/deployment-target.md` (Initial Resource Budget); update
  that document whenever container `resources` in `deploy/base/` change.
- Keep the baseline deployable without a managed database.
- PostgreSQL and NATS JetStream require persistent volumes; Valkey must never
  mount one. Object payload retention must match the documented cleanup model
  in `docs/architecture/storage-model.md`.
- Verify S3-compatible object storage behavior (OCI Object Storage in
  S3-compatibility mode) against a real development bucket rather than relying
  solely on MinIO.
- Keep public manifests portable without embedding one deployment's tenancy,
  domain, bucket, or network assumptions.
