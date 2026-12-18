#!/usr/bin/env bash
set -euo pipefail

go list -m -json github.com/duckdb/duckdb-go/v2 \
  go.duckdb.org/libduckdb/linux-amd64 go.duckdb.org/libduckdb/linux-arm64 |
  jq -ser --slurpfile pins packages/docker/cli-tools.json -f scripts/check-duckdb-pin.jq
