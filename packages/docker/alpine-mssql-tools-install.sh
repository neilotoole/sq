#!/usr/bin/env bash
# Installs Microsoft ODBC Driver 18 (msodbcsql18) and mssql-tools18 (sqlcmd, bcp).
# https://learn.microsoft.com/en-us/sql/connect/odbc/linux-mac/installing-the-microsoft-odbc-driver-for-sql-server?view=sql-server-ver17&tabs=alpine18-install
#
# The package versions and download URLs below are copied from that page. When
# Microsoft publishes a new build, update both the version and the URL: each
# release has its own download path.
set -euo pipefail

case $(uname -m) in
  x86_64) architecture="amd64" ;;
  aarch64 | arm64) architecture="arm64" ;;
  *)
    echo "Alpine architecture $(uname -m) is not currently supported." >&2
    exit 1
    ;;
esac

driver_url="https://download.microsoft.com/download/5b705670-6f53-4df8-a084-d6c6098d95d7"
tools_url="https://download.microsoft.com/download/a5dcc5e7-6124-49d3-8df4-48d738a0e784"
driver_package="msodbcsql18_18.7.2.1-1_${architecture}.apk"
tools_package="mssql-tools18_18.7.1.1-1_${architecture}.apk"
driver_signature="${driver_package%.apk}.sig"
tools_signature="${tools_package%.apk}.sig"

# Download the packages and their signatures.
curl -fSLO "$driver_url/$driver_package"
curl -fSLO "$driver_url/$driver_signature"
curl -fSLO "$tools_url/$tools_package"
curl -fSLO "$tools_url/$tools_signature"

# Verify the signatures against Microsoft's key.
curl -fSL https://packages.microsoft.com/keys/microsoft.asc -o microsoft.asc
gpg --import microsoft.asc
gpg --verify "$driver_signature" "$driver_package"
gpg --verify "$tools_signature" "$tools_package"

# Install the packages.
apk add --allow-untrusted "$driver_package"
apk add --allow-untrusted "$tools_package"

# Clean up.
rm -rf msodbcsql18_* mssql-tools18_* microsoft.asc
