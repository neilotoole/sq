#!/usr/bin/env bash
# Build the Hugo site and check its generated links with lychee.

set -euo pipefail

scope="${LYCHEE_SCOPE:-full}"
if [[ -n "${1:-}" ]]; then
  scope="$1"
fi

if [[ "${scope}" != "internal" && "${scope}" != "full" ]]; then
  echo "Usage: $0 [internal|full]" >&2
  echo "LYCHEE_SCOPE may also select the scope (default: full)." >&2
  exit 2
fi

hugo="./node_modules/.bin/hugo/hugo"
lychee="./node_modules/.bin/lychee"
config="./lychee.toml"
lint_dir="./.serve-lint"

if [[ ! -f "${config}" ]]; then
  echo "Required link-check dependency not found: ${config}" >&2
  echo "Run 'make deps' (or 'make deps-links' for link-only installs) from site/ first." >&2
  exit 1
fi

for bin in "${hugo}" "${lychee}"; do
  if [[ ! -x "${bin}" ]]; then
    echo "Required link-check dependency not found or not executable: ${bin}" >&2
    echo "Run 'make deps' (or 'make deps-links' for link-only installs) from site/ first." >&2
    exit 1
  fi
done

rm -rf "${lint_dir}"
"${hugo}" --gc --minify --destination "${lint_dir}"
./scripts/stage-jsonschema.sh "${lint_dir}"

site_root="$(cd "${lint_dir}" && pwd -P)"
site_url="$(bun -e \
  'import { pathToFileURL } from "node:url"; console.log(pathToFileURL(process.argv.at(-1)).href)' \
  "${site_root}")"
# Only the current collection is local. Exempt known historical revisions and
# production aliases after lychee remaps both absolute and site-relative links.
# shellcheck disable=SC2016
schema_exclusions="$(bun -e '
  import { readdir } from "node:fs/promises";
  const [siteURL, siteRoot] = process.argv.slice(-2);
  const schemaRoot = `${siteRoot}/jsonschema`;
  const { revisions } = await Bun.file(`${schemaRoot}/revisions.json`).json();
  const stagedEntries = await readdir(schemaRoot, { withFileTypes: true });
  const current = stagedEntries.find((entry) => entry.isDirectory()).name;
  const escapeRegex = (value) => value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const unstaged = ["dev", ...Object.keys(revisions)]
    .filter((revision) => revision !== current)
    .map(escapeRegex);
  const aliases = ["latest", "v[0-9]+\\.[0-9]+\\.[0-9]+", ...unstaged];
  console.log(`^${escapeRegex(siteURL)}/jsonschema/(?:${aliases.join("|")})(?:[/?#]|$)`);
' "${site_url}" "${site_root}")"
args=(
  --config "${config}"
  --root-dir "${site_root}"
  --remap "^https://sq\\.io/ ${site_url}/"
  --exclude "${schema_exclusions}"
)

if [[ "${scope}" == "internal" ]]; then
  args+=(--offline)
fi

echo "Checking generated site links (scope=${scope})"
"${lychee}" "${args[@]}" "${lint_dir}/**/*.html"
