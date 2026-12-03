#!/usr/bin/env bash
#
# Exercise a built sq through the CLI: its embedded SQLite and DuckDB engines
# (both cgo), the SQLite build tags, DuckDB extensions, cross-source joins,
# diff, and CSV/XLSX. Use it to check a binary on a machine other than the
# one it was built on (an older macOS, a VM), or a package-manager build.
#
# Usage:
#   features.sh <sq>         Run the checks. <sq> is a path to a binary, or a
#                            command on PATH (e.g. "sq" for a Homebrew install).
#   features.sh --stage DIR  Copy this script and its fixtures into DIR, so
#                            DIR can be copied to another machine and run
#                            there as: DIR/features.sh <sq>
#
# Fixtures are read from the script's own directory when present (a staged
# bundle), otherwise from the repo checkout the script lives in. They are
# copied into a temp dir before use, so the originals are never opened.
#
# Three DuckDB checks load extensions on first use, which downloads them
# (network access, and a write to ~/.duckdb).
#
# Exits 0 if every check passes, 1 otherwise. See README.md.

set -u

here="$(cd "$(dirname "$0")" && pwd)"

fixture_names="sakila.db sakila.duckdb empty.duckdb person.csv"

# fixture_src prints the source path of fixture $1.
fixture_src() {
  if [ -f "$here/$1" ]; then
    printf '%s\n' "$here/$1"
    return
  fi
  repo="$here/../.."
  case "$1" in
    sakila.db) printf '%s\n' "$repo/drivers/sqlite3/testdata/sakila.db" ;;
    sakila.duckdb) printf '%s\n' "$repo/drivers/duckdb/testdata/sakila.duckdb" ;;
    empty.duckdb) printf '%s\n' "$repo/drivers/duckdb/testdata/empty.duckdb" ;;
    person.csv) printf '%s\n' "$repo/drivers/csv/testdata/person.csv" ;;
  esac
}

if [ "$#" -eq 2 ] && [ "$1" = "--stage" ]; then
  mkdir -p "$2" || exit 1
  cp "$here/features.sh" "$2/" || exit 1
  for f in $fixture_names; do
    cp "$(fixture_src "$f")" "$2/$f" || exit 1
  done
  echo "staged features.sh and fixtures in $2"
  exit 0
fi

if [ "$#" -ne 1 ] || [ "${1#-}" != "$1" ]; then
  echo "usage: $0 <sq> | --stage <dir>" >&2
  exit 2
fi

case "$1" in
  */*) bin="$(cd "$(dirname "$1")" && pwd)/$(basename "$1")" ;;
  *) bin="$(command -v "$1")" ;;
esac
if [ -z "$bin" ] || [ ! -x "$bin" ]; then
  echo "not an executable: $1" >&2
  exit 2
fi

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
for f in $fixture_names; do
  src="$(fixture_src "$f")"
  if [ ! -f "$src" ]; then
    echo "missing fixture: $src" >&2
    exit 2
  fi
  cp "$src" "$work/$f"
done
# A zero-length file is a valid, empty SQLite database.
: > "$work/scratch.db"
mv "$work/empty.duckdb" "$work/scratch.duckdb"

cfg="$work/sq.yml"
pass=0
fail=0

if command -v sw_vers > /dev/null 2>&1; then
  host="$(sw_vers -productName) $(sw_vers -productVersion)"
else
  host="$(uname -sr)"
fi
echo "host: $host ($(uname -m)), binary: $bin"

# sq runs sq with the private config. stdin is /dev/null because sq treats
# piped stdin as data, and over ssh stdin is a pipe.
sq() {
  "$bin" --config "$cfg" "$@" < /dev/null
}

# q <name> <expected-substring> <sq args...>
#
# The check passes if sq exits 0 (or $OKRC) and, when <expected-substring> is
# not empty, the output contains it.
q() {
  name="$1"
  want="$2"
  shift 2
  out="$(sq "$@" 2>&1)"
  rc=$?
  okrc="${OKRC:-0}"
  if { [ "$rc" -eq 0 ] || [ "$rc" -eq "$okrc" ]; } \
    && { [ -z "$want" ] || printf '%s\n' "$out" | grep -qF -- "$want"; }; then
    pass=$((pass + 1))
    printf 'PASS  %s\n' "$name"
  else
    fail=$((fail + 1))
    printf 'FAIL  %s (exit %s, want %q)\n' "$name" "$rc" "$want"
    printf '%s\n' "$out" | head -6 | sed 's/^/      /'
  fi
}

sq add "$work/sakila.db" --handle @sl > /dev/null
sq add "$work/sakila.duckdb" --handle @dk > /dev/null
sq add --driver sqlite3 "$work/scratch.db" --handle @s3 > /dev/null
sq add --driver duckdb "$work/scratch.duckdb" --handle @ddb > /dev/null
sq add "$work/person.csv" --handle @csv > /dev/null

echo
echo "--- SQLite (mattn/go-sqlite3, cgo)"
q "sqlite version" "3." sql --src @sl "SELECT sqlite_version()"
q "SLQ query" "PENELOPE" '@sl.actor | .[0:1] | .first_name'
q "SLQ join + count" "5462" '@sl.actor | join(.film_actor, .actor_id) | count'
q "native SQL aggregate" "1000" sql --src @sl "SELECT count(*) FROM film"
q "FTS5 create" "" sql --src @s3 "CREATE VIRTUAL TABLE docs USING fts5(body)"
q "FTS5 insert" "" sql --src @s3 "INSERT INTO docs(body) VALUES ('the quick brown fox'), ('lazy dog')"
q "FTS5 MATCH" "quick brown fox" sql --src @s3 "SELECT body FROM docs WHERE docs MATCH 'quick'"
q "JSON json_extract" "42" sql --src @s3 "SELECT json_extract('{\"a\":{\"b\":42}}', '\$.a.b') AS v"
q "JSON json_each (vtab)" "3" sql --src @s3 "SELECT count(*) FROM json_each('[1,2,3]')"
q "math sqrt/pi" "1.414" sql --src @s3 "SELECT sqrt(2) AS r, pi() AS p"
q "math ln/pow" "8" sql --src @s3 "SELECT pow(2,3) AS p, ln(1) AS l"
q "introspect pragma_module_list" "fts5" sql --src @s3 "SELECT name FROM pragma_module_list WHERE name='fts5'"
q "stat4 setup" "" sql --src @s3 "CREATE TABLE t(a INT, b INT)"
q "stat4 index" "" sql --src @s3 "CREATE INDEX t_a ON t(a)"
q "stat4 rows" "" sql --src @s3 "INSERT INTO t VALUES (1,1),(2,2),(3,3)"
q "stat4 ANALYZE" "" sql --src @s3 "ANALYZE"
q "stat4 table populated" "sqlite_stat4" sql --src @s3 "SELECT name FROM sqlite_master WHERE name='sqlite_stat4'"
q "SLQ --insert into SQLite" "200 rows inserted" '@sl.actor' --insert @s3.actor_copy
q "read back inserted rows" "200" '@s3.actor_copy | count'
q "tbl copy" "" tbl copy @s3.actor_copy @s3.actor_copy2
q "inspect SQLite" "film_actor" inspect @sl
q "UPDATE" "1 row" sql --src @s3 "UPDATE actor_copy SET first_name='X' WHERE actor_id=1"

echo
echo "--- DuckDB (duckdb-go, cgo + prebuilt static libduckdb)"
q "duckdb version" "v" sql --src @dk "SELECT version()"
q "SLQ query" "1000" '@dk.film | count'
q "SLQ join + count" "5462" '@dk.actor | join(.film_actor, .actor_id) | count'
q "LIST type" "[1, 2, 3]" sql --src @ddb "SELECT [1,2,3]::VARCHAR AS l"
q "STRUCT type" "{'a': 1" sql --src @ddb "SELECT {'a': 1, 'b': 'x'}::VARCHAR AS s"
q "MAP type" "k=v" sql --src @ddb "SELECT map(['k'], ['v'])::VARCHAR AS m"
q "HUGEINT" "170141183460469231731687303715884105727" sql --src @ddb "SELECT 170141183460469231731687303715884105727::HUGEINT::VARCHAR AS h"
q "DECIMAL" "12345.67" sql --src @ddb "SELECT 12345.67::DECIMAL(10,2)::VARCHAR AS d"
q "UUID" "-" sql --src @ddb "SELECT gen_random_uuid()::VARCHAR AS u"
q "TIMESTAMPTZ" "2024" sql --src @ddb "SELECT TIMESTAMPTZ '2024-01-02 03:04:05+00'::VARCHAR AS t"
q "window function" "200" sql --src @dk "SELECT max(rn) FROM (SELECT row_number() OVER (ORDER BY actor_id) rn FROM actor)"
q "parquet COPY TO" "" sql --src @ddb "COPY (SELECT 7 AS a) TO '$work/x.parquet' (FORMAT parquet)"
q "parquet read_parquet" "7" sql --src @ddb "SELECT a FROM read_parquet('$work/x.parquet')"
q "json extension" "1" sql --src @ddb "SELECT json_extract('{\"a\":1}', '\$.a')::VARCHAR AS v"
q "SLQ --insert into DuckDB" "200 rows inserted" '@sl.actor' --insert @ddb.actor_copy
q "read back inserted rows" "200" '@ddb.actor_copy | count'
q "inspect DuckDB" "film_actor" inspect @dk
q "duckdb_extensions() listing" "parquet" sql --src @ddb "SELECT extension_name FROM duckdb_extensions() WHERE loaded"

echo
echo "--- DuckDB extensions loaded on first use (downloaded; needs network)"
q "icu" "true" sql --src @ddb "SELECT (icu_sort_key('abc', 'en') IS NOT NULL)::VARCHAR AS v"
q "inet" "127.0.0.1" sql --src @ddb "SELECT host('127.0.0.1/24'::INET) AS h"
q "autocomplete" "true" sql --src @ddb "SELECT (count(*) > 0)::VARCHAR AS v FROM sql_auto_complete('SELE')"

echo
echo "--- Cross-engine and ingest"
q "cross-source join SQLite x DuckDB" "5462" '@sl.actor | join(@dk.film_actor, .actor_id) | count'
OKRC=1 q "diff SQLite vs DuckDB actor" "+++ @dk.actor" diff @sl.actor @dk.actor
OKRC=1 q "diff --data detects the UPDATE" "X         GUINESS" diff --data @s3.actor_copy @s3.actor_copy2
q "CSV ingest + query" "7" '@csv.data | count'
q "XLSX output" "" '@sl.actor | .[0:3]' --xlsx --output "$work/out.xlsx"
if [ -s "$work/out.xlsx" ]; then
  echo "      out.xlsx size: $(wc -c < "$work/out.xlsx") bytes"
else
  fail=$((fail + 1))
  echo "FAIL  XLSX output file is empty or missing"
fi

echo
echo "RESULT: $pass passed, $fail failed"
[ "$fail" -eq 0 ]
