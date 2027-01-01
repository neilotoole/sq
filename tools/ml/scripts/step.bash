#!/bin/bash

# -----------------------------------------------------------------------------------------------------------
# Script Name: step.bash
#
# Runs a command as one step of a make target: a spinner while it runs, then a line that says it's done. The
# command's output shows only if it fails.
#
# Usage: bash scripts/step.bash "Installing packages" "Packages are installed" some_command [args]
# -----------------------------------------------------------------------------------------------------------

set -uo pipefail

# shellcheck source=/dev/null
source "$(dirname "$0")/log.bash"

doing=$1
did=$2
shift 2

output=$(mktemp)
trap 'rm -f "$output"' EXIT
trap 'kill "$pid" 2>/dev/null; printf "\r\033[K" >&2; exit 130' INT TERM

start=$SECONDS
"$@" >"$output" 2>&1 &
pid=$!
if [[ -t 2 ]]; then
  tick=0
  while kill -0 "$pid" 2>/dev/null; do
    printf '\r\033[K   %b%s%b  %b%s%b' "$BLUE" "$(log_spinner_frame "$tick")" "$RESET" "$DIM" "$doing" "$RESET" >&2
    tick=$((tick + 1))
    sleep 0.1
  done
  printf '\r\033[K' >&2
fi

if wait "$pid"; then
  took=$((SECONDS - start))
  if ((took >= 2)); then
    did="$did ${RESET}${DIM}(${took}s)"
  fi
  log_indent log_success "$did"
else
  code=$?
  log_indent log_error "$doing: failed"
  echo ""
  sed 's/^/     /' "$output"
  exit "$code"
fi
