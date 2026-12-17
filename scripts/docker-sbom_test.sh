#!/usr/bin/env bash
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
pins="$here/../packages/docker/cli-tools.json"
filter="$here/docker-sbom.jq"
fixture='{
  "spdxVersion": "SPDX-2.3",
  "SPDXID": "SPDXRef-DOCUMENT",
  "packages": [
    {"name": "sq", "SPDXID": "SPDXRef-Image"},
    {"name": "github.com/duckdb/duckdb-go/v2", "SPDXID": "SPDXRef-Driver"}
  ],
  "relationships": [
    {"spdxElementId": "SPDXRef-DOCUMENT", "relationshipType": "DESCRIBES", "relatedSpdxElement": "SPDXRef-Image"}
  ]
}'

result=$(jq -e --slurpfile cli_tools "$pins" -f "$filter" <<< "$fixture")
jq -e --slurpfile cli_tools "$pins" '
  (.packages | length == 4) and
  any(.packages[]; .SPDXID == "SPDXRef-Driver") and
  any(.packages[]; .name == "duckdb" and .versionInfo == $cli_tools[0].duckdb.version) and
  any(.packages[]; .name == "clickhouse" and .versionInfo == $cli_tools[0].clickhouse.version) and
  ([.relationships[] | select(.spdxElementId == "SPDXRef-Image" and .relationshipType == "CONTAINS")
    | .relatedSpdxElement] | sort == ["SPDXRef-sq-bundled-clickhouse", "SPDXRef-sq-bundled-duckdb"])
' <<< "$result" > /dev/null

# Reprocessing a document preserves one package and one relationship per CLI.
test "$(jq -e --slurpfile cli_tools "$pins" -f "$filter" <<< "$result")" = "$result"
if jq -e --argjson cli_tools '[{"duckdb":{"version":"2.0.1"}}]' -f "$filter" \
    <<< "$fixture" >/dev/null 2>&1; then
  echo 'docker-sbom_test: accepted a missing ClickHouse version pin' >&2
  exit 1
fi
echo 'docker-sbom_test: PASS'
