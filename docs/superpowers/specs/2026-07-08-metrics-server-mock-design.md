# Mock Metrics Server for KWOK — Design

Date: 2026-07-08

## Problem

KWOK's built-in metrics mocking emulates kubelet `/metrics/resource` endpoints driven
by pod annotations, and a real metrics-server scrapes them. That means annotation
plumbing plus a scrape-interval delay before values show up. We want instant,
programmatic control of the values `kubectl top` (and any `metrics.k8s.io` consumer)
sees.

## Solution

A standalone Go server that implements the `metrics.k8s.io/v1beta1` REST API itself,
registered in a kwokctl (docker runtime) cluster as an aggregated `APIService`. No
metrics-server, no scraping. A separate plain-HTTP admin API mutates an in-memory
store; the next metrics API read reflects it immediately.

Pods are the source of truth. Node metrics are derived: usage summed over pods
grouped by `nodeName`. Pods with no metrics set are absent from responses — same as
real metrics-server before its first scrape.

## Components

### `internal/store`

Thread-safe in-memory store keyed by `namespace/name`. Per pod: list of containers
(name, CPU quantity, memory quantity), optional `nodeName`, timestamp of last update.
Operations: set one, bulk replace all, delete one, clear, get, list, list-nodes
(derived aggregation).

### `internal/metricsapi` — HTTPS :8443

Serves exactly what the kube-aggregator forwards:

- `GET /apis/metrics.k8s.io/v1beta1` — `APIResourceList` discovery (pods, nodes)
- `GET /apis/metrics.k8s.io/v1beta1/pods` — all pods
- `GET /apis/metrics.k8s.io/v1beta1/namespaces/{ns}/pods` — namespace list
- `GET /apis/metrics.k8s.io/v1beta1/namespaces/{ns}/pods/{name}` — single pod
- `GET /apis/metrics.k8s.io/v1beta1/nodes` and `/nodes/{name}` — derived node metrics
- `GET /readyz`, `GET /livez` — 200

Response types come from `k8s.io/metrics/pkg/apis/metrics/v1beta1` and quantities
from `k8s.io/apimachinery` (`resource.Quantity`), so the wire format matches what
kubectl/HPA expect byte-for-byte. Label/field selectors are ignored (the store has no
labels). Unknown pod/node → standard Kubernetes `Status` NotFound JSON.

TLS: self-signed cert generated at startup (in-process, no openssl dependency). The
`APIService` uses `insecureSkipTLSVerify: true`.

### `internal/adminapi` — HTTP :8080

- `PUT /api/v1/pods/{ns}/{name}` — set one pod:
  `{"cpu":"100m","memory":"64Mi","nodeName":"node-1","containers":[{"name":"app","cpu":"80m","memory":"48Mi"}]}`
  — `containers` optional; when omitted, a single container named after the pod is
  synthesized from top-level `cpu`/`memory`. When `containers` is present it wins and
  top-level `cpu`/`memory` are ignored.
- `PUT /api/v1/pods` — bulk replace the entire store with the given array of
  `{namespace, name, cpu, memory, nodeName, containers}` objects
- `DELETE /api/v1/pods/{ns}/{name}` — remove one
- `DELETE /api/v1/pods` — clear all
- `GET /api/v1/pods` — dump current store (for debugging/tests)

Errors: malformed quantities or JSON → 400 with a message naming the offending field.
Unknown pod on DELETE → 404.

## Deployment

- `Dockerfile` — multi-stage (golang builder → distroless/static), single binary.
- `scripts/create-cluster.sh <cluster-name>`:
  1. `kwokctl create cluster --name <n> --runtime docker`
  2. Build mock image, run container attached to the `kwok-<n>` docker network
  3. `docker inspect` the container IP
  4. `kubectl apply`: namespace-less wiring — `Service` (no selector, port 443 →
     targetPort 8443) in `kube-system`, manual `Endpoints` with the container IP,
     `APIService v1beta1.metrics.k8s.io` pointing at the Service with
     `insecureSkipTLSVerify: true`
  5. Wait until the APIService reports `Available`
  Admin port 8080 is published to the host for test/manual access.
- `scripts/delete-cluster.sh <cluster-name>` — remove container + `kwokctl delete cluster`.

## Testing

- **Unit** (`go test ./...`): store set/replace/delete/aggregation, node derivation
  math, quantity parsing errors, both HTTP APIs via `httptest` (metrics API responses
  decoded with the real `v1beta1` types).
- **Integration** (`go test -tags integration ./test/integration`, script wrapper in
  `scripts/integration-test.sh`):
  1. Create cluster via `create-cluster.sh`
  2. Create a fake node + fake pod (scheduled to it) via kubectl
  3. `PUT` metrics via admin API on the published host port
  4. Poll `kubectl top pod` until output appears (bounded retries — only APIService
     availability propagation, no scrape delay), assert exact CPU/memory values
  5. Bulk replace, assert `kubectl top` reflects new values; assert
     `kubectl top nodes` shows the derived sum; delete pod metrics, assert it
     disappears from output
  6. Tear down (also on failure)

## Out of Scope

- Label/field selector filtering
- Auth on either API (mock runs on a private docker network)
- Watching the kube API (no pod existence validation, no default metrics)
- Windows/podman kwokctl runtimes
