# Compatibility checks

Manual scripts for checking a built `sq` somewhere other than CI: an older macOS than GitHub's
runners offer, a VM, or a package manager's build of `sq`. CI doesn't run them. They were written
for [#1435](https://github.com/neilotoole/sq/issues/1435) (checking `sq` on macOS 12), and
[#1442](https://github.com/neilotoole/sq/issues/1442) plans to point them at package-manager
builds.

| Script            | Runs on       | What it does                                                                                                                                                                                               |
| ----------------- | ------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `features.sh`     | target        | About 50 CLI checks of one `sq` binary: embedded SQLite (FTS5, JSON, math, stat4), embedded DuckDB (types, Parquet, extensions downloaded on first use), cross-source joins, `diff`, `tbl copy`, CSV, XLSX |
| `build-bundle.sh` | macOS, a repo | Builds `sq` and the cgo-heavy Go test binaries with the release build settings, inside a copy of the source tree, for a target with no Go toolchain                                                        |
| `run-gotests.sh`  | target        | Runs the bundled test binaries with `-test.short`                                                                                                                                                          |

## `features.sh`

```shell
scripts/compat/features.sh dist/sq         # a binary
scripts/compat/features.sh sq              # whatever "sq" is on PATH, e.g. a Homebrew install
scripts/compat/features.sh --stage /tmp/b  # copy the script and its fixtures to /tmp/b
```

From a checkout, it reads its fixtures from the repo (Sakila SQLite and DuckDB databases, a CSV).
`--stage` copies the script and those fixtures into a directory you can copy to another machine
and run there. Either way the fixtures are copied to a temp dir first, and `sq` gets its own
temporary config, so your `sq` config and the repo's fixtures are never touched.

It prints `PASS` or `FAIL` per check and exits non-zero if any check fails. A few checks are setup
statements (e.g. `CREATE TABLE`) that only check the exit code; the checks after them verify the
results. Three checks load DuckDB extensions, which downloads them (needs network, and writes to
`~/.duckdb`).

## Bundle: `build-bundle.sh` and `run-gotests.sh`

```shell
scripts/compat/build-bundle.sh /tmp/bundle                       # default package set
GOARCH=amd64 scripts/compat/build-bundle.sh /tmp/bundle-amd64    # for an Intel target
scripts/compat/build-bundle.sh /tmp/bundle drivers/duckdb cli    # specific packages
```

It reads the cgo flags (including the `-mmacosx-version-min` pin) and build tags from
[`.goreleaser-darwin.yml`](../../.goreleaser-darwin.yml), and prints each binary's declared minimum
macOS. The bundle is `/tmp/bundle/tree`: `git archive HEAD`, plus `tree/sq` and each test binary in
its package dir, since tests read `testdata` relative to their package. It's about 2 GB with the
default packages. Commit first: the binaries come from the working tree, but the bundled tree
(testdata and these scripts) comes from `HEAD`.

On the target:

```shell
tree/scripts/compat/features.sh tree/sq
tree/scripts/compat/run-gotests.sh            # or name packages: run-gotests.sh drivers/duckdb
```

`run-gotests.sh` prints one line per package and writes verbose logs to
`tree/scripts/compat/logs/`. Its counts are top-level tests only: a passing top-level test can
contain skipped subtests, such as the per-source subtests for server databases, which skip without
their `SQ_TEST_SRC__*` envar. Compare against the same bundle run on the build machine to tell a
platform difference from an ordinary test failure.

## Running on an older macOS with tart

GitHub's hosted runners only go back to macOS 15. For older versions, [tart](https://tart.run) runs
macOS VMs on Apple Silicon (no nested virtualization, so not on GitHub runners). Cirrus Labs
publishes images for older releases, e.g. `ghcr.io/cirruslabs/macos-monterey-vanilla` (macOS 12,
user `admin`, password `admin`). The "vanilla" images have no Homebrew, but they do include the
Xcode Command Line Tools (version 14.2 on the Monterey image). These scripts need neither.

```shell
brew install openai/tools/tart     # see the note below for macOS 15 hosts
tart clone ghcr.io/cirruslabs/macos-monterey-vanilla:latest monterey
tart run monterey --no-graphics &
ip="$(tart ip monterey)"
ssh-copy-id admin@"$ip"            # password: admin

scripts/compat/build-bundle.sh /tmp/bundle
rsync -a /tmp/bundle/tree admin@"$ip":
ssh admin@"$ip" 'tree/scripts/compat/features.sh tree/sq; tree/scripts/compat/run-gotests.sh'

tart stop monterey
```

Notes:

- tart's formula depends on `softnet`, which requires macOS 26. On older hosts, install with
  `brew install --ignore-dependencies openai/tools/tart`. `softnet` is only needed for
  `--net-softnet`.
- Over `ssh`, a remote command's stdin is a pipe, and `sq` reads piped stdin as data. Both scripts
  redirect stdin from `/dev/null` for this reason; do the same if you run `sq` by hand over `ssh`.
- The image download is about 28 GB, and tart keeps it in a cache besides the cloned VM. Once the
  VM is cloned, `tart prune --entries=caches` frees the cache.
