#!/bin/sh
set -eu

arch=$1
# ClickHouse publishes SHA-512 files alongside its tarballs. GitHub publishes
# the DuckDB and Databricks SHA-256 digests in their tagged release metadata.
case "$arch" in
    amd64)
        duckdb_sha256=a4b71ca703c143b1ee198a1d2d4c49778fc6660157098782acb94973a3ebcea1
        clickhouse_sha512=bc7c217ed756031a99d6c50314e060f9f5632de654db7c8166385fc865d37b358fe229510808e2b5270a8dc5f46c5ef8e98fb9a17b39143abe6be952665a8a1a
        databricks_sha256=995659818ef0d55b6f7727927237b7ae0eed403e1fb93e723697e28118dbc18b
        ;;
    arm64)
        duckdb_sha256=70b9c629688ba8a76e15021b4b9e2ee5687e04d835d2d2f14367ea698bcca913
        clickhouse_sha512=832cf7e134a73362ccd8477a1f00055f030a017df894d2adfc7922ae497e986763241918a9f34e9992becc925953e0ccb0078127133245c18c4c8f1f436d270c
        databricks_sha256=b8986af38fe873d0c025ff587b98d5eca6943ba0511e025018e849ac2cb7bbc8
        ;;
    *) echo "Unsupported CLI tools architecture: $arch" >&2; exit 1 ;;
esac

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
duckdb_version=2.0.1
download_verified \
    "https://github.com/duckdb/duckdb/releases/download/v${duckdb_version}/duckdb-cli-linux-${arch}-musl.tar.gz" \
    duckdb.tar.gz sha256sum "$duckdb_sha256"
tar -xzf duckdb.tar.gz -C /usr/local/bin duckdb

databricks_version=1.31.0
download_verified \
    "https://github.com/databricks/cli/releases/download/v${databricks_version}/databricks_cli_${databricks_version}_linux_${arch}.tar.gz" \
    databricks.tar.gz sha256sum "$databricks_sha256"
tar -xzf databricks.tar.gz databricks LICENSE
install -m755 databricks /usr/local/bin/databricks
install -Dm644 LICENSE /usr/share/licenses/databricks-cli/LICENSE

# The upstream clickhouse-client command is a symlink to this binary.
clickhouse_version=26.11.21.36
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
