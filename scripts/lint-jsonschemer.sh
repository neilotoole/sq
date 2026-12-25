#!/usr/bin/env bash
# Lint the tools/jsonschemer module.
#
# GOLANGCI_LINT names a golangci-lint binary to use. CI sets it to the prebuilt
# one it has already installed. The default builds the version pinned in
# tools/golangci-lint from source, which takes over a minute without a warm Go
# build cache.
set -euo pipefail
cd "$(dirname "$0")/../tools/jsonschemer"
go mod tidy -diff

if [[ -n "${GOLANGCI_LINT:-}" ]]; then
  lint=("$GOLANGCI_LINT")
else
  lint=(go tool -modfile=../golangci-lint/go.mod golangci-lint)
fi
"${lint[@]}" run --config ../../.golangci.yml ./...
