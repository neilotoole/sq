#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../tools/jsonschemer"
: "${1:?set VERSION}"
exec go run -tags "${BUILD_TAGS:-}" . release verify "$@"
