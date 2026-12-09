#!/usr/bin/env bash
# Hermetic test for repology-check.sh. The fixtures are real data from
# 2026-12-08: Repology's API response for sq, and `gh release list` for
# neilotoole/sq, whose latest release then was v0.56.0 (2026-12-02). `gh` is
# stubbed on PATH, so --issue runs without GitHub: the stub logs its arguments
# and answers `gh issue list` with STUB_ISSUES and `gh issue view` with
# STUB_BODY, the body of the issue found.
# The expected output has markdown code spans, in single quotes on purpose.
# shellcheck disable=SC2016
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
data="$here/testdata/repology-check"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

cat > "$tmp/gh" << 'STUB'
#!/usr/bin/env bash
echo "$*" >> "$STUB_LOG"
case "$1 $2" in
  "issue list") echo "${STUB_ISSUES:-[]}" ;;
  "issue view") jq -n --arg body "${STUB_BODY:-}" '{body: $body}' ;;
  "issue create") echo "https://github.com/neilotoole/sq/issues/99" ;;
  "issue comment") if [ "${STUB_COMMENT_FAIL:-0}" = 1 ]; then exit 1; fi ;;
  "issue edit" | "issue close") ;;
  *) echo "gh stub: unexpected: $*" >&2; exit 1 ;;
esac
STUB
chmod +x "$tmp/gh"
export PATH="$tmp:$PATH"
export STUB_LOG="$tmp/gh.log"
# The script takes the repo from the Actions envar; a fork's CI sets its own.
export GITHUB_REPOSITORY=neilotoole/sq
export GITHUB_ACTIONS=true
unset GITHUB_RUN_ID

dec8=1796731200  # 2026-12-08T12:00Z: v0.56.0 is 6 days old.
v0560=1796199866 # v0.56.0's publishedAt, 2026-12-02T08:24:26Z.
grace=$((v0560 + 14 * 86400)) # exactly 14 days: still in the grace period.

check() { # check NOW REPOLOGY [ARGS...]: run the check with the fixture releases.
  local now="$1" repology="$2"
  shift 2
  "$here/repology-check.sh" --now "$now" --repology "$repology" --releases "$data/releases.json" "$@"
}

fail() { echo "FAIL: $*" >&2; exit 1; }
has() { grep -qF -- "$2" <<< "$1" || fail "$3: missing: $2"; }
hasnt() { ! grep -qF -- "$2" <<< "$1" || fail "$3: unexpected: $2"; }

# Writes the fixture with a jq filter applied, and prints its path.
variant() {
  local f
  f="$(mktemp "$tmp/repology.XXXXXX")"
  jq "$1" "$data/repology.json" > "$f"
  echo "$f"
}

# 1. The snapshot: Void and Chimera are far behind; the 0.55.0 packages are in
#    the grace period; frozen branches are listed, not flagged; subpackages
#    (sq-doc, sq-zshcomp, ...) are ignored.
out="$(check $dec8 "$data/repology.json")"
has "$out" "2 tracked packages behind for more than 14 days: Void, Chimera." snapshot
has "$out" "| [Void](https://github.com/void-linux/void-packages/blob/master/srcpkgs/sq/template) | 0.48.5 | **behind** since v0.48.9 (2025-12-28), 345 days |" snapshot
has "$out" "| [Chimera](https://github.com/chimera-linux/cports/blob/master/user/sq/template.py) | 0.50.0 | **behind** since v0.50.2 (2026-04-24), 228 days |" snapshot
has "$out" "| 0.55.0 | behind since v0.56.0 (2026-12-02), 6 days, in the grace period |" snapshot
has "$out" "| [Homebrew](https://github.com/Homebrew/homebrew-core/blob/main/Formula/s/sq.rb) | 0.56.0 | current |" snapshot
has "$out" '| `nix_stable_26_05` | 0.50.0 |' snapshot
has "$out" '| `alpine_3_24` | 0.48.11 |' snapshot
hasnt "$out" "Not in the config" snapshot
hasnt "$out" "zshcomp" snapshot

# 2. The grace period ends 14 days to the second after the release, not after
#    14 whole days have been counted.
out="$(check $grace "$data/repology.json")"
has "$out" "2 tracked packages behind" grace
has "$out" "14 days, in the grace period" grace
out="$(check $((grace + 1)) "$data/repology.json")"
has "$out" "5 tracked packages behind for more than 14 days: MacPorts, Alpine edge, nixpkgs unstable, Void, Chimera." grace
has "$out" "| 0.55.0 | **behind** since v0.56.0 (2026-12-02), 14 days |" grace
hasnt "$out" "in the grace period" grace

# 3. A repository that isn't in the config is flagged, even with only
#    subpackages, so a new package gets noticed.
f="$(variant '. + [{repo: "debian_unstable", srcname: "sq", binname: "sq", version: "0.56.0", status: "newest"},
  {repo: "gentoo", srcname: "sq", binname: "sq-doc", version: "0.56.0", status: "newest"}]')"
out="$(check $dec8 "$f")"
has "$out" '2 repositories not in `.github/repology.json`: `debian_unstable`, `gentoo`.' unknown
has "$out" '| `debian_unstable` | 0.56.0 |' unknown
has "$out" '| `gentoo` | (no `sq` package) |' unknown

# 4. A tracked repository where Repology stops listing sq is flagged, as
#    missing rather than behind, also when every package is current.
f="$(variant 'map(select(.repo != "homebrew"))')"
out="$(check $dec8 "$f")"
has "$out" "2 tracked packages behind for more than 14 days: Void, Chimera. 1 tracked repository where Repology lists no \`sq\` package: Homebrew." missing
has "$out" "|  | **missing**: Repology lists no \`sq\` package here |" missing
f="$(variant 'map(select(.repo != "homebrew") | .version = "0.56.0")')"
out="$(check $dec8 "$f")"
has "$out" "1 tracked repository where Repology lists no \`sq\` package: Homebrew." missing
hasnt "$out" "behind for more" missing
hasnt "$out" "behind since" missing

# 5. Nothing flagged.
current="$(variant 'map(.version = "0.56.0")')"
out="$(check $dec8 "$current")"
has "$out" "Nothing flagged: no tracked package has been behind for more than 14 days." current
hasnt "$out" "behind since" current

# 5a. An ignored repository is listed with its reason, never flagged, and not
#     reported as unknown, whether or not it is still in tracked.
jq '.ignored = [{repo: "void_x86_64", reason: "waiting on void-packages#64096"}]' \
  "$here/../.github/repology.json" > "$tmp/ignore.json"
jq '.tracked |= map(select(.repo != "void_x86_64"))' "$tmp/ignore.json" > "$tmp/ignore-untracked.json"
for cfg in ignore ignore-untracked; do
  out="$(check $dec8 "$data/repology.json" --config "$tmp/$cfg.json")"
  has "$out" "1 tracked package behind for more than 14 days: Chimera." "$cfg"
  has "$out" '| `void_x86_64` | 0.48.5 | waiting on void-packages#64096 |' "$cfg"
  hasnt "$out" "Not in the config" "$cfg"
  hasnt "$out" "[Void]" "$cfg"
done

# An ignored entry is still listed when Repology drops the repository, an entry
# without a reason says so, and an ignored repository matching a frozen pattern
# shows only as ignored.
jq '.ignored = [{repo: "void_x86_64", reason: "waiting on void-packages#64096"}, {repo: "alpine_3_24"}]' \
  "$here/../.github/repology.json" > "$tmp/ignore-more.json"
f="$(variant 'map(select(.repo != "void_x86_64"))')"
out="$(check $dec8 "$f" --config "$tmp/ignore-more.json")"
has "$out" '| `void_x86_64` | (not on Repology) | waiting on void-packages#64096 |' ignore-more
has "$out" '| `alpine_3_24` | 0.48.11 | (no reason given) |' ignore-more
[ "$(grep -c 'alpine_3_24' <<< "$out")" -eq 1 ] || fail "ignore-more: alpine_3_24 listed more than once"
hasnt "$out" "missing" ignore-more

# 5b. A two-part version is the same as its three-part form.
f="$(variant 'map(if .repo == "homebrew" then .version = "0.56" else . end)')"
out="$(check $dec8 "$f")"
has "$out" "| [Homebrew](https://github.com/Homebrew/homebrew-core/blob/main/Formula/s/sq.rb) | 0.56 | current |" twopart

# 6. Unusable input fails the run.
echo '{}' > "$tmp/object.json"
echo '[]' > "$tmp/empty.json"
echo '[{"repo": "homebrew"}]' > "$tmp/noversion.json"
for f in object empty noversion; do
  if check $dec8 "$tmp/$f.json" > /dev/null 2>&1; then fail "bad input: $f.json accepted"; fi
done
if "$here/repology-check.sh" --now $dec8 --repology "$data/repology.json" --releases "$tmp/empty.json" > /dev/null 2>&1; then
  fail "bad input: empty release list accepted"
fi

# 7. A draft release, which has no publish date, is not the latest release.
jq '[{tagName: "v0.57.0", publishedAt: null, isDraft: true, isPrerelease: false}] + .' \
  "$data/releases.json" > "$tmp/draft.json"
out="$("$here/repology-check.sh" --now $dec8 --repology "$data/repology.json" --releases "$tmp/draft.json")"
has "$out" "Latest release: [v0.56.0]" draft
has "$out" "| [Homebrew](https://github.com/Homebrew/homebrew-core/blob/main/Formula/s/sq.rb) | 0.56.0 | current |" draft

# 8. --issue keeps one issue in step, and only runs in Actions.
: > "$STUB_LOG"
if GITHUB_ACTIONS='' check $dec8 "$data/repology.json" --issue > /dev/null 2>&1; then
  fail "--issue ran outside Actions"
fi
[ ! -s "$STUB_LOG" ] || fail "gh run by --issue outside Actions: $(cat "$STUB_LOG")"

title="Downstream packages are behind the latest sq release"
bot='{"login": "app/github-actions", "is_bot": true}'
human='{"login": "someone", "is_bot": false}'
# A person's issue with the same title comes first, and must be left alone.
open="[{\"number\": 12, \"title\": \"Something else\", \"author\": $bot},
  {\"number\": 50, \"title\": \"$title\", \"author\": $human},
  {\"number\": 77, \"title\": \"$title\", \"author\": $bot}]"

# Without --issue, gh isn't run.
: > "$STUB_LOG"
check $dec8 "$data/repology.json" > /dev/null
[ ! -s "$STUB_LOG" ] || fail "gh run without --issue: $(cat "$STUB_LOG")"

: > "$STUB_LOG"
STUB_ISSUES="[{\"number\": 12, \"title\": \"Something else\", \"author\": $bot},
  {\"number\": 50, \"title\": \"$title\", \"author\": $human}]" \
  check $dec8 "$data/repology.json" --issue > /dev/null 2>&1
log="$(cat "$STUB_LOG")"
has "$log" "issue list --repo neilotoole/sq --state open --limit 1000 --json number,title,author" create
hasnt "$log" "issue list --repo neilotoole/sq --state open --label" create
has "$log" "issue create --repo neilotoole/sq --title $title --label packaging --body-file" create
hasnt "$log" "issue edit" create
hasnt "$log" "issue close" create

: > "$STUB_LOG"
STUB_ISSUES="$open" check $dec8 "$data/repology.json" --issue > /dev/null 2>&1
log="$(cat "$STUB_LOG")"
has "$log" "issue edit 77 --repo neilotoole/sq --body-file" edit
has "$log" "issue view 77 --repo neilotoole/sq --json body" edit
# No marker from an earlier run, so everything flagged is new.
has "$log" "issue comment 77 --repo neilotoole/sq --body Newly flagged: Void, Chimera. See the table above." edit
hasnt "$log" "issue create" edit
hasnt "$log" "issue edit 12" edit
hasnt "$log" "issue edit 50" edit

: > "$STUB_LOG"
STUB_ISSUES="$open" check $dec8 "$current" --issue > /dev/null 2>&1
log="$(cat "$STUB_LOG")"
has "$log" "issue close 77 --repo neilotoole/sq --comment Nothing flagged" close
hasnt "$log" "issue close 12" close
hasnt "$log" "issue close 50" close

: > "$STUB_LOG"
STUB_ISSUES='[]' check $dec8 "$current" --issue > /dev/null 2>&1
log="$(cat "$STUB_LOG")"
hasnt "$log" "issue create" quiet
hasnt "$log" "issue close" quiet

# 9. A comment, which notifies watchers, only when a package is newly flagged:
#    not when the flagged set is unchanged or shrinks.
: > "$STUB_LOG"
STUB_BODY="table
<!-- repology-check flagged: void_x86_64,chimera -->" STUB_ISSUES="$open" \
  check $dec8 "$data/repology.json" --issue > /dev/null 2>&1
log="$(cat "$STUB_LOG")"
has "$log" "issue edit 77" unchanged
hasnt "$log" "issue comment" unchanged

: > "$STUB_LOG"
STUB_BODY="<!-- repology-check flagged: void_x86_64,chimera,macports -->" STUB_ISSUES="$open" \
  check $dec8 "$data/repology.json" --issue > /dev/null 2>&1
hasnt "$(cat "$STUB_LOG")" "issue comment" shrunk

: > "$STUB_LOG"
STUB_BODY="<!-- repology-check flagged: void_x86_64 -->" STUB_ISSUES="$open" \
  check $((grace + 1)) "$data/repology.json" --issue > /dev/null 2>&1
has "$(cat "$STUB_LOG")" "issue comment 77 --repo neilotoole/sq --body Newly flagged: MacPorts, Alpine edge, nixpkgs unstable, Chimera. See the table above." grown

# Only the marker that ends the body counts, so an old one quoted higher up
# doesn't hide a new package. Trailing whitespace, such as the CRLF the web
# editor saves, is fine.
: > "$STUB_LOG"
STUB_BODY="$(printf '%s\r\n' 'Example:' '```' '<!-- repology-check flagged: void_x86_64,chimera -->' '```' \
  'table' '<!-- repology-check flagged: void_x86_64 -->')" STUB_ISSUES="$open" \
  check $dec8 "$data/repology.json" --issue > /dev/null 2>&1
has "$(cat "$STUB_LOG")" "issue comment 77 --repo neilotoole/sq --body Newly flagged: Chimera. See the table above." quoted

# A failed comment stops the run before the edit records the new marker, so
# the next run, reading the same body, comments again.
: > "$STUB_LOG"
if STUB_COMMENT_FAIL=1 STUB_BODY="<!-- repology-check flagged: void_x86_64 -->" STUB_ISSUES="$open" \
  check $dec8 "$data/repology.json" --issue > /dev/null 2>&1; then
  fail "commentfail: run succeeded"
fi
log="$(cat "$STUB_LOG")"
has "$log" "issue comment 77" commentfail
hasnt "$log" "issue edit" commentfail
: > "$STUB_LOG"
STUB_BODY="<!-- repology-check flagged: void_x86_64 -->" STUB_ISSUES="$open" \
  check $dec8 "$data/repology.json" --issue > /dev/null 2>&1
log="$(cat "$STUB_LOG")"
has "$log" "issue comment 77 --repo neilotoole/sq --body Newly flagged: Chimera." commentfail
has "$log" "issue edit 77" commentfail

# The issue body carries the marker the next run reads.
cat > "$tmp/gh-body" << 'STUB'
#!/usr/bin/env bash
case "$1 $2" in
  "issue list") echo "[]" ;;
  "issue create") while [ $# -gt 0 ]; do [ "$1" = --body-file ] && cat "$2"; shift; done ;;
esac
STUB
chmod +x "$tmp/gh-body"
mkdir "$tmp/bodybin" && cp "$tmp/gh-body" "$tmp/bodybin/gh"
body="$(PATH="$tmp/bodybin:$PATH" check $dec8 "$data/repology.json" --issue 2>&1 > /dev/null)"
has "$body" "<!-- repology-check flagged: void_x86_64,chimera -->" marker

echo "repology-check_test.sh: ok"
