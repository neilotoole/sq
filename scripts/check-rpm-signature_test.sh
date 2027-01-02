#!/usr/bin/env bash
# Hermetic test for check-rpm-signature.sh.
#
# testdata/rpm-signature has two small packages, one of them signed with key.asc,
# a throwaway key. Needs rpmkeys: without it, the test is skipped, except in CI.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
script="$here/check-rpm-signature.sh"
testdata="$here/testdata/rpm-signature"
fingerprint=4D4332719850629708D12FC20362572F2E6AA5BE

if ! command -v rpmkeys >/dev/null && [ -z "${CI:-}" ]; then
  echo "check-rpm-signature_test: SKIP: rpmkeys isn't installed"
  exit 0
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

fail() {
  echo "check-rpm-signature_test: FAIL: $*" >&2
  cat "$tmp/out" >&2
  exit 1
}

# want STATUS TEXT ARG...: run the script, and check its exit status and output.
want() {
  local status="$1" text="$2" rc=0
  shift 2
  bash "$script" "$@" >"$tmp/out" 2>&1 || rc=$?
  [ "$rc" = "$status" ] || fail "exit status $rc, not $status: $*"
  grep -qF -- "$text" "$tmp/out" || fail "no \"$text\" in the output: $*"
}

test_key=(--key "$testdata/key.asc" "$fingerprint")
signed="$testdata/signed.rpm" unsigned="$testdata/unsigned.rpm"

want 0 "ok: $signed: signed with $fingerprint" "${test_key[@]}" "$signed"
want 1 "$unsigned isn't signed" "${test_key[@]}" "$unsigned"

# One bad package fails the run, wherever it is in the list.
want 1 "$unsigned isn't signed" "${test_key[@]}" "$unsigned" "$signed"
want 1 "$unsigned isn't signed" "${test_key[@]}" "$signed" "$unsigned"

# Validly signed, but not with our key. This also checks that the key we publish
# has the expected fingerprint.
want 1 "$signed isn't signed with 0F498F79EAE1DCC08BAE025F2EED1528503DD05F" "$signed"

# Changed after it was signed: the last byte is part of the payload.
cp "$signed" "$tmp/changed.rpm"
printf 'X' | dd of="$tmp/changed.rpm" bs=1 seek="$(($(wc -c <"$signed") - 1))" conv=notrunc 2>/dev/null
want 1 "changed.rpm isn't signed" "${test_key[@]}" "$tmp/changed.rpm"

# The wrong key in the file, or a second one.
want 1 "has key $fingerprint, not ABCD" --key "$testdata/key.asc" ABCD "$signed"
cat "$testdata/key.asc" "$here/../site/static/package-signing-key.asc" >"$tmp/two.asc"
want 1 "has key $fingerprint, 0F49" --key "$tmp/two.asc" "$fingerprint" "$signed"

want 1 "missing.rpm isn't signed" "${test_key[@]}" "$tmp/missing.rpm"
want 2 "usage:"
want 2 "usage:" "${test_key[@]}"

echo "check-rpm-signature_test: PASS"
