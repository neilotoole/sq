#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

# The group tree recurses through an optional array. Both validators
# exercise valid and invalid descendants in the schema tests.
go tool -modfile=tools/vacuum/go.mod vacuum schema lint --ignore-array-circle-ref \
  --no-banner --no-style --no-update-check --remote=false --fail-severity warn \
  -r tools/vacuum/jsonschema.yaml jsonschema/cmd

# Use the checkout's pinned CLI even if another jsonschema is on PATH.
cli=(bun run --bun ./node_modules/@sourcemeta/jsonschema/npm/cli.js)
"${cli[@]}" metaschema jsonschema/cmd
# Source options and collection keys such as conn.max-open and active.source
# use the literal configuration keys emitted by sq.
# Go comments end in periods. Keep explicit types alongside enums and constants
# for readers and code generators.
"${cli[@]}" lint jsonschema/cmd --exclude simple_properties_identifiers \
  --exclude description_trailing_period \
  --exclude enum_with_type \
  --exclude const_with_type
