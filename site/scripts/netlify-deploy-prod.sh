#!/usr/bin/env bash
# Upload site/public to Netlify production and poll until ready.
#
# Usage: netlify-deploy-prod.sh "Deploy message"
#
# Run only from site-publish-netlify.yml after make ci and make jsonschemer.
# DEV is the pinned master commit. RELEASE is empty for manual master builds.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SITE_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
LOG_BASH="${SCRIPT_DIR}/log.bash"

if [[ -f "${LOG_BASH}" ]]; then
	# shellcheck disable=SC1090
	source "${LOG_BASH}"
else
	log_info() { echo "$*"; }
	log_error() { echo "ERROR: $*" >&2; }
	log_indent() { "$@"; }
	log_dim() { echo "$*"; }
	log_info_dim() { echo "  $*"; }
	log_success() { echo "$*"; }
fi

MESSAGE="${1:-}"
if [[ -z "${MESSAGE}" ]]; then
	log_error "Usage: netlify-deploy-prod.sh \"Deploy message\""
	exit 1
fi
if [[ -z "${NETLIFY_AUTH_TOKEN:-}" ]]; then
	log_error "NETLIFY_AUTH_TOKEN is not set."
	exit 1
fi
if [[ -z "${NETLIFY_SITE_ID:-}" ]]; then
	log_error "NETLIFY_SITE_ID is not set."
	exit 1
fi
if [[ ! -d "${SITE_DIR}/public" ]]; then
	log_error "site/public not found; run make ci first."
	exit 1
fi
if ! bun x netlify-cli --version >/dev/null 2>&1; then
	log_error "netlify-cli not available via bun x (run: cd site && bun install)."
	exit 1
fi

cd "${SITE_DIR}"

# Build immediately before the upload. A standalone Hugo build omits the
# history, and an ordinary deploy preview includes only the current revision.
case "${GITHUB_REF:-}" in
	refs/heads/master) expected_release="" ;;
	refs/tags/v*) expected_release="${GITHUB_REF#refs/tags/}" ;;
	*) log_error "Unsupported production ref"; exit 1 ;;
esac
if [[ "${RELEASE?Missing release input}" != "${expected_release}" || ! "${DEV:-}" =~ ^[a-f0-9]{40}$ ]]; then
	log_error "Missing or inconsistent release and development refs."
	exit 1
fi
(
	unset NETLIFY_AUTH_TOKEN NETLIFY_SITE_ID
	../dist/jsonschemer site build --release "${RELEASE}" --dev-ref "${DEV}"
)

deploy_json=$(mktemp)
trap 'rm -f "${deploy_json}"' EXIT

log_info "Publishing site/public to Netlify (production)…"
log_indent log_dim "Message: ${MESSAGE}"

bun x netlify-cli deploy \
	--prod \
	--no-build \
	--dir=public \
	--message "${MESSAGE}" \
	--json \
	| tee "${deploy_json}"

deploy_id=$(jq -r '.deploy_id // empty' "${deploy_json}")
deploy_url=$(jq -r '.deploy_url // .url // empty' "${deploy_json}")
log_indent log_info_dim "Deploy ID:  ${deploy_id:-<empty>}"
log_indent log_info_dim "Deploy URL: ${deploy_url:-<empty>}"
if [[ -z "${deploy_id}" ]]; then
	log_error "netlify-cli did not return deploy_id; cannot verify state."
	exit 1
fi

"${SCRIPT_DIR}/netlify-deploy-poll.sh" "${deploy_id}"
