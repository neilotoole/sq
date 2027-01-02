#!/usr/bin/env bash
# Hermetic tests for run-script-tests.sh, in a scratch git repo.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

# run WANT_RC ARG...: runs the script, leaving its output in $out.
run() {
  local want="$1" rc=0
  shift
  out="$(bash "$here/run-script-tests.sh" "$@" 2>&1)" || rc=$?
  [ "$rc" -eq "$want" ] || fail "exit $rc, want $want, for: $* ($out)"
}

has() {
  case "$out" in *"$1"*) ;; *) fail "$2: no \"$1\" in: $out" ;; esac
}

# Keep the caller's git config and environment out of the scratch repo.
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null
export GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.com
export GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.com

mkdir "$tmp/repo"
cd "$tmp/repo"
echo 'echo ran-good' >good.sh
echo 'echo ran-bad; exit 3' >bad.sh
mkdir in
echo one >in/file
git init -q .
git checkout -q -b master
git add .
git commit -q -m base
git checkout -q -b topic

# Without --if-changed, every test runs, in order, and any failure counts.
run 0 good.sh
has ran-good "plain run"
run 1 bad.sh good.sh
has "FAIL: bad.sh (exit 3)" "failing test"
has ran-good "test after a failure"
has "1 of 2 script tests failed: bad.sh" "summary"

run 0 --if-changed "in other" bad.sh
has "Skipping 1 script tests" "no changes"

echo note >unrelated
run 0 --if-changed in bad.sh
has Skipping "unrelated change"

echo two >in/new
run 1 --if-changed in bad.sh
has ran-bad "untracked file"
rm in/new

echo two >in/file
run 1 --if-changed "other in" bad.sh
has ran-bad "uncommitted change"

git commit -q -a -m change
run 1 --if-changed in bad.sh
has ran-bad "committed change"

git rm -q in/file
git commit -q -m delete
run 1 --if-changed in bad.sh
has ran-bad "deleted file"

# With nothing to compare against, run the tests.
git branch -q -D master
run 1 --if-changed in bad.sh
has ran-bad "no master branch"

run 2
run 2 --if-changed
run 2 --if-changed in
run 2 --if-changed "" good.sh
has usage: "usage"

echo "run-script-tests_test: PASS"
