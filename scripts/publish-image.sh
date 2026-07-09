#!/usr/bin/env bash
# Builds and pushes a multi-arch mock image (combined manifest) to Docker Hub.
# Usage: publish-image.sh [repo] [tag]
#   repo defaults to rangoo94/kwok-metrics-server-mock, tag to latest.
# Env: PLATFORMS — buildx platforms (default linux/amd64,linux/arm64).
# Requires docker buildx; --push publishes the manifest list directly.
set -euo pipefail

REPO="${1:-rangoo94/kwok-metrics-server-mock}"
TAG="${2:-latest}"
PLATFORMS="${PLATFORMS:-linux/amd64,linux/arm64}"
IMAGE="${REPO}:${TAG}"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

docker buildx build --platform "${PLATFORMS}" -t "${IMAGE}" --push "${ROOT}"

echo "published ${IMAGE} (${PLATFORMS})"
