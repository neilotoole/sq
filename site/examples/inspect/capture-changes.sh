#!/usr/bin/env bash
# Capture the same fixtures with two sq binaries. See docs/RELEASING.md.
set -euo pipefail

if (( $# < 2 || $# > 3 )); then
  echo "Usage: $0 BEFORE_BINARY AFTER_BINARY [OUTPUT_DIR]" >&2
  exit 2
fi

repo=$(cd "$(dirname "$0")/../../.." && pwd)
before=$1
after=$2
out=${3:-"$repo/dist-jsonschema/inspect-examples"}
validator="$repo/dist/jsonschemer"
engines="$repo/.github/sakila-db.json"
work=$(mktemp -d)
container=""
cleanup() {
  if [[ -n "$container" ]]; then
    docker rm -f "$container" >/dev/null || true
  fi
  rm -rf "$work"
}
trap cleanup EXIT
unset SQ_BUILD_VERSION
export NO_COLOR=1
for tool in "$before" "$after" "$validator" docker jq; do
  command -v "$tool" >/dev/null || { echo "Missing executable: $tool" >&2; exit 1; }
done

# Each run has its own output and each binary has its own config and cache.
mkdir -p "$out"
run=$(mktemp -d "$out/run.XXXXXX")
echo "$run"
for side in before after; do
  binary=$before
  if [[ $side == after ]]; then binary=$after; fi
  mkdir "$run/$side"
  SQ_CONFIG="$work/$side" "$binary" version -jM |
    jq -e '{version, commit, revision: .jsonschema.revision} | select(.version and .revision)' >"$run/$side/version.json"
done

# Use private databases for both sides so the DDL never touches a shared fixture.
fixture() {
  local handle=$1 location=$2 description=$3
  echo "$handle: $description" >>"$run/fixtures.txt"
  SQ_CONFIG="$work/before" "$before" add "$location" --handle "@$handle" >/dev/null
  SQ_CONFIG="$work/after" "$after" add "$location" --handle "@$handle" >/dev/null
}

capture() {
  local name=$1 target=$2 side binary dir
  echo "$name: sq inspect $target --json -M" | tee -a "$run/commands.txt"
  for side in before after; do
    binary=$before
    if [[ $side == after ]]; then binary=$after; fi
    export SQ_CONFIG="$work/$side"
    dir="$run/$side"
    "$binary" inspect "$target" --jsonschema -M >"$dir/$name.schema.json"
    "$binary" inspect "$target" --json -M >"$dir/$name.json"
    "$validator" validate "$dir/$name.schema.json" "$dir/$name.json"
    if [[ ${3:-} == verbose ]]; then
      "$binary" inspect "$target" -vM >"$dir/$name.txt"
    fi
  done
  if [[ ${3:-} == verbose ]]; then
    echo "$name: sq inspect $target -vM" >>"$run/commands.txt"
  fi
}

private_server() {
  local engine=$1 tag port internal image address dsn deadline health
  tag=$(jq -er --arg k "$engine" '.[$k].tags[0]' "$engines")
  port=$(jq -er --arg k "$engine" '.[$k].port' "$engines")
  internal=$(jq -er --arg k "$engine" '.[$k] | .container_port // .port' "$engines")
  image="sakiladb/$engine:$tag"
  container=$(docker run -d --rm -p "127.0.0.1::$internal" "$image")
  address=$(docker port "$container" "$internal/tcp")
  deadline=$((SECONDS + 240))
  while true; do
    health=$(docker inspect -f '{{.State.Health.Status}}' "$container")
    [[ $health == healthy ]] && break
    if (( SECONDS >= deadline )); then
      echo "$image did not become healthy" >&2
      exit 1
    fi
    sleep 1
  done
  dsn=$(jq -er --arg k "$engine" '.[$k].dsn' "$engines")
  if [[ $dsn != *"@localhost:$port"* || $address != 127.0.0.1:* ]]; then
    echo "Unexpected fixture address for $engine" >&2
    exit 1
  fi
  fixture "$engine" "${dsn/localhost:$port/$address}" "$image"
}

ddl() {
  echo "$1: $2" >>"$run/fixtures.txt"
  SQ_CONFIG="$work/after" "$after" sql --src="@$1" "$2" >/dev/null
}

cp "$repo/drivers/sqlite3/testdata/sakila.db" "$work/sakila.db"
fixture sqlite "$work/sakila.db" "SQLite Sakila copy"
ddl sqlite 'CREATE TABLE orders (amount DECIMAL(10,2) DEFAULT (1 + 6), id INTEGER PRIMARY KEY, token UUID)'
capture sqlite-orders @sqlite.orders

cp "$repo/drivers/duckdb/testdata/empty.duckdb" "$work/payments.duckdb"
fixture duck "$work/payments.duckdb" "Empty DuckDB copy"
ddl duck 'CREATE TABLE payment (paid_at TIMESTAMPTZ, amount DECIMAL(10,2), token UUID)'
capture duck-payment @duck.payment

cp "$repo/drivers/csv/testdata/sakila-csv/actor.csv" "$work/actor.csv"
fixture csv "$work/actor.csv" "Sakila actor.csv"
capture csv-actor @csv

# Run one server at a time to keep the memory requirement down.
for engine in postgres clickhouse mysql mariadb rqlite sqlserver oracle; do
  private_server "$engine"
  case $engine in
    postgres)
      ddl postgres 'CREATE DOMAIN event_time AS timestamp(0) with time zone'
      ddl postgres 'CREATE TABLE events (start_at timestamp(0) with time zone,
        end_at event_time, local_at timestamp(0) without time zone)'
      capture postgres-film @postgres.film verbose
      capture postgres-events @postgres.events
      capture postgres-source @postgres ;;
    clickhouse)
      ddl clickhouse "CREATE TABLE events (received_at DateTime64(0, 'America/Denver'),
        raw DateTime, day Date MATERIALIZED toDate(raw), label LowCardinality(Nullable(String)))
        ENGINE = MergeTree PARTITION BY day ORDER BY raw"
      capture clickhouse-events @clickhouse.events ;;
    mysql|mariadb)
      capture "$engine-staff" "@$engine.staff"
      capture "$engine-film" "@$engine.film" ;;
    rqlite)
      ddl rqlite 'CREATE TABLE orders (amount DECIMAL(10,2) DEFAULT (1 + 6), id INTEGER PRIMARY KEY)'
      capture rqlite-orders @rqlite.orders
      capture rqlite-film @rqlite.film ;;
    sqlserver)
      ddl sqlserver 'CREATE TABLE events (start_at datetimeoffset(0))'
      capture sqlserver-film @sqlserver.film
      capture sqlserver-events @sqlserver.events ;;
    oracle)
      ddl oracle 'CREATE TABLE events (start_at TIMESTAMP(0) WITH TIME ZONE,
        local_at TIMESTAMP(0) WITH LOCAL TIME ZONE)'
      capture oracle-film @oracle.FILM
      capture oracle-events @oracle.EVENTS ;;
  esac
  docker rm -f "$container" >/dev/null
  container=""
done
echo "Validated both sets of captures in $run"
