#!/usr/bin/env bash
set -euo pipefail

image=$1
metadata=$2
SPDX=https://spdx.dev/Document

# Registry listings can lag briefly after pushing the attestations.
retry() {
  local n=0 delay=5
  until "$@"; do
    n=$((n + 1))
    [ "$n" -ge 10 ] && return 1
    echo "not ready (attempt $n), retrying in ${delay}s..." >&2
    sleep "$delay"
    delay=$((delay * 2 > 30 ? 30 : delay * 2))
  done
}

index="$image@$(cat "$metadata/index.digest")"
gh attestation verify "oci://$index" --repo neilotoole/sq
retry gh attestation verify "oci://$index" --repo neilotoole/sq --bundle-from-oci
retry cosign verify "$index" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity-regexp '^https://github\.com/neilotoole/sq/\.github/workflows/main\.yml@refs/tags/v[0-9]+\.[0-9]+\.[0-9]+$' \
  > /dev/null

for arch in amd64 arm64; do
  ref="oci://$image@$(cat "$metadata/$arch.digest")"
  gh attestation verify "$ref" --repo neilotoole/sq --predicate-type "$SPDX"
  retry gh attestation verify "$ref" --repo neilotoole/sq --bundle-from-oci --predicate-type "$SPDX"
done
