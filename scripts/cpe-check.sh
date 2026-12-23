#!/usr/bin/env bash
# Reports which sq release tags have no entry in the NIST CPE dictionary, and
# writes the JSON that NIST asks for to request them (#1958). See docs/CPE.md
# for when to run it and how to submit the result.
#
# Usage: scripts/cpe-check.sh [--json FILE] [--tags FILE] [--nvd FILE]
#
# Prints a report to stdout. With --json, it also writes the entries for the
# missing tags to FILE, in the format of NIST's CPE import schema, ready to
# attach to an email to cpe_dictionary@nist.gov, and prints a subject and body
# for that email after the report. FILE is written only when a tag is missing,
# and removed if nothing is, so an old submission can't be attached by mistake.
#
# A tag vX.Y.Z maps to cpe:2.3:a:neilotoole:sq:X.Y.Z:*:..., and a tag with a
# suffix, vX.Y.Z-SUFFIX, puts the suffix in the update field, as NIST did for
# v0.19.0-dev1 (cpe:2.3:a:neilotoole:sq:0.19.0:dev1:...). Tags that look like
# neither are skipped. Dictionary entries that match no tag are listed too, so
# a mistake on either side gets noticed. Names are compared case-insensitively.
#
# A tag counts as present only with an active (not deprecated) entry. A tag
# whose only entries are deprecated is listed for review instead, and isn't
# put in the submission: NIST deprecates an entry when it replaces it, and
# sometimes when the name was wrong, so whether to request it again is a
# judgment call.
#
# --tags and --nvd read saved input instead of fetching it, for tests: a list
# of tag names, one per line, and the body of the NVD CPE API response for
# cpe:2.3:a:neilotoole:sq.
#
# The exit status is non-zero only when the check itself fails, such as the
# NVD API being unreachable or returning unexpected data. Missing entries are
# reported, not treated as a failure.
set -euo pipefail

repo="neilotoole/sq"
cpe_prefix="cpe:2.3:a:neilotoole:sq"

usage() {
  echo "usage: $0 [--json FILE] [--tags FILE] [--nvd FILE]" >&2
  exit 2
}

json_file=""
tags_file=""
nvd_file=""
while [ $# -gt 0 ]; do
  case "$1" in
    --json | --tags | --nvd) if [ $# -lt 2 ] || [ -z "$2" ]; then usage; fi ;;
    *) usage ;;
  esac
  case "$1" in
    --json) json_file="$2" ;;
    --tags) tags_file="$2" ;;
    --nvd) nvd_file="$2" ;;
  esac
  shift 2
done

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

if [ -z "$tags_file" ]; then
  tags_file="$tmp/tags.txt"
  # Each line is "<sha> TAB refs/tags/<name>". Only the leading refs/tags/ of
  # the ref column is stripped, so a tag name containing "refs/tags/" stays
  # whole.
  git ls-remote --tags --refs "https://github.com/$repo.git" 'refs/tags/v*' |
    cut -f2 | sed 's#^refs/tags/##' > "$tags_file"
fi
if [ -z "$nvd_file" ]; then
  # Without an API key, NVD allows 5 requests in 30 seconds, and a single
  # response holds up to 10,000 entries, so one request is enough.
  nvd_file="$tmp/nvd.json"
  curl -fsS --retry 3 --retry-delay 10 \
    -A "sq-cpe-check (+https://github.com/$repo)" \
    -o "$nvd_file" "https://services.nvd.nist.gov/rest/json/cpes/2.0?cpeMatchString=$cpe_prefix"
fi

# Exactly one response, holding every entry (so none past the first page would
# be reported as missing), with at least one entry (so an empty result can't
# turn into a request to re-add the whole product), each a full CPE 2.3 name
# of 13 parts for this product.
jq -e -s --arg p "$cpe_prefix:" 'length == 1 and (.[0]
  | (.products | type) == "array"
  and (.products | length) > 0
  and .totalResults == (.products | length)
  and all(.products[]; (.cpe.cpeName | type) == "string"
    and (.cpe.cpeName | ascii_downcase | startswith($p))
    and (.cpe.cpeName | split(":") | length) == 13))' \
  "$nvd_file" > /dev/null || {
  echo "$0: unexpected NVD data in $nvd_file" >&2
  exit 1
}

jq -n --rawfile tags "$tags_file" --slurpfile nvd "$nvd_file" --arg repo "$repo" --arg prefix "$cpe_prefix" '
# A version as numbers, for sorting.
def ver: split(".") | map(tonumber);
# "*" and "-" (ANY and NA) both mean no update in a CPE name.
def update: if . == "*" or . == "-" then "" else . end;
def key: "\(.version):\(.update)";

# Carriage returns are dropped, so a file saved with CRLF line endings works.
($tags | split("\n") | map(rtrimstr("\r") | select(length > 0))) as $all
| ($all | map(capture("^v(?<version>[0-9]+\\.[0-9]+\\.[0-9]+)(-(?<update>[A-Za-z0-9._]+))?$")
    // null)) as $parsed
| [$all, $parsed] | transpose
| (map(select(.[1] == null) | .[0])) as $skipped
| (map(select(.[1] != null) | {tag: .[0], version: .[1].version, update: (.[1].update // "" | ascii_downcase)})
  | sort_by((.version | ver), .update)) as $wanted
| ($nvd[0].products | map(.cpe | (.cpeName | ascii_downcase | split(":")) as $f
    | {name: .cpeName, version: $f[5], update: ($f[6] | update), deprecated: (.deprecated == true)})) as $listed
| ($listed | map(select(.deprecated | not) | key)) as $activeKeys
| ($listed | map(key)) as $listedKeys
| ($wanted | map(key)) as $wantedKeys
| ($wanted | map(select(key as $k | $listedKeys | index($k) | not))) as $missing
| ($wanted | map(select(key as $k | ($listedKeys | index($k)) and ($activeKeys | index($k) | not)))) as $review
| ($listed | map(select(key as $k | $wantedKeys | index($k) | not))) as $extra
| {
    wanted: ($wanted | length),
    missing: $missing,
    report: ([
      "The NIST CPE dictionary has active entries for \($wanted | length - ($missing | length) - ($review | length)) of \($wanted | length) sq tags under \($prefix).",
      (if ($missing | length) == 0 and ($review | length) == 0 then "No tag is missing."
       elif ($missing | length) > 0 then "Missing (\($missing | length)): \($missing | map(.tag) | join(" "))"
       else empty end),
      (if ($review | length) > 0 then "Only deprecated entries, needs review (\($review | length)): \($review | map(.tag) | join(" "))" else empty end),
      (if ($extra | length) > 0 then "In the dictionary but not a tag (\($extra | length)): \($extra | map(.name) | join(" "))" else empty end),
      ($listed | map(select(.deprecated)) | if length > 0 then "Deprecated in the dictionary (\(length)): \(map(.name) | join(" "))" else empty end),
      (if ($skipped | length) > 0 then "Skipped tags that aren'"'"'t vX.Y.Z or vX.Y.Z-SUFFIX: \($skipped | join(" "))" else empty end)
    ] | join("\n")),
    # The shape NIST published for the existing entries, so moderators have
    # little to normalize. The valid ref types are Advisory, Change Log,
    # Product, Project, Vendor and Version.
    submission: {products: ($missing | map({cpe: {
      deprecated: false,
      cpeName: "\($prefix):\(.version):\(if .update == "" then "*" else .update end):*:*:*:*:*:*",
      titles: [{
        title: ("neilotoole (Neil O'"'"'Toole) sq \(.version)"
          + (if .update == "" then "" else " " + (.update[:1] | ascii_upcase) + .update[1:] end)),
        lang: "en-US"
      }],
      refs: [
        {ref: "https://github.com/\($repo)", type: "Product"},
        {ref: "https://sq.io/", type: "Product"},
        {ref: "https://neilotoole.io/", type: "Vendor"},
        {ref: "https://github.com/\($repo)/tags", type: "Change Log"},
        {ref: "https://github.com/\($repo)/releases/tag/\(.tag)", type: "Version"}
      ]
    }}))}
  }' > "$tmp/result.json"

if [ "$(jq .wanted "$tmp/result.json")" -eq 0 ]; then
  echo "$0: no vX.Y.Z or vX.Y.Z-SUFFIX tags in $tags_file" >&2
  exit 1
fi

jq -r .report "$tmp/result.json"

n="$(jq '.missing | length' "$tmp/result.json")"
if [ -n "$json_file" ] && [ "$n" -eq 0 ]; then
  rm -f -- "$json_file"
fi
if [ -n "$json_file" ] && [ "$n" -gt 0 ]; then
  jq --tab .submission "$tmp/result.json" > "$json_file"
  if [ "$n" -eq 1 ]; then noun=entry; else noun=entries; fi
  echo "Wrote $n $noun to $json_file." >&2
  # A draft of the email that carries the file. The versions are named in the
  # subject when there are a few, and counted when there are more.
  jq -r --arg file "${json_file##*/}" --arg prefix "$cpe_prefix" '
    def names: if length == 1 then .[0]
      else (.[:-1] | join(", ")) + " and " + .[-1] end;
    (.missing | map(.tag | ltrimstr("v"))) as $v
    | ($v | length) as $n
    | (if $n <= 3 then "sq \($v | names)" else "\($n) sq versions" end) as $what
    | [
        "",
        "Email cpe_dictionary@nist.gov with \($file) attached:",
        "",
        "Subject: CPE Dictionary submission for \($what) (neilotoole:sq)",
        "",
        "Hello,",
        "",
        "Please add the attached CPE \(if $n == 1 then "entry" else "entries" end) for sq \($v | names) to the CPE dictionary. \(if $n == 1 then "It is a release" else "They are releases" end) of the existing \($prefix) product, and \(if $n == 1 then "the entry links" else "each entry links" end) to the release it names.",
        "",
        "Thank you,"
      ] | join("\n")' "$tmp/result.json"
fi
