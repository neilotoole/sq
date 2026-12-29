#!/usr/bin/env bash

# Stops the containers started by sakila-start-local.sh.
#
# Usage:
#
#   ./sakila-stop-local.sh                  # every engine
#   ./sakila-stop-local.sh postgres mysql   # just these
#
# Engine names are the keys of .github/sakila-db.json.

set -uo pipefail

# cname prints the container name for engine $1, or nothing for an unknown
# engine. Works with the macOS system bash (3.2), which has no associative
# arrays. Keep in sync with sakila-start-local.sh.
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

for engine in "${engines[@]}"; do
  docker rm -f "$(cname "$engine")"
done
