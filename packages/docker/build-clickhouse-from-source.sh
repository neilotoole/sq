#!/usr/bin/env bash
# Run from the extracted archive root. See README.md for the build prerequisites.
set -euo pipefail

case "${1:-$(uname -m)}" in
  amd64|x86_64) arch=x86_64 ;;
  arm64|aarch64) arch=aarch64 ;;
  *) echo "Expected amd64 or arm64" >&2; exit 1 ;;
esac

source_dir="$(pwd)/ClickHouse"
build_dir="$(pwd)/build-$arch"

# The archive has no Git metadata. The upstream license helper accepts the
# source root, so pass it explicitly instead of relying on git rev-parse.
# shellcheck disable=SC2016  # Match the upstream shell variable literally.
sed -i 's|^\${ROOT_PATH}/utils/list-licenses/list-licenses.sh |"${ROOT_PATH}/utils/list-licenses/list-licenses.sh" "$ROOT_PATH" |' \
  "$source_dir/src/Storages/System/StorageSystemLicenses.sh"

# Use the release's static musl toolchain and enable the LGPL libraries.
# Build without the optional upstream PGO/BOLT profiles or split debug files.
cmake -G Ninja -S "$source_dir" -B "$build_dir" \
  -DCMAKE_TOOLCHAIN_FILE="$source_dir/cmake/linux/toolchain-$arch.cmake" \
  -DCMAKE_C_COMPILER="${CC:-clang-23}" \
  -DCMAKE_CXX_COMPILER="${CXX:-clang++-23}" \
  -DCMAKE_BUILD_TYPE=None -DUSE_MUSL=ON -DENABLE_MYSQL=ON \
  -DENABLE_HDFS=ON -DENABLE_GSASL_LIBRARY=ON -DENABLE_NLP=ON -DENABLE_SSH=ON \
  -DCLICKHOUSE_OFFICIAL_BUILD=1 -DENABLE_THINLTO=1 -DCOMPILER_CACHE=disabled \
  -DENABLE_TESTS=0 -DENABLE_LEXER_TEST=0 -DENABLE_UTILS=0 \
  -DCMAKE_FIND_PACKAGE_NO_PACKAGE_REGISTRY=ON
cmake --build "$build_dir" --target clickhouse
"$build_dir/programs/clickhouse" local -q "
  SELECT throwIf(count() != 3) FROM system.build_options
  WHERE name IN ('USE_MYSQL', 'USE_HDFS', 'USE_NLP') AND value = '1'"
