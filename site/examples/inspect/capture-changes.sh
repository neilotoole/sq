#!/usr/bin/env bash
# Capture the same fixtures with two sq binaries. See docs/RELEASING.md.
set -euo pipefail

# Only the piped input examples should supply stdin to sq.
exec </dev/null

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

# Scope OS cache paths to each sq process so Docker keeps its usual settings.
run_sq() {
  local side=$1 binary=$before
  shift
  if [[ $side == after ]]; then binary=$after; fi
  HOME="$work/$side" XDG_CACHE_HOME="$work/$side/cache" TMPDIR="$work" \
    SQ_CONFIG="$work/$side/config" "$binary" "$@"
}

for side in before after; do
  mkdir "$run/$side" "$work/$side"
  run_sq "$side" version -jM |
    jq -e '{version, commit, revision: .jsonschema.revision} | select(.version and .revision)' >"$run/$side/version.json"
done

# Use private databases for both sides so the DDL never touches a shared fixture.
fixture() {
  local handle=$1 location=$2 description=$3
  echo "$handle: $description" >>"$run/fixtures.txt"
  run_sq before add "$location" --handle "@$handle" >/dev/null
  run_sq after add "$location" --handle "@$handle" >/dev/null
}

capture() {
  local name=$1 side dir input=/dev/null
  shift
  # Reopen the input for each binary. Only the pipe examples read a file.
  if [[ $1 == --stdin ]]; then
    input=$2
    shift 2
    echo "$name: read ${input##*/} with @precision active" >>"$run/fixtures.txt"
  fi
  echo "$name: sq inspect $* --json -M" | tee -a "$run/commands.txt"
  for side in before after; do
    dir="$run/$side"
    if ! run_sq "$side" inspect "$@" --json -M <"$input" >"$work/result" 2>"$work/stderr"; then
      # The baseline predates Oracle catalog support.
      if [[ $name == oracle-catalogs && $side == before ]] &&
        jq -e '.version == "v0.57.0"' "$dir/version.json" >/dev/null &&
        grep -Fxq 'sq: Oracle does not support catalogs' "$work/stderr"; then
        cp "$work/stderr" "$dir/$name.err"
        continue
      fi
      cat "$work/stderr" >&2
      return 1
    fi
    cat "$work/stderr" >&2
    cp "$work/result" "$dir/$name.json"
    run_sq "$side" inspect "$@" --jsonschema -M >"$dir/$name.schema.json"
    "$validator" validate "$dir/$name.schema.json" "$dir/$name.json"
  done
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
  run_sq after sql --src="@$1" "$2" >/dev/null
}

cp "$repo/drivers/sqlite3/testdata/sakila.db" "$work/sakila.db"
fixture sqlite "$work/sakila.db" "SQLite Sakila copy"
ddl sqlite 'CREATE TABLE orders (amount DECIMAL(10,2) DEFAULT (1 + 6), id INTEGER PRIMARY KEY, token UUID)'
capture sqlite-orders @sqlite.orders
ddl sqlite 'CREATE TABLE SQLiteInfo (order_id INTEGER REFERENCES orders(id))'
capture sqlite-incoming @sqlite.orders

cp "$repo/drivers/duckdb/testdata/empty.duckdb" "$work/payments.duckdb"
fixture duck "$work/payments.duckdb" "Empty DuckDB copy"
ddl duck 'CREATE TABLE payment (paid_at TIMESTAMPTZ, amount DECIMAL(10,2), token UUID)'
capture duck-payment @duck.payment
ddl duck 'CREATE SCHEMA reporting'
ddl duck 'CREATE TABLE reporting.payment (id INTEGER)'
capture duck-override @duck.payment --src.schema reporting

cp "$repo/drivers/csv/testdata/sakila-csv/actor.csv" "$work/actor.csv"
fixture csv "$work/actor.csv" "Sakila actor.csv"
capture csv-actor @csv
printf 'id,amount\n1,0.1234567890123456789\n2,1.5\n' >"$work/precision.csv"
fixture precision "$work/precision.csv" 'CSV with a high-precision decimal'
capture csv-precision @precision
for side in before after; do
  run_sq "$side" src @precision >/dev/null
done
capture piped-table --stdin "$work/actor.csv" .data
capture piped-active --stdin "$work/actor.csv" @active.data
capture piped-named --stdin "$work/actor.csv" @precision.data

# Run one server at a time to keep the memory requirement down.
for engine in postgres clickhouse mysql mariadb rqlite sqlserver oracle; do
  private_server "$engine"
  case $engine in
    postgres)
      ddl postgres 'CREATE DOMAIN event_time AS timestamp(0) with time zone'
      ddl postgres 'CREATE TABLE events (start_at timestamp(0) with time zone,
        end_at event_time, local_at timestamp(0) without time zone)'
      ddl postgres 'CREATE TABLE labels (code CHAR(2), enabled BOOLEAN, starts TIMETZ)'
      capture postgres-labels @postgres.labels
      capture postgres-film @postgres.film
      echo 'postgres-film: sq inspect @postgres.film -vM' >>"$run/commands.txt"
      for side in before after; do
        run_sq "$side" inspect @postgres.film -vM >"$run/$side/postgres-film.txt"
      done
      capture postgres-events @postgres.events
      ddl postgres 'CREATE TABLE users (id int PRIMARY KEY)'
      ddl postgres 'CREATE TABLE orgs (id int PRIMARY KEY)'
      ddl postgres 'CREATE TABLE orders (owner_id int CONSTRAINT fk_owner REFERENCES users(id))'
      ddl postgres 'CREATE TABLE invoices (owner_id int CONSTRAINT fk_owner REFERENCES orgs(id))'
      capture postgres-orders @postgres.orders
      capture postgres-users @postgres.users
      capture postgres-source @postgres ;;
    clickhouse)
      ddl clickhouse "CREATE TABLE events (received_at DateTime64(0, 'America/Denver'),
        utc DateTime('UTC'), raw DateTime, day Date MATERIALIZED toDate(raw),
        label LowCardinality(Nullable(String)))
        ENGINE = MergeTree PARTITION BY day ORDER BY raw"
      capture clickhouse-events @clickhouse.events
      ddl clickhouse 'CREATE DATABASE reporting'
      ddl clickhouse 'CREATE TABLE reporting.events (id Int32) ENGINE = Memory'
      capture clickhouse-override @clickhouse.events --src.schema reporting ;;
    mysql|mariadb)
      capture "$engine-staff" "@$engine.staff"
      capture "$engine-film" "@$engine.film"
      ddl "$engine" 'CREATE TABLE flags (id INT, flag TINYINT(1))'
      ddl "$engine" 'INSERT INTO flags VALUES (1,0),(2,1),(3,2),(4,-1),(5,NULL)'
      query='SELECT flag FROM flags ORDER BY id'
      echo "$engine: sq sql --src @$engine '$query' -jM" >>"$run/commands.txt"
      for side in before after; do
        run_sq "$side" sql --src="@$engine" "$query" -jM >"$run/$side/$engine-flags.json"
      done
      echo "$engine: sq config set --src @$engine driver.mysql.tinyint1-as int" >>"$run/commands.txt"
      run_sq after config set --src "@$engine" driver.mysql.tinyint1-as int >/dev/null
      run_sq after sql --src="@$engine" "$query" -jM >"$run/after/$engine-int.json" ;;
    rqlite)
      ddl rqlite 'CREATE TABLE orders (amount DECIMAL(10,2) DEFAULT (1 + 6), id INTEGER PRIMARY KEY)'
      capture rqlite-orders @rqlite.orders
      capture rqlite-film @rqlite.film ;;
    sqlserver)
      ddl sqlserver 'CREATE TYPE dbo.event_code FROM VARCHAR(11)'
      ddl sqlserver 'CREATE TABLE events (start_at datetimeoffset(0), code dbo.event_code)'
      capture sqlserver-film @sqlserver.film
      capture sqlserver-events @sqlserver.events ;;
    oracle)
      ddl oracle 'CREATE TABLE events (start_at TIMESTAMP(0) WITH TIME ZONE,
        local_at TIMESTAMP(0) WITH LOCAL TIME ZONE)'
      capture oracle-film @oracle.FILM
      capture oracle-events @oracle.EVENTS
      capture oracle-catalogs @oracle --catalogs
      capture oracle-schemata @oracle --schemata ;;
  esac
  docker rm -f "$container" >/dev/null
  container=""
done
echo "Validated both sets of captures in $run"
