#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

# Vacuum requires either files or directories. Pass both linters the same
# files, excluding the catalog and release inventory.
schemas=()
while IFS= read -r -d '' path; do
  schemas+=("$path")
done < <(find jsonschema -type f -name '*.schema.json' -print0)
if (( ${#schemas[@]} == 0 )); then
  echo "No JSON Schemas found" >&2
  exit 1
fi

# The group tree recurses through an optional array. Both validators
# exercise valid and invalid descendants in the schema tests.
go tool -modfile=tools/vacuum/go.mod vacuum schema lint --ignore-array-circle-ref \
  --no-banner --no-style --no-update-check --remote=false --fail-severity warn \
  --ignore-file tools/vacuum/recursive-layout.yaml -r tools/vacuum/jsonschema.yaml "${schemas[@]}"

# Use the checkout's pinned CLI even if another jsonschema is on PATH.
cli=(bun run --bun ./node_modules/@sourcemeta/jsonschema/npm/cli.js)
"${cli[@]}" metaschema "${schemas[@]}"
# Source options and collection keys such as conn.max-open and active.source
# use the literal configuration keys emitted by sq.
# Go comments end in periods. Keep explicit types alongside enums and constants
# for readers and code generators.
"${cli[@]}" lint "${schemas[@]}" --exclude simple_properties_identifiers \
  --exclude description_trailing_period \
  --exclude enum_with_type \
  --exclude const_with_type
