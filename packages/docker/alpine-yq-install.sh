#!/bin/sh
set -eu

arch=$1
packaging_dir=$(cd "$(dirname "$0")" && pwd)
pins="$packaging_dir/cli-tools.json"
version=$(jq -er '.yq.version' "$pins")
checksum=$(jq -er --arg arch "$arch" '.yq.sha256[$arch]' "$pins")
package="$packaging_dir/apk/$arch/yq-go-$version.apk"
printf '%s  %s\n' "$checksum" "$package" | sha256sum -c -
apk add --no-cache "$package"

licenses="$packaging_dir/licenses"
install -Dm644 "$licenses/yq-go.txt" /usr/share/licenses/yq-go/LICENSE
install -m644 "$licenses/yq-go-$version.NOTICES.txt" /usr/share/licenses/yq-go/THIRD-PARTY-NOTICES
