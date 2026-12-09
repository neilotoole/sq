#!/usr/bin/env bash
# Reports which downstream packages of sq, as Repology lists them, are behind
# the latest sq release (#1559). .github/workflows/repology.yml runs it weekly.
#
# Usage: scripts/repology-check.sh [--issue] [--repology FILE] [--releases FILE] [--now EPOCH] [--config FILE]
#
# Prints a markdown report to stdout. The repositories to check are in
# .github/repology.json. A tracked package counts as behind once the first sq
# release newer than its version is more than graceDays old, so a package gets
# time to catch up after each release. These are flagged:
#
#   - a tracked package that is behind,
#   - a tracked repository where Repology no longer lists an sq package, and
#   - a repository Repology lists that isn't in the config, so a new package
#     gets noticed.
#
# Frozen stable branches (Alpine 3.x, nixpkgs stable) are listed but never
# flagged, because they don't take new releases by design. Repositories in
# the config's ignored list, each with a reason, are listed but never flagged
# either: that is how a maintainer sets aside a package that is stuck.
#
# With --issue, it also keeps one open GitHub issue in step with the report:
# created or updated while anything is flagged, and closed once nothing is.
# Editing an issue body notifies no one, so when a package is newly flagged it
# also comments. --issue only runs in GitHub Actions (with issues: write): the
# issue is found by its author, the Actions bot, so an issue opened by anyone
# else would never be updated or closed.
#
# --config reads another config, and --repology and --releases read saved
# input instead of fetching it, for tests:
# the body of https://repology.org/api/v1/project/sq, and the output of
# `gh release list --json tagName,publishedAt,isPrerelease,isDraft`.
#
# The exit status is non-zero only when the check itself fails, such as
# Repology being unreachable or returning unexpected data. A package being
# behind isn't something CI here can fix, so it doesn't fail the run.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
config="$here/../.github/repology.json"
repo="${GITHUB_REPOSITORY:-neilotoole/sq}"
issue_title="Downstream packages are behind the latest sq release"
issue_label="packaging"

issue=0
repology_file=""
releases_file=""
now="$(date +%s)"
while [ $# -gt 0 ]; do
  case "$1" in
    --issue) issue=1 ;;
    --repology) repology_file="$2"; shift ;;
    --releases) releases_file="$2"; shift ;;
    --now) now="$2"; shift ;;
    --config) config="$2"; shift ;;
    *) echo "usage: $0 [--issue] [--repology FILE] [--releases FILE] [--now EPOCH] [--config FILE]" >&2; exit 2 ;;
  esac
  shift
done

if [ "$issue" -eq 1 ] && [ "${GITHUB_ACTIONS:-}" != true ]; then
  echo "$0: --issue only runs in GitHub Actions" >&2
  exit 2
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

if [ -z "$repology_file" ]; then
  # One request per run, with a User-Agent that says who is asking, as
  # https://repology.org/api asks.
  repology_file="$tmp/repology.json"
  curl -fsS --retry 3 --retry-delay 10 \
    -A "sq-repology-check (+https://github.com/$repo)" \
    -o "$repology_file" https://repology.org/api/v1/project/sq
fi
if [ -z "$releases_file" ]; then
  releases_file="$tmp/releases.json"
  gh release list --repo "$repo" --limit 1000 \
    --json tagName,publishedAt,isPrerelease,isDraft > "$releases_file"
fi

jq -e 'type == "array" and length > 0 and all(.[]; (.repo | type) == "string" and (.version | type) == "string")' \
  "$repology_file" > /dev/null || {
  echo "$0: unexpected Repology data in $repology_file" >&2
  exit 1
}
jq -e 'type == "array" and any(.[]; (.isDraft or .isPrerelease) | not)' "$releases_file" > /dev/null || {
  echo "$0: no releases in $releases_file" >&2
  exit 1
}

# Builds the report as {flagged: N, summary: "...", markdown: "..."}.
jq -n --slurpfile cfg "$config" --slurpfile pkgs "$repology_file" \
  --slurpfile rels "$releases_file" --argjson now "$now" --arg repo "$repo" '
# A version as numbers, padded to three parts so 0.56 sorts with 0.56.0.
def ver: ltrimstr("v") | split(".") | map(tonumber? // 0) | . + [range(3 - length) | 0];
def day: strftime("%Y-%m-%d");
def glob($p): test("^" + ($p | gsub("\\*"; ".*")) + "$");
def days($t): ($now - $t) / 86400 | floor;
def plural($n; $one; $many): "\($n) " + (if $n == 1 then $one else $many end);

$cfg[0] as $c
| ($rels[0] | map(select((.isDraft or .isPrerelease) | not)
  | {tag: .tagName, v: (.tagName | ver), t: (.publishedAt | fromdateiso8601)})) as $r
| ($r | max_by(.v)) as $latest
# The main package in each repository, skipping subpackages such as sq-doc.
| ($pkgs[0] | map(select((.binname // .srcname) as $n | $c.packages | index($n)))
  | group_by(.repo) | map(max_by(.version | ver))) as $main
| ($c.ignored // [] | map(.repo)) as $ignoredRepos
| ($c.tracked | map(select(.repo as $n | $ignoredRepos | index($n) | not)) | map(. as $t
  | ($main | map(select(.repo == $t.repo)) | first) as $p
  | if $p == null then $t + {version: "", status: "**missing**: Repology lists no `sq` package here", flagged: true, missing: true}
    else ($p.version | ver) as $pv
    | ($r | map(select(.v > $pv)) | min_by(.t)) as $next
    | if $next == null then $t + {version: $p.version, status: "current", flagged: false}
      else days($next.t) as $d
      | ($now - $next.t > $c.graceDays * 86400) as $f
      | $t + {version: $p.version, flagged: $f,
          status: ((if $f then "**behind**" else "behind" end)
            + " since \($next.tag) (\($next.t | day)), \(plural($d; "day"; "days"))"
            + (if $f then "" else ", in the grace period" end))}
      end
    end)) as $tracked
| ($pkgs[0] | map(.repo) | unique) as $listed
# Ignored wins over frozen, so no repository shows in both tables.
| ($listed - $ignoredRepos | map(. as $n | select(any($c.frozen[]; . as $g | $n | glob($g))))) as $frozen
# Every ignored entry is listed, even one Repology has dropped, so a stale
# entry stays visible.
| ($c.ignored // []) as $ignored
| ($listed - ($c.tracked | map(.repo)) - $frozen - $ignoredRepos) as $unknown
| ($tracked | map(select(.flagged and (.missing | not)))) as $behind
| ($tracked | map(select(.missing))) as $missing
| (($behind | length) + ($missing | length) + ($unknown | length)) as $flagged
| def version_of($n): $main | map(select(.repo == $n)) | first | .version // "(no `sq` package)";
  def table($head; $rows): ([$head, ($head | gsub("[^|]"; "-"))] + $rows) | join("\n");
  (if $flagged == 0 then "Nothing flagged: no tracked package has been behind for more than \(plural($c.graceDays; "day"; "days"))."
   else [
     (if ($behind | length) > 0 then "\(plural($behind | length; "tracked package"; "tracked packages")) behind for more than \(plural($c.graceDays; "day"; "days")): \($behind | map(.name) | join(", "))." else empty end),
     (if ($missing | length) > 0 then "\(plural($missing | length; "tracked repository"; "tracked repositories")) where Repology lists no `sq` package: \($missing | map(.name) | join(", "))." else empty end),
     (if ($unknown | length) > 0 then "\(plural($unknown | length; "repository"; "repositories")) not in `.github/repology.json`: \($unknown | map("`\(.)`") | join(", "))." else empty end)
   ] | join(" ")
   end) as $summary
| {
    flagged: $flagged,
    # What is flagged, keyed by repository, to tell newly flagged ones apart.
    items: (($behind + $missing | map({key: .repo, name})) + ($unknown | map({key: ., name: "`\(.)`"}))),
    summary: $summary,
    markdown: ([
      $summary,
      "",
      "Latest release: [\($latest.tag)](https://github.com/\($repo)/releases/tag/\($latest.tag)), published \($latest.t | day). Checked \($now | day) against [Repology](https://repology.org/project/sq/versions). A package counts as behind once the first release newer than its version is more than \(plural($c.graceDays; "day"; "days")) old.",
      "",
      "## Tracked packages",
      "",
      table("| Package | Version | Status |"; $tracked | map("| [\(.name)](\(.recipe)) | \(.version) | \(.status) |")),
      (if ($unknown | length) > 0 then
        "", "## Not in the config", "",
        "Repology lists these repositories, but `.github/repology.json` doesn'"'"'t track, ignore or list them as frozen.",
        "",
        table("| Repository | Version |"; $unknown | map("| `\(.)` | \(version_of(.)) |"))
       else empty end),
      (if ($ignored | length) > 0 then
        "", "## Ignored", "",
        "`.github/repology.json` sets these aside, so they are listed but never flagged.",
        "",
        table("| Repository | Version | Reason |"; $ignored | map("| `\(.repo)` | \(.repo as $n | if $listed | index($n) then version_of($n) else "(not on Repology)" end) | \(.reason // "(no reason given)") |"))
       else empty end),
      (if ($frozen | length) > 0 then
        "", "## Frozen stable branches", "",
        "These don'"'"'t take new releases by design, so they are listed but never flagged.",
        "",
        table("| Repository | Version |"; $frozen | map("| `\(.)` | \(version_of(.)) |"))
       else empty end)
    ] | join("\n"))
  }' > "$tmp/report.json"

jq -r .markdown "$tmp/report.json"

[ "$issue" -eq 1 ] || exit 0

flagged="$(jq -r .flagged "$tmp/report.json")"
# Found by title and author, not label, so a relabeled issue is still found
# and an issue someone else opened with the same title is left alone. gh shows
# the workflow token's bot as app/github-actions.
number="$(gh issue list --repo "$repo" --state open --limit 1000 --json number,title,author |
  jq -r --arg t "$issue_title" \
    'map(select(.title == $t and .author.login == "app/github-actions")) | first | .number // empty')"

run=""
if [ -n "${GITHUB_RUN_ID:-}" ]; then
  run="${GITHUB_SERVER_URL:-https://github.com}/$repo/actions/runs/$GITHUB_RUN_ID"
fi

if [ "$flagged" -gt 0 ]; then
  keys="$(jq -r '.items | map(.key) | join(",")' "$tmp/report.json")"
  {
    jq -r .markdown "$tmp/report.json"
    echo
    echo "---"
    echo
    echo "Kept up to date by \`scripts/repology-check.sh\` (#1559)${run:+, last run $run}. It closes this issue once nothing is flagged."
    echo
    # What this run flagged, for the next run to compare with.
    echo "<!-- repology-check flagged: $keys -->"
  } > "$tmp/body.md"
  if [ -n "$number" ]; then
    # The marker this script wrote last time ends the body. One quoted higher
    # up, say in a pasted example, is not it.
    prev="$(gh issue view "$number" --repo "$repo" --json body |
      jq -r '(.body | capture("<!-- repology-check flagged: (?<k>[^ ]*) -->\\s*\\z").k) // ""')"
    added="$(jq -r --arg prev "$prev" \
      '($prev | split(",")) as $p | .items | map(select(.key as $k | $p | index($k) | not)) | map(.name) | join(", ")' \
      "$tmp/report.json")"
    # Comment first: if it fails, the run stops before the edit records the
    # new marker, so the next run comments again. The other order would lose
    # the alert; this one at worst repeats it.
    if [ -n "$added" ]; then
      gh issue comment "$number" --repo "$repo" \
        --body "Newly flagged: $added. See the table above${run:+ ($run)}." > /dev/null
      echo "Commented on issue #$number: newly flagged: $added." >&2
    fi
    gh issue edit "$number" --repo "$repo" --body-file "$tmp/body.md" > /dev/null
    echo "Updated issue #$number." >&2
  else
    gh issue create --repo "$repo" --title "$issue_title" --label "$issue_label" \
      --body-file "$tmp/body.md" >&2
  fi
elif [ -n "$number" ]; then
  gh issue close "$number" --repo "$repo" \
    --comment "$(jq -r .summary "$tmp/report.json")${run:+ ($run)}" > /dev/null
  echo "Closed issue #$number." >&2
fi
