#!/usr/bin/env bash
# Smoke-tests an sq Docker image that is already local (pulled or loaded). It
# runs the image with --pull=never, so docker run never pulls it implicitly and
# a missing image fails.
#
#   scripts/docker-smoke-test.sh IMAGE slim|full VERSION
#
# Checks that sq reports VERSION, that the tools shared by both variants run,
# and that the database clients are present in full and absent in slim. The
# release canary (test-install.yml) runs it against the published images, and
# docker-smoke.yml runs it against images built from a PR.
#
# To test an image for another platform under QEMU, set
# DOCKER_DEFAULT_PLATFORM, for example to linux/arm64.
set -euo pipefail

if [ "$#" -ne 3 ]; then
  echo "Usage: $0 IMAGE slim|full VERSION" >&2
  exit 2
fi
image=$1
variant=$2
version=$3

case "$variant" in
  slim | full) ;;
  *)
    echo "Unknown variant: $variant" >&2
    exit 2
    ;;
esac

# entrypoint.sh exec's its args, so pass the full `sq version` command.
got="$(docker run --rm --pull=never "$image" sq version | awk '{print $2}')"
if [ "$got" != "$version" ]; then
  echo "Expected sq $version from $image but got: $got" >&2
  exit 1
fi
echo "OK: Docker image $image reports $got"

yaml_name="$(printf 'name: sq\n' | docker run --rm --pull=never -i "$image" yq -er '.name')"
if [ "$yaml_name" != sq ]; then
  echo "Expected yq to extract sq from YAML but got: $yaml_name" >&2
  exit 1
fi
echo "OK: Docker image $image runs yq"

sqlite_result="$(docker run --rm --pull=never "$image" sqlite3 :memory: 'SELECT 42')"
if [ "$sqlite_result" != 42 ]; then
  echo "Expected sqlite3 to return 42 but got: $sqlite_result" >&2
  exit 1
fi
echo "OK: Docker image $image runs sqlite3"

if [ "$variant" = slim ]; then
  docker run --rm --pull=never --network none "$image" sh -ec '
    for tool in vim psql mysql sqlcmd duckdb clickhouse-client databricks; do
      if command -v "$tool"; then
        echo "Unexpected tool in slim image: $tool" >&2
        exit 1
      fi
    done
  '
  echo "OK: Docker image $image has no full-only clients"
  exit 0
fi

docker run --rm --pull=never "$image" sqlcmd '-?' > /dev/null
docker run --rm --pull=never "$image" vim --version > /dev/null
docker run --rm --pull=never "$image" psql --version
docker run --rm --pull=never "$image" mysql --version
docker run --rm --pull=never --network none "$image" sh -ec '
  sq add --handle @smoke duckdb:///tmp/smoke.duckdb
  sq sql --src @smoke "CREATE TABLE smoke AS SELECT 42 AS n"
  result="$(duckdb -batch -readonly -csv -noheader /tmp/smoke.duckdb -c "SELECT n FROM smoke")"
  if [ "$result" != 42 ]; then
    echo "Expected DuckDB to read 42 from the database created by sq but got: $result" >&2
    exit 1
  fi
'
echo "OK: Docker image $image runs duckdb on a database created by sq"
docker run --rm --pull=never --network none "$image" clickhouse-client --version
docker run --rm --pull=never --network none "$image" databricks warehouses list --help > /dev/null
echo "OK: Docker image $image runs the ClickHouse and Databricks clients"
