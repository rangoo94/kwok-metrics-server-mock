# metrics-server-mock

Mock `metrics.k8s.io/v1beta1` server for KWOK clusters. Unlike the
annotation-driven, scrape-delayed built-in metrics path, this replaces
metrics-server entirely: an HTTP admin API mutates an in-memory store;
`kubectl top` reflects changes immediately.

## Quickstart

```bash
# Create cluster + deploy mock (IMAGE=rangoo94/kwok-metrics-server-mock:latest
# to pull the published image instead of building locally)
scripts/create-cluster.sh my-cluster

# Optional: create a fake node first: kubectl --context kwok-my-cluster apply -f deploy/node.yaml
curl -X PUT http://localhost:18080/api/v1/pods/default/nginx \
  -d '{"cpu":"100m","memory":"64Mi","nodeName":"node-1"}' \
  -H 'Content-Type: application/json'

# View metrics
kubectl --context kwok-my-cluster top pod
```

## Admin API

| Method | Endpoint | Purpose |
|--------|----------|---------|
| `PUT` | `/api/v1/pods/{ns}/{name}` | Set metrics for one pod |
| `PUT` | `/api/v1/pods` | Bulk replace all pods (array of above + `namespace`/`name` fields) |
| `DELETE` | `/api/v1/pods/{ns}/{name}` | Delete one pod's metrics |
| `DELETE` | `/api/v1/pods` | Clear all metrics |
| `GET` | `/api/v1/pods` | Dump all pod metrics |

Pod payload: `{"cpu":"100m","memory":"64Mi","nodeName":"node-1"}` or with
containers: `{"nodeName":"node-1","containers":[{"name":"c1","cpu":"50m","memory":"32Mi"},...]}`.

## Teardown

```bash
scripts/delete-cluster.sh my-cluster
```

## Architecture

One binary, two listeners: HTTPS :8443 serves `metrics.k8s.io/v1beta1` via
aggregated APIService; HTTP :8080 is the admin API. Node metrics are computed
from pod sums. See CLAUDE.md for details and docs/USAGE.md for the full
walkthrough (publishing the image, updating metrics).
