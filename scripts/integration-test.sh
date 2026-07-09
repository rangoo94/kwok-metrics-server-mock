#!/usr/bin/env bash
# Runs the kwok integration test (creates and destroys cluster msm-itest).
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
go test -tags integration -count=1 -timeout 15m -v ./test/integration/
