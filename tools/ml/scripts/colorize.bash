#!/bin/bash

# -----------------------------------------------------------------------------------------------------------
# Script Name: colorize.bash
#
# Turns the output of `go test -v` into a line per test, with the functions in log.bash. Other lines, such as
# the reason for a failure, stay as they are.
#
# Usage: go test -v ./... 2>&1 | bash scripts/colorize.bash
# -----------------------------------------------------------------------------------------------------------

# shellcheck source=/dev/null
source "$(dirname "$0")/log.bash"

tests=0
while IFS= read -r line || [[ -n "$line" ]]; do
  case "$line" in
    "=== "* | PASS | FAIL | "") ;;
    "--- PASS: "*)
      tests=$((tests + 1))
      name=${line#--- PASS: }
      log_indent log_success "${name% (*}"
      ;;
    "--- FAIL: "*)
      tests=$((tests + 1))
      name=${line#--- FAIL: }
      log_indent log_error "${name% (*}"
      ;;
    "--- SKIP: "*)
      name=${line#--- SKIP: }
      log_indent log_warning "${name% (*}: skipped"
      ;;
    "ok  "$'\t'* | "FAIL"$'\t'*)
      echo ""
      log_indent log_dim "Ran $tests tests in ${line##*$'\t'}"
      ;;
    *) printf '     %s\n' "$line" ;;
  esac
done
