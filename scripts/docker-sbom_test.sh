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
    {"name": "github.com/duckdb/duckdb-go/v2", "SPDXID": "SPDXRef-Driver"},
    {"name": "mariadb-connector-c", "SPDXID": "SPDXRef-Alpine-MariaDB", "versionInfo": "3.4.9-r0"}
  ],
  "relationships": [
    {"spdxElementId": "SPDXRef-DOCUMENT", "relationshipType": "DESCRIBES", "relatedSpdxElement": "SPDXRef-Image"},
    {"spdxElementId": "SPDXRef-Image", "relationshipType": "CONTAINS", "relatedSpdxElement": "SPDXRef-Alpine-MariaDB"}
  ]
}'

result=$(jq -e --slurpfile cli_tools "$pins" -f "$filter" <<< "$fixture")
jq -e --slurpfile cli_tools "$pins" '
  . as $document
  | $cli_tools[0].clickhouse as $clickhouse
  | ["lemmagen-c", "libgsasl", "libssh", "mariadb-connector-c"] as $libraries
  | ($clickhouse.lgpl_libraries | keys) == $libraries and
  (.packages | length == 9) and
  any(.packages[]; .SPDXID == "SPDXRef-Driver") and
  any(.packages[]; .name == "duckdb" and .versionInfo == $cli_tools[0].duckdb.version) and
  any(.packages[]; .name == "clickhouse" and .versionInfo == $clickhouse.version) and
  any(.packages[]; .SPDXID == "SPDXRef-Alpine-MariaDB"
    and .name == "mariadb-connector-c" and .versionInfo == "3.4.9-r0") and
  all($libraries[]; . as $library
    | $clickhouse.lgpl_libraries[$library] as $pin
    | $document
    | any(.packages[]; .SPDXID == "SPDXRef-sq-bundled-\($library)"
      and .name == $library and .versionInfo == $pin.version
      and .downloadLocation == "git+https://github.com/ClickHouse/\($library).git@\($pin.revision)"
      and any(.externalRefs[]; .referenceLocator == "pkg:github/clickhouse/\($library)@\($pin.revision)"))) and
  ([.relationships[] | select(.spdxElementId == "SPDXRef-Image" and .relationshipType == "CONTAINS")
    | .relatedSpdxElement] | sort == ["SPDXRef-Alpine-MariaDB", "SPDXRef-sq-bundled-clickhouse", "SPDXRef-sq-bundled-duckdb"]) and
  ([.relationships[] | select(.relationshipType == "STATIC_LINK")] | sort_by(.relatedSpdxElement)) ==
  [$libraries[] | {
    spdxElementId: "SPDXRef-sq-bundled-clickhouse",
    relationshipType: "STATIC_LINK",
    relatedSpdxElement: "SPDXRef-sq-bundled-\(.)"
  }]
' <<< "$result" > /dev/null

# Reprocessing a document preserves its packages and relationships.
test "$(jq -e --slurpfile cli_tools "$pins" -f "$filter" <<< "$result")" = "$result"
if jq -e --argjson cli_tools '[{"duckdb":{"version":"2.0.1"}}]' -f "$filter" \
    <<< "$fixture" >/dev/null 2>&1; then
  echo 'docker-sbom_test: accepted a missing ClickHouse version pin' >&2
  exit 1
fi
unpinned=$(jq -c '[del(.clickhouse.lgpl_libraries.libssh.revision)]' "$pins")
if jq -e --argjson cli_tools "$unpinned" -f "$filter" <<< "$fixture" >/dev/null 2>&1; then
  echo 'docker-sbom_test: accepted a missing libssh revision' >&2
  exit 1
fi
echo 'docker-sbom_test: PASS'
