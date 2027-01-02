# CPE dictionary entries

A Common Platform Enumeration (CPE) name identifies a product version, so that inventory tools and
vulnerability scanners can match an installed `sq` to the CVEs that apply to it. `sq`'s names are
in the NIST [Official CPE Dictionary](https://nvd.nist.gov/products/cpe):

```text
cpe:2.3:a:neilotoole:sq:0.56.1:*:*:*:*:*:*:*
```

The vendor is `neilotoole`, after the repository and Go module.
[#1958](https://github.com/neilotoole/sq/issues/1958) has the reasoning. NIST
added an entry for each of the 115 `v*` tags on 2026-12-17. The three `-dev` tags have the
suffix in the update field, as in `cpe:2.3:a:neilotoole:sq:0.19.0:dev1:*:*:*:*:*:*`.
[Look up the current entries](https://services.nvd.nist.gov/rest/json/cpes/2.0?cpeMatchString=cpe:2.3:a:neilotoole:sq)
with the NVD CPE API.

Each version needs its own entry: the
[dictionary specification, §6.1](https://nvlpubs.nist.gov/nistpubs/Legacy/IR/nistir7697.pdf#page=20),
rules out `*` for the version. NIST asks maintainers to request entries for new releases.

## When to check

- **Every quarter**: run the check and request every missing release in one submission.
- **When publishing an advisory with a CVE**: check right away that the affected and patched
  versions have entries, and request any that are missing. The patched release is usually new, so
  expect it to be missing. Scanners need its entry to report the vulnerability as fixed.

Don't request an entry for every release. NIST moderators review each submission by hand, by
email, and NIST suggested no schedule. An entry matters most when there's a CVE to match against,
which the second check covers.

## Requesting missing entries

1. **Run the check** from the repository root:

   ```shell
   scripts/cpe-check.sh --json sq-cpe.json
   ```

   If it prints `No tag is missing.`, you're done until the next check. The script then removes
   `sq-cpe.json` if an earlier run left one, so an old submission can't be attached by mistake.
   If it lists tags under `Only deprecated entries, needs review`, see
   [Deprecated entries](#deprecated-entries).
2. **Otherwise, send the email the script drafts.** With a tag missing, the script writes
   `sq-cpe.json` and prints a subject and body after its report. For example, after a v0.57.0
   release:

   ```text
   The NIST CPE dictionary has active entries for 115 of 116 sq tags under cpe:2.3:a:neilotoole:sq.
   Missing (1): v0.57.0
   Wrote 1 entry to sq-cpe.json.

   Email cpe_dictionary@nist.gov with sq-cpe.json attached:

   Subject: CPE Dictionary submission for sq 0.57.0 (neilotoole:sq)

   Hello,

   Please add the attached CPE entry for sq 0.57.0 to the CPE dictionary. It is a release of the existing cpe:2.3:a:neilotoole:sq product, and the entry links to the release it names.

   Thank you,
   ```

   Email [cpe_dictionary@nist.gov](mailto:cpe_dictionary@nist.gov) with `sq-cpe.json` attached,
   and sign it. The JSON file is the submission. Replying in the thread of the last submission
   keeps the history in front of the moderator.
3. **Answer NIST's reply.** Moderators review every submission. If they change a name, they email
   to confirm the change before adding it.
4. **Confirm the entries.** Once NIST adds them, they can take up to 24 hours to appear on the
   website and in the data feeds. Then run the check again, without `--json`, and expect
   `No tag is missing.`

To change an existing entry, such as its product or vendor name, or to deprecate one, email the
change you propose with links that support it. The script doesn't cover that.

There is no submission API yet; NIST says a web and REST process is in the works. If that changes
the process, update this page and the script.

## How the check works

The script compares the repository's `v*` tags with the dictionary, and prints which tags have no
entry. It also lists entries that match no tag, and deprecated entries, so a mistake on either side
gets noticed. Names are compared without regard to case. The check fails, rather than reporting
tags as missing, if the NVD response is empty, partial, for another product, or holds a name that
isn't a full CPE 2.3 name. It also fails if no tag looks like `vX.Y.Z` or `vX.Y.Z-SUFFIX`. The
script needs `git`, `curl` and `jq`, and makes one request to the NVD API. The hermetic
`scripts/cpe-check_test.sh` runs in `make lint-script-tests` and the `lint` job.

### Deprecated entries

A tag counts as present only if it has an active entry. NIST deprecates an entry when it replaces
the name, and sometimes when the name was wrong. If a tag's only entries are deprecated, the script
lists it under `Only deprecated entries, needs review`, prints no all-clear, and leaves it out of
the submission. Look up the entry in the dictionary to see why it was deprecated. If it was
replaced by a name the script doesn't match, nothing needs doing. Otherwise, email NIST about it,
with links that support the version.

## The submission file

`sq-cpe.json` holds one entry per missing tag, in the JSON format NIST asks for. NIST asks for this
format for large requests. For a small one, such as a single version, listing the proposed entries
with links that support them would do, but the JSON works for both. Each entry copies the shape of
the published ones, so there is little for NIST to normalize:

- **Name**: `cpe:2.3:a:neilotoole:sq:0.57.0:*:*:*:*:*:*:*`. A tag with a suffix, such as
  `v0.19.0-dev1`, puts the suffix in the update field.
- **Title**: `neilotoole (Neil O'Toole) sq 0.57.0`.
- **Refs**: the repository and `https://sq.io/` (`Product`), `https://neilotoole.io/` (`Vendor`)
  and the tags page (`Change Log`), as NIST published them.
- **Version ref**: the tag's release page, so each new entry links to the version it names.

Every entry needs links that support it, and a ref's type must be one of `Advisory`, `Change Log`,
`Product`, `Project`, `Vendor` or `Version`.

NIST doesn't publish the format. It sent a schema and a sample with its reply to the first
request, kept in [`scripts/testdata/cpe-check/`](../scripts/testdata/cpe-check/) as
`nist-import-schema.json` and `nist-import-sample.json`. The test checks that each entry the
script writes has the same fields as the sample's entries. The schema only constrains the first
item of each array, so a file that passes it can still have bad entries. Titles use
`"lang": "en-US"`, as in the sample, although the published entries show `"en"`.

## Elsewhere

[`sq`'s OpenSSF Best Practices entry](https://www.bestpractices.dev/en/projects/6857/passing)
has an optional CPE field, set to `cpe:2.3:a:neilotoole:sq:*:*:*:*:*:*:*:*` (any version). Update it
if the name ever changes.

The naming rules are in
[NIST IR 7695, the naming specification](https://nvlpubs.nist.gov/nistpubs/Legacy/IR/nistir7695.pdf),
and the dictionary rules in
[NIST IR 7697, the dictionary specification](https://nvlpubs.nist.gov/nistpubs/Legacy/IR/nistir7697.pdf).
