#!/bin/sh
set -eu

workdir=$(mktemp -d)
trap 'rm -rf -- "$workdir"' EXIT
config="$workdir/sq.yml"

sq --config "$config" add --handle @duckdb "duckdb://$workdir/duckdb.db" >/dev/null
engine_version=$(sq --config "$config" sql --src @duckdb --raw 'SELECT version()' </dev/null)
cli_version=$(duckdb -batch -no-init -noheader -csv -c 'SELECT version()')
if [ -z "$engine_version" ] || [ "$engine_version" != "$cli_version" ]; then
    printf 'DuckDB version mismatch: sq embeds %s, CLI reports %s\n' "$engine_version" "$cli_version" >&2
    exit 1
fi
