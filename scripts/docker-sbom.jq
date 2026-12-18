# Add the standalone DuckDB and ClickHouse binaries and ClickHouse's linked LGPL libraries.
def github_package($name; $version; $repository; $ref; $license):
    if ($version | type) != "string" or $version == "" then
        error("Missing version pin for \($name)")
    else
        {
            name: $name,
            SPDXID: "SPDXRef-sq-bundled-\($name)",
            versionInfo: $version,
            filesAnalyzed: false,
            licenseConcluded: "NOASSERTION",
            licenseDeclared: $license,
            copyrightText: "NOASSERTION",
            externalRefs: [{
                referenceCategory: "PACKAGE-MANAGER",
                referenceType: "purl",
                referenceLocator: "pkg:github/\($repository | ascii_downcase)@\($ref)"
            }]
        }
    end;

def cli_package($name; $version; $repository; $tag; $license):
    github_package($name; $version; $repository; $tag; $license)
    | .downloadLocation = "https://github.com/\($repository)/releases/tag/\($tag)";

def add_package($subject; $relationship_type; $package):
    {spdxElementId: $subject, relationshipType: $relationship_type, relatedSpdxElement: $package.SPDXID} as $relationship
    | .packages |= (map(select(.SPDXID != $package.SPDXID)) + [$package])
    | if any(.relationships[]; . == $relationship) then . else .relationships += [$relationship] end;

$cli_tools[0] as $pins
| cli_package("clickhouse"; $pins.clickhouse.version; "ClickHouse/ClickHouse";
    "v\($pins.clickhouse.version)-stable"; "Apache-2.0") as $clickhouse
| [
    cli_package("duckdb"; $pins.duckdb.version; "duckdb/duckdb"; "v\($pins.duckdb.version)"; "MIT"),
    $clickhouse
] as $bundled
| [
    $pins.clickhouse.lgpl_libraries | to_entries[]
    | .key as $name | .value.revision as $revision
    | if ($revision | type) != "string" or ($revision | test("^[0-9a-f]{40}$") | not) then
        error("Expected a pinned ClickHouse Git revision for \($name)")
      else . end
    | "ClickHouse/\($name)" as $repository
    | github_package($name; .value.version; $repository; $revision; "NOASSERTION")
    | .downloadLocation = "git+https://github.com/\($repository).git@\($revision)"
] as $linked
| if ($linked | length) == 0 then error("Missing ClickHouse LGPL library pins") else . end
| .SPDXID as $document
| [.relationships[] | select(.spdxElementId == $document and .relationshipType == "DESCRIBES")
    | .relatedSpdxElement] as $images
| if .spdxVersion != "SPDX-2.3" or ($images | length) != 1
    or (any(.packages[]; .SPDXID == $images[0]) | not) then
    error("Expected one image package in the SPDX 2.3 document")
  else
    reduce $bundled[] as $package (.; add_package($images[0]; "CONTAINS"; $package))
  end
| reduce $linked[] as $package (.; add_package($clickhouse.SPDXID; "STATIC_LINK"; $package))
| if .packages | contains($bundled + $linked) then . else error("Missing bundled packages in the image SBOM") end
