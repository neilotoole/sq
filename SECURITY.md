# Security Policy

## Supported Versions

Only the latest release of `sq` receives security fixes.

## Reporting a Vulnerability

Report vulnerabilities privately, using GitHub's
[Report a vulnerability](https://github.com/neilotoole/sq/security/advisories/new) form.
The `sq` team will respond to vulnerability reports within 14 days.

Do not open a public issue, discussion, or pull request for a vulnerability.

Fixes for reported vulnerabilities ship as a patch release of the latest version, and the
advisory is published once that release is out. See
[Patch releases](docs/RELEASING.md#patch-releases).

## Identifying `sq` in vulnerability data

Published advisories are listed on the repository's
[security advisories](https://github.com/neilotoole/sq/security/advisories) page.

`sq` releases are in the NIST CPE dictionary under the vendor `neilotoole` and the product `sq`,
with one entry per version, such as `cpe:2.3:a:neilotoole:sq:0.56.1:*:*:*:*:*:*:*`. Use this name
to match an installed `sq` to its CVEs. See [CPE dictionary entries](docs/CPE.md).
