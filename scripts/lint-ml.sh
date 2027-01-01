#!/usr/bin/env bash
# Lint the tools/ml module.
#
# GOLANGCI_LINT names a golangci-lint binary to use. The default builds the
# version pinned in tools/golangci-lint from source.
set -euo pipefail
cd "$(dirname "$0")/../tools/ml"
go mod tidy -diff

if [[ -n "${GOLANGCI_LINT:-}" ]]; then
  lint=("$GOLANGCI_LINT")
else
  lint=(go tool -modfile=../golangci-lint/go.mod golangci-lint)
fi
"${lint[@]}" run --config ../../.golangci.yml ./...
