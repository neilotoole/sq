#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../tools/jsonschemer"
args=(release prepare "${1:?set VERSION}")
if [[ -n "${2:-}" ]]; then
  args+=(--supersede "$2")
fi
exec go run -tags "${BUILD_TAGS:-}" . "${args[@]}"
