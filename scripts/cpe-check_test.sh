#!/usr/bin/env bash
# Hermetic test for cpe-check.sh. The fixtures are real data from 2026-12-17,
# the day NIST added sq to the CPE dictionary: the NVD CPE API response for
# cpe:2.3:a:neilotoole:sq (115 entries), and the 115 v* tags of neilotoole/sq.
# nist-import-schema.json and nist-import-sample.json are the files NIST sent
# with its reply, unchanged apart from line endings (Git stores them as LF).
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
data="$here/testdata/cpe-check"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

fail() { echo "FAIL: $*" >&2; exit 1; }
has() { grep -qF -- "$2" <<< "$1" || fail "$3: missing: $2"; }
hasnt() { ! grep -qF -- "$2" <<< "$1" || fail "$3: unexpected: $2"; }

check() { # check NVD TAGS [ARGS...]: run the check on saved input.
  local nvd="$1" tags="$2"
  shift 2
  "$here/cpe-check.sh" --nvd "$nvd" --tags "$tags" "$@"
}

# Writes the NVD fixture with a jq filter applied to its products, keeping
# totalResults in step, and prints its path.
nvd_variant() {
  local f
  f="$(mktemp "$tmp/nvd.XXXXXX")"
  jq ".products |= ($1) | .totalResults = (.products | length)" "$data/nvd.json" > "$f"
  echo "$f"
}

# Writes the tags fixture with lines appended, and prints its path.
tags_variant() {
  local f
  f="$(mktemp "$tmp/tags.XXXXXX")"
  cat "$data/tags.txt" > "$f"
  printf '%s\n' "$@" >> "$f"
  echo "$f"
}

# 1. The snapshot: every tag is listed, including the three -dev tags, which
#    NIST put in the update field. No JSON is written.
out="$(check "$data/nvd.json" "$data/tags.txt" --json "$tmp/none.json")"
has "$out" "lists 115 of 115 sq tags" snapshot
has "$out" "No tag is missing." snapshot
hasnt "$out" "not a tag" snapshot
hasnt "$out" "Deprecated" snapshot
hasnt "$out" "Skipped" snapshot
[ ! -e "$tmp/none.json" ] || fail "snapshot: wrote JSON with nothing missing"

# 2. A new release, a dropped entry and a dropped -dev entry are missing, in
#    version order, whatever order the tags come in. A tag that isn't a
#    version is skipped.
nvd="$(nvd_variant 'map(select(.cpe.cpeName | test(":0\\.56\\.1:|:0\\.18\\.1:dev:") | not))')"
tags="$(tags_variant v0.57.0 not-a-version)"
sort -r -o "$tags" "$tags"
out="$(check "$nvd" "$tags" --json "$tmp/missing.json" 2> /dev/null)"
has "$out" "lists 113 of 116 sq tags" missing
has "$out" "Missing (3): v0.18.1-dev v0.56.1 v0.57.0" missing
has "$out" "Skipped tags that aren't vX.Y.Z or vX.Y.Z-SUFFIX: not-a-version" missing
[ -s "$tmp/missing.json" ] || fail "missing: no JSON written"
has "$out" "Email cpe_dictionary@nist.gov with missing.json attached:" email
has "$out" "Subject: CPE Dictionary submission for sq 0.18.1-dev, 0.56.1 and 0.57.0 (neilotoole:sq)" email
has "$out" "Please add the attached CPE entries for sq 0.18.1-dev, 0.56.1 and 0.57.0 to the CPE dictionary. They are releases of the existing cpe:2.3:a:neilotoole:sq product, and each entry links to the release it names." email

# 2a. Without --json, there's no file to attach, so no email draft.
out="$(check "$nvd" "$tags")"
has "$out" "Missing (3)" no-json
hasnt "$out" "Subject:" no-json

# 2b. One missing version reads in the singular. More than three are counted
#     in the subject, and all are named in the body.
out="$(check "$data/nvd.json" "$(tags_variant v0.57.0)" --json "$tmp/one.json" 2> /dev/null)"
has "$out" "Subject: CPE Dictionary submission for sq 0.57.0 (neilotoole:sq)" one
has "$out" "Please add the attached CPE entry for sq 0.57.0 to the CPE dictionary. It is a release of the existing cpe:2.3:a:neilotoole:sq product, and the entry links to the release it names." one
out="$(check "$data/nvd.json" "$(tags_variant v0.57.0 v0.57.1 v0.58.0 v0.58.1)" --json "$tmp/four.json" 2> /dev/null)"
has "$out" "Subject: CPE Dictionary submission for 4 sq versions (neilotoole:sq)" four
has "$out" "for sq 0.57.0, 0.57.1, 0.58.0 and 0.58.1 to the CPE dictionary." four

# 3. The JSON has the shape of NIST's import schema and the published entries.
jq -e '.products | map(.cpe.cpeName) == [
  "cpe:2.3:a:neilotoole:sq:0.18.1:dev:*:*:*:*:*:*",
  "cpe:2.3:a:neilotoole:sq:0.56.1:*:*:*:*:*:*:*",
  "cpe:2.3:a:neilotoole:sq:0.57.0:*:*:*:*:*:*:*"
]' "$tmp/missing.json" > /dev/null || fail "json: names"
jq -e 'all(.products[].cpe; .deprecated == false
  and (.titles | length) == 1 and .titles[0].lang == "en-US"
  and all(.refs[]; .type | IN("Advisory", "Change Log", "Product", "Project", "Vendor", "Version")))' \
  "$tmp/missing.json" > /dev/null || fail "json: fields"
# Every entry has the fields of the entries in NIST's sample, and no others.
jq -e --slurpfile s "$data/nist-import-sample.json" '
  def fields: [paths | map(if type == "number" then 0 else . end)] | unique;
  ($s[0].products | map(fields) | unique) as $want
  | ($want | length) == 1 and all(.products[]; fields == $want[0])' \
  "$tmp/missing.json" > /dev/null || fail "json: fields differ from NIST's sample"
jq -e '.products[0].cpe.titles[0].title == "neilotoole (Neil O'"'"'Toole) sq 0.18.1 Dev"
  and .products[2].cpe.titles[0].title == "neilotoole (Neil O'"'"'Toole) sq 0.57.0"' \
  "$tmp/missing.json" > /dev/null || fail "json: titles"
jq -e '.products[2].cpe.refs | map(select(.type == "Version")) ==
  [{ref: "https://github.com/neilotoole/sq/releases/tag/v0.57.0", type: "Version"}]' \
  "$tmp/missing.json" > /dev/null || fail "json: version ref"

# 4. The published refs, other than the Version ref, are the ones the script
#    writes, so new entries match the existing ones.
jq -e --slurpfile nvd "$data/nvd.json" '
  ($nvd[0].products[0].cpe.refs | map({ref, type}) | sort)
  == (.products[1].cpe.refs | map(select(.type != "Version")) | sort)' \
  "$tmp/missing.json" > /dev/null || fail "json: refs differ from the published entries"

# 5. An entry that matches no tag is listed, and so is a deprecated entry,
#    which still counts as present.
nvd="$(nvd_variant '. + [{cpe: {deprecated: false, cpeName: "cpe:2.3:a:neilotoole:sq:9.9.9:*:*:*:*:*:*:*"}}]
  | map(if .cpe.cpeName | test(":0\\.55\\.0:") then .cpe.deprecated = true else . end)')"
out="$(check "$nvd" "$data/tags.txt")"
has "$out" "lists 115 of 115 sq tags" extra
has "$out" "In the dictionary but not a tag (1): cpe:2.3:a:neilotoole:sq:9.9.9:*:*:*:*:*:*:*" extra
has "$out" "Deprecated in the dictionary (1): cpe:2.3:a:neilotoole:sq:0.55.0:*:*:*:*:*:*:*" extra

# 6. A partial page, data for another product, or no tags fails the check
#    rather than reporting entries as missing.
bad() { # bad NAME NVD TAGS: the check must fail.
  if check "$2" "$3" > /dev/null 2>&1; then fail "$1: check passed"; fi
}
partial="$tmp/partial.json"
jq '.totalResults = 200' "$data/nvd.json" > "$partial"
bad partial "$partial" "$data/tags.txt"
bad other-product "$(nvd_variant '.[0].cpe.cpeName = "cpe:2.3:a:jqlang:jq:1.7:*:*:*:*:*:*:*"')" "$data/tags.txt"
echo '<html>' > "$tmp/html.json"
bad not-json "$tmp/html.json" "$data/tags.txt"
: > "$tmp/empty.txt"
bad no-tags "$data/nvd.json" "$tmp/empty.txt"

echo "cpe-check: all tests passed"
