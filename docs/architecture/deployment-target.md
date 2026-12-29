---
type: Architecture
title: Deployment Target
description: Generic k3s Kubernetes resources, Traefik retry/transport setup, initial OCI Always Free resource budgets, and multi-replica scaling boundaries.
tags: [architecture, deploy, k3s, resources]
status: stable
---

# Deployment Target

Flick targets small self-hosted Kubernetes clusters, including OCI Always
Free-sized environments, without requiring a managed database.

## Baseline Runtime

```text
flick-web      SvelteKit frontend (nginx)
flick-api      Go HTTP API
flick-worker   Go NATS worker
postgres       PostgreSQL 17, two logical databases (flick_api, flick_worker)
valkey         Valkey 8, non-persistent shared state
nats           NATS JetStream broker
```

Persistent data:

- PostgreSQL data volume (`flick_api` and `flick_worker` databases)
- NATS JetStream filestore
- S3-compatible object storage bucket for large ciphertext

Valkey persists nothing (`--save "" --appendonly no`, `security-model.md`).
`flick-api` and `flick-worker` mount no local volumes so `flick-api` can scale
horizontally.

## Kubernetes Resources

Generic base manifests (`deploy/base/kustomization.yaml`):

```text
Namespace/flick
Deployment/flick-web, Deployment/flick-api, Deployment/flick-worker
Deployment/postgres, Deployment/valkey
StatefulSet/nats
ConfigMap/flick-config, ConfigMap/postgres-init
Service/flick-web, Service/flick-api, Service/flick-api-headless
Service/flick-worker-metrics, Service/flick-worker-metrics-headless
Service/postgres, Service/valkey, Service/nats, Service/nats-headless
PersistentVolumeClaim/postgres-data, PersistentVolumeClaim/nats-data
Secret/flick-secrets, Secret/flick-db-api, Secret/flick-db-worker, Secret/flick-db-admin
NetworkPolicy/flick-api, NetworkPolicy/postgres, NetworkPolicy/valkey
Ingress/flick
ServersTransport/flick-backends, Middleware/flick-retry
```

Key wiring details:

- **Metrics and discovery:** `Service/flick-worker-metrics`
  (`deploy/base/worker.yaml`) exposes the worker's bearer-guarded `/metrics`
  listener on port `9091`. Headless twins `Service/flick-api-headless` and
  `Service/flick-worker-metrics-headless` back VictoriaMetrics `dns_sd_configs`
  scraping (`deploy/base/monitoring/vmsingle.yaml`). `Service/nats-headless`
  governs `StatefulSet/nats` while clients connect via `Service/nats`.
- **Database credentials:** `Secret/flick-db-api` and `Secret/flick-db-worker`
  each hold one role password. `deploy/base/api.yaml` builds
  `FLICK_DATABASE_URL` and `deploy/base/worker.yaml` builds
  `FLICK_WORKER_DATABASE_URL` from their own role secret only.
  `Secret/flick-db-admin` holds the postgres superuser password (unused by Flick
  workloads). `ConfigMap/postgres-init` creates both roles and databases on an
  empty `postgres-data` volume.
- **Network policies:** Restrict PostgreSQL to `flick-api` and `flick-worker`,
  Valkey to `flick-api`, and `flick-api`'s live-transfer stream port
  (`FLICK_INTERNAL_HTTP_PORT`) to other `flick-api` pods.
- **Traefik dead-node resilience (`deploy/base/traefik.yaml`):** When a node
  dies, its pods remain in Service endpoints for ~50 seconds until Kubernetes
  marks the node `NotReady`, dropping packets silently. Without these settings,
  Traefik kept sending every other request there, and each one hung on a reused
  keep-alive connection until the client gave up.
  `ServersTransport/flick-backends` opens a fresh backend connection per
  request (~1 ms in-cluster) with a 2-second dial timeout, and
  `Middleware/flick-retry` retries up to 3 attempts (under concurrent traffic
  the round-robin can hand a retry to the dead pod again). Traefik retries only
  a request whose headers never reached a pod, so a `POST`, an open-once
  request, or a streaming live-transfer body is never sent twice. The retry
  middleware sets no `status`, so Traefik does not buffer request bodies
  either. In the 2026-11-18 failure drill (`k3s-killall.sh` on the node holding
  one replica of each, a sequential 0.5 s probe on `GET /api/config`), every
  probe during the outage returned 200, and probes that first picked the dead
  pod took about 2.3 s instead of failing. Requests already in flight on the dead
  node still fail. `scripts/ci/k3d-smoke.sh` waits for Traefik CRDs before
  applying `deploy/k3d`, because k3s installs them in a job that finishes after
  `k3d cluster create --wait` returns.
- **Opt-in monitoring:** `deploy/base/monitoring/` is excluded from
  `deploy/base/kustomization.yaml` and applied separately via
  `kubectl apply -k deploy/base/monitoring`. It adds `kube-state-metrics`,
  `node-exporter`, VictoriaMetrics single (`vmsingle`), Loki, two Alloy
  DaemonSets (`alloy` for logs, `alloy-cadvisor` for container usage), and
  Grafana with its own `Ingress/grafana`. Grafana uses one SQLite writer,
  a 1 GiB `grafana-data` PVC and `Recreate` rollouts. Migrate existing ephemeral
  data before applying the Deployment. Components, scrape targets, and
  resource requests are documented in `deploy/base/monitoring/README.md`.

## Initial Resource Budget

Verify these starting budgets against real traffic with `kubectl top`, restart
counts, and upload/download smoke tests:

```text
flick-web:
  request: 32Mi memory, 10m cpu
  limit:   128Mi memory, 100m cpu

flick-api:
  request: 64Mi memory, 25m cpu
  limit:   256Mi memory, 250m cpu
  /tmp:    600Mi emptyDir on node disk (two request finalize spools)

flick-worker:
  request: 64Mi memory, 25m cpu
  limit:   256Mi memory, 250m cpu

postgres:
  request: 128Mi memory, 50m cpu
  limit:   512Mi memory, 500m cpu

valkey:
  request: 16Mi memory, 10m cpu
  limit:   128Mi memory, 250m cpu

nats:
  request: 64Mi memory, 25m cpu
  limit:   256Mi memory, 250m cpu

loki (opt-in monitoring):
  request: 256Mi memory, 100m cpu
  limit:   768Mi memory, 500m cpu
  /tmp:    256Mi emptyDir on node disk for retention marker processing
```

### Rollout and Placement

In `deploy/base/api.yaml` and `deploy/base/web.yaml`, `flick-api` and
`flick-web` use `RollingUpdate` (`maxSurge: 0`, `maxUnavailable: 1`) so a
rollout never runs more pods than the replica count (no surge pod needs spare
memory), plus a 5-second `preStop` sleep and soft `topologySpreadConstraints`
on `kubernetes.io/hostname` (spreading across nodes when available while still
scheduling on single-node clusters). `flick-api` sets
`terminationGracePeriodSeconds: 60` for live-transfer draining
(`cmd/flick-api/main.go:shutdownTimeout`, 50 seconds).

Base manifests stay node-agnostic; pin workloads in a private overlay. As a
reference layout, the public demo overlay places the data tier (`postgres`,
`valkey`, `nats`), `flick-worker`, `loki`, and one `flick-api` + `flick-web`
replica on its larger Osaka arm64 node (~5.9 GiB), and the second `flick-api` +
`flick-web` replica on its smaller Osaka amd64 node (~952 MiB). It keeps these
workloads off its Korea-region nodes, because cross-region RTT to the Osaka
Postgres/NATS/S3 tier would tax every request. `loki` sits on the larger node
to free memory on the smaller one.

## Free Tier Notes

One PostgreSQL 17 pod on a persistent volume avoids managed-database costs, and
multiple S3-compatible backends (`FLICK_STORAGE_BACKENDS=oci,r2`) can run in
parallel to pool provider free tiers (`storage-model.md`, `env-contract.md`).
Valkey runs memory-only and adds no storage cost. Always verify current tenancy
quotas, object storage limits, request limits, and block volume capacity—plus
the corresponding free-tier limits for every other configured backend—before
production deployment.

## Scaling Boundaries

Default replica counts:

```text
flick-web: 2
flick-api: 2
flick-worker: 1
postgres: 1
valkey: 1
nats: 1
```

`flick-web` and `flick-api` scale horizontally because neither holds
process-local durable state, and `maxSurge: 0` avoids transient double
scheduling on tight nodes. Scaling beyond these defaults requires review:

- A third `flick-api` replica requires checking node memory headroom and
  `maxSurge`/placement rules.
- Additional `flick-worker` replicas require verifying job receipt idempotency
  and NATS durable consumer behavior; one worker collocated with the data tier
  is the baseline.
- PostgreSQL HA (Patroni or similar), Valkey Sentinel/Cluster, and NATS
  clustering are out of scope for the OCI Always Free memory budget.
