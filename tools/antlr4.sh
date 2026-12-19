#!/usr/bin/env bash
# Run the pinned ANTLR tool, which generates the SLQ and SQLite parsers. On the first run it
# downloads the complete JAR from Maven Central with curl and caches it under cache/antlr/ at the
# repo root. Every run verifies the JAR's SHA-256, and a cached JAR that doesn't match is
# downloaded again. Arguments are passed to org.antlr.v4.Tool.
#
# To change the version, update both values below and regenerate the parsers with make gen. The
# Go runtime, github.com/antlr4-go/antlr/v4 in go.mod, must be compatible with it.

set -euo pipefail

version=4.13.0
checksum=bc6f4abc0d225a27570126c51402569f000a8deda3487b70e7642840e570e4a6

jar_name="antlr4-${version}-complete.jar"
cache_dir="$(dirname "${BASH_SOURCE[0]}")/../cache/antlr"
jar="${cache_dir}/${jar_name}"

if ! command -v java >/dev/null 2>&1; then
  echo "ANTLR needs Java, and java isn't on PATH." >&2
  exit 1
fi

if command -v sha256sum >/dev/null 2>&1; then
  sha256_cmd=(sha256sum)
elif command -v shasum >/dev/null 2>&1; then
  sha256_cmd=(shasum -a 256)
else
  echo "Verifying the ANTLR JAR needs sha256sum or shasum, and neither is on PATH." >&2
  exit 1
fi

# Print the SHA-256 of a file, or nothing if it can't be read. Read from stdin so the output
# doesn't include the path.
sha256() {
  local sum
  sum="$("${sha256_cmd[@]}" < "$1")" || return
  printf '%s\n' "${sum%% *}"
}

if [[ ! -f "$jar" || "$(sha256 "$jar")" != "$checksum" ]]; then
  mkdir -p "$cache_dir"
  # Keep the temporary file on the same filesystem for an atomic rename.
  tmp_dir="$(mktemp -d "${cache_dir}/install.XXXXXX")"
  trap 'rm -rf "$tmp_dir"' EXIT

  echo "Downloading ANTLR ${version}." >&2
  curl -fsSL --retry 3 -o "${tmp_dir}/${jar_name}" \
    "https://repo1.maven.org/maven2/org/antlr/antlr4/${version}/${jar_name}"

  if ! actual_checksum="$(sha256 "${tmp_dir}/${jar_name}")"; then
    echo "Couldn't compute the SHA-256 of ${jar_name}." >&2
    exit 1
  fi
  if [[ "$actual_checksum" != "$checksum" ]]; then
    echo "ANTLR checksum mismatch for ${jar_name}." >&2
    exit 1
  fi

  mv -f "${tmp_dir}/${jar_name}" "$jar"
  rm -rf "$tmp_dir"
  trap - EXIT
fi

exec java -Xmx500M -cp "${jar}${CLASSPATH:+:$CLASSPATH}" org.antlr.v4.Tool "$@"
