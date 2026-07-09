#!/usr/bin/env bash
# Tears down a cluster created by create-cluster.sh. Never fails on
# already-deleted pieces. Usage: delete-cluster.sh [cluster-name]
set -uo pipefail

CLUSTER="${1:-mock}"
docker rm -f "metrics-server-mock-${CLUSTER}" >/dev/null 2>&1 || true
kwokctl delete cluster --name "${CLUSTER}" || true
