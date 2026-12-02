#!/usr/bin/env bash
# Hermetic test for release-notes.sh.
#
# testdata/release-notes/CHANGELOG.md is a frozen copy of the v0.56.0 and
# v0.55.0 sections plus every link definition, so later edits to the real
# CHANGELOG.md don't break this test. Each *.golden.md matches that version's
# published GitHub release body, apart from whitespace in the hand-pasted
# originals.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
script="$here/release-notes.sh"
testdata="$here/testdata/release-notes"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

fail() {
  echo "release-notes_test: FAIL: $*" >&2
  exit 1
}

# 1. Real sections match their golden files.
for v in v0.56.0 v0.55.0; do
  "$script" -c "$testdata/CHANGELOG.md" "$v" >"$tmp/$v.md"
  diff -u "$testdata/$v.golden.md" "$tmp/$v.md" || fail "$v differs from golden"
done

# 2. Markdown structure. The last section is followed directly by the link
# definitions, which must not leak into its body. Inside a fence, a "## "
# line doesn't end the section, and a "[#N]: url" line isn't a definition.
cat >"$tmp/edge.md" <<'MD'
# CHANGELOG

## Unreleased

### Added

- [#10], [#9]: First paragraph wrapped
  across two lines, linking [docs](https://sq.io) and the
  [legacy tap][tap].
  - Nested bullet wrapped
    onto a second line.

  A second paragraph in the
  same list item.

  ```shell
  $ sq '.actor | .[0:2]'
  # [#404] inside fenced code is not a reference.
  ```

> [!NOTE]
> A quoted note wrapped
> over lines.
> - Quoted item one.
> - Quoted item two.

````markdown
## Example heading

[#42]: https://example.com/example
```
````

1. Ordered item
   wrapped.
2. Second item.

- `[#405]` in a code span and [#406](https://example.com) inline need no definition.

## [v0.0.1] - 2020-01-01

- [#1]: Initial release.

[#1]: https://github.com/neilotoole/sq/issues/1
[#9]: https://github.com/neilotoole/sq/issues/9
[#10]: https://github.com/neilotoole/sq/pull/10
[tap]: https://example.com/tap
[unused]: https://example.com/unused
MD

cat >"$tmp/want-unreleased.md" <<'MD'
### Added

- [#10], [#9]: First paragraph wrapped across two lines, linking [docs](https://sq.io) and the [legacy tap][tap].
  - Nested bullet wrapped onto a second line.

  A second paragraph in the same list item.

  ```shell
  $ sq '.actor | .[0:2]'
  # [#404] inside fenced code is not a reference.
  ```

> [!NOTE]
> A quoted note wrapped over lines.
> - Quoted item one.
> - Quoted item two.

````markdown
## Example heading

[#42]: https://example.com/example
```
````

1. Ordered item wrapped.
2. Second item.

- `[#405]` in a code span and [#406](https://example.com) inline need no definition.

[#9]: https://github.com/neilotoole/sq/issues/9
[#10]: https://github.com/neilotoole/sq/pull/10
[tap]: https://example.com/tap
MD
"$script" -c "$tmp/edge.md" Unreleased >"$tmp/got.md"
diff -u "$tmp/want-unreleased.md" "$tmp/got.md" || fail "Unreleased section differs"

cat >"$tmp/want-v0.0.1.md" <<'MD'
- [#1]: Initial release.

[#1]: https://github.com/neilotoole/sq/issues/1
MD
"$script" -c "$tmp/edge.md" v0.0.1 >"$tmp/got.md"
diff -u "$tmp/want-v0.0.1.md" "$tmp/got.md" || fail "last section differs"

# 3. Failures exit non-zero, say why on stderr, and print nothing to stdout.
expect_fail() {
  local name="$1" changelog="$2" version="$3" want_err="$4"
  if "$script" -c "$changelog" "$version" >"$tmp/out" 2>"$tmp/err"; then
    fail "$name: expected failure"
  fi
  [ ! -s "$tmp/out" ] || fail "$name: wrote to stdout"
  grep -qF -- "$want_err" "$tmp/err" || fail "$name: stderr lacks '$want_err': $(cat "$tmp/err")"
}

expect_fail "missing section" "$tmp/edge.md" v9.9.9 "has no section for v9.9.9"
# A version must match exactly, not as a prefix.
expect_fail "prefix version" "$tmp/edge.md" v0.0 "has no section for v0.0"

cat >"$tmp/bad.md" <<'MD'
## [v0.0.5] - 2020-01-05

- The [legacy tap][legacy-tap] target is undefined.

## [v0.0.4] - 2020-01-04

- [#42]: Defined only inside a code sample.

```markdown
[#42]: https://example.com/example
```

## [v0.0.3] - 2020-01-03

### Added

## [v0.0.2] - 2020-01-02

- [#1], [#2]: Two refs, the second undefined, as is [#3].

[#1]: https://github.com/neilotoole/sq/issues/1
MD
expect_fail "empty section" "$tmp/bad.md" v0.0.3 "section v0.0.3 is empty"
expect_fail "undefined ref" "$tmp/bad.md" v0.0.2 "references undefined: [#2] [#3]"
expect_fail "ref defined in code" "$tmp/bad.md" v0.0.4 "references undefined: [#42]"
expect_fail "undefined label" "$tmp/bad.md" v0.0.5 "references undefined: [legacy-tap]"

echo "release-notes_test: PASS"
