# Usage

End-to-end guide: publish the image, start a KWOK cluster wired to the mock
metrics server, and control the metrics `kubectl top` reports.

## 1. Publish the image (once)

```bash
docker login                       # as rangoo94
scripts/publish-image.sh           # -> rangoo94/kwok-metrics-server-mock:latest
scripts/publish-image.sh rangoo94/kwok-metrics-server-mock v0.1.0   # custom tag
```

Builds `linux/amd64,linux/arm64` by default and pushes one combined manifest
(via `docker buildx --push`). Override with `PLATFORMS=linux/amd64` etc.

## 2. Start a KWOK cluster with the mock

```bash
# From the published image (no local build needed):
IMAGE=rangoo94/kwok-metrics-server-mock:latest scripts/create-cluster.sh my-cluster

# Or build from this repo:
scripts/create-cluster.sh my-cluster
```

The script creates the kwok cluster (docker runtime), runs the mock container
on the cluster network, registers it as the `v1beta1.metrics.k8s.io`
APIService and waits until it is Available. The admin API is published on
`127.0.0.1:18080` (change with `ADMIN_PORT`).

Create a fake node and pod so there is something to look at:

```bash
kubectl --context kwok-my-cluster apply -f deploy/node.yaml   # node-1
kubectl --context kwok-my-cluster apply -f deploy/pod.yaml    # test-pod on node-1
```

Any pod works as long as it tolerates the `kwok.x-k8s.io/node` taint and sets
`nodeName` (see `deploy/pod.yaml`).

## 3. Update metrics

Changes are visible on the next `kubectl top` call — no scrape delay.

```bash
# Set metrics for one pod
curl -X PUT http://localhost:18080/api/v1/pods/default/test-pod \
  -d '{"cpu":"250m","memory":"128Mi","nodeName":"node-1"}'

# Per-container breakdown (containers win over top-level cpu/memory)
curl -X PUT http://localhost:18080/api/v1/pods/default/test-pod \
  -d '{"nodeName":"node-1","containers":[
        {"name":"app","cpu":"200m","memory":"96Mi"},
        {"name":"sidecar","cpu":"50m","memory":"32Mi"}]}'

# Bulk replace ALL pod metrics
curl -X PUT http://localhost:18080/api/v1/pods \
  -d '[{"namespace":"default","name":"test-pod","cpu":"100m","memory":"64Mi","nodeName":"node-1"},
       {"namespace":"default","name":"other-pod","cpu":"50m","memory":"32Mi","nodeName":"node-1"}]'

# Delete one / clear all / dump current state
curl -X DELETE http://localhost:18080/api/v1/pods/default/test-pod
curl -X DELETE http://localhost:18080/api/v1/pods
curl http://localhost:18080/api/v1/pods
```

## 4. Read metrics

```bash
kubectl --context kwok-my-cluster top pod            # pod values as set above
kubectl --context kwok-my-cluster top node           # sum of pod usage per nodeName
```

Pods without metrics set are absent from the output, like a real
metrics-server before its first scrape. Node metrics exist only for nodes
referenced by some pod's `nodeName`.

## 5. Teardown

```bash
scripts/delete-cluster.sh my-cluster
```
