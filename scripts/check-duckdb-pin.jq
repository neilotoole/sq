# duckdb-go encodes the engine version as v2.MMmmPP.x.
($go_mod | capture("(?m)^[ \\t]*(?:require[ \\t]+)?github\\.com/duckdb/duckdb-go/v2[ \\t]+v2\\.(?<engine>[0-9]+)\\.[0-9]+[ \\t]*(?://[^\\n]*)?$").engine
    // error("Unable to read the DuckDB engine version from go.mod")) as $encoded
| ($encoded | tonumber) as $number
| "\(($number / 10000) | floor).\((($number / 100) | floor) % 100).\($number % 100)" as $engine
| if .duckdb.version == $engine then
    "DuckDB CLI pin matches the embedded engine version \($engine)"
  else
    error("go.mod embeds DuckDB \($engine), but the Docker CLI is pinned to \(.duckdb.version)")
  end
