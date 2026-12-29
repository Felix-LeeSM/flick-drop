---
type: Reference
title: Monitoring Stack (Opt-In)
description: Lightweight k3s monitoring add-ons (kube-state-metrics, node-exporter, VictoriaMetrics, Loki, Alloy, alloy-cadvisor, Grafana), log privacy, and dashboard layout.
tags: [reference, monitoring, k3s, grafana, loki]
status: stable
---

# Monitoring Stack (Opt-In)

This directory contains lightweight, opt-in observability add-ons for the Flick
cluster. They are not included in `deploy/base/kustomization.yaml` and must be
applied separately after `deploy/base`.

**Upgrading an existing installation?** Check the Grafana data volume before
applying any manifests. If it uses `emptyDir`, [migrate the live database
first](#grafana-persistence-and-upgrades). Replacing that pod removes its data.

## kube-state-metrics (Pod Status)

Exposes pod and node status metrics in Prometheus text format without polling
`kubectl` or installing `metrics-server`.

The deployment is scoped to `--resources=pods,nodes`, keeping RBAC read-only on
two resource kinds and memory usage small (32Mi request, 96Mi limit; ~42Mi RSS
measured).

### Apply

Ensure the `flick` namespace already exists (`deploy/base` applied first):

```sh
kubectl apply -k deploy/base/monitoring
kubectl -n flick rollout status deploy/kube-state-metrics
```

### Inspect

```sh
kubectl -n flick port-forward service/kube-state-metrics 18080:8080
curl -fsS http://127.0.0.1:18080/metrics | grep -E '^kube_pod_(status_phase|status_ready|container_status_restarts_total)'
```

Key series:

- `kube_pod_status_phase`: Pending, Running, Succeeded, Failed, or Unknown.
- `kube_pod_container_status_restarts_total`: Restart count per container.
- `kube_pod_status_ready`: Readiness condition per pod.
- `kube_pod_status_reason`: Eviction, OOMKilled, or NodeLost reason.

### Node placement on constrained clusters

Base manifests stay node-agnostic. On a small cluster with a tight control-plane
node, pin this Deployment to a worker node from a private overlay rather than
editing the base:

```yaml
# overlay patch
apiVersion: apps/v1
kind: Deployment
metadata:
  name: kube-state-metrics
spec:
  template:
    spec:
      nodeSelector:
        kubernetes.io/hostname: <worker-node>
```

## node-exporter (Host Metrics)

Runs as a DaemonSet (one pod per node, including the control plane via a blanket
toleration) exposing host CPU, memory, filesystem, disk, and network metrics on
`:9100`.

It mounts host `/proc`, `/sys`, and `/` read-only (`--path.*`) so metrics
reflect the host rather than the pod sandbox. Running on the pod overlay network
(not `hostNetwork`) keeps scraping working across nodes even when the host
firewall blocks node-IP `:9100`. It requires no Kubernetes API access or RBAC
(16Mi request, 48Mi limit per node; ~3-14Mi RSS measured).

### Inspect

Because the Service is headless, port-forward to the DaemonSet directly:

```sh
kubectl -n flick port-forward ds/node-exporter 19100:9100
curl -fsS http://127.0.0.1:19100/metrics | grep -E '^node_(cpu_seconds_total|memory_MemAvailable_bytes|filesystem_avail_bytes)'
```

Key series:

- `node_cpu_seconds_total`: Per-CPU time by mode (take `rate()` for utilization).
- `node_memory_MemAvailable_bytes` and `node_memory_MemTotal_bytes`.
- `node_filesystem_avail_bytes`: Free space per mount.
- `node_load1`: 1-minute load average.

## VictoriaMetrics Single (Storage and Queries)

VictoriaMetrics single-node (`vmsingle`) scrapes the five targets defined in
`ConfigMap/vmsingle-scrape` (`vmsingle.yaml`), stores series on a PVC, and
serves the query API and `vmui` on `:8428`.

It replaces full Prometheus on ~1 GiB nodes (128Mi request, 384Mi limit,
`--memory.allowedPercent=70`, 14-day retention). Per-container cAdvisor series
arrive separately via remote write from `alloy-cadvisor` to `/api/v1/write`;
the `nodes/metrics` RBAC belongs to `alloy-cadvisor`.

`vmsingle` uses static and `dns_sd` scraping instead of Kubernetes service
discovery, so it needs no Kubernetes API access and no RBAC. Its targets:

- `vmsingle` (`127.0.0.1:8428`): Internal metrics.
- `flick-api` (`flick-api-headless.flick.svc.cluster.local:8080/metrics`):
  Bearer-authenticated using `FLICK_METRICS_TOKEN` from `flick-secrets`. Each
  replica is scraped individually, so counters use `sum()` across replicas while
  database-backed cluster gauges (`flick_active_uploads`,
  `flick_outbox_pending`, `flick_storage_bytes_used`) use `max()`.
- `flick-worker` (`flick-worker-metrics-headless.flick.svc.cluster.local:9091/metrics`):
  Worker's dedicated metrics listener (`Service/flick-worker-metrics-headless` in
  `deploy/base/worker.yaml`), guarded by the same `FLICK_METRICS_TOKEN`.
- `kube-state-metrics:8080`: ClusterIP Service DNS.
- `node-exporter`: Headless Service A record (`node-exporter.flick.svc.cluster.local`,
  assuming the `flick` namespace) returns every pod IP on the overlay network.

### Token setup

`flick-api` and `flick-worker` scrapes send
`Authorization: Bearer <flick-secrets/FLICK_METRICS_TOKEN>`. With the base
placeholder (`replace-me-before-use`), both return `401` and stay down. Set the
real `FLICK_METRICS_TOKEN` in the private overlay to match the API value, with
no trailing newline (`printf %s "$token"`, not `echo`), because the API compares
the raw token byte-for-byte.

The `vmsingle`, `kube-state-metrics`, and `node-exporter` targets are
unauthenticated.

### Apply and inspect

```sh
kubectl apply -k deploy/base/monitoring
kubectl -n flick rollout status deploy/vmsingle

kubectl -n flick port-forward service/vmsingle 18428:8428
# vmui dashboard:
open http://127.0.0.1:18428/vmui
# scrape target health (every target should report up=1):
curl -fsS 'http://127.0.0.1:18428/api/v1/query?query=up' | jq '.data.result[] | {job:.metric.job, up:.value[1]}'
```

### Node placement and PVC pinning

Pin `vmsingle` to a worker node in a private overlay using `nodeSelector`.
Because `vmsingle` owns a `ReadWriteOnce` PVC (`vmsingle-data`) on the default
`local-path` StorageClass, the PV binds to the node where the pod first
schedules. Keep the overlay `nodeSelector` on that same node; rescheduling onto
a different node mounts an empty volume and loses history unless you migrate the
PV (see [backup and restore](../../../docs/runbook/backup-restore.md)).

## Metrics Authentication

`kube-state-metrics` and `node-exporter` expose only cluster object metadata and
host stats, so their `/metrics` endpoints are unauthenticated. `flick-api`
`/metrics` and `flick-worker`'s ClusterIP-only `flick-worker-metrics` listener
(`deploy/base/worker.yaml`) both require `FLICK_METRICS_TOKEN`, which `vmsingle`
mounts from `flick-secrets`.

## Loki (Access-Log Storage)

Single-binary Loki stores container logs tailed by Alloy on a 5 GiB filesystem
PVC with 7-day retention enforced by the compactor (`retention_period: 168h`,
`retention_enabled: true`). Do not remove the retention flags or the PVC will
grow without bound.

Keep the root filesystem read-only and mount the 256 MiB disk-backed
`emptyDir` at `/tmp`. The retention sweeper creates temporary marker views
there. Repeated `failed to process marks` warnings require checking that
mount and available disk space. Never clear marker files by hand.

Loki requests 100m CPU and 256 MiB memory, with limits of 500m and 768 MiB.
The Go heap and runtime have a soft 600 MiB budget. The querier runs at most
two concurrent tasks, with parallelism capped at two and a 45-second timeout.
The startup probe allows ten minutes for recovery. After startup, six
consecutive failed `/ready` checks at 30-second intervals trigger a restart.
Readiness removes unhealthy pods from the service sooner.

Loki is ClusterIP-only. Inspect directly with:

```sh
kubectl -n flick port-forward service/loki 13100:3100
curl -fsS 'http://127.0.0.1:13100/loki/api/v1/query_range' \
  --data-urlencode 'query=sum by (DownstreamStatus) (rate({namespace="kube-system", app="traefik"} | json [5m]))'
```

### Loki alerts

`vmsingle.yaml` scrapes the Loki service every 30 seconds. Grafana evaluates
`grafana-alerts.yaml` every minute against VictoriaMetrics, so evaluation
does not need the Loki query API. Check **Alerting → Alert rules → Flick**.

| Signal | When the rule fires |
| --- | --- |
| Unreachable service or absent scrape | 2 minutes |
| Working set above 85% of the container limit | 5 minutes |
| Container restart | Any increase in 10 minutes |
| Compactor stalled | Last retention success or startup over 45 minutes ago for 10 minutes |
| Sweeper stalled | Eligible markers remain with no deletions in 15 minutes for another 15 minutes |

Missing data and evaluation errors enter the alerting state. For off-cluster
delivery, provision a contact point and notification policy in the private
overlay or monitor Grafana's alert state externally. Keep destinations and
credentials outside this repository. Monitor Grafana itself independently.

After changing scrape configuration, wait for the ConfigMap volume to
refresh and POST to `/-/reload` on the private VictoriaMetrics service.
Check `up{job="loki"}` after two scrape intervals. Restart Grafana after
changes to provisioned alert rules and verify all five rules evaluate.

## Alloy (Log Shipper)

Runs as a DaemonSet tailing container logs through the Kubernetes API
(`loki.source.kubernetes` streams `pods/log` with no privileged container, no
root user, and no node filesystem mounts).

- **RBAC:** Its ClusterRole grants `pods` (`get`, `list`, `watch`) and
  `pods/log` (`get`). Without `pods/log`, discovery and probes stay green while
  every log stream returns `403`.
- **Node scoping:** A `spec.nodeName` field selector (from `NODE_NAME`) limits
  each replica to its own node so logs are stored once.
- **Namespace filter:** Keeps only the `flick` namespace, `cert-manager`
  (certificate renewal errors), and the `kube-system` Traefik pod using a single
  RE2-safe keep rule on `namespace/pod-name` (RE2 has no lookahead). All other
  namespaces are dropped before reading.
- **Traefik JSON format:** Dashboard queries expect Traefik access logs in JSON
  (`accessLog` with `format: json` in the ops overlay).

### Log privacy

Shipped logs carry no client IP address and no delivery ID (see
`docs/architecture/security-model.md`, Logs). Three layers enforce this:

- **Alloy (always on):** Every line passes through `loki.process "private"` in
  `alloy.yaml` before `loki.write`. Its `stage.replace` rules rewrite delivery
  IDs in `/s/`, `/m/`, `/r/`, `/api/secrets/`, `/api/requests/`, and
  `/internal/secrets/` paths and in `managed/secrets/` and `managed/requests/`
  object keys to `<id>`, and mask IPv4 and IPv6 addresses to `<ip>`. There is no
  flag to disable it.
- **flick-web nginx:** The `flick_private` `log_format` in `web/nginx.conf`
  records time, method, masked path, status, size, duration, and User-Agent
  while omitting client address, referrer, and query string. nginx error lines
  still include the client IP, which Alloy masks.
- **Traefik:** Configured in the operator's ops overlay to drop `ClientHost`,
  `ClientAddr`, `ClientPort`, and all request headers (live relay codes and
  tokens travel in `X-Flick-Pipe-*` headers). Traefik's `RequestPath` still
  contains the delivery ID, which Alloy masks. Other ingress controllers must
  apply equivalent field and header drops.

## alloy-cadvisor (Per-Container Usage)

`alloy-cadvisor.yaml` runs a second Alloy DaemonSet that scrapes each node's
kubelet `/metrics/cadvisor` endpoint and remote-writes two series to `vmsingle`:
`container_memory_working_set_bytes` and `container_cpu_usage_seconds_total`
(job `cadvisor`, with `container=""` rows and per-cgroup `id`/`name` labels
dropped).

- **Networking:** Uses `hostNetwork: true` because the node firewall drops
  pod-network traffic to kubelet port `10250`.
- **RBAC:** ClusterRole grants only `nodes/metrics` `get` (avoiding the
  API-server proxy path, which requires `nodes/proxy` and grants kubelet exec).
- **Debug listener and resources:** The Alloy HTTP server binds to
  `127.0.0.1:12346` so the debug UI is not exposed on the node IP; therefore the
  pod has no HTTP readiness probe. Requests are 10m CPU / 64Mi memory per node
  with a 160Mi limit (measured 39-96Mi right after start, leaving up to ~32Mi of
  startup peak above the request).

## Grafana (Admin Dashboards)

Grafana provisions three Korean-labeled dashboards (`grafana.yaml`) pinned to UTC
(`timezone: utc`).

### Usage, queue, and access dashboard (`usage.json`)

Titled `Flick 사용량·큐·접속`, with a six-hour default range, a selectable `버킷` variable (1분, 15분,
1시간, 1일 in UTC) and a `오늘(UTC 00:00부터)` shortcut:

- **Delivery counters:** `전달 생성 (${window:text})`, `열람 (${window:text})`,
  and `요청 링크 (${window:text})` from VictoriaMetrics.
- **State and capacity:** `저장된(암호화된) 바이트`, `진행 중인 대용량 업로드`,
  `실행 중인 프로세스`, and `파드 단계별 수(flick)`.
- **Queues:** `outbox 백로그(발행 대기)`, `outbox 발행, 분당`, and
  `worker 작업, 분당`.
- **Access logs (Loki)** include `상태코드별 요청, 분당(traefik 접속 로그)`
  and `최근 1시간 인기 경로` (by masked path pattern).

### Errors and failed requests dashboard (`errors.json`)

`Flick 에러·실패 요청` defaults to the last hour. Links between the usage and
error dashboards preserve the selected time range.

- Check `Loki 연결`, `Loki 메모리 사용률` and `Loki 삭제 대기 마커` before
  interpreting an empty log panel. These panels read VictoriaMetrics.
- `앱 에러, 분당` and `최근 에러 로그` show the rate and log lines for JSON
  records with `level=ERROR` in the Flick namespace.
- `실패한 요청 4xx/5xx, 분당(traefik)` groups failed requests by HTTP status.
  Browser console errors and direct browser uploads to object storage bypass
  Traefik and are outside these panels.

### Cluster dashboard (`cluster.json`)

Titled `Flick 클러스터: 노드와 파드`, with a `노드·네임스페이스·파드 읽는 법`
guide panel. Node names are derived dynamically by joining `node-exporter` pod
IPs to `kube_pod_info`.

- **Treemap (`어디에 무엇이 도나: 노드 > 네임스페이스 > 파드 > 컨테이너`):**
  Tile area reflects memory request (16MiB floor when unset), color shows
  container state, and hover text shows role, image, pod phase, namespace, and
  node.
- **Tables and timelines:** `노드` (free/total memory and disk with percentages,
  idle CPU, swap used), `네임스페이스`, `파드 상태 추이`, and `현재 파드`.
- **Host and container history:** `노드별 파드 수`, `단계별 파드 수`,
  `노드별 가용 메모리`, `노드별 스왑 사용량`, `노드별 루트 디스크 사용률`,
  `노드별 CPU 사용률`, plus cAdvisor graphs `컨테이너별 실제 메모리` (working
  set) and `컨테이너별 CPU 사용량`.

### Metric caveats

- **`다운된 노드`:** Counts nodes whose Ready condition is not true
  (`kube_node_status_condition`) and adds 1 when `kube-state-metrics` itself
  fails its scrape (`up{job="kube-state-metrics"} == 0`). If the node running
  the single `kube-state-metrics` replica dies, Ready series go stale, so `up=0`
  keeps the panel at 1 until the replica reschedules (~5 minutes with default
  eviction timeout). Failed `node-exporter` scrapes cannot substitute because
  the headless Service drops a dead node's NotReady pod from DNS (expected
  within about a minute from the node lifecycle defaults; not measured here),
  so the target vanishes instead of reporting `up=0`.
  During a `kube-state-metrics` restart or outage, the panel briefly reads 1 and
  cannot detect a second dead node until rescheduling completes.
- **Restart panels:** `컨테이너 재시작(최근 24시간)` and
  `1시간별 컨테이너 재시작` read high during the first 24 hours of a new series
  because VictoriaMetrics `increase()` counts from zero.

### Treemap plugin and provisioning

- **Plugin:** `GF_INSTALL_PLUGINS=marcusolsson-treemap-panel` downloads the
  Grafana Labs-signed plugin from `grafana.com` on every start. Because the
  image runs `bash -e`, an unreachable `grafana.com` crash-loops Grafana. The
  plugin ID is intentionally unpinned because `grafana.com` publishes no version
  history for it and a `@version` suffix returns `404: Plugin not found` and
  crash-loops the pod. The unpinned ID installs the catalog's latest
  version, which the dashboards are built against. Other panels do not depend
  on it.
- **Datasources, auth, and storage:** `vmsingle` and `loki` datasources are
  provisioned automatically. Anonymous access is disabled, and admin credentials
  come from the `grafana-admin` Secret (replace the base placeholder in the ops
  overlay before exposing ingress). Base ingress uses `grafana.localhost`; the
  ops overlay patches it to `grafana.<domain>` with cert-manager TLS.

### Grafana persistence and upgrades

The 1 GiB `grafana-data` claim holds SQLite under `/var/lib/grafana`, including
login sessions, user preferences and dashboards created in Grafana. Provisioned
dashboards and alerts remain file-managed. Plugins and scratch space use
separate temporary volumes. Keep one replica and the `Recreate` strategy so
two Grafana processes never write the same database. Expect a short outage
during replacement. Local storage pins the claim to its node.

**Before upgrading from an ephemeral data volume**, keep the existing pod
running. Applying the new Deployment first destroys the old database.

1. Create only the `grafana-data` claim and mount it on a temporary pod on
   the Grafana node. Confirm that the destination is empty and writable by
   UID 472. Preserve any existing encryption key configuration.
2. Pause user changes. Take a consistent SQLite online backup of the live
   `grafana.db` into private storage. Restore it to the claim with owner
   472:472 and mode 0600. Verify `PRAGMA integrity_check` and the expected
   account and preference records. Never commit or print the database.
3. Remove the temporary pod, keep the claim, then deploy Grafana. Check an
   existing login and a saved preference before and after a second rollout.
   Keep a protected backup independent of the node for disaster recovery.

The admin Secret seeds the initial account. For an existing database, rotate
the password in Grafana and update the operator-managed Secret to match.
