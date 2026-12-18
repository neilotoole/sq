#!/bin/sh
set -eu

arch=$1
case "$arch" in
    amd64|arm64) ;;
    *) echo "Unsupported CLI tools architecture: $arch" >&2; exit 1 ;;
esac

packaging_dir=$(cd "$(dirname "$0")" && pwd)
pins="$packaging_dir/cli-tools.json"
licenses="$packaging_dir/licenses"

download_verified() {
    url=$1
    archive=$2
    checksum_command=$3
    digest=$4
    curl -fsSL --retry 3 -o "$archive" "$url"
    printf '%s  %s\n' "$digest" "$archive" | "$checksum_command" -c -
}

workdir=$(mktemp -d)
trap 'rm -rf -- "$workdir"' EXIT
cd "$workdir"

# Match the version of the embedded DuckDB engine in go.mod.
duckdb_version=$(jq -er '.duckdb.version' "$pins")
duckdb_sha256=$(jq -er --arg arch "$arch" '.duckdb.sha256[$arch]' "$pins")
download_verified \
    "https://github.com/duckdb/duckdb/releases/download/v${duckdb_version}/duckdb-cli-linux-${arch}-musl.tar.gz" \
    duckdb.tar.gz sha256sum "$duckdb_sha256"
tar -xzf duckdb.tar.gz -C /usr/local/bin duckdb
install -Dm644 "$licenses/duckdb.txt" /usr/share/licenses/duckdb/LICENSE
install -m644 "$licenses/duckdb-$duckdb_version.NOTICES.txt" /usr/share/licenses/duckdb/THIRD-PARTY-NOTICES

databricks_version=$(jq -er '.databricks.version' "$pins")
databricks_sha256=$(jq -er --arg arch "$arch" '.databricks.sha256[$arch]' "$pins")
download_verified \
    "https://github.com/databricks/cli/releases/download/v${databricks_version}/databricks_cli_${databricks_version}_linux_${arch}.tar.gz" \
    databricks.tar.gz sha256sum "$databricks_sha256"
tar -xzf databricks.tar.gz databricks LICENSE
install -m755 databricks /usr/local/bin/databricks
install -Dm644 LICENSE /usr/share/licenses/databricks-cli/LICENSE
install -m644 "$licenses/databricks-$databricks_version.NOTICES.txt" /usr/share/licenses/databricks-cli/THIRD-PARTY-NOTICES

# The upstream clickhouse-client command is a symlink to this binary.
clickhouse_version=$(jq -er '.clickhouse.version' "$pins")
clickhouse_sha512=$(jq -er --arg arch "$arch" '.clickhouse.sha512[$arch]' "$pins")
clickhouse_package="clickhouse-common-static-${clickhouse_version}"
download_verified \
    "https://packages.clickhouse.com/tgz/stable/${clickhouse_package}-${arch}.tgz" \
    clickhouse.tgz sha512sum "$clickhouse_sha512"
clickhouse_docs="$clickhouse_package/usr/share/doc/clickhouse-common-static"
tar -xzf clickhouse.tgz "$clickhouse_package/usr/bin/clickhouse" \
    "$clickhouse_docs/LICENSE" "$clickhouse_docs/AUTHORS"
chown 0:0 "$clickhouse_package/usr/bin/clickhouse"
mv "$clickhouse_package/usr/bin/clickhouse" /usr/local/bin/clickhouse
ln -s clickhouse /usr/local/bin/clickhouse-client
install -Dm644 "$clickhouse_docs/LICENSE" /usr/share/licenses/clickhouse/LICENSE
install -m644 "$clickhouse_docs/AUTHORS" /usr/share/licenses/clickhouse/AUTHORS
clickhouse_licenses=$(jq -er '.clickhouse.lgpl_libraries | to_entries[] | "\(.key)/\(.value.license_file)"' "$pins")
while IFS= read -r license_path; do
    install -Dm644 "$licenses/clickhouse/$license_path" "/usr/share/licenses/clickhouse/$license_path"
done <<EOF
$clickhouse_licenses
EOF
install -m644 "$packaging_dir/clickhouse-sources.md" /usr/share/licenses/clickhouse/SOURCE.md
