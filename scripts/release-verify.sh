#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
: "${1:?set VERSION}"
bash check-apt-repo.sh
cd ../tools/jsonschemer
exec go run -tags "${BUILD_TAGS:-}" . release verify "$@"
