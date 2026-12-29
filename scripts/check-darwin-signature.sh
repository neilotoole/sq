#!/usr/bin/env bash
# Verify that sq's macOS release binaries are signed, notarized and able to run.
#
# Usage:
#   check-darwin-signature.sh <binary>...
#
# Run by the binaries-darwin release job on the GoReleaser output, so that a bad
# signature stops the job before it uploads the binaries. GoReleaser can't be
# relied on for this: it skips signing if the certificate is missing, and
# notarization if one of the notary secrets is, and succeeds either way.
#
# For each binary, checks that:
#   - it has a valid signature from sq's Developer ID Application certificate,
#     with the hardened runtime and a secure timestamp
#   - its entitlements are exactly those in packages/macos/sq.entitlements
#   - Apple has notarized it
#   - it starts. The hardened runtime can kill a binary that lacks an
#     entitlement it needs, even though its signature is valid.
#
# Needs macOS and network access. On an arm64 Mac, the amd64 binary needs
# Rosetta.
set -euo pipefail

if [ "$#" -eq 0 ]; then
  echo "usage: $0 <binary>..." >&2
  exit 2
fi

# The Apple Developer team that signs sq.
team="KY4LAGE98R"

# Apple's own requirement for Developer ID Application, plus the team. The two
# OIDs mark the Developer ID intermediate and leaf certificates.
requirement="anchor apple generic"
requirement+=" and certificate 1[field.1.2.840.113635.100.6.2.6] exists"
requirement+=" and certificate leaf[field.1.2.840.113635.100.6.1.13] exists"
requirement+=" and certificate leaf[subject.OU] = \"$team\""

# Apple can take a moment to make a new notarization ticket available.
notarized_attempts=6
notarized_delay=10

root="$(cd "$(dirname "$0")/.." && pwd)"
entitlements="$root/packages/macos/sq.entitlements"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

fail=0

# err reports a failed check for the binary being checked. An annotation only
# shows its first line, so a multi-line message is joined into one.
err() {
  echo "::error::$bin: ${1//$'\n'/ }"
  fail=1
}

# is_notarized asks Apple whether the binary at $1 is notarized. The ticket
# can't be stapled to a bare binary, so this needs the network. If it fails,
# notarized_err is codesign's last error, which may be about the lookup.
is_notarized() {
  local i
  for ((i = 1; i <= notarized_attempts; i++)); do
    if notarized_err="$(codesign --verify --check-notarization -R="notarized" "$1" 2>&1)"; then
      return 0
    fi
    if [ "$i" -lt "$notarized_attempts" ]; then
      sleep "$notarized_delay"
    fi
  done
  return 1
}

plutil -convert xml1 -o "$tmp/want.plist" "$entitlements"

for bin in "$@"; do
  # Without a slash, bash would run the sq on PATH instead of this file.
  case "$bin" in
    */*) ;;
    *) bin="./$bin" ;;
  esac

  if ! out="$(codesign --verify --strict -R="$requirement" "$bin" 2>&1)"; then
    err "not validly signed with the Developer ID certificate of team $team: $out"
    # The remaining checks would only repeat this failure.
    continue
  fi
  echo "ok: $bin: signed by team $team"

  info="$(codesign --display --verbose=2 "$bin" 2>&1)"
  if grep -qE '^CodeDirectory .*flags=0x[0-9a-f]+\([a-z,-]*runtime' <<< "$info"; then
    echo "ok: $bin: hardened runtime"
  else
    err "the hardened runtime isn't enabled"
  fi
  # A signature without a secure timestamp has "Signed Time=" instead.
  if grep -q '^Timestamp=' <<< "$info"; then
    echo "ok: $bin: secure timestamp"
  else
    err "the signature has no secure timestamp"
  fi

  if codesign --display --entitlements - --xml "$bin" 2> /dev/null \
    | plutil -convert xml1 -o "$tmp/got.plist" - > /dev/null 2>&1 \
    && diff -u "$tmp/want.plist" "$tmp/got.plist"; then
    echo "ok: $bin: entitlements"
  else
    err "the entitlements differ from packages/macos/sq.entitlements"
  fi

  if is_notarized "$bin"; then
    echo "ok: $bin: notarized"
  else
    err "couldn't confirm that Apple notarized it. Check the MACOS_NOTARY_* secrets and GoReleaser's log. codesign said: $notarized_err"
  fi

  if version="$("$bin" --config "$tmp/config" version 2>&1)"; then
    echo "ok: $bin: runs ($(head -n 1 <<< "$version"))"
  else
    err "doesn't run, check packages/macos/sq.entitlements: ${version:-no output}"
  fi
done

exit "$fail"
