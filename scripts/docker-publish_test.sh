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
# Hermetic: ambient settings must not leak into the script under test.
unset DOCKER_PUBLISH_ATTEMPTS DOCKER_PUBLISH_DELAY GH_TOKEN GITHUB_REPOSITORY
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

for t in regctl gh git sleep; do
  make_stub "$t"
done

# The goreleaser stub logs the call like the others, then runs the snippet
# $tmp/gr.N for call N (it can write dist/artifacts.json, print, and exit).
cat >"$tmp/bin/goreleaser" <<STUB
#!/usr/bin/env bash
tmp="$tmp"
echo "\$* ENV SQ_DOCKER_IMAGE=\${SQ_DOCKER_IMAGE-} GORELEASER_CURRENT_TAG=\${GORELEASER_CURRENT_TAG-}" >>"\$tmp/calls.goreleaser"
echo "\${SQ_DOCKER_TAG-} \${SQ_DOCKER_VARIANT-}" >>"\$tmp/calls.variant"
n=\$(wc -l <"\$tmp/calls.goreleaser" | tr -d ' ')
if [ ! -f "\$tmp/gr.\$n" ]; then
  echo "stub goreleaser: no behavior for call \$n" >&2
  exit 99
fi
source "\$tmp/gr.\$n"
STUB
chmod +x "$tmp/bin/goreleaser"

# gr_ok N DIGEST: GoReleaser call N succeeds and writes artifacts.json.
gr_ok() {
  cat >"$tmp/gr.$1" <<GR
mkdir -p dist
cat >dist/artifacts.json <<'JSON'
[{"type":"Docker Image","name":"x:amd64","extra":{"ID":"other","Digest":"sha256:ffff"}},
 {"type":"Docker Manifest","extra":{"ID":"sq","Digest":"sha256:eeee"}},
 {"type":"Docker Image","name":"x","extra":{"ID":"sq","Digest":"$2"}}]
JSON
GR
}

# gr_fail N: GoReleaser call N leaves a file in dist/ and fails.
gr_fail() {
  cat >"$tmp/gr.$1" <<'GR'
mkdir -p dist
echo junk >dist/partial
echo "failed to push ghcr.io/neilotoole/sq:v0.56.0-arm64: exit status 1: unknown blob"
exit 1
GR
}

aaa="sha256:$(printf 'a%.0s' {1..64})"
bbb="sha256:$(printf 'b%.0s' {1..64})"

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
  rm -f "$tmp"/q.* "$tmp"/calls.* "$tmp"/gr.*
  rm -rf "$tmp/work"
  mkdir -p "$tmp/work"
  workdir="$tmp/work"
}

# run_script ARGS...: runs the script with the stubs; stdout to $tmp/out,
# stderr to $tmp/err, exit code in $rc.
rc=0
workdir="$tmp/work"
mkdir -p "$workdir"
run_script() {
  rc=0
  (
    cd "$workdir"
    REGCTL="$tmp/bin/regctl" GORELEASER="$tmp/bin/goreleaser" GH="$tmp/bin/gh" \
      GIT="$tmp/bin/git" SLEEP="$tmp/bin/sleep" GH_TOKEN="${TEST_GH_TOKEN-test-token}" \
      GITHUB_REPOSITORY="${TEST_GITHUB_REPOSITORY-neilotoole/sq}" \
      DOCKER_PUBLISH_DELAY="${DOCKER_PUBLISH_DELAY-10}" \
      "$script" "$@" >"$tmp/out" 2>"$tmp/err"
  ) || rc=$?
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
  assert_eq "manifest head ghcr.io/neilotoole/sq:v0.56.0 ENV SQ_DOCKER_IMAGE= GORELEASER_CURRENT_TAG= GH_TOKEN=test-token" \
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

img=ghcr.io/neilotoole/sq
pub_args=(publish --image "$img" --tag v9.9.9 --commit d538255aedd1965497f4e43f84abe6905a79eabb
  --signer-workflow neilotoole/sq/.github/workflows/main.yml)

test_publish_unknown_blob_then_success() {
  reset
  queue_text regctl 1 "request failed: not found [http 404]"
  queue_text regctl 1 "request failed: not found [http 404]"
  queue_text regctl 0 "$aaa"
  queue_text sleep 0 ""
  gr_fail 1
  gr_ok 2 "$aaa"
  run_script "${pub_args[@]}"
  assert_eq 0 "$rc" "unknown blob: exit"
  assert_eq "$aaa" "$(cat "$tmp/out")" "unknown blob: stdout"
  assert_eq 2 "$(call_count goreleaser)" "unknown blob: goreleaser calls"
  assert_eq 1 "$(call_count sleep)" "unknown blob: sleeps"
  local line
  while read -r line; do
    case "$line" in
      "release --clean -f .goreleaser-docker.yml ENV SQ_DOCKER_IMAGE=$img GORELEASER_CURRENT_TAG=v9.9.9") ;;
      *) fail "unknown blob: goreleaser call: $line" ;;
    esac
  done <"$tmp/calls.goreleaser"
}

test_publish_two_tags_at_head() {
  reset
  git -C "$workdir" init -q
  git -C "$workdir" -c user.name=t -c user.email=t@t commit -q --allow-empty -m x
  git -C "$workdir" tag v9.9.8
  git -C "$workdir" tag v9.9.9
  queue_text regctl 1 "request failed: not found [http 404]"
  queue_text regctl 0 "$aaa"
  gr_ok 1 "$aaa"
  run_script publish --image "$img" --tag v9.9.8 --commit abc \
    --signer-workflow neilotoole/sq/.github/workflows/main.yml
  assert_eq 0 "$rc" "two tags: exit"
  case "$(cat "$tmp/calls.goreleaser")" in
    *"GORELEASER_CURRENT_TAG=v9.9.8") ;;
    *) fail "two tags: wrong tag: $(cat "$tmp/calls.goreleaser")" ;;
  esac
}

test_publish_success_then_429_then_digest() {
  reset
  queue_text regctl 1 "request failed: not found [http 404]"
  queue_text regctl 1 "request failed: too many requests [http 429]"
  queue_text regctl 0 "$aaa"
  queue_text sleep 0 ""
  gr_ok 1 "$aaa"
  run_script "${pub_args[@]}"
  assert_eq 0 "$rc" "429: exit"
  assert_eq "$aaa" "$(cat "$tmp/out")" "429: stdout"
  assert_eq 1 "$(call_count goreleaser)" "429: goreleaser calls"
  assert_eq 3 "$(call_count regctl)" "429: regctl calls"
}

test_publish_reported_digest_mismatch() {
  reset
  queue_text regctl 1 "request failed: not found [http 404]"
  queue_text regctl 0 "$bbb"
  gr_ok 1 "$aaa"
  run_script "${pub_args[@]}"
  assert_eq 1 "$rc" "mismatch: exit"
  assert_eq "" "$(cat "$tmp/out")" "mismatch: stdout"
  grep -q "$aaa" "$tmp/err" || fail "mismatch: stderr lacks reported digest"
  grep -q "$bbb" "$tmp/err" || fail "mismatch: stderr lacks registry digest"
}

test_publish_confirm_missing_after_write() {
  reset
  queue_text regctl 1 "request failed: not found [http 404]"
  queue_text regctl 1 "request failed: not found [http 404]"
  gr_ok 1 "$aaa"
  run_script "${pub_args[@]}"
  assert_eq 1 "$rc" "confirm missing: exit"
  assert_eq 1 "$(call_count goreleaser)" "confirm missing: no second push"
}

test_publish_no_digest_in_artifacts() {
  local body
  for body in '[]' '[{"type":"Docker Image","extra":{"ID":"sq","Digest":""}}]' 'not json'; do
    reset
    queue_text regctl 1 "request failed: not found [http 404]"
    printf 'mkdir -p dist\necho %q >dist/artifacts.json\n' "$body" >"$tmp/gr.1"
    run_script "${pub_args[@]}"
    assert_eq 1 "$rc" "no digest [$body]: exit"
    assert_eq "" "$(cat "$tmp/out")" "no digest [$body]: stdout"
    assert_eq 1 "$(call_count regctl)" "no digest [$body]: no further regctl calls"
    assert_eq 1 "$(call_count goreleaser)" "no digest [$body]: goreleaser calls"
  done
  # artifacts.json absent altogether.
  reset
  queue_text regctl 1 "request failed: not found [http 404]"
  echo "true" >"$tmp/gr.1"
  run_script "${pub_args[@]}"
  assert_eq 1 "$rc" "no artifacts file: exit"
}

test_publish_ambiguous_success() {
  reset
  queue_text regctl 1 "request failed: not found [http 404]"
  queue regctl regctl-head-found.txt
  queue regctl regctl-labels.txt
  queue gh gh-verify-pass.txt
  queue_text sleep 0 ""
  gr_fail 1
  run_script publish --image "$img" --tag v0.56.0 \
    --commit d538255aedd1965497f4e43f84abe6905a79eabb \
    --signer-workflow neilotoole/sq/.github/workflows/main.yml
  assert_eq 0 "$rc" "ambiguous: exit"
  assert_eq "$full" "$(cat "$tmp/out")" "ambiguous: stdout"
  assert_eq 1 "$(call_count goreleaser)" "ambiguous: goreleaser calls"
  assert_eq 1 "$(call_count gh)" "ambiguous: reuse-check ran"
}

test_publish_found_fails_reuse() {
  reset
  queue regctl regctl-head-found.txt
  queue regctl regctl-labels.txt
  queue gh gh-verify-policy-ref.txt
  run_script publish --image "$img" --tag v0.56.0 \
    --commit d538255aedd1965497f4e43f84abe6905a79eabb \
    --signer-workflow neilotoole/sq/.github/workflows/main.yml
  assert_eq 1 "$rc" "found, policy fail: exit"
  assert_eq "" "$(cat "$tmp/out")" "found, policy fail: stdout"
  assert_eq 0 "$(call_count goreleaser)" "found, policy fail: goreleaser calls"
}

test_publish_lookup_errors_exhausted() {
  reset
  queue regctl regctl-head-error.txt
  queue regctl regctl-head-error.txt
  queue regctl regctl-head-error.txt
  queue_text sleep 0 ""
  queue_text sleep 0 ""
  DOCKER_PUBLISH_ATTEMPTS=3 run_script "${pub_args[@]}"
  assert_eq 1 "$rc" "exhausted: exit"
  assert_eq 3 "$(call_count regctl)" "exhausted: regctl calls"
  assert_eq 0 "$(call_count goreleaser)" "exhausted: goreleaser calls"
  assert_eq 2 "$(call_count sleep)" "exhausted: sleeps"
}

test_publish_goreleaser_failures_exhausted() {
  reset
  local i
  for i in 1 2; do
    queue_text regctl 1 "request failed: not found [http 404]"
    gr_fail "$i"
  done
  queue_text sleep 0 ""
  DOCKER_PUBLISH_ATTEMPTS=2 run_script "${pub_args[@]}"
  assert_eq 1 "$rc" "gr exhausted: exit"
  assert_eq 2 "$(call_count goreleaser)" "gr exhausted: goreleaser calls"
  assert_eq 1 "$(call_count sleep)" "gr exhausted: sleeps"
}

test_publish_usage() {
  reset
  run_script publish --image "$img"
  assert_eq 2 "$rc" "publish missing flags: exit"
  run_script publish --bogus x
  assert_eq 2 "$rc" "publish bad flag: exit"
}

test_publish_final_attempt_confirm_floor() {
  reset
  queue_text regctl 1 "request failed: not found [http 404]"
  queue_text regctl 1 "request failed: not found [http 404]"
  queue_text regctl 1 "request failed: not found [http 404]"
  queue_text regctl 1 "request failed: too many requests [http 429]"
  queue_text regctl 0 "$aaa"
  queue_text sleep 0 ""
  queue_text sleep 0 ""
  queue_text sleep 0 ""
  gr_fail 1
  gr_fail 2
  gr_ok 3 "$aaa"
  DOCKER_PUBLISH_ATTEMPTS=3 run_script "${pub_args[@]}"
  assert_eq 0 "$rc" "final attempt confirm: exit"
  assert_eq "$aaa" "$(cat "$tmp/out")" "final attempt confirm: stdout"
  assert_eq 3 "$(call_count goreleaser)" "final attempt confirm: goreleaser calls"
}

# reuse_run [ARGS...]: reuse-check with the fixture image's commit and tag,
# overridable by trailing flags.
reuse_run() {
  run_script reuse-check --image "$img" --tag v0.56.0 --digest "$full" \
    --commit d538255aedd1965497f4e43f84abe6905a79eabb \
    --signer-workflow neilotoole/sq/.github/workflows/main.yml "$@"
}

test_reuse_labels_ok_provenance_absent() {
  reset
  queue regctl regctl-labels.txt
  queue gh gh-verify-absent.txt
  reuse_run
  assert_eq 0 "$rc" "absent: exit"
  assert_eq "ok" "$(cat "$tmp/out")" "absent: stdout"
}

test_reuse_provenance_pass() {
  reset
  queue regctl regctl-labels.txt
  queue gh gh-verify-pass.txt
  reuse_run
  assert_eq 0 "$rc" "pass: exit"
  grep -q "provenance verified for $img@$full; reusing" "$tmp/err" ||
    fail "pass: stderr lacks the reuse log: $(cat "$tmp/err")"
  assert_eq "ok" "$(cat "$tmp/out")" "pass: stdout"
  case "$(head -n 1 "$tmp/calls.regctl")" in
    "image config --platform linux/amd64 $img@$full --format "*) ;;
    *) fail "pass: labels not read by digest: $(cat "$tmp/calls.regctl")" ;;
  esac
  assert_eq "attestation verify oci://$img@$full --repo neilotoole/sq --predicate-type https://slsa.dev/provenance/v1 --signer-workflow neilotoole/sq/.github/workflows/main.yml --source-ref refs/tags/v0.56.0 --source-digest d538255aedd1965497f4e43f84abe6905a79eabb ENV SQ_DOCKER_IMAGE= GORELEASER_CURRENT_TAG= GH_TOKEN=test-token" \
    "$(cat "$tmp/calls.gh")" "pass: gh argv"
}

test_reuse_source_ref_flag() {
  reset
  queue regctl regctl-labels.txt
  queue gh gh-verify-pass.txt
  reuse_run --source-ref refs/heads/x
  assert_eq 0 "$rc" "source-ref: exit"
  case "$(cat "$tmp/calls.gh")" in
    *" --source-ref refs/heads/x "*) ;;
    *) fail "source-ref: gh argv: $(cat "$tmp/calls.gh")" ;;
  esac
}

test_reuse_repo_from_env() {
  reset
  queue regctl regctl-labels.txt
  queue gh gh-verify-pass.txt
  TEST_GITHUB_REPOSITORY=other/repo reuse_run
  case "$(cat "$tmp/calls.gh")" in
    *" --repo other/repo "*) ;;
    *) fail "repo env: gh argv: $(cat "$tmp/calls.gh")" ;;
  esac
}

test_reuse_rejects_malformed_digest() {
  local d
  for d in latest sha256:abc "${full}x" ""; do
    reset
    run_script reuse-check --image "$img" --tag v0.56.0 --digest "$d" \
      --commit d538255aedd1965497f4e43f84abe6905a79eabb \
      --signer-workflow neilotoole/sq/.github/workflows/main.yml
    case "$rc" in 1 | 2) ;; *) fail "digest [$d]: exit $rc" ;; esac
    assert_eq 0 "$(call_count regctl)" "digest [$d]: regctl calls"
  done
}

test_reuse_label_revision_mismatch() {
  reset
  queue regctl regctl-labels.txt
  reuse_run --commit 0000000000000000000000000000000000000000
  assert_eq 1 "$rc" "revision mismatch: exit"
  assert_eq "" "$(cat "$tmp/out")" "revision mismatch: stdout"
  assert_eq 0 "$(call_count gh)" "revision mismatch: gh calls"
}

test_reuse_label_version_mismatch() {
  reset
  queue regctl regctl-labels.txt
  reuse_run --tag v0.57.0
  assert_eq 1 "$rc" "version mismatch: exit"
  assert_eq 0 "$(call_count gh)" "version mismatch: gh calls"
}

test_publish_full_uses_release_and_image_tags() {
  reset
  queue regctl regctl-head-missing-ghcr.txt
  gr_ok 1 "$aaa"
  queue_text regctl 0 "$aaa"
  run_script publish --image "$img" --tag v0.57.0-full \
    --commit d538255aedd1965497f4e43f84abe6905a79eabb \
    --signer-workflow neilotoole/sq/.github/workflows/main.yml
  assert_eq 0 "$rc" "full build: exit"
  assert_eq "v0.57.0-full full" "$(cat "$tmp/calls.variant")" "full build: target"
  grep -q 'GORELEASER_CURRENT_TAG=v0.57.0$' "$tmp/calls.goreleaser" ||
    fail "full build did not use the bare release tag"
}

test_reuse_full_checks_variant_and_provenance() {
  reset
  queue_text regctl 0 'd538255aedd1965497f4e43f84abe6905a79eabb 0.56.0 slim'
  reuse_run --tag v0.56.0-full
  assert_eq 1 "$rc" "full reuse with slim label: exit"
  assert_eq 0 "$(call_count gh)" "full reuse with slim label: gh calls"
  reset
  queue_text regctl 0 'd538255aedd1965497f4e43f84abe6905a79eabb 0.56.0 full'
  queue gh gh-verify-pass.txt
  reuse_run --tag v0.56.0-full
  assert_eq 0 "$rc" "full reuse: exit"
  grep -q -- '--source-ref refs/tags/v0.56.0 ' "$tmp/calls.gh" ||
    fail "full reuse did not verify the bare release ref"
}

test_full_promotion_leaves_latest_alone() {
  reset
  printf 'v0.56.0\nv0.57.0\n' > "$tmp/tags"
  queue regctl regctl-head-missing-ghcr.txt
  queue_text regctl 0 ""
  queue_text regctl 0 "$aaa"
  run_script promote-latest --image "$img" --tag v0.57.0-full --digest "$aaa" --tags-file "$tmp/tags"
  assert_eq 0 "$rc" "full promotion: exit"
  assert_eq promoted "$(cat "$tmp/out")" "full promotion: stdout"
  grep -q "${img}:full " "$tmp/calls.regctl" || fail "full promotion did not target :full"
  if grep -q "${img}:latest " "$tmp/calls.regctl"; then
    fail "full promotion touched :latest"
  fi
}

test_reuse_policy_failures() {
  local f
  for f in gh-verify-policy-ref.txt gh-verify-policy-workflow.txt gh-verify-policy-commit.txt gh-verify-error.txt; do
    reset
    queue regctl regctl-labels.txt
    queue gh "$f"
    reuse_run
    assert_eq 1 "$rc" "$f: exit"
    assert_eq "" "$(cat "$tmp/out")" "$f: stdout"
  done
}

test_reuse_policy_ref() { test_reuse_one gh-verify-policy-ref.txt; }
test_reuse_policy_workflow() { test_reuse_one gh-verify-policy-workflow.txt; }
test_reuse_policy_commit() { test_reuse_one gh-verify-policy-commit.txt; }
test_reuse_gh_error() { test_reuse_one gh-verify-error.txt; }
test_reuse_one() {
  reset
  queue regctl regctl-labels.txt
  queue gh "$1"
  reuse_run
  assert_eq 1 "$rc" "$1: exit"
}

test_reuse_unrecognized_gh_output() {
  reset
  queue regctl regctl-labels.txt
  queue_text gh 1 "something unexpected"
  reuse_run
  assert_eq 1 "$rc" "unrecognized gh: exit"
  # A bare 404 that isn't the attestations lookup is not "absent".
  reset
  queue regctl regctl-labels.txt
  queue_text gh 1 "HTTP 404: Not Found (https://api.github.com/repos/x/y)"
  reuse_run
  assert_eq 1 "$rc" "bare 404: exit"
}

test_reuse_requires_gh_token() {
  reset
  TEST_GH_TOKEN="" reuse_run
  assert_eq 1 "$rc" "no token: exit"
  assert_eq 0 "$(call_count regctl)" "no token: regctl calls"
}

test_reuse_label_read_error() {
  reset
  queue regctl regctl-head-error.txt
  reuse_run
  assert_eq 1 "$rc" "label read error: exit"
}

# confirm_digest REF EXPECTED ATTEMPTS_LEFT.
test_confirm_digest() {
  local rc
  reset
  queue_text regctl 0 "$aaa"
  rc=0
  call_fn confirm_digest r:t "$aaa" 3 2>/dev/null || rc=$?
  assert_eq 0 "$rc" "confirm equal: exit"
  reset
  queue_text regctl 0 "$bbb"
  rc=0
  call_fn confirm_digest r:t "$aaa" 3 2>"$tmp/err" || rc=$?
  assert_eq 1 "$rc" "confirm other: exit"
  grep -q "$bbb" "$tmp/err" || fail "confirm other: stderr lacks registry digest"
  grep -q "$aaa" "$tmp/err" || fail "confirm other: stderr lacks expected digest"
  reset
  queue_text regctl 1 "request failed: not found [http 404]"
  rc=0
  call_fn confirm_digest r:t "$aaa" 3 2>/dev/null || rc=$?
  assert_eq 1 "$rc" "confirm missing: exit"
  assert_eq 1 "$(call_count regctl)" "confirm missing: no retry"
  reset
  queue regctl regctl-head-error.txt
  queue regctl regctl-head-error.txt
  queue regctl regctl-head-error.txt
  queue_text sleep 0 ""
  queue_text sleep 0 ""
  rc=0
  call_fn confirm_digest r:t "$aaa" 0 2>/dev/null || rc=$?
  assert_eq 1 "$rc" "confirm errors: exit"
  assert_eq 3 "$(call_count regctl)" "confirm errors: reads (floor of 3)"
  assert_eq 2 "$(call_count sleep)" "confirm errors: sleeps"
}

# copy_count: number of "image copy" calls regctl has received.
copy_count() {
  if [ -f "$tmp/calls.regctl" ]; then
    grep -c '^image copy ' "$tmp/calls.regctl" || true
  else
    echo 0
  fi
}

src=ghcr.io/neilotoole/sq
dst=neilotoole/sq
copy_args=(copy --src-image "$src" --dst-image "$dst" --tag v9.9.9 --digest "$aaa")
miss="request failed: not found [http 404]"

test_copy_fresh() {
  reset
  queue_text regctl 1 "$miss"
  queue_text regctl 0 ""
  queue_text regctl 0 "$aaa"
  run_script "${copy_args[@]}"
  assert_eq 0 "$rc" "copy fresh: exit"
  assert_eq "$aaa" "$(cat "$tmp/out")" "copy fresh: stdout"
  assert_eq 1 "$(copy_count)" "copy fresh: copy calls"
  assert_eq 3 "$(call_count regctl)" "copy fresh: regctl calls"
  assert_eq 0 "$(call_count sleep)" "copy fresh: sleeps"
  local want="image copy $src@$aaa $dst:v9.9.9"
  grep -q "^$want ENV" "$tmp/calls.regctl" || fail "copy fresh: argv: $(cat "$tmp/calls.regctl")"
}

test_copy_already_present() {
  reset
  queue_text regctl 0 "$aaa"
  run_script "${copy_args[@]}"
  assert_eq 0 "$rc" "copy present: exit"
  assert_eq "$aaa" "$(cat "$tmp/out")" "copy present: stdout"
  assert_eq 0 "$(copy_count)" "copy present: copy calls"
  assert_eq 1 "$(call_count regctl)" "copy present: regctl calls"
}

test_copy_conflict() {
  reset
  queue_text regctl 0 "$bbb"
  run_script "${copy_args[@]}"
  assert_eq 1 "$rc" "copy conflict: exit"
  assert_eq "" "$(cat "$tmp/out")" "copy conflict: stdout"
  assert_eq 0 "$(copy_count)" "copy conflict: copy calls"
  assert_eq 1 "$(call_count regctl)" "copy conflict: regctl calls"
  grep -q "$aaa" "$tmp/err" || fail "copy conflict: stderr lacks wanted digest"
  grep -q "$bbb" "$tmp/err" || fail "copy conflict: stderr lacks registry digest"
}

test_copy_failed_but_committed() {
  reset
  queue_text regctl 1 "$miss"
  queue_text regctl 1 "copy failed: connection reset"
  queue_text regctl 0 "$aaa"
  queue_text sleep 0 ""
  run_script "${copy_args[@]}"
  assert_eq 0 "$rc" "copy committed: exit"
  assert_eq "$aaa" "$(cat "$tmp/out")" "copy committed: stdout"
  assert_eq 1 "$(copy_count)" "copy committed: copy calls"
  assert_eq 3 "$(call_count regctl)" "copy committed: regctl calls"
  assert_eq 1 "$(call_count sleep)" "copy committed: sleeps"
}

test_copy_success_then_429_then_digest() {
  reset
  queue_text regctl 1 "$miss"
  queue_text regctl 0 ""
  queue_text regctl 1 "request failed: too many requests [http 429]"
  queue_text regctl 0 "$aaa"
  queue_text sleep 0 ""
  run_script "${copy_args[@]}"
  assert_eq 0 "$rc" "copy 429: exit"
  assert_eq "$aaa" "$(cat "$tmp/out")" "copy 429: stdout"
  assert_eq 1 "$(copy_count)" "copy 429: copy calls"
  assert_eq 4 "$(call_count regctl)" "copy 429: regctl calls"
  assert_eq 1 "$(call_count sleep)" "copy 429: sleeps"
}

test_copy_lookup_errors_exhausted() {
  reset
  queue regctl regctl-head-error.txt
  queue regctl regctl-head-error.txt
  queue regctl regctl-head-error.txt
  queue_text sleep 0 ""
  queue_text sleep 0 ""
  DOCKER_PUBLISH_ATTEMPTS=3 run_script "${copy_args[@]}"
  assert_eq 1 "$rc" "copy exhausted: exit"
  assert_eq 3 "$(call_count regctl)" "copy exhausted: regctl calls"
  assert_eq 0 "$(copy_count)" "copy exhausted: copy calls"
  assert_eq 2 "$(call_count sleep)" "copy exhausted: sleeps"
}

test_copy_confirm_conflict() {
  reset
  queue_text regctl 1 "$miss"
  queue_text regctl 0 ""
  queue_text regctl 0 "$bbb"
  run_script "${copy_args[@]}"
  assert_eq 1 "$rc" "copy confirm conflict: exit"
  assert_eq "" "$(cat "$tmp/out")" "copy confirm conflict: stdout"
  assert_eq 1 "$(copy_count)" "copy confirm conflict: copy calls"
  assert_eq 3 "$(call_count regctl)" "copy confirm conflict: regctl calls"
}

test_copy_failures_exhausted() {
  reset
  local i
  for i in 1 2; do
    queue_text regctl 1 "$miss"
    queue_text regctl 1 "copy failed"
  done
  queue_text sleep 0 ""
  DOCKER_PUBLISH_ATTEMPTS=2 run_script "${copy_args[@]}"
  assert_eq 1 "$rc" "copy failures: exit"
  assert_eq 2 "$(copy_count)" "copy failures: copy calls"
  assert_eq 1 "$(call_count sleep)" "copy failures: sleeps"
}

test_copy_rejects_bad_input() {
  reset
  run_script copy --src-image "$src" --dst-image "$dst" --tag v9.9.9 --digest sha256:abc
  assert_eq 1 "$rc" "copy bad digest: exit"
  assert_eq 0 "$(call_count regctl)" "copy bad digest: regctl calls"
  run_script copy --src-image "$src" --dst-image "$dst" --tag v9.9.9
  assert_eq 2 "$rc" "copy missing digest: exit"
  run_script copy --src-image "$src" --tag v9.9.9 --digest "$aaa"
  assert_eq 2 "$rc" "copy missing dst: exit"
  assert_eq 0 "$(call_count regctl)" "copy usage: regctl calls"
}

# Latest guard tests. "latest_args TAG" builds the promote-latest argv for the tag,
# reading release tags from $tmp/tags (see set_tags).
set_tags() {
  printf '%s\n' "$@" >"$tmp/tags"
}

latest_args() {
  echo promote-latest --image "$src" --tag "$1" --digest "$aaa" --tags-file "$tmp/tags"
}

# run_latest TAG: runs promote-latest for TAG with the tags file.
run_latest() {
  # shellcheck disable=SC2046
  run_script $(latest_args "$1")
}

latest_ref="$src:latest"

# latest_label_read VERSION: queues the regctl response to a labels read.
latest_label_read() {
  queue_text regctl 0 "0123abcd $1"
}

test_latest_newest_promotes() {
  reset
  set_tags v0.55.0 v0.56.0 v0.57.0
  queue_text regctl 0 "$bbb"
  latest_label_read 0.56.0
  queue_text regctl 0 ""
  queue_text regctl 0 "$aaa"
  run_latest v0.57.0
  assert_eq 0 "$rc" "latest newest: exit"
  assert_eq promoted "$(cat "$tmp/out")" "latest newest: stdout"
  assert_eq 4 "$(call_count regctl)" "latest newest: regctl calls"
  assert_eq 1 "$(copy_count)" "latest newest: writes"
  grep -q "^image copy $src@$aaa $latest_ref ENV" "$tmp/calls.regctl" ||
    fail "latest newest: argv: $(cat "$tmp/calls.regctl")"
  grep -q "^image config .* $src@$bbb" "$tmp/calls.regctl" ||
    fail "latest newest: labels not read by digest: $(cat "$tmp/calls.regctl")"
  assert_eq 0 "$(call_count git)" "latest newest: git calls"
}

test_latest_missing_created() {
  reset
  set_tags v0.57.0
  queue_text regctl 1 "$miss"
  queue_text regctl 0 ""
  queue_text regctl 0 "$aaa"
  run_latest v0.57.0
  assert_eq 0 "$rc" "latest missing: exit"
  assert_eq promoted "$(cat "$tmp/out")" "latest missing: stdout"
  assert_eq 3 "$(call_count regctl)" "latest missing: regctl calls"
  assert_eq 1 "$(copy_count)" "latest missing: writes"
}

test_latest_older_tag_skipped() {
  reset
  set_tags v0.56.0 v0.57.0
  run_latest v0.56.0
  assert_eq 0 "$rc" "latest older: exit"
  assert_eq "skipped: not newest" "$(cat "$tmp/out")" "latest older: stdout"
  assert_eq 0 "$(call_count regctl)" "latest older: regctl calls"
}

test_latest_dev_tag_skipped() {
  reset
  set_tags v0.22.4-dev v0.57.0
  run_latest v0.22.4-dev
  assert_eq 0 "$rc" "latest dev: exit"
  assert_eq "skipped: not a release tag" "$(cat "$tmp/out")" "latest dev: stdout"
  assert_eq 0 "$(call_count regctl)" "latest dev: regctl calls"
  assert_eq 0 "$(call_count git)" "latest dev: git calls"
}

test_latest_registry_newer_skipped() {
  reset
  set_tags v0.56.0
  queue_text regctl 0 "$bbb"
  latest_label_read 0.58.0
  run_latest v0.56.0
  assert_eq 0 "$rc" "latest registry newer: exit"
  assert_eq "skipped: registry latest is newer" "$(cat "$tmp/out")" "latest registry newer: stdout"
  assert_eq 0 "$(copy_count)" "latest registry newer: writes"
  assert_eq 2 "$(call_count regctl)" "latest registry newer: regctl calls"
}

test_latest_unparsable_label_fails() {
  reset
  set_tags v0.56.0
  queue_text regctl 0 "$bbb"
  latest_label_read latest
  run_latest v0.56.0
  assert_eq 1 "$rc" "latest unparsable: exit"
  assert_eq "" "$(cat "$tmp/out")" "latest unparsable: stdout"
  assert_eq 0 "$(copy_count)" "latest unparsable: writes"
  assert_eq 0 "$(call_count sleep)" "latest unparsable: sleeps"
}

test_latest_lookup_errors_exhausted() {
  reset
  set_tags v0.56.0
  queue regctl regctl-head-error.txt
  queue regctl regctl-head-error.txt
  queue regctl regctl-head-error.txt
  queue_text sleep 0 ""
  queue_text sleep 0 ""
  DOCKER_PUBLISH_ATTEMPTS=3 run_latest v0.56.0
  assert_eq 1 "$rc" "latest exhausted: exit"
  assert_eq 3 "$(call_count regctl)" "latest exhausted: regctl calls"
  assert_eq 0 "$(copy_count)" "latest exhausted: writes"
  assert_eq 2 "$(call_count sleep)" "latest exhausted: sleeps"
}

test_latest_same_version_rerun() {
  reset
  set_tags v0.57.0
  queue_text regctl 0 "$bbb"
  latest_label_read 0.57.0
  queue_text regctl 0 ""
  queue_text regctl 0 "$aaa"
  run_latest v0.57.0
  assert_eq 0 "$rc" "latest same version: exit"
  assert_eq promoted "$(cat "$tmp/out")" "latest same version: stdout"
  assert_eq 1 "$(copy_count)" "latest same version: writes"
}

test_latest_already_promoted() {
  reset
  set_tags v0.57.0
  queue_text regctl 0 "$aaa"
  run_latest v0.57.0
  assert_eq 0 "$rc" "latest already: exit"
  assert_eq promoted "$(cat "$tmp/out")" "latest already: stdout"
  assert_eq 1 "$(call_count regctl)" "latest already: regctl calls"
  assert_eq 0 "$(copy_count)" "latest already: writes"
}

test_latest_semver_width() {
  reset
  set_tags v0.9.0 v0.10.0
  run_latest v0.9.0
  assert_eq 0 "$rc" "latest width: exit"
  assert_eq "skipped: not newest" "$(cat "$tmp/out")" "latest width: stdout"
  reset
  set_tags v0.9.0 v0.10.0
  queue_text regctl 0 "$bbb"
  latest_label_read 0.9.0
  queue_text regctl 0 ""
  queue_text regctl 0 "$aaa"
  run_latest v0.10.0
  assert_eq promoted "$(cat "$tmp/out")" "latest width: v0.10.0 vs 0.9.0"
  reset
  set_tags v0.9.0
  queue_text regctl 0 "$bbb"
  latest_label_read 0.10.0
  run_latest v0.9.0
  assert_eq "skipped: registry latest is newer" "$(cat "$tmp/out")" "latest width: label 0.10.0"
}

test_latest_ls_remote_parsing() {
  reset
  queue_text git 0 "1111111111111111111111111111111111111111	refs/tags/v0.55.0
2222222222222222222222222222222222222222	refs/tags/v0.56.0
3333333333333333333333333333333333333333	refs/tags/v0.56.0^{}
4444444444444444444444444444444444444444	refs/tags/v0.22.4-dev
5555555555555555555555555555555555555555	refs/tags/not-a-version"
  queue_text regctl 1 "$miss"
  queue_text regctl 0 ""
  queue_text regctl 0 "$aaa"
  run_script promote-latest --image "$src" --tag v0.56.0 --digest "$aaa"
  assert_eq 0 "$rc" "latest ls-remote: exit"
  assert_eq promoted "$(cat "$tmp/out")" "latest ls-remote: stdout"
  assert_eq 1 "$(call_count git)" "latest ls-remote: git calls"
  case "$(cat "$tmp/calls.git")" in
    "ls-remote --tags origin ENV"*) ;;
    *) fail "latest ls-remote: argv: $(cat "$tmp/calls.git")" ;;
  esac
  # The same listing with a newer release tag makes v0.56.0 not newest.
  reset
  queue_text git 0 "2222222222222222222222222222222222222222	refs/tags/v0.56.0
2222222222222222222222222222222222222222	refs/tags/v0.57.0
3333333333333333333333333333333333333333	refs/tags/v0.57.0^{}"
  run_script promote-latest --image "$src" --tag v0.56.0 --digest "$aaa"
  assert_eq "skipped: not newest" "$(cat "$tmp/out")" "latest ls-remote: newer"
}

test_latest_ls_remote_failure_is_error() {
  reset
  queue_text git 128 "fatal: unable to access origin"
  queue_text git 128 "fatal: unable to access origin"
  queue_text sleep 0 ""
  DOCKER_PUBLISH_ATTEMPTS=2 run_script promote-latest --image "$src" --tag v0.56.0 --digest "$aaa"
  assert_eq 1 "$rc" "latest ls-remote failure: exit"
  assert_eq "" "$(cat "$tmp/out")" "latest ls-remote failure: stdout"
  assert_eq 2 "$(call_count git)" "latest ls-remote failure: git calls"
  assert_eq 1 "$(call_count sleep)" "latest ls-remote failure: sleeps"
  assert_eq 0 "$(call_count regctl)" "latest ls-remote failure: regctl calls"
}

test_latest_retag_fails_then_succeeds() {
  reset
  # Attempt 1: latest is the previous release, the write fails.
  queue_text git 0 "2222222222222222222222222222222222222222	refs/tags/v0.57.0"
  queue_text regctl 0 "$bbb"
  latest_label_read 0.56.0
  queue_text regctl 1 "copy failed: connection reset"
  queue_text sleep 0 ""
  # Attempt 2: fresh listing and resolve, the write succeeds.
  queue_text git 0 "2222222222222222222222222222222222222222	refs/tags/v0.57.0"
  queue_text regctl 0 "$bbb"
  latest_label_read 0.56.0
  queue_text regctl 0 ""
  queue_text regctl 0 "$aaa"
  run_script promote-latest --image "$src" --tag v0.57.0 --digest "$aaa"
  assert_eq 0 "$rc" "latest retag: exit"
  assert_eq promoted "$(cat "$tmp/out")" "latest retag: stdout"
  assert_eq 2 "$(call_count git)" "latest retag: git calls"
  assert_eq 2 "$(copy_count)" "latest retag: writes"
  assert_eq 1 "$(call_count sleep)" "latest retag: sleeps"
  assert_eq 7 "$(call_count regctl)" "latest retag: regctl calls"
}

test_latest_newer_tag_appears_between_attempts() {
  reset
  queue_text git 0 "2222222222222222222222222222222222222222	refs/tags/v0.57.0"
  queue_text regctl 0 "$bbb"
  latest_label_read 0.56.0
  queue_text regctl 1 "copy failed: connection reset"
  queue_text sleep 0 ""
  queue_text git 0 "2222222222222222222222222222222222222222	refs/tags/v0.57.0
3333333333333333333333333333333333333333	refs/tags/v0.58.0"
  run_script promote-latest --image "$src" --tag v0.57.0 --digest "$aaa"
  assert_eq 0 "$rc" "latest newer appears: exit"
  assert_eq "skipped: not newest" "$(cat "$tmp/out")" "latest newer appears: stdout"
  assert_eq 2 "$(call_count git)" "latest newer appears: git calls"
  assert_eq 1 "$(copy_count)" "latest newer appears: writes"
}

test_latest_listing_lacks_tag() {
  local what
  for what in empty lacks; do
    reset
    local i
    for i in 1 2 3; do
      if [ "$what" = empty ]; then
        queue_text git 0 ""
      else
        queue_text git 0 "2222222222222222222222222222222222222222	refs/tags/v0.56.0"
      fi
    done
    queue_text sleep 0 ""
    queue_text sleep 0 ""
    DOCKER_PUBLISH_ATTEMPTS=3 run_script promote-latest --image "$src" --tag v0.57.0 --digest "$aaa"
    assert_eq 1 "$rc" "latest $what listing: exit"
    assert_eq "" "$(cat "$tmp/out")" "latest $what listing: stdout"
    assert_eq 3 "$(call_count git)" "latest $what listing: git calls"
    assert_eq 0 "$(call_count regctl)" "latest $what listing: regctl calls"
    assert_eq 2 "$(call_count sleep)" "latest $what listing: sleeps"
  done
}

test_latest_crlf_tags_file() {
  reset
  printf 'v0.10.0\r\nv0.58.0\r\n' >"$tmp/tags"
  run_latest v0.10.0
  assert_eq 0 "$rc" "latest crlf: exit"
  assert_eq "skipped: not newest" "$(cat "$tmp/out")" "latest crlf: stdout"
  assert_eq 0 "$(call_count regctl)" "latest crlf: regctl calls"
}

test_latest_rejects_bad_input() {
  reset
  run_script promote-latest --image "$src" --tag v0.57.0 --digest sha256:abc --tags-file "$tmp/tags"
  assert_eq 1 "$rc" "latest bad digest: exit"
  run_script promote-latest --image "$src" --tag v0.57.0
  assert_eq 2 "$rc" "latest missing digest: exit"
  assert_eq 0 "$(call_count regctl)" "latest bad input: regctl calls"
  assert_eq 0 "$(call_count git)" "latest bad input: git calls"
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
  test_publish_unknown_blob_then_success
  test_publish_two_tags_at_head
  test_publish_success_then_429_then_digest
  test_publish_final_attempt_confirm_floor
  test_publish_reported_digest_mismatch
  test_publish_confirm_missing_after_write
  test_publish_no_digest_in_artifacts
  test_publish_ambiguous_success
  test_publish_found_fails_reuse
  test_publish_lookup_errors_exhausted
  test_publish_goreleaser_failures_exhausted
  test_publish_usage
  test_reuse_labels_ok_provenance_absent
  test_reuse_provenance_pass
  test_reuse_source_ref_flag
  test_reuse_repo_from_env
  test_reuse_rejects_malformed_digest
  test_reuse_label_revision_mismatch
  test_reuse_label_version_mismatch
  test_publish_full_uses_release_and_image_tags
  test_reuse_full_checks_variant_and_provenance
  test_full_promotion_leaves_latest_alone
  test_reuse_policy_failures
  test_reuse_policy_ref
  test_reuse_policy_workflow
  test_reuse_policy_commit
  test_reuse_gh_error
  test_reuse_unrecognized_gh_output
  test_reuse_requires_gh_token
  test_reuse_label_read_error
  test_confirm_digest
  test_copy_fresh
  test_copy_already_present
  test_copy_conflict
  test_copy_failed_but_committed
  test_copy_success_then_429_then_digest
  test_copy_lookup_errors_exhausted
  test_copy_confirm_conflict
  test_copy_failures_exhausted
  test_copy_rejects_bad_input
  test_latest_newest_promotes
  test_latest_missing_created
  test_latest_older_tag_skipped
  test_latest_dev_tag_skipped
  test_latest_registry_newer_skipped
  test_latest_unparsable_label_fails
  test_latest_lookup_errors_exhausted
  test_latest_same_version_rerun
  test_latest_already_promoted
  test_latest_semver_width
  test_latest_ls_remote_parsing
  test_latest_ls_remote_failure_is_error
  test_latest_retag_fails_then_succeeds
  test_latest_newer_tag_appears_between_attempts
  test_latest_listing_lacks_tag
  test_latest_crlf_tags_file
  test_latest_rejects_bad_input
)
for t in "${tests[@]}"; do
  "$t"
  echo "ok $t"
done
echo "docker-publish_test: PASS"
