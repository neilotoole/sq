# Syft detects the Go drivers, but misses the standalone DuckDB and ClickHouse binaries.
def cli_package($name; $version; $repository; $tag; $license):
    if ($version | type) != "string" or $version == "" then
        error("Missing version pin for \($name)")
    else
        {
            name: $name,
            SPDXID: "SPDXRef-sq-bundled-\($name)",
            versionInfo: $version,
            downloadLocation: "https://github.com/\($repository)/releases/tag/\($tag)",
            filesAnalyzed: false,
            licenseConcluded: "NOASSERTION",
            licenseDeclared: $license,
            copyrightText: "NOASSERTION",
            externalRefs: [{
                referenceCategory: "PACKAGE-MANAGER",
                referenceType: "purl",
                referenceLocator: "pkg:github/\($repository | ascii_downcase)@\($tag)"
            }]
        }
    end;

def add_cli($image; $package):
    {spdxElementId: $image, relationshipType: "CONTAINS", relatedSpdxElement: $package.SPDXID} as $relationship
    | .packages |= (map(select(.SPDXID != $package.SPDXID)) + [$package])
    | if any(.relationships[]; . == $relationship) then . else .relationships += [$relationship] end;

$cli_tools[0] as $pins
| [
    cli_package("duckdb"; $pins.duckdb.version; "duckdb/duckdb"; "v\($pins.duckdb.version)"; "MIT"),
    cli_package("clickhouse"; $pins.clickhouse.version; "ClickHouse/ClickHouse";
        "v\($pins.clickhouse.version)-stable"; "Apache-2.0")
] as $bundled
| .SPDXID as $document
| [.relationships[] | select(.spdxElementId == $document and .relationshipType == "DESCRIBES")
    | .relatedSpdxElement] as $images
| if .spdxVersion != "SPDX-2.3" or ($images | length) != 1
    or (any(.packages[]; .SPDXID == $images[0]) | not) then
    error("Expected one image package in the SPDX 2.3 document")
  else
    reduce $bundled[] as $package (.; add_cli($images[0]; $package))
  end
| if .packages | contains($bundled) then . else error("Missing bundled CLI versions in the image SBOM") end
