# metrics-server-mock

Mock `metrics.k8s.io/v1beta1` server for KWOK clusters. Replaces
metrics-server entirely: no pod annotations, no scrape delay. An HTTP admin
API mutates an in-memory store; `kubectl top` reflects changes immediately.

## Commands

- Unit tests: `go test ./...`
- Build: `go build ./cmd/metrics-server-mock`
- Create cluster + deploy mock: `scripts/create-cluster.sh <name>` (default `mock`, admin port via `ADMIN_PORT`, default 18080; `IMAGE=<registry image>` pulls instead of building locally)
- Tear down: `scripts/delete-cluster.sh <name>`
- Integration test (real kwok cluster, ~3-5 min): `scripts/integration-test.sh`
- Publish image to Docker Hub: `scripts/publish-image.sh [repo] [tag]` (default `rangoo94/kwok-metrics-server-mock:latest`; multi-arch amd64+arm64 combined manifest via buildx by default, override with `PLATFORMS`)

Full walkthrough (publish, start cluster, update metrics): `docs/USAGE.md`.

## Architecture

One binary, two listeners:
- HTTPS :8443 — `metrics.k8s.io/v1beta1` (discovery, pods, nodes). Registered
  in the cluster as an aggregated APIService (`insecureSkipTLSVerify: true`,
  self-signed in-memory cert).
- HTTP :8080 — admin API (`internal/adminapi`), no auth.

Wiring into kwok (see `scripts/create-cluster.sh`): selector-less Service +
manual Endpoints pointing at the mock container's IP on the `kwok-<cluster>`
docker network + APIService `v1beta1.metrics.k8s.io`. The create-cluster.sh passes
`--extra-args "kube-apiserver=enable-aggregator-routing=true"` to kwokctl because
kwok docker clusters have no kube-proxy, so the aggregator must dial Endpoint IPs
directly.

Node metrics are NOT stored — derived by summing pod usage per `nodeName`
(`internal/store`). Pods without metrics set are absent from responses, like
real metrics-server before first scrape. Label/field selectors are ignored.

## Admin API

- `PUT /api/v1/pods/{ns}/{name}` — `{"cpu":"100m","memory":"64Mi","nodeName":"node-1","containers":[...]}`.
  `containers` optional (single container named after the pod synthesized);
  when present it wins over top-level cpu/memory.
- `PUT /api/v1/pods` — bulk replace all (array of the above + `namespace`/`name` fields)
- `DELETE /api/v1/pods/{ns}/{name}`, `DELETE /api/v1/pods` (clear), `GET /api/v1/pods` (dump)

## Gotchas

- The Endpoints IP is the container's docker-network IP, captured at deploy
  time; recreating the mock container requires re-running the kubectl apply
  part of create-cluster.sh (or the whole script — it is idempotent).
- kwok docker clusters have no kube-proxy, so `create-cluster.sh` passes
  `--extra-args "kube-apiserver=enable-aggregator-routing=true"`; without it
  the APIService never becomes Available.
- Integration test uses fixed cluster name `msm-itest` and host port 18080;
  a leaked cluster (SIGKILL) is cleaned with `scripts/delete-cluster.sh msm-itest`.
- Fake pods must tolerate the `kwok.x-k8s.io/node` taint and set `nodeName`
  directly (no scheduler in the test flow) — see `deploy/pod.yaml`.
