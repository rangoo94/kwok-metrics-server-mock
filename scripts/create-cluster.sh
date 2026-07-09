#!/usr/bin/env bash
# Creates a kwok cluster with the mock metrics server registered as the
# metrics.k8s.io APIService. Usage: create-cluster.sh [cluster-name]
# Env: ADMIN_PORT — host port for the mock's admin API (default 18080).
#      IMAGE — use a pre-built registry image (pulled, not built) instead
#              of building from this repo, e.g.
#              IMAGE=rangoo94/kwok-metrics-server-mock:latest
set -euo pipefail

CLUSTER="${1:-mock}"
ADMIN_PORT="${ADMIN_PORT:-18080}"
CONTAINER="metrics-server-mock-${CLUSTER}"
CONTEXT="kwok-${CLUSTER}"
NETWORK="kwok-${CLUSTER}"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

if [[ -n "${IMAGE:-}" ]]; then
  docker pull "${IMAGE}"
else
  IMAGE="metrics-server-mock:latest"
  docker build -t "${IMAGE}" "${ROOT}"
fi

kwokctl create cluster --name "${CLUSTER}" --runtime docker --wait 120s \
  --extra-args "kube-apiserver=enable-aggregator-routing=true"

docker rm -f "${CONTAINER}" >/dev/null 2>&1 || true
docker run -d --name "${CONTAINER}" --network "${NETWORK}" \
  -p "127.0.0.1:${ADMIN_PORT}:8080" "${IMAGE}" >/dev/null

IP="$(docker inspect -f "{{(index .NetworkSettings.Networks \"${NETWORK}\").IPAddress}}" "${CONTAINER}")"
echo "mock metrics server on ${NETWORK} at ${IP}, admin API on host port ${ADMIN_PORT}"

kubectl --context "${CONTEXT}" apply -f - <<EOF
apiVersion: v1
kind: Service
metadata:
  name: metrics-server-mock
  namespace: kube-system
spec:
  ports:
    - port: 443
      targetPort: 8443
---
apiVersion: v1
kind: Endpoints
metadata:
  name: metrics-server-mock
  namespace: kube-system
subsets:
  - addresses:
      - ip: ${IP}
    ports:
      - port: 8443
---
apiVersion: apiregistration.k8s.io/v1
kind: APIService
metadata:
  name: v1beta1.metrics.k8s.io
spec:
  group: metrics.k8s.io
  version: v1beta1
  service:
    name: metrics-server-mock
    namespace: kube-system
    port: 443
  insecureSkipTLSVerify: true
  groupPriorityMinimum: 100
  versionPriority: 100
EOF

kubectl --context "${CONTEXT}" wait --for=condition=Available \
  "apiservice/v1beta1.metrics.k8s.io" --timeout=120s

echo "cluster ${CLUSTER} ready"
