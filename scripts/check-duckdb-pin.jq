# Read the versions selected by go list -m, including both Linux static engines.
def engine($path; $prefix):
    (map(select(.Path == $path)) | first // error("Missing module \($path)")) as $module
    | if $module.Replace then error("Cannot verify replacement module for \($path)") else $module end
    | (.Version | capture("^v\($prefix)[.](?<engine>[0-9]+)[.][0-9]+$").engine
        // error("Unexpected version for \($path): \($module.Version)"))
    | tonumber
    | "\((. / 10000) | floor).\(((. / 100) | floor) % 100).\(. % 100)";

$pins[0].duckdb.version as $pin
| [
    engine("github.com/duckdb/duckdb-go/v2"; "2"),
    engine("go.duckdb.org/libduckdb/linux-amd64"; "0"),
    engine("go.duckdb.org/libduckdb/linux-arm64"; "0")
  ] as $engines
| if all($engines[]; . == $pin) then
    "DuckDB CLI and both Linux engines match version \($pin)"
  else
    error("DuckDB CLI \($pin) disagrees with the wrapper, linux-amd64, or linux-arm64 versions \($engines)")
  end
