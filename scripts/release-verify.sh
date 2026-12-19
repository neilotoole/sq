#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../tools/jsonschemer"
exec go run -tags "${BUILD_TAGS:-}" . release verify "${1:?set VERSION}"
