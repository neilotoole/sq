#!/usr/bin/env bash
# Post-deploy smoke checks against production sq.io.
#
# Usage: smoke-production.sh [BASE_URL]
# Default BASE_URL: https://sq.io
set -euo pipefail

BASE_URL="${1:-https://sq.io}"
BASE_URL="${BASE_URL%/}"

fail() {
	echo "smoke-production: FAIL: $1" >&2
	exit 1
}

pass() {
	echo "smoke-production: PASS: $1"
}

# For a problem that shouldn't fail a release.
warn() {
	echo "smoke-production: WARN: $1" >&2
	if [[ -n "${GITHUB_ACTIONS:-}" ]]; then
		echo "::warning title=sq.io smoke check::$1"
	fi
}

HTML=$(curl -fsS "${BASE_URL}/") || fail "homepage fetch failed"

if echo "${HTML}" | grep -q 'gh-stars\.min'; then
	fail "homepage still references gh-stars.min.js"
fi
pass "no legacy gh-stars.min.js"

if echo "${HTML}" | grep -q 'sq-version\.min'; then
	fail "homepage still references sq-version.min.js"
fi
pass "no legacy sq-version.min.js"

if ! echo "${HTML}" | grep -qE 'navbar-version[^>]*>v[0-9]+\.[0-9]+\.[0-9]+'; then
	fail "baked version badge (navbar-version > vX.Y.Z) not found"
fi
pass "baked version badge present"

if ! echo "${HTML}" | grep -qE 'gh-stars-count[^>]*>[0-9][0-9.]*k?'; then
	fail "baked star count (gh-stars-count) not found"
fi
pass "baked star count present"

VERSION_JSON=$(curl -fsS "${BASE_URL}/version") || fail "/version fetch failed"
if ! echo "${VERSION_JSON}" | jq -e '.["latest-version"] | test("^[0-9]+\\.[0-9]+\\.[0-9]+$")' >/dev/null; then
	fail "/version JSON missing valid latest-version"
fi
pass "/version JSON valid"

CSP=$(curl -fsSI "${BASE_URL}/" | tr -d '\r' | grep -i '^content-security-policy:' || true)
if [[ -z "${CSP}" ]]; then
	fail "Content-Security-Policy header missing"
fi
if ! echo "${CSP}" | grep -qi 'cdn\.vemetric\.com'; then
	fail "CSP missing cdn.vemetric.com in script-src"
fi
if ! echo "${CSP}" | grep -qi 'hub\.vemetric\.com'; then
	fail "CSP missing hub.vemetric.com in connect-src"
fi
if ! echo "${CSP}" | grep -qi 'www\.google\.com'; then
	fail "CSP missing www.google.com in connect-src (GA4 /g/collect)"
fi
pass "CSP includes Vemetric and GA4 domains"

CACHE=$(curl -fsSI "${BASE_URL}/" | tr -d '\r' | grep -i '^cache-control:' || true)
if [[ -z "${CACHE}" ]]; then
	fail "Cache-Control header missing on /"
fi
if ! echo "${CACHE}" | grep -qiE 'max-age=0|must-revalidate'; then
	fail "homepage Cache-Control should revalidate (got: ${CACHE})"
fi
pass "homepage Cache-Control allows revalidation"

# /install.sh redirects to the install.sh attached to the latest release
# (static/_redirects). Check the redirect itself, then that it ends in the
# script.
REDIRECTS="$(dirname "$0")/../static/_redirects"
WANT_LOCATION=$(awk '$1 == "/install.sh" { print $2 }' "${REDIRECTS}")
[[ -n "${WANT_LOCATION}" ]] || fail "no /install.sh rule in ${REDIRECTS}"
WANT_STATUS=$(awk '$1 == "/install.sh" { print $3 }' "${REDIRECTS}")
INSTALL_HEADERS=$(curl -sS -o /dev/null -D - "${BASE_URL}/install.sh" | tr -d '\r') ||
	fail "/install.sh fetch failed"
INSTALL_STATUS=$(echo "${INSTALL_HEADERS}" | awk 'NR == 1 { print $2 }')
if [[ "${INSTALL_STATUS}" != "${WANT_STATUS}" ]]; then
	fail "/install.sh status ${INSTALL_STATUS}, want ${WANT_STATUS}"
fi
INSTALL_LOCATION=$(echo "${INSTALL_HEADERS}" | grep -i '^location:' | awk '{ print $2 }' || true)
if [[ "${INSTALL_LOCATION}" != "${WANT_LOCATION}" ]]; then
	fail "/install.sh redirects to ${INSTALL_LOCATION}, want ${WANT_LOCATION}"
fi
INSTALL_CACHE=$(echo "${INSTALL_HEADERS}" | grep -i '^cache-control:' || true)
# Match the whole directive: max-age=060 is 60 seconds, not 0.
if ! echo "${INSTALL_CACHE}" | grep -qiE '(^|[,:[:space:]])max-age=0([,[:space:]]|$)'; then
	fail "/install.sh Cache-Control should be max-age=0 (got: ${INSTALL_CACHE})"
fi
pass "/install.sh redirects (${INSTALL_STATUS}, max-age=0) to ${WANT_LOCATION}"

INSTALL_SH=$(curl -fsSL "${BASE_URL}/install.sh") || fail "/install.sh does not resolve to a file"
if [[ "${INSTALL_SH}" != '#!'* ]]; then
	fail "/install.sh does not resolve to a shell script"
fi
pass "/install.sh resolves to a shell script"

# The data for the cards on GitHub links: the hourly file, which Netlify gets from
# the site-link-hovercard branch, and the copy that the build saves. The links work
# without them, so only warn.
for path in /link-hovercard/cards.json /link-hovercard-saved/cards.json; do
	if curl -fsS --max-time 20 "${BASE_URL}${path}" | jq -e '.version == 1 and any(.cards[]; . != null)' >/dev/null; then
		pass "${path} has GitHub link cards"
	else
		warn "${path} has no GitHub link cards"
	fi
done

echo "smoke-production: all required checks passed (${BASE_URL})"
