#!/usr/bin/env bash
# Hermetic test for docker-publish.sh (gh #1457). No network, no real regctl.
#
# Harness API (later tasks reuse it):
#
#   make_stub TOOL         create an executable stub $tmp/bin/TOOL that replays
#                          queued responses, one per call, and appends one line
#                          per call to $tmp/calls.TOOL: the argv, then " ENV "
#                          and the relevant envars (see stub_env).
#   queue TOOL FIXTURE     queue the response from testdata/docker-publish/FIXTURE
#                          (line 1 is "exit=N", the rest is the output; the stub
#                          prints the rest and exits N).
#   queue_text TOOL N TEXT queue an inline response (output TEXT, exit N).
#   call_count TOOL        number of calls the stub has received.
#   reset                  clear all queues and call logs.
#   assert_eq WANT GOT MSG fail unless WANT equals GOT.
#   fail MSG               print MSG and exit 1.
#
# A call with nothing queued fails loudly (exit 99), so a test that makes more
# calls than it queued can't pass by accident. Stubs exist for regctl,
# goreleaser, gh, git and sleep; run_script points the script at them through
# REGCTL, GORELEASER, GH, GIT and SLEEP.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
script="$here/docker-publish.sh"
testdata="$here/testdata/docker-publish"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/bin"

fail() {
  echo "docker-publish_test: FAIL: $*" >&2
  exit 1
}

assert_eq() {
  [ "$1" = "$2" ] || fail "$3: want [$1], got [$2]"
}

# Envars worth recording per call, so tests can check what a tool was given.
stub_env='SQ_DOCKER_IMAGE GORELEASER_CURRENT_TAG GH_TOKEN'

make_stub() {
  local tool="$1"
  cat >"$tmp/bin/$tool" <<STUB
#!/usr/bin/env bash
tmp="$tmp"
tool="$tool"
envline=""
for v in $stub_env; do
  envline="\$envline \$v=\${!v-}"
done
echo "\$* ENV\$envline" >>"\$tmp/calls.\$tool"
n=\$(wc -l <"\$tmp/calls.\$tool" | tr -d ' ')
resp="\$tmp/q.\$tool.\$n"
if [ ! -f "\$resp" ]; then
  echo "stub \$tool: no response queued for call \$n: \$*" >&2
  exit 99
fi
tail -n +2 "\$resp"
rc="\$(head -n 1 "\$resp")"
exit "\${rc#exit=}"
STUB
  chmod +x "$tmp/bin/$tool"
}

for t in regctl goreleaser gh git sleep; do
  make_stub "$t"
done

call_count() {
  if [ -f "$tmp/calls.$1" ]; then
    wc -l <"$tmp/calls.$1" | tr -d ' '
  else
    echo 0
  fi
}

# Index of the next free response slot for TOOL, derived from the files so it
# works when called from a command substitution.
next_slot() {
  local n=1
  while [ -e "$tmp/q.$1.$n" ]; do n=$((n + 1)); done
  echo "$n"
}

queue() {
  local slot
  slot="$(next_slot "$1")"
  cp "$testdata/$2" "$tmp/q.$1.$slot"
}

queue_text() {
  local slot
  slot="$(next_slot "$1")"
  printf 'exit=%s\n%s\n' "$2" "$3" >"$tmp/q.$1.$slot"
}

reset() {
  rm -f "$tmp"/q.* "$tmp"/calls.*
}

# run_script ARGS...: runs the script with the stubs; stdout to $tmp/out,
# stderr to $tmp/err, exit code in $rc.
rc=0
run_script() {
  rc=0
  REGCTL="$tmp/bin/regctl" GORELEASER="$tmp/bin/goreleaser" GH="$tmp/bin/gh" \
    GIT="$tmp/bin/git" SLEEP="$tmp/bin/sleep" \
    DOCKER_PUBLISH_DELAY="${DOCKER_PUBLISH_DELAY-10}" \
    "$script" "$@" >"$tmp/out" 2>"$tmp/err" || rc=$?
}

digest="sha256:717a17e7"
full="$(tail -n +2 "$testdata/regctl-head-found.txt")"

test_resolve_found() {
  reset
  queue regctl regctl-head-found.txt
  run_script resolve ghcr.io/neilotoole/sq:v0.56.0
  assert_eq 0 "$rc" "found: exit"
  assert_eq "found $full" "$(cat "$tmp/out")" "found: stdout"
  case "$full" in "$digest"*) ;; *) fail "found: fixture digest unexpected: $full" ;; esac
  assert_eq 1 "$(call_count regctl)" "found: regctl calls"
  assert_eq "manifest head ghcr.io/neilotoole/sq:v0.56.0 ENV SQ_DOCKER_IMAGE= GORELEASER_CURRENT_TAG= GH_TOKEN=" \
    "$(cat "$tmp/calls.regctl")" "found: regctl argv"
}

test_resolve_missing_ghcr() {
  reset
  queue regctl regctl-head-missing-ghcr.txt
  run_script resolve ghcr.io/neilotoole/sq:v0.0.0-nope
  assert_eq 0 "$rc" "missing ghcr: exit"
  assert_eq "missing" "$(cat "$tmp/out")" "missing ghcr: stdout"
}

test_resolve_missing_hub() {
  reset
  queue regctl regctl-head-missing-hub.txt
  run_script resolve docker.io/neilotoole/sq:v0.0.0-nope
  assert_eq 0 "$rc" "missing hub: exit"
  assert_eq "missing" "$(cat "$tmp/out")" "missing hub: stdout"
}

test_resolve_norepo_hub_is_error() {
  reset
  queue regctl regctl-head-norepo-hub.txt
  run_script resolve docker.io/neilotoole/sq-no-such-repo-xyz:v1.0.0
  assert_eq 1 "$rc" "norepo hub: exit"
  assert_eq "" "$(cat "$tmp/out")" "norepo hub: stdout"
}

test_resolve_error() {
  local f
  for f in regctl-head-error.txt regctl-head-missing-ghcr-anon.txt regctl-head-norepo-ghcr-anon.txt; do
    reset
    queue regctl "$f"
    run_script resolve localhost:1/x:y
    assert_eq 1 "$rc" "error $f: exit"
    assert_eq "" "$(cat "$tmp/out")" "error $f: stdout"
    [ -s "$tmp/err" ] || fail "error $f: expected a diagnostic on stderr"
    assert_eq 1 "$(call_count regctl)" "error $f: single attempt"
  done
}

test_resolve_rejects_malformed() {
  # Exit 0 with output that isn't a digest must not read as found.
  reset
  queue_text regctl 0 "not a digest"
  run_script resolve ghcr.io/neilotoole/sq:v1.0.0
  assert_eq 1 "$rc" "malformed ok output: exit"
  assert_eq "" "$(cat "$tmp/out")" "malformed ok output: stdout"
  # Exit 0 whose output merely mentions a 404 isn't missing either.
  reset
  queue_text regctl 0 "request failed: not found [http 404]"
  run_script resolve ghcr.io/neilotoole/sq:v1.0.0
  assert_eq 1 "$rc" "exit 0 with 404 text: exit"
  # Nonzero exit whose output is a digest isn't found.
  reset
  queue_text regctl 1 "$full"
  run_script resolve ghcr.io/neilotoole/sq:v1.0.0
  assert_eq 1 "$rc" "nonzero with digest: exit"
}

test_queue_sequence() {
  reset
  queue regctl regctl-head-error.txt
  queue regctl regctl-head-found.txt
  queue_text regctl 1 "third"
  run_script resolve ghcr.io/neilotoole/sq:v1.0.0
  assert_eq 1 "$rc" "queue call 1: exit"
  run_script resolve ghcr.io/neilotoole/sq:v1.0.0
  assert_eq 0 "$rc" "queue call 2: exit"
  assert_eq "found $full" "$(cat "$tmp/out")" "queue call 2: stdout"
  run_script resolve ghcr.io/neilotoole/sq:v1.0.0
  assert_eq 1 "$rc" "queue call 3: exit"
  assert_eq 3 "$(call_count regctl)" "queue: calls"
}

test_resolve_usage() {
  reset
  run_script resolve
  assert_eq 2 "$rc" "resolve without REF: exit"
  run_script bogus
  assert_eq 2 "$rc" "unknown command: exit"
  assert_eq 0 "$(call_count regctl)" "usage: no regctl calls"
}

# call_fn FUNC ARGS...: sources the script in a fresh bash, with the stubs, and
# calls FUNC. The environment (e.g. DOCKER_PUBLISH_DELAY) comes from the caller.
# shellcheck disable=SC2016  # Expanded by the inner bash, not here.
call_fn_body='source "$1"; shift; "$@"'
call_fn() {
  REGCTL="$tmp/bin/regctl" SLEEP="$tmp/bin/sleep" \
    bash -c "$call_fn_body" _ "$script" "$@"
}

test_read_labels() {
  reset
  queue regctl regctl-labels.txt
  local out
  out="$(call_fn read_labels ghcr.io/neilotoole/sq:v0.56.0)"
  assert_eq "revision=d538255aedd1965497f4e43f84abe6905a79eabb
version=0.56.0" "$out" "read_labels: output"
  case "$(cat "$tmp/calls.regctl")" in
    "image config --platform linux/amd64 ghcr.io/neilotoole/sq:v0.56.0 --format "*) ;;
    *) fail "read_labels: unexpected argv: $(cat "$tmp/calls.regctl")" ;;
  esac
}

test_read_labels_error() {
  reset
  queue regctl regctl-head-error.txt
  local rc=0 out
  out="$(call_fn read_labels ghcr.io/neilotoole/sq:v0.56.0 2>/dev/null)" || rc=$?
  assert_eq 1 "$rc" "read_labels error: exit"
  assert_eq "" "$out" "read_labels error: stdout"
  # Labels absent: fail closed rather than print empty values.
  reset
  queue_text regctl 0 " "
  rc=0
  out="$(call_fn read_labels ghcr.io/neilotoole/sq:v0.56.0 2>/dev/null)" || rc=$?
  assert_eq 1 "$rc" "read_labels empty: exit"
  assert_eq "" "$out" "read_labels empty: stdout"
}

test_backoff() {
  local attempt want got pair
  # attempt:seconds, with DOCKER_PUBLISH_DELAY=10.
  for pair in "1 10" "2 20" "3 40" "4 80" "5 120" "9 120"; do
    attempt="${pair% *}"
    want="${pair#* }"
    reset
    queue_text sleep 0 ""
    DOCKER_PUBLISH_DELAY=10 call_fn backoff "$attempt" 2>/dev/null
    got="$(cut -d' ' -f1 "$tmp/calls.sleep")"
    assert_eq "$want" "$got" "backoff $attempt"
  done
  # Default delay is 10.
  reset
  queue_text sleep 0 ""
  env -u DOCKER_PUBLISH_DELAY REGCTL="$tmp/bin/regctl" SLEEP="$tmp/bin/sleep" \
    bash -c "$call_fn_body" _ "$script" backoff 2 2>/dev/null
  assert_eq "20" "$(cut -d' ' -f1 "$tmp/calls.sleep")" "backoff default delay"
  # Exactly one sleep per call.
  assert_eq 1 "$(call_count sleep)" "backoff: one sleep"
}

tests=(
  test_resolve_found
  test_resolve_missing_ghcr
  test_resolve_missing_hub
  test_resolve_norepo_hub_is_error
  test_resolve_error
  test_resolve_rejects_malformed
  test_queue_sequence
  test_resolve_usage
  test_read_labels
  test_read_labels_error
  test_backoff
)
for t in "${tests[@]}"; do
  "$t"
  echo "ok $t"
done
echo "docker-publish_test: PASS"
