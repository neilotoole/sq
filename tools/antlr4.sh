#!/usr/bin/env bash
# Run the pinned ANTLR tool, which generates the SLQ and SQLite parsers. On the first run it
# downloads the complete JAR from Maven Central, verifies its SHA-256, and caches it under
# cache/antlr/ at the repo root. Arguments are passed to org.antlr.v4.Tool.
#
# To change the version, update both values below and regenerate the parsers with make gen. The
# Go runtime, github.com/antlr4-go/antlr/v4 in go.mod, must be compatible with it.

set -euo pipefail

version=4.13.0
checksum=bc6f4abc0d225a27570126c51402569f000a8deda3487b70e7642840e570e4a6

jar_name="antlr4-${version}-complete.jar"
cache_dir="$(dirname "${BASH_SOURCE[0]}")/../cache/antlr"
jar="${cache_dir}/${jar_name}"

if [[ ! -f "$jar" ]]; then
  mkdir -p "$cache_dir"
  # Keep the temporary file on the same filesystem for an atomic rename.
  tmp_dir="$(mktemp -d "${cache_dir}/install.XXXXXX")"
  trap 'rm -rf "$tmp_dir"' EXIT

  echo "Downloading ANTLR ${version}." >&2
  curl -fsSL --retry 3 -o "${tmp_dir}/${jar_name}" \
    "https://repo1.maven.org/maven2/org/antlr/antlr4/${version}/${jar_name}"

  # Read from stdin so checksum output is independent of the file path.
  if command -v sha256sum >/dev/null 2>&1; then
    actual_checksum="$(sha256sum < "${tmp_dir}/${jar_name}")"
  else
    actual_checksum="$(shasum -a 256 < "${tmp_dir}/${jar_name}")"
  fi
  if [[ "${actual_checksum%% *}" != "$checksum" ]]; then
    echo "ANTLR checksum mismatch for ${jar_name}." >&2
    exit 1
  fi

  mv -f "${tmp_dir}/${jar_name}" "$jar"
  rm -rf "$tmp_dir"
  trap - EXIT
fi

exec java -Xmx500M -cp "${jar}${CLASSPATH:+:$CLASSPATH}" org.antlr.v4.Tool "$@"
