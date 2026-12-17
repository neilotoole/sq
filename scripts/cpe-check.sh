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
# for that email after the report. FILE is written only when a tag is missing.
#
# A tag vX.Y.Z maps to cpe:2.3:a:neilotoole:sq:X.Y.Z:*:..., and a tag with a
# suffix, vX.Y.Z-SUFFIX, puts the suffix in the update field, as NIST did for
# v0.19.0-dev1 (cpe:2.3:a:neilotoole:sq:0.19.0:dev1:...). Tags that look like
# neither are skipped. Dictionary entries that match no tag are listed too, so
# a mistake on either side gets noticed. A deprecated entry still counts as
# present: NIST deprecates an entry when it replaces it, so requesting it again
# would be wrong.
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

json_file=""
tags_file=""
nvd_file=""
while [ $# -gt 0 ]; do
  case "$1" in
    --json) json_file="$2"; shift ;;
    --tags) tags_file="$2"; shift ;;
    --nvd) nvd_file="$2"; shift ;;
    *) echo "usage: $0 [--json FILE] [--tags FILE] [--nvd FILE]" >&2; exit 2 ;;
  esac
  shift
done

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

if [ -z "$tags_file" ]; then
  tags_file="$tmp/tags.txt"
  git ls-remote --tags --refs "https://github.com/$repo.git" 'refs/tags/v*' |
    sed 's#.*refs/tags/##' > "$tags_file"
fi
if [ -z "$nvd_file" ]; then
  # Without an API key, NVD allows 5 requests in 30 seconds, and a single
  # response holds up to 10,000 entries, so one request is enough.
  nvd_file="$tmp/nvd.json"
  curl -fsS --retry 3 --retry-delay 10 \
    -A "sq-cpe-check (+https://github.com/$repo)" \
    -o "$nvd_file" "https://services.nvd.nist.gov/rest/json/cpes/2.0?cpeMatchString=$cpe_prefix"
fi

grep -q . "$tags_file" || {
  echo "$0: no tags in $tags_file" >&2
  exit 1
}
# Every entry must have been returned, or entries past the first page would
# be reported as missing.
jq -e --arg p "$cpe_prefix:" '(.products | type) == "array"
  and .totalResults == (.products | length)
  and all(.products[]; (.cpe.cpeName | type) == "string" and (.cpe.cpeName | startswith($p)))' \
  "$nvd_file" > /dev/null || {
  echo "$0: unexpected NVD data in $nvd_file" >&2
  exit 1
}

jq -n --rawfile tags "$tags_file" --slurpfile nvd "$nvd_file" --arg repo "$repo" --arg prefix "$cpe_prefix" '
# A version as numbers, for sorting.
def ver: split(".") | map(tonumber);
# "*" and "-" (ANY and NA) both mean no update in a CPE name.
def update: if . == "*" or . == "-" then "" else . end;

($tags | split("\n") | map(select(length > 0))) as $all
| ($all | map(capture("^v(?<version>[0-9]+\\.[0-9]+\\.[0-9]+)(-(?<update>[A-Za-z0-9._]+))?$")
    // null)) as $parsed
| [$all, $parsed] | transpose
| (map(select(.[1] == null) | .[0])) as $skipped
| (map(select(.[1] != null) | {tag: .[0], version: .[1].version, update: (.[1].update // "" | ascii_downcase)})
  | sort_by((.version | ver), .update)) as $wanted
| ($nvd[0].products | map(.cpe | (.cpeName | split(":")) as $f
    | {name: .cpeName, version: $f[5], update: ($f[6] | update), deprecated})) as $listed
| ($listed | map("\(.version):\(.update)")) as $listedKeys
| ($wanted | map("\(.version):\(.update)")) as $wantedKeys
| ($wanted | map(select("\(.version):\(.update)" as $k | $listedKeys | index($k) | not))) as $missing
| ($listed | map(select("\(.version):\(.update)" as $k | $wantedKeys | index($k) | not))) as $extra
| {
    missing: $missing,
    report: ([
      "The NIST CPE dictionary lists \($wanted | length - ($missing | length)) of \($wanted | length) sq tags under \($prefix).",
      (if ($missing | length) == 0 then "No tag is missing."
       else "Missing (\($missing | length)): \($missing | map(.tag) | join(" "))" end),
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

jq -r .report "$tmp/result.json"

n="$(jq '.missing | length' "$tmp/result.json")"
if [ -n "$json_file" ] && [ "$n" -gt 0 ]; then
  jq --tab .submission "$tmp/result.json" > "$json_file"
  if [ "$n" -eq 1 ]; then noun=entry; else noun=entries; fi
  echo "Wrote $n $noun to $json_file." >&2
  # A draft of the email that carries the file. The versions are named in the
  # subject when there are a few, and counted when there are more.
  jq -r --arg file "$(basename "$json_file")" --arg prefix "$cpe_prefix" '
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
