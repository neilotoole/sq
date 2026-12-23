#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../tools/jsonschemer"
go mod tidy -diff
go tool -modfile=../golangci-lint/go.mod golangci-lint run --config ../../.golangci.yml ./...
