#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

go tool -modfile=tools/vacuum/go.mod vacuum schema lint \
  --no-banner --no-style --no-update-check --remote=false --fail-severity warn \
  -r tools/vacuum/jsonschema.yaml jsonschema/cmd

# Use the checkout's pinned CLI even if another jsonschema is on PATH.
cli=(bun run --bun ./node_modules/@sourcemeta/jsonschema/npm/cli.js)
"${cli[@]}" metaschema jsonschema/cmd
# Go comments end in periods. Keep explicit types alongside enums and constants
# for readers and code generators. Handwritten examples are planned for rev2.
"${cli[@]}" lint jsonschema/cmd \
  --exclude description_trailing_period \
  --exclude enum_with_type \
  --exclude const_with_type \
  --exclude top_level_examples
