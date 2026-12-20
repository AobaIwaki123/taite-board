#!/usr/bin/env bash
# verify.sh: Fast, unified mechanical verification for taite-board.
# Runs Go tests, helper script tests, schedule validation, Web tests, typecheck, and bundle build.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"

echo "=== [1/6] Running Go unit tests ==="
(cd "${ROOT_DIR}" && go test ./...)

echo "=== [2/6] Running repository script and extension unit tests ==="
(cd "${ROOT_DIR}" && node --test scripts/*.test.mjs apps/extension/*.test.mjs)

echo "=== [3/6] Validating fixture JSON schema (read-only; production data SoT is GCS) ==="
(cd "${ROOT_DIR}" && go run ./cmd/taite validate --file data/generated/schedule.json)

echo "=== [4/6] Running Web unit tests ==="
(cd "${ROOT_DIR}/apps/web" && npm test)

echo "=== [5/6] Running TypeScript typecheck ==="
(cd "${ROOT_DIR}/apps/web" && npm run typecheck)

echo "=== [6/6] Running Web bundle build ==="
(cd "${ROOT_DIR}/apps/web" && npm run build)

echo ""
echo "All verifications PASSED."
