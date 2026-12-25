#!/usr/bin/env bash

# Starts local Postgres, MySQL, MariaDB, SQL Server, ClickHouse, Oracle, rqlite, and
# Cassandra (via the sakiladb/* docker images) for repo-wide integration tests.
#
# Usage: source its output to export the SQ_TEST_SRC__SAKILA_* DSN vars into the
# current shell, then run the tests:
#
#   source <(./sakila-start-local.sh)                  # every engine
#   source <(./sakila-start-local.sh postgres mysql)   # just these
#   make test
#
# Engine names are the keys of .github/sakila-db.json: postgres, mysql,
# mariadb, sqlserver, clickhouse, oracle, rqlite, cassandra. Tests for engines
# that aren't started skip themselves, since their envar is unset.
#
# Progress and health-check status are written to stderr; stdout carries only
# the `export ...` lines, so the output is safe to source.
#
# Image tags, ports, DSNs, and envar names come from .github/sakila-db.json
# (single source of truth, shared with CI). Each engine uses its first tag
# (tags[0], the newest supported version; tags are newest-first and never
# list "latest"). `--pull always` avoids a silently-stale image.
#
# NOTE: tested on macOS / Apple Silicon, with the system bash (3.2), so no
# associative arrays. SQL Server is amd64-only.

set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
config="$here/.github/sakila-db.json"

# cname prints the container name for engine $1, or nothing for an unknown
# engine. Keep in sync with sakila-stop-local.sh.
cname() {
  case "$1" in
    postgres) echo sakiladb-pg ;;
    mysql) echo sakiladb-my ;;
    mariadb) echo sakiladb-maria ;;
    sqlserver) echo sakiladb-ms ;;
    clickhouse) echo sakiladb-ch ;;
    oracle) echo sakiladb-or ;;
    rqlite) echo sakiladb-rq ;;
    cassandra) echo sakiladb-cass ;;
  esac
}

# platform prints the docker run --platform flag that engine $1 needs, if any.
platform() {
  case "$1" in
    sqlserver) echo "--platform=linux/amd64" ;;
  esac
}

engines=("$@")
if [ ${#engines[@]} -eq 0 ]; then
  engines=(postgres mysql mariadb sqlserver clickhouse oracle rqlite cassandra)
fi

for engine in "${engines[@]}"; do
  if [ -z "$(cname "$engine")" ]; then
    echo "unknown engine: $engine" >&2
    exit 2
  fi
done

# Stop any of the selected engines that are already running. Engines that
# weren't selected keep running.
"$here/sakila-stop-local.sh" "${engines[@]}" &>/dev/null || true

exports=()

for engine in "${engines[@]}"; do
  tag=$(jq -r --arg e "$engine" '.[$e].tags[0]' "$config")
  port=$(jq -r --arg e "$engine" '.[$e].port' "$config")
  # The port the image listens on; defaults to port. mariadb listens on 3306
  # but is published on 3307, so it can run alongside mysql.
  cport=$(jq -r --arg e "$engine" '.[$e].container_port // .[$e].port' "$config")
  env=$(jq -r --arg e "$engine" '.[$e].env' "$config")
  dsn=$(jq -r --arg e "$engine" '.[$e].dsn' "$config")
  vars=$(jq -r --arg e "$engine" '.[$e].container_env // {} | to_entries[] | "\(.key)=\(.value)"' "$config")
  env_args=()
  while IFS= read -r var; do
    if [ -n "$var" ]; then env_args+=(--env "$var"); fi
  done <<<"$vars"
  # bash 3.2 treats an empty array as unset, hence the ${env_args[@]+...}.
  # shellcheck disable=SC2046
  docker run -d --pull always $(platform "$engine") ${env_args[@]+"${env_args[@]}"} \
    -p "$port:$cport" --name "$(cname "$engine")" "sakiladb/$engine:$tag" &>/dev/null
  exports+=("export $env=\"$dsn\"")
done

# Wait for every container to report healthy (images ship a HEALTHCHECK).
echo "Waiting for containers to become healthy..." >&2
for engine in "${engines[@]}"; do
  c="$(cname "$engine")"
  for _ in $(seq 1 60); do
    status=$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}' "$c" 2>/dev/null || echo missing)
    [ "$status" = healthy ] && break
    [ "$status" = none ] && break    # no healthcheck: don't block
    [ "$status" = missing ] && break # container gone: stop waiting
    sleep 5
  done
  echo "  $c: $(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}running{{end}}' "$c" 2>/dev/null || echo '?')" >&2
done

echo >&2
echo "# Source these into your shell, e.g.: source <(./sakila-start-local.sh)" >&2

# Emit only the `export ...` lines on stdout, so the output is safe to source.
printf '%s\n' "${exports[@]}"
