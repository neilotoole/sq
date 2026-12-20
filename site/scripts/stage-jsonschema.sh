#!/usr/bin/env bash
# Copy the checkout's current JSON Schema collection into a local site build.
set -euo pipefail

if [[ $# != 1 || -z "$1" ]]; then
  echo "Usage: $0 <site-output-directory>" >&2
  exit 2
fi

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
source_dir="${script_dir}/../../jsonschema"
destination="$1"
revision="$(cat "${source_dir}/REVISION")"
if [[ ! "${revision}" =~ ^(dev|rev[1-9][0-9]*)$ ]]; then
  echo "Invalid JSON Schema revision in ${source_dir}/REVISION: ${revision}" >&2
  exit 1
fi

# The source tree also contains a jsonschema directory. Restrict replacement
# to the three generated outputs so a mistaken argument cannot erase it.
case "${destination#./}" in
  public|.generated|.serve-lint) ;;
  *) echo "Unsupported site output: ${destination}" >&2; exit 2 ;;
esac
cd "${script_dir}/.."
if [[ -L "${destination}" || -L "${destination}/jsonschema" ]]; then
  echo "Refusing to stage through a symlink." >&2
  exit 1
fi
mkdir -p -- "${destination}"
staged="$(mktemp -d "${destination}/.jsonschema.XXXXXX")"
trap 'rm -rf -- "${staged}"' EXIT

mkdir -- "${staged}/${revision}"
cp -R -- "${source_dir}/cmd" "${staged}/${revision}/"
cp -- "${source_dir}/error.schema.json" "${source_dir}/schemacatalog.json" "${staged}/${revision}/"
cp -- "${source_dir}/revisions.json" "${staged}/"

# Replace an earlier local staging so switching revisions leaves only the current one.
chmod 755 "${staged}"
rm -rf -- "${destination}/jsonschema"
mv -- "${staged}" "${destination}/jsonschema"
