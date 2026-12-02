#!/usr/bin/env bash
# Prints the GitHub release notes for VERSION, generated from its CHANGELOG.md
# section (gh #1455). The release job passes the output to
# `goreleaser release --release-notes`.
#
# Usage: scripts/release-notes.sh [-c CHANGELOG] VERSION
#
# VERSION is the section name: a tag such as v0.56.0, which matches the
# heading "## [v0.56.0] - 2026-12-02", or "Unreleased".
#
# The output is the section without its heading, reshaped for a GitHub release
# body:
#
#   - Wrapped lines are joined, because GitHub renders a single newline in a
#     release body as a line break. List items, nested lists, headings,
#     blockquotes and fenced code keep their line structure; fenced code is
#     copied verbatim.
#   - The link definitions the section uses (e.g. "[#1409]: https://...") are
#     copied from the bottom of CHANGELOG.md and appended, issue numbers in
#     numeric order, then any other labels in order of first use. Without
#     them GitHub shows "[#1409]" with its brackets.
#
# Exits non-zero, printing nothing to stdout, if the section is missing or
# has nothing but subheadings, or if an issue reference ("[#N]") or a full
# reference's label ("[text][label]") has no link definition. Fenced code is
# ignored throughout: a "## " or "[#N]: url" line in a sample is neither a
# heading nor a definition.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
changelog="$here/../CHANGELOG.md"

usage() {
  echo "usage: $(basename "$0") [-c CHANGELOG] VERSION" >&2
  exit 2
}

while getopts "c:h" opt; do
  case "$opt" in
    c) changelog="$OPTARG" ;;
    *) usage ;;
  esac
done
shift $((OPTIND - 1))
[ $# -eq 1 ] || usage
version="$1"

if [ ! -r "$changelog" ]; then
  echo "release-notes: cannot read $changelog" >&2
  exit 1
fi

# The file is read twice: the first pass (NR == FNR) collects the link
# definitions, which live at the bottom; the second extracts the section.
# Portable awk only: this runs on BSD awk (macOS) as well as gawk and mawk.
awk -v version="$version" -v file="$changelog" '
function ltrim(s) { sub(/^[ \t]+/, "", s); return s }
function rtrim(s) { sub(/[ \t]+$/, "", s); return s }

function is_def(s) { return s ~ /^\[[^][]+\]: / }

function def_label(s) { return substr(s, 2, index(s, "]:") - 2) }

# is_heading reports whether s is the heading of the wanted section:
# "## [VERSION]" or "## VERSION", alone or followed by a space.
function is_heading(s,    h, n, i) {
  for (i = 1; i <= 2; i++) {
    h = (i == 1) ? "## [" version "]" : "## " version
    n = length(h)
    if (substr(s, 1, n) == h && (length(s) == n || substr(s, n + 1, 1) == " "))
      return 1
  }
  return 0
}

# fence_line updates the fence state for s and reports whether s opens or
# closes a fenced code block. A fence closes only on a run of the same
# character at least as long as the one that opened it, so a ```` fence can
# hold ``` lines.
function fence_line(s,    t, c, n) {
  t = s
  sub(/^[ \t]+/, "", t)
  c = substr(t, 1, 1)
  if (c != "`" && c != "~") return 0
  n = 0
  while (substr(t, n + 1, 1) == c) n++
  if (n < 3) return 0
  if (!infence) { infence = 1; fence_ch = c; fence_len = n; return 1 }
  if (c == fence_ch && n >= fence_len && substr(t, n + 1) ~ /^[ \t]*$/) {
    infence = 0
    return 1
  }
  return 0
}

function emit(s, is_code) { out[++nout] = s; code[nout] = is_code }

function flush() {
  if (buf != "") { emit(buf, 0); buf = "" }
  bufquote = 0; bufalert = 0
}

# A line that starts its own block rather than continuing a paragraph:
# heading, list item, table row or HTML.
function is_block_start(s) {
  return s ~ /^[ \t]*(#|[-*+][ \t]|[0-9]+[.)][ \t]|\||<)/
}

# Collect the labels that s references, ignoring code spans, and note any
# with no definition: an issue reference ("[#N]"), or the label of a full
# reference ("[text][label]"). Other bracketed text, such as "[0:2]", may not
# be a reference at all.
function scan_refs(s,    rest, label, next_ch, target, prev_open) {
  gsub(/`[^`]*`/, "", s)
  rest = s
  prev_open = 0
  while (match(rest, /\[[^][]+\]/)) {
    label = substr(rest, RSTART + 1, RLENGTH - 2)
    next_ch = substr(rest, RSTART + RLENGTH, 1)
    target = prev_open && RSTART == 1
    rest = substr(rest, RSTART + RLENGTH)
    prev_open = (next_ch == "[")
    if (next_ch == "(") continue # Inline link: [text](url).
    if (label in def) {
      if (!(label in used)) { used[label] = 1; order[++nused] = label }
    } else if ((target || (label ~ /^#[0-9]+$/ && next_ch != "[")) && !(label in missing)) {
      missing[label] = 1; nmissing++
      missing_list = missing_list " [" label "]"
    }
  }
}

# Both passes skip fenced code: a "[#N]: url" or "## " line in a code sample
# is neither a definition nor a heading.
NR == FNR {
  if (!fence_line($0) && !infence && is_def($0)) def[def_label($0)] = $0
  next
}

FNR == 1 { infence = 0 }

!found {
  if (!fence_line($0) && !infence && is_heading($0)) found = insec = 1
  next
}

!insec { next }

{
  line = rtrim($0)

  if (infence) {
    fence_line(line)
    emit(line, 1)
    next
  }

  if (fence_line(line)) {
    flush()
    emit(line, 1)
    next
  }

  if (line ~ /^## /) { insec = 0; next }

  if (line == "") { flush(); emit("", 0); next }

  if (is_def(line)) { flush(); next }

  if (line ~ /^[ \t]*>/) {
    content = line
    sub(/^[ \t]*>[ \t]?/, "", content)
    if (content ~ /^[ \t]*$/) { flush(); emit(line, 0); next }
    # A GitHub alert marker ("> [!NOTE]") must stay on its own line, as must
    # a block such as a list item inside the quote.
    if (bufquote && !bufalert && !is_block_start(content)) {
      buf = buf " " ltrim(content)
      next
    }
    flush()
    buf = line; bufquote = 1
    bufalert = (content ~ /^\[![A-Z]+\]$/)
    next
  }

  if (is_block_start(line)) { flush(); buf = line; next }

  if (buf != "") buf = buf " " ltrim(line)
  else buf = line
}

END {
  flush()

  if (!found) {
    printf "release-notes: %s has no section for %s\n", file, version > "/dev/stderr"
    exit 1
  }

  first = 1; last = nout
  while (first <= last && out[first] == "") first++
  while (last >= first && out[last] == "") last--
  for (i = first; i <= last; i++) if (out[i] != "" && out[i] !~ /^#/) content++
  if (!content) {
    printf "release-notes: %s section %s is empty\n", file, version > "/dev/stderr"
    exit 1
  }

  for (i = first; i <= last; i++) if (!code[i]) scan_refs(out[i])

  if (nmissing) {
    printf "release-notes: %s section %s references undefined:%s\n", file, version, missing_list > "/dev/stderr"
    exit 1
  }

  for (i = first; i <= last; i++) print out[i]
  if (!nused) exit 0

  # Issue numbers in numeric order (insertion sort), then other labels in
  # order of first use.
  nnum = 0; nother = 0
  for (i = 1; i <= nused; i++) {
    label = order[i]
    if (label ~ /^#[0-9]+$/) nums[++nnum] = substr(label, 2) + 0
    else others[++nother] = label
  }
  for (i = 2; i <= nnum; i++) {
    v = nums[i]
    for (j = i - 1; j >= 1 && nums[j] > v; j--) nums[j + 1] = nums[j]
    nums[j + 1] = v
  }

  print ""
  for (i = 1; i <= nnum; i++) print def["#" nums[i]]
  for (i = 1; i <= nother; i++) print def[others[i]]
}
' "$changelog" "$changelog"
