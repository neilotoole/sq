# CI

How `sq`'s continuous integration works, for two readers: contributors who want to know what
runs on their pull request and what a release does, and maintainers who need to change it.
The local development loop is in [`DEVELOPER.md`](./DEVELOPER.md); the release procedure is in
[`RELEASING.md`](./RELEASING.md).

## The 30-second version

- A pull request gets a fast loop: lint, the Go suite with `-short` on Linux and macOS, a
  Windows smoke suite, a formatting check, a dependency review and CodeQL for Go and the site's
  JavaScript. Four to five minutes. One job, `ci-ok`, sums up lint and the Go test jobs, and it's
  the only required check. On a PR from a fork, it also requires that
  [maintainer edits](./PULL_REQUESTS.md#maintainer-edits) are allowed.
- Every merge to master also runs the suite under the race detector, which is too slow for the
  PR loop.
- Touch a database driver and the PR also runs that engine's integration legs, against the
  newest and oldest supported versions.
- Touch file handling or shell completion and the PR also runs the full Windows suite (see
  [Main Pipeline](#main-pipeline) for the paths).
- Every night the full suite runs against every SQL engine at both version bookends; every
  week against every supported version.
- A `v*` tag runs everything, including every engine at every version, and only then publishes
  and smoke-tests the installers.

## Workflow inventory

All workflows live in [`.github/workflows/`](../.github/workflows).

| Workflow                    | File                        | Trigger                                                                           | Purpose                                                                                      | Gates                                              |
| --------------------------- | --------------------------- | --------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------- | -------------------------------------------------- |
| Main Pipeline               | `main.yml`                  | PR, push `master`, tag `v*`, nightly 09:17 UTC, dispatch                          | Build, test, lint; on tags build, publish and canary the release                             | `publish`, `docker-publish*`                       |
| Format                      | `format.yml`                | push `master`/`develop` or PR touching formatted file types                       | `dprint check`, Biome, CHANGELOG release notes check                                         | nothing (advisory)                                 |
| Dev Container               | `devcontainer.yml`          | push/PR on `.devcontainer/**`, `Makefile`; weekly; dispatch                       | Build the dev container; `make gen`, `lint`, `test-short` in it                              | nothing                                            |
| Dependency Review           | `dependency-review.yml`     | PR, ignoring `**.md`, `sq.json` and `.github/**`                                  | Flags risky dependency changes                                                               | nothing (advisory)                                 |
| DB integration              | `db-integration.yml`        | `workflow_call`, dispatch                                                         | One job per engine:version, `go test ./...` against a live container                         | callers decide                                     |
| DB integration (scheduled)  | `db-scheduled.yml`          | 04:00 UTC daily except Monday, Mon 05:00 UTC, dispatch                            | Full-suite coverage plus DB bookends nightly and every version weekly                        | nothing                                            |
| DB integration (PR)         | `db-pr.yml`                 | PR touching `drivers/**` or the DB machinery                                      | That engine's bookends, or every engine's for machinery changes                              | nothing (advisory)                                 |
| DB integration (Databricks) | `db-databricks.yml`         | PR on the Databricks driver or this workflow, `workflow_call`, dispatch           | Tests against a hosted workspace; see [Databricks](#databricks)                              | release (as `db-release-databricks`); else nothing |
| DB integration (BigQuery)   | `db-bigquery.yml`           | PR on the BigQuery driver or this workflow, `workflow_call`, dispatch             | Tests against a hosted project; see [BigQuery](#bigquery)                                    | release (as `db-release-bigquery`); else nothing   |
| Coverage                    | `coverage.yml`              | `workflow_call` from `db-scheduled.yml`                                           | Full suite with coverage, uploaded to Codecov                                                | nothing                                            |
| Fuzz                        | `fuzz.yml`                  | Sun 02:41 UTC, dispatch                                                           | Runs each `libsq` fuzz target; see [Fuzzing](#fuzzing)                                       | nothing                                            |
| SLQ parse corpus            | `slq-corpus.yml`            | Mon 07:23 UTC, dispatch                                                           | Refreshes the [parse corpus](#slq-parse-corpus) through a PR                                 | nothing                                            |
| CodeQL                      | `codeql.yml`                | every PR, tag `v*`, nightly 10:36 UTC, dispatch                                   | Go security analysis                                                                         | nothing                                            |
| CodeQL site                 | `codeql-site.yml`           | every PR, push on `site/**` or its CodeQL files, Fri 11:00 UTC                    | JavaScript security analysis for the site                                                    | nothing                                            |
| Test Install                | `test-install.yml`          | `workflow_call`, dispatch                                                         | Installs the published release on each channel                                               | nothing (post-publish canary)                      |
| Docker Smoke                | `docker-smoke.yml`          | PR on `packages/docker/**`, its GoReleaser configs, workflow or scripts; dispatch | Builds both image variants for both platforms and smoke-tests them                           | nothing                                            |
| Test install.sh             | `test-install-sh.yml`       | push/PR on `install.sh`, `.deb` config or tests, Wed 08:41 UTC, dispatch          | Runs the checked-out `install.sh` in containers, one job per case                            | nothing                                            |
| Repology check              | `repology.yml`              | PR on its script or config, Thu 08:53 UTC, dispatch                               | Reports downstream packages behind the latest release                                        | nothing                                            |
| Package repos               | `pkg-repos.yml`             | PR on its script or workflow, daily 08:29 UTC, dispatch                           | Checks that `pkg.sq.io`, the address of the apt and yum repos, works                         | nothing                                            |
| Site CI                     | `site-ci.yml`               | push/PR on `site/**` or `jsonschema/**`                                           | Lint and build the site (`make ci`)                                                          | nothing                                            |
| Site Publish (dispatch)     | `site-publish-dispatch.yml` | dispatch, type `DEPLOY`                                                           | Manual production publish                                                                    | n/a                                                |
| Site Publish (release)      | `site-publish-release.yml`  | stable release published                                                          | Auto-publish sq.io                                                                           | n/a                                                |
| Site Publish to Netlify     | `site-publish-netlify.yml`  | `workflow_call`                                                                   | Shared build, upload, post-deploy smoke                                                      | n/a                                                |
| Site data (nightly)         | `site-data-nightly.yml`     | daily 07:00 UTC, dispatch                                                         | Refresh `site/data/github.toml`                                                              | n/a                                                |
| Site link cards (hourly)    | `site-link-cards.yml`       | hourly at :17, dispatch                                                           | Publish the card data to the `site-link-hovercard` branch, for cards on sq.io's GitHub links | n/a                                                |
| Site Links (nightly)        | `site-links-nightly.yml`    | daily 07:15 UTC, dispatch                                                         | External link crawl                                                                          | n/a                                                |

"Gates" means a `needs:` edge that stops a later job on the release path. On a PR the only
required check is Main Pipeline's `ci-ok`; every other workflow is advisory (see
[What gates what](#what-gates-what)).

## What runs when

### On a pull request

> [!NOTE]
> **First-time contributors.** If you submit a PR from a fork and haven't yet had a commit
> or PR merged into `sq`, GitHub Actions waits for a maintainer with write access to
> [approve the workflow runs](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/approve-runs-from-forks).
> You don't need to do anything while approval is pending. Workflow approval and PR
> review are separate steps.

```mermaid
flowchart TD
  PR[pull_request] --> main["Main Pipeline<br/>lint · test-nix: Linux, macOS ×2 (-short) · test-windows-smoke · maintainer-edits (forks) → ci-ok"]
  PR -->|"drivers/**, libsq/files/**, libsq/core/ioz/lockfile/**, cli/complete*, main.yml or go-test-shard.sh (Markdown counts only under testdata/)"| twf["Main Pipeline<br/>test-windows-full ×3 (by package)"]
  PR -->|code changes| schemas["Main Pipeline<br/>jsonschema-diff (advisory)"]
  PR --> dep[Dependency Review]
  PR --> cq["CodeQL<br/>Go"]
  PR --> cqs[CodeQL site]
  PR -->|formatted file types| fmt[Format]
  PR -->|"drivers/** or DB machinery"| dbpr["DB integration (PR)<br/>select → db-integration"]
  PR -->|".devcontainer/** or Makefile"| dc[Dev Container]
  PR -->|"site/** or jsonschema/**"| site[Site CI]
  PR -->|"install.sh, the .deb config or their tests"| tis[Test install.sh]
  PR -->|"packages/docker/**, the image's GoReleaser configs, or the workflow and its scripts"| dsm[Docker Smoke]
  PR -->|"Repology check or its config"| rep["Repology check<br/>report only"]
```

On a PR that touches only `**.md`, `sq.json` (the Scoop manifest, which the release updates) or
`site/**`, Main Pipeline's `changes` job skips lint, the Go tests and `jsonschema-diff`. The
`ci-ok` check still passes, unless `maintainer-edits` fails. Exceptions are files that tests or lint read: files under `jsonschema/` or a `testdata/` directory, including the
published fixture copies in `site/static/testdata/`, and the shell scripts under `site/`, some of
which `lint` checks with ShellCheck. Docs-only PRs still get both CodeQL workflows, which run on
every PR, and Format, which runs on every Markdown, Go, JSON, YAML, TOML, SCSS, CSS and JS change.
`site/**` changes also get Site CI.

Pushing again to a PR cancels its in-flight Main Pipeline, CodeQL, CodeQL site and `db-pr.yml`
runs. Master merges and release tags always run to completion. On master the concurrency group is
keyed on the commit, not the ref: a group holds one running and one pending run, and a newer run
replaces the pending one, so with one group for master a burst of merges skipped a commit.

`db-pr.yml` selects engines from the PR's whole diff against its base, using the engine keys of
[`sakila-db.json`](#sakila-dbjson-is-the-source-of-truth), not a hand-maintained path list. A PR
touching only an embedded driver such as `drivers/duckdb/` matches the `drivers/**` trigger but
selects no external engine, so the run job skips and the workflow shows green with nothing under
it.

### On merge to master

Main Pipeline runs the full fast loop, without cancel-on-push, plus `test-race`. Unlike on a PR, it
doesn't skip lint and the Go jobs for docs-only changes. Format, Site CI, CodeQL site, Test
install.sh and Dev Container run if their paths changed. Nothing else runs: no DB integration, no
coverage, no CodeQL for Go. Master relies on the nightly schedule for everything expensive, trading
"known good within a day" for a merge loop that stays minutes long.

### Nightly and weekly

All times UTC.

| Time                      | Workflow                   | What                                                                                     |
| ------------------------- | -------------------------- | ---------------------------------------------------------------------------------------- |
| :17 every hour            | Site link cards (hourly)   | look up the GitHub issues and PRs that sq.io links to, and publish the card data         |
| 02:41 Sunday              | Fuzz                       | each `libsq` fuzz target for five minutes                                                |
| 04:00 daily except Monday | DB integration (scheduled) | full-suite coverage plus DB coverage at the version bookends                             |
| 05:00 Monday              | DB integration (scheduled) | full-suite coverage plus DB coverage at every version, and Databricks and BigQuery tests |
| 06:23 Tuesday             | Dev Container              | build image; run gen, lint, `-short` tests                                               |
| 07:00 daily               | Site data (nightly)        | refresh `site/data/github.toml`, commit if changed                                       |
| 07:15 daily               | Site Links (nightly)       | lychee external link crawl                                                               |
| 07:23 Monday              | SLQ parse corpus           | refresh the corpus and open or update a PR if needed                                     |
| 08:29 daily               | Package repos              | `pkg.sq.io`: certificate, packages, signing keys and downloads                           |
| 08:41 Wednesday           | Test install.sh            | every `install.sh` case, against the package repos as they are now                       |
| 08:53 Thursday            | Repology check             | downstream packages behind the latest release; updates the tracking issue                |
| 09:17 daily               | Main Pipeline              | full suite (no `-short`) on Linux, macOS, Windows; also with `-race` on Linux            |
| 10:36 daily               | CodeQL                     | Go analysis                                                                              |
| 11:00 Friday              | CodeQL site                | JavaScript analysis                                                                      |

The nightly DB runs skip Monday, because the weekly run is a superset of them.

### On a release tag

```mermaid
flowchart LR
  tag["push tag v*"] --> lint & rs[release-scripts] & tnix[test-nix full] & twin["test-windows-full ×3"] & bdar[binaries-darwin] & bamd[binaries-linux-amd64] & barm[binaries-linux-arm64] & bwin[binaries-windows] & rv[release-verify]
  rv --> dbr["db-release<br/>every engine × every version"] & dbd["db-release-databricks"] & dbb["db-release-bigquery"]
  lint & rs & tnix & twin & bdar & bamd & barm & bwin & dbr & dbd & dbb --> publish
  lint & rs & tnix & twin & bamd & barm & dbr & dbd & dbb --> docker[docker-publish] & dfull[docker-publish-full]
  publish --> ti[test-install]
  publish --> prov[release-provenance]
  publish --> verify-schema-asset
  docker --> hub[docker-publish-hub]
  docker --> tidg[test-install-docker-ghcr]
  hub --> tidh[test-install-docker-hub]
  dfull --> hfull[docker-publish-hub-full]
  dfull --> tfg[test-install-docker-ghcr-full]
  hfull --> tfh[test-install-docker-hub-full]
  publish -. GitHub release published .-> sp["Site Publish (release)"]
  tag --> cq[CodeQL]
```

- `publish` cuts the GitHub release with GoReleaser, its body generated from `CHANGELOG.md`, and
  pushes to every package [channel](#channels). It signs `checksums.txt` and the `.rpm` packages
  first.
- `release-provenance` attests SLSA build provenance for every file in the release's
  `checksums.txt`. See [Signed release files](#signed-release-files).
- Both Docker publishers run alongside `publish` and consume the Linux binaries.
  Each has its own Docker Hub mirror job. A failure in one variant's publisher or
  mirror leaves the other variant's jobs eligible to run.
- The [`test-install`](#test-install-the-post-publish-canary) jobs check the published artifacts
  and gate nothing.
- The site auto-publishes on the `release: published` event, but only for a `v`-prefixed tag that
  is neither a prerelease nor a draft.

### Manual dispatch

| Workflow                               | Inputs                                                       | Use it to                                                                              |
| -------------------------------------- | ------------------------------------------------------------ | -------------------------------------------------------------------------------------- |
| Main Pipeline                          | none                                                         | run the full suite against a branch                                                    |
| DB integration (scheduled)             | `mode: bookends \| all`                                      | run both coverage suites, with DB legs at bookends or every supported version          |
| DB integration                         | one input per engine, comma-separated selectors; blank skips | specific engines and versions, e.g. `postgres=all`, or `postgres=10 mysql=8 rqlite=10` |
| CodeQL, Test Install                   | none                                                         | on demand                                                                              |
| Test install.sh                        | none                                                         | test a branch's `install.sh`                                                           |
| Docker Smoke                           | none                                                         | build and smoke-test a branch's Docker images                                          |
| Repology check                         | none                                                         | check downstream packages, e.g. a few days after a release                             |
| Package repos                          | none                                                         | check `pkg.sq.io` now                                                                  |
| SLQ parse corpus                       | none                                                         | refresh the corpus from `master` on demand                                             |
| Site Publish (dispatch)                | `confirm: DEPLOY`, optional message                          | publish sq.io from `master` between releases                                           |
| Site data, Site link cards, Site Links | none                                                         | on demand                                                                              |

Dispatch from the Actions tab or `gh workflow run <file> --ref <branch> -f key=value`. Every job
in `test-install.yml` requires a `refs/tags/v*` ref, so dispatch it against a release tag;
against a branch it skips every job.

For the [first development schema deployment](./RELEASING.md#first-publication-and-integration),
dispatch Site Publish once from the `v0.57.0` tag. Wait for `v0.58.1` before publishing from
`master`.

## Main Pipeline

The lint job checks the generated JSON Schemas and tests the separate `jsonschemer`
module. On PRs that change a `*.schema.json` file under `jsonschema/`, the lint
script, Vacuum configuration or tool dependencies, the job also runs
`make jsonschema-lint` with Vacuum and Sourcemeta. Changes to the Makefile and the
main workflow trigger this check too. See [JSON Schemas](./JSONSCHEMA.md) for
the driver acceptance tests.

[`main.yml`](../.github/workflows/main.yml) is the core Go workflow. `FULL_RUN` is true on
schedule, on `v*` tags and on dispatch; otherwise `test-nix` and `test-race` pass `-short`, which
skips tests marked with `tu.SkipShort` and every test against an external engine.

- `test-nix`: `go build` then `go test` on `ubuntu-24.04` and `macos-15`. It sets no
  `SQ_TEST_SRC__*` envar, so the external engines only run in
  [DB integration](#db-integration). Output goes through `tparse`. macOS is the slower platform,
  so it runs as two jobs, `test-nix (macos-15, 1, 2)` and `(macos-15, 2, 2)`, each testing a share
  of the packages (see [Sharded test jobs](#sharded-test-jobs)). The first macOS shard also checks
  the [minimum macOS version](#minimum-macos-version) pin.
  - `SQ_TEST_NETWORK` is set on the nightly leg only. HTTP fixtures are otherwise served from a
    local test server (`testh/fixtsrv`); the one test that uses a real remote host,
    `TestDownloader_liveNetwork`, skips via `tu.SkipNoNetwork` unless it's set. It's narrower
    than `FULL_RUN` so that a flaky external fetch can't block a release.
- `release-scripts`: runs the shell completion and man page scripts that `publish` runs from
  `.goreleaser.yml`, so a broken script fails a PR and not a release.
- `test-race`: the suite under `go test -race`, on `ubuntu-24.04`, on master merges, the
  nightly, tags and dispatch, with the same `FULL_RUN` rule. A racy test usually passes, so
  without this job races went unreported until someone ran `-race` by hand. It skips PRs because
  it would add about two minutes to each, and running it on every master merge still ties a race
  to one commit. To run it on a branch, dispatch the workflow or run `make test-race`. It passes
  `-count=1`, because the restored build cache holds test results. It doesn't gate `publish`,
  and the external engines' tests don't use `-race`.
- `changes` runs first on every event. On a PR it diffs against the base and decides whether to
  run the code checks, `test-windows-full` and JSON Schema linting. Markdown, `sq.json` and
  `site/**` usually skip the code checks. Files under `jsonschema/` or `testdata/` and the site's
  shell scripts always count as code.
- `jsonschema-diff` runs on code PRs independently of `ci-ok`. Open the Main Pipeline
  run summary to see structural changes by command and output field. It builds
  `jsonschemer` from the PR head and compares freshly generated schemas with the
  committed collection at the merge base. This excludes unrelated changes on the base
  branch. The summary explains when the merge base predates the first collection or
  the PR's version of `jsonschemer` lacks `diff --generated`. In the latter case,
  update the branch to get the comparison. The report also appears in the job log.
  Differences alone succeed. Invalid inputs and
  [unsupported comparisons](../tools/jsonschemer/README.md#comparing-collections) fail this advisory job
  and block release preparation and verification. Resolve those failures before
  release. The required freshness check in `lint` still catches stale files.
- `test-windows-smoke`: PRs and master merges only. Builds everything, which catches CGO/SQLite
  breakage cheaply, and runs the focused `./test/smoke/...` suite.
- `test-windows-full`: the full Windows suite on schedule, tags and dispatch, and on a PR that
  touches `drivers/`, `libsq/files/`, `libsq/core/ioz/lockfile/`, the shell completion code
  (`cli/complete*`), `main.yml`, `.github/actions/` or `scripts/go-test-shard.sh`, Markdown aside
  (except under `testdata/`). File handling is where Windows-only bugs have slipped past the smoke suite
  ([#1434](https://github.com/neilotoole/sq/issues/1434)), which doesn't run the file-locking tests,
  and path completion depends on the path separator
  ([#372](https://github.com/neilotoole/sq/issues/372)). It runs without `-short`, which on Windows
  saves only about 5%. It gates `publish`. The `changes` job that decides whether it runs on a PR
  runs on every event, because a skipped job in `publish`'s needs chain would skip `publish` too.
  It runs as three jobs, `test-windows-full (1)` to `(3)`; see
  [Sharded test jobs](#sharded-test-jobs).
- `maintainer-edits`: PRs from forks only. Fails if the author hasn't
  [allowed maintainer edits](./PULL_REQUESTS.md#maintainer-edits), whatever files the PR changes.
  It reads the setting from the GitHub API, so a re-run picks up a change. Changing the setting
  doesn't start a run: the author pushes a commit, or a maintainer re-runs the job. If the API
  doesn't return the setting after three attempts, the job fails and says so.
- `ci-ok`: PRs only, the required status check. It needs `changes`, `lint`, `maintainer-edits`,
  `release-scripts`, `test-nix`, `test-windows-smoke` and `test-windows-full`, and fails unless each
  of them succeeded or was skipped. If the run is cancelled, `ci-ok` comes out cancelled, or reports
  nothing if the run was still queued. Either way the required check isn't met, and a commit whose
  run a newer push cancelled isn't left with a failed `ci-ok`.
- `lint` runs `make lint-shell` to check the same scripts as local `make lint`. It runs actionlint
  over the workflows with the same pinned ShellCheck binary for inline scripts. The job also runs
  the hermetic shell script tests (`make lint-script-tests`), the Go import-grouping check
  (`scripts/fmt-go-imports.sh`, changed files only on a PR), and golangci-lint on the main module and
  on `tools/jsonschemer`. Both golangci-lint runs use the prebuilt binary that `golangci-lint-action` installs, and the action
  caches their results between runs. Vacuum is a prebuilt binary too. Compiling either tool from
  source adds minutes to the job.
- `binaries-*`: four per-platform GoReleaser builds on `v*` tags (see
  [Why six GoReleaser configs](#why-six-goreleaser-configs)). `binaries-darwin` also
  [signs and notarizes](#macos-signing-and-notarization) its binaries.
- `release-verify`: on `v*` tags. It first generates the [release notes](#release-notes), so a bad
  CHANGELOG section fails within seconds, then runs the
  [JSON Schema release checks](#json-schema-release-checks), and checks that
  [`sqio`](./RELEASING.md#the-sqio-deb) is public in our apt repo. The `db-release*` jobs wait for
  it, but not for `lint`, which takes several minutes longer. If `lint` fails on a tag, the database
  tests may already be running, but nothing is published.
- `db-release`, `db-release-databricks`, `db-release-bigquery`, `publish`, `release-provenance`, and
  the `docker-publish*` and `test-install*` jobs: see [Release](#release).

Pinned tool versions live in the `env:` block at the top of `main.yml`. It sets `BUILD_TAGS` for
`go build` and `go test`. `coverage.yml`, `db-integration.yml`, `db-databricks.yml`,
`db-bigquery.yml` and `fuzz.yml` also define `BUILD_TAGS`. Keep the SQLite tags in all six
workflows, the `Makefile`, and the four per-platform GoReleaser configs in sync. The source
installation instructions use `make install`, which takes its tags from the `Makefile`.

### Go cache

Jobs set up Go with the [`setup-go`](../.github/actions/setup-go/action.yml) composite action, which
restores one shared cache of modules and build output. There is one entry per OS and set of
dependencies, and only one job per OS saves it, always on master:

| OS      | Saved by                                            |
| ------- | --------------------------------------------------- |
| Linux   | `test-nix`, on every merge                          |
| macOS   | first `test-nix` shard, on every merge              |
| Windows | first `test-windows-full` shard, on the nightly run |

A PR only reads the cache. If it changes `go.mod`, it starts from the newest entry on master and
fetches and builds the difference on each run. An entry isn't updated after it's saved, so a new one
is saved only when the dependencies change. After a dependency change, Windows jobs use the old
entry until the nightly run. To save one sooner, dispatch Main Pipeline on master.

`actions/setup-go`'s own cache is turned off. The first job to finish would save it, often without
the test builds, and each PR that changes `go.mod` would save its own copy for every OS. The repo's
caches share a 10 GB limit, past which GitHub evicts entries. `db-databricks.yml` still uses the built-in
cache.

### Sharded test jobs

The slowest test jobs run as several parallel jobs, each testing a share of the packages:

| Job                 | Shards | Job names                                          |
| ------------------- | ------ | -------------------------------------------------- |
| `test-windows-full` | 3      | `test-windows-full (1)` to `(3)`                   |
| `test-nix` on macOS | 2      | `test-nix (macos-15, 1, 2)` and `(macos-15, 2, 2)` |
| `test-nix` on Linux | 1      | `test-nix (ubuntu-24.04, 1, 1)`, all packages      |

[`scripts/go-test-shard.sh`](../scripts/go-test-shard.sh) decides which packages each shard tests,
with the same rule for every platform; its header explains the rule. A new package needs no
listing. To change a platform's shard count, edit its matrix in `main.yml`.

When a shard fails, open that job: its `Test output` step lists only its own packages. "Re-run
failed jobs" reruns only the shards that failed. Jobs that need a sharded job, such as `publish`,
wait for every shard.

## DB integration

SQL drivers are tested against real databases from the [`sakiladb`](https://github.com/sakiladb)
images (see [SAKILA.md](./SAKILA.md)). The design is recorded in
[#1133](https://github.com/neilotoole/sq/issues/1133).

### Topology: one engine per job

Every job starts exactly one engine container and runs `go test ./...` against it.
SQLite and DuckDB are embedded, so every job also has two live embedded sources, which is how
cross-source coverage works: each leg runs {embedded} × {engine} in both directions
(`sakila.CrossSourceDests`). No job runs two server engines at once
([#964](https://github.com/neilotoole/sq/issues/964),
[#1143](https://github.com/neilotoole/sq/issues/1143)).

A single runner can't host every engine plus a parallel `go test ./...`, and a shared job couldn't
name which engine failed. The price is that the engine-independent part of the suite runs once per
leg. Wall clock, not aggregate compute, is what anyone waits on.

```mermaid
flowchart LR
  subgraph dbi["db-integration.yml"]
    setup["setup<br/>build-db-matrix.sh → dedup-db-matrix.sh"] --> test["test (matrix)<br/>one job per engine:tag<br/>start DB in background → wait healthy → go test ./..."]
  end
  sched["db-scheduled.yml<br/>cron or dispatch"] -->|selection| dbi
  sched --> cov["coverage.yml<br/>full suite with coverage"]
  pr["db-pr.yml<br/>select job"] -->|selection| dbi
  rel["main.yml<br/>db-release"] -->|selection| dbi
  disp["db-integration.yml<br/>dispatch inputs"] --> dbi
```

### `sakila-db.json` is the source of truth

[`.github/sakila-db.json`](../.github/sakila-db.json) maps each engine to its port, the
`SQ_TEST_SRC__*` envar the test harness reads, the DSN, and the supported `tags`, newest first.
`latest` is a floating tag and is never listed.

- The engine keys are the `drivers/<engine>/` directory names, which `db-pr.yml` depends on. An
  engine served by another engine's driver names that driver's directory in a `driver` field:
  `mariadb` has `"driver": "mysql"`, so a `drivers/mysql/` change selects both.
- `port` is the host port the DSN uses. An image that listens on another port sets it as
  `container_port`: `mariadb` publishes its 3306 on 3307, so it can run alongside `mysql`
  locally.
- `container_env` holds envars to start the container with. `cassandra` uses it to enable
  materialized views, which are off by default: see [`SAKILA.md`](./SAKILA.md#the-engine-matrix).
- The hermetic test `scripts/build-db-matrix_test.sh` fails if `tags` is not newest-first, if two
  engines share a port or an envar, or if an entry's driver directory doesn't exist.

To add a version, add the tag to `tags` in the right position. To add an engine, add an entry and
publish a `sakiladb/<engine>` image with a `HEALTHCHECK`; the scheduled, PR and release paths pick
it up through the `*` expansion. To dispatch it on its own, also add a per-engine
`workflow_dispatch` input, and its wiring in the `setup` step, to `db-integration.yml` (see the
[driver ship checklist](./DRIVERS.md#driver-ship-checklist)).

### The selection grammar

A selection is `{engine: [selector, ...]}`. Selectors:

| Selector                              | Resolves to                                |
| ------------------------------------- | ------------------------------------------ |
| an explicit tag (`18`, `5.7`, `2019`) | that tag, even if not yet listed in `tags` |
| `latest`                              | the floating `:latest` image               |
| `newest`                              | the first entry in `tags`                  |
| `oldest`                              | the last entry in `tags`                   |
| `bookends`                            | `newest` + `oldest`                        |
| `all`                                 | every entry in `tags`                      |

The engine key `*` means every engine; explicit keys alongside it append to that engine, so
`{"*":["latest"],"postgres":["9"]}` gives postgres `["latest","9"]` and every other engine
`["latest"]`. Any other word fails the `setup` job with `unknown selector "<word>" for engine
<engine>`. Resolution is in [`scripts/build-db-matrix.sh`](../scripts/build-db-matrix.sh), which
drops duplicate tags (so `bookends` on a single-tag engine is one leg); then
[`scripts/dedup-db-matrix.sh`](../scripts/dedup-db-matrix.sh) drops entries whose image digest
matches an earlier one, keeping any whose digest can't be resolved.

No scheduled or PR selection uses `latest`, so a run doesn't change when sakiladb publishes a new
`:latest`. A new release is tested once its tag is added to `tags`, or by dispatching it.

### Scenarios

| Scenario     | Trigger                                        | Selection                   |
| ------------ | ---------------------------------------------- | --------------------------- |
| Nightly      | 04:00 UTC, not Monday                          | `{"*":["bookends"]}`        |
| Weekly       | Monday 05:00 UTC                               | `{"*":["all"]}`             |
| Release      | tag `v*`, gates package and image publication  | `{"*":["all"]}`             |
| Driver PR    | paths `drivers/<engine>/**`                    | `{"<engine>":["bookends"]}` |
| Machinery PR | DB workflows, matrix scripts, `sakila-db.json` | `{"*":["bookends"]}`        |
| Ad hoc       | dispatch                                       | as given                    |

Legs run in parallel with `fail-fast` off, so the wall clock of a run is its slowest leg plus
queueing. The largest images take a while to pull: 80 to 110 seconds for Oracle, 30 to 50 seconds
for SQL Server. The job pulls in the background so that the pull overlaps with the rest of the
setup.

### The `test` job, step by step

1. `Start DB container (background)`: pulls the engine's image and starts it as the container
   `sakila-db`, in a background process. The pull is anonymous, so the images must be public, and
   it tries up to three times. The engine is not a `services:` container, because GitHub runs no
   step until a service container has been pulled and is healthy.
2. `Check disk space`: logs free space and inodes on `/`. Below 30 GB free, it removes
   preinstalled toolchains (Android, CodeQL, .NET, GHC, Swift) and warns. A runner starts with
   about 89 GB free, and the heaviest leg (Oracle, with coverage) peaks at about 18.5 GB used, so
   the removal is a fallback for a runner image with less room.
3. Checkout, Go setup and the DuckDB extension cache.
4. `Build`.
5. `Wait for DB healthy`: waits up to ten minutes for the pull and `docker run` to finish, printing
   their log, then polls the container's Docker healthcheck for up to five minutes, failing at once
   if the container exits. An image without a `HEALTHCHECK` is not waited on. On timeout the step
   prints the last 100 lines of `docker logs` and fails.
6. `Integration tests`: exports the engine's `SQ_TEST_SRC__*` envar from the DSN
   in `sakila-db.json`, looked up at runtime so the credential never travels through job outputs
   (see [gotchas](#reusable-workflow-gotchas-learned-the-hard-way)), and runs
   `go test -timeout 25m ./...`. Every other engine's envar is unset, so their tests skip; the
   whole SQLite and DuckDB suite runs in every leg. With the `coverage` input, the run adds
   `-coverpkg=./... -coverprofile=coverage.out`.
7. `Upload coverage to Codecov`: only with the `coverage` input, which only `db-scheduled.yml`
   sets, with flag `db-<engine>` (see [Coverage](#coverage)).
8. `DB container log`: only when an earlier step failed. Prints the pull and start log and the
   last 300 lines of the server's `docker logs`.

## Databricks

Databricks is hosted only, so it is not part of the container matrix.
[`db-databricks.yml`](../.github/workflows/db-databricks.yml) tests it against a real workspace,
using the fixture described in [SAKILA.md](./SAKILA.md#databricks).

- **Triggers:** called by `db-scheduled.yml`'s Monday run and by `main.yml`'s
  `db-release-databricks` job on a release tag; dispatch; and PRs touching
  `drivers/databricks/**` or `db-databricks.yml`. Other PRs that can affect Databricks, such as a
  `databricks-sql-go` update in `go.mod` or a change to `libsq`, are first tested by the Monday
  run, so dispatch the workflow on those branches if it matters. Fork and Dependabot PRs get no secrets, so the job's `if` skips them
  (Dependabot by the PR's author, so a maintainer's re-run still skips).
- **Spending limit:** the workspace bills for usage. PR and weekly runs first compare the
  account's usage this calendar month (UTC), at list price, with a limit in US dollars. Once usage
  reaches it, they skip the tests, and the job passes with a warning. If the check itself fails,
  the job fails without running the tests. That includes when some usage has no list price and the
  rest is under the limit, because the total could be too low. The log names the SKUs with no price.
  Free Genie usage (`GENIE_FREE_USAGE`) has no list price, and counts as $0 unless it's given one.
  Release and dispatched runs skip the check and always run. The limit isn't exact: usage data lags
  by hours, and the check starts the warehouse, which costs a little even when the tests are
  skipped. Local test runs count toward the usage but aren't limited.

  The limit is $20 unless the repository variable `SQ_DATABRICKS_CI_BUDGET_MAX_MONTH_USD` is set. To
  change it: `gh variable set SQ_DATABRICKS_CI_BUDGET_MAX_MONTH_USD --body 50`.
- **Concurrency:** one run per ref. A newer push to a PR cancels the running PR run, whose drop
  step still runs; other events wait.
- **Per-run catalog:** each run builds catalog `sq_test_run_gh<run_id>_<run_attempt>` and drops
  it in a step that runs whatever happened before it, once the secret check has passed. A failed
  drop or sweep is a warning: the next run's sweep removes old `sq_test_run_*` catalogs.
- **Steps:** mask the bare access token, build the `dbxfixture` command, `check-env --ci` (fails
  on an empty, malformed or query-bearing secret), sweep, check the month's spend, test, drop. Each step has its own
  timeout, and the job's exceeds their sum, so a slow step can't pre-empt the drop.
- **What runs:** `./drivers/databricks/...`, `./libsq/...` and `./cli/...`, so the shared Sakila
  suites exercise `@sakila_dbx` like every other engine. A parent test passes when all of its
  children skip, so a green run alone doesn't show that anything ran against Databricks:
  [`scripts/assert-go-test-leaves.sh`](../scripts/assert-go-test-leaves.sh) reads the
  `go test -json` output and fails unless named leaf tests pass. It prints only test names and
  actions, since test output can contain secrets.
- **Failures:** the raw test output is never printed or uploaded. `dbxfixture failures` prints each
  failed test's name, elapsed time and error text. If a test binary times out or exits early (for
  example, on a panic in a goroutine), it also prints the tests that were still running, as
  `UNFINISHED`. It redacts the token, the workspace host, the warehouse ID, and the workspace ID if
  it's in the secret's path. In error text, it also redacts URLs and email addresses. It leaves out
  all other output, such as log lines and panics. A failure after 10 to 15 seconds suggests a
  stalled connection: `conn.open-timeout` defaults to 10 seconds, and the check for a stopped
  warehouse that follows can take 5 more. The workspace's query history shows whether the test's
  query was received.
- **Secret:** `SQ_TEST_SRC__SAKILA_DBX`, `sq`'s `databricks://` location
  (`databricks://token:<PAT>@<host>:443/sql/1.0/warehouses/<id>`) with no query string, since the
  workflow appends `?catalog=`. The token is scoped to `sql` and `unity-catalog` only, so it
  can't create tokens, run jobs or call the Secrets API.
- **Accepted risk:** scopes limit APIs, not data. Through SQL the token can read and write
  anything its owner can, including secret values via SQL's `secret()` function. The workspace
  holds only test data.

## BigQuery

BigQuery is hosted only, so it is not part of the container matrix either.
[`db-bigquery.yml`](../.github/workflows/db-bigquery.yml) tests it in the Google Cloud project
`sq-ci-bigquery`, using the fixture described in [SAKILA.md](./SAKILA.md#bigquery).

- **Triggers:** called by `db-scheduled.yml`'s Monday run and by `main.yml`'s `db-release-bigquery`
  job on a release tag; dispatch; and PRs touching `drivers/bigquery/**` or `db-bigquery.yml`.
  Dispatch it for other changes that can affect BigQuery, such as an update of Google's client. Fork
  and Dependabot PRs can't sign in to Google, so the job's `if` skips them.
- **Sign-in:** there is no stored key. GitHub gives the job an ID token, and Google lets its holder
  act as a service account
  ([workload identity federation](https://cloud.google.com/iam/docs/workload-identity-federation)).
  Two repository variables, neither of them secret, name the provider and the account:
  `SQ_BIGQUERY_CI_PROVIDER` and `SQ_BIGQUERY_CI_SERVICE_ACCOUNT`. Any workflow job in this
  repository that has `id-token: write` can sign in as this account. Fork and Dependabot PRs can't.
- **Permissions:** the account has one role, BigQuery User on `sq-ci-bigquery`. It can run queries
  and create datasets, and it owns the ones that it creates. The project holds only test data.
- **Credentials file:** the sign-in step writes a file that lets its holder get the job's ID token.
  The next step moves it out of the checkout, to `$RUNNER_TEMP/google.json`. Only the steps that
  name the file use it.
- **Per-run dataset:** each run builds `sq_test_run_gh<run_id>_<run_attempt>`, and drops it in a
  step that runs whatever happened before it, once the setup check has passed. Its tables expire
  after 24 hours in any case.
- **Sweep and drop:** a failure is only a warning. The account can't delete a dataset that a
  developer's own test run created, so the sweep warns until that developer deletes it.
- **Cost:** a run bills about 8 GiB of queries, and the project has a quota of 1 TiB a day. There is
  no check of the month's spending.
- **What runs:** the same packages as for [Databricks](#databricks), with `./drivers/bigquery/...`,
  and the same check that named leaf tests passed.
- **Failures:** the raw test output is never printed or uploaded. `bqfixture failures` prints each
  failed test's name, elapsed time and error text, with URLs, email addresses and tokens redacted.
  The service account's address does appear in the log, because GitHub prints the inputs of the
  sign-in step.
- **Stalled opens:** opening a source in CI takes four requests in a row: GitHub's ID token, Google's
  token exchange, the service account's token, and the dataset. They share the 10 seconds of
  `conn.open-timeout`, and if one stalls, the error may be only `context deadline exceeded`. If it
  stalls in the TLS handshake, `sq` gives up on that after 3 seconds, and tries again on a new
  connection, until the open runs out of time. The log then has each try, with about 3000 ms of `tls`
  for those that stalled, and it can have the requests before it more than once too.
  `bqfixture opens` prints each open that failed or took over 3 seconds, with the time (UTC) at which
  it ended and how long each request took, and then statistics for all the opens. If an open timed
  out, the last item of its line is what it was waiting for. It prints only times, package paths and
  fixed names. The values come from `sq`'s debug log, where they're the `open_steps` attribute.
- **Writing a test:** the account can't tell a dataset that doesn't exist from one that it can't
  read. So a cleanup such as `DROP SCHEMA IF EXISTS`, on a dataset that the test has already
  dropped, passes for the project's owner but fails in CI with "Access Denied".
- **Concurrency:** one run per ref, as for Databricks.

## Release

The procedure (CHANGELOG, tag, push) is in [`RELEASING.md`](./RELEASING.md). This is what the
tag triggers.

### Why six GoReleaser configs

Each platform builds on its own runner (`macos-15`, `windows-2022`, `ubuntu-24.04` with a
cross-compiler for arm64), using a per-platform config that only builds the CGO binary with `sq`'s
SQLite tags. `publish` downloads the four artifact sets and runs `.goreleaser.yml`, whose
`builder: prebuilt` picks them up and produces the archives, checksums, packages and channel
pushes. `docker-publish` and `docker-publish-full` each run `.goreleaser-docker.yml`
(`dockers_v2`) against the same two Linux artifact sets. GoReleaser Pro is used
(`GORELEASER_KEY`). `make goreleaser-verify-config`
validates all six configs locally.

The release itself is `draft: false`, `prerelease: auto`, but `sq` doesn't cut prerelease tags (see
[No prereleases](./RELEASING.md#no-prereleases)).

### Release notes

[`scripts/release-notes.sh`](../scripts/release-notes.sh) turns the tag's
[`CHANGELOG.md`](../CHANGELOG.md) section into the GitHub release body: it drops the heading,
joins each paragraph's wrapped lines (GitHub renders a single newline in a release body as a line
break), and appends the link definitions the section uses. `publish` passes the result to
`goreleaser release --release-notes`. GoReleaser's own changelog stays unconfigured rather than
`disable: true`, which would make it ignore `--release-notes` too.

The script fails if the tag has no section or the section references an undefined `[#N]`. It runs
in `format.yml` on any Markdown change, in `release-verify` on the tag, and in `publish`.
`scripts/release-notes_test.sh` checks it against published release bodies.

### Minimum macOS version

The darwin binaries are built with cgo, so clang does the final link and records the build
machine's macOS version as the binary's minimum (`minos` in `otool -l`) unless told otherwise.
`.goreleaser-darwin.yml` pins it to Go's own minimum with `-mmacosx-version-min` in
`CGO_CFLAGS`, `CGO_CXXFLAGS` and `CGO_LDFLAGS`, rather than the `MACOSX_DEPLOYMENT_TARGET`
envar, because the cgo flags are part of the Go build cache key.

`minos` only reflects the final link, so `CGO_LDFLAGS` also carries `-Wl,-fatal_warnings`: an
object compiled for a newer macOS (a dropped pin, or a prebuilt library such as DuckDB's) makes
ld warn, and the warning fails the build. `-Wl,-no_warn_duplicate_libraries` silences the one
harmless warning the build emits today. A future Xcode that adds another linker warning will also
fail the build; silence that warning specifically.

`scripts/check-darwin-minos.sh` reads Go's minimum from a pure Go probe binary and checks against it
twice: on every run of `test-nix`, its first macOS shard (`test-nix (macos-15, 1, 2)`) checks the
config (each envar assigned exactly once, carrying the pin, plus `-Wl,-fatal_warnings`), so a Go
upgrade that raises the minimum fails its own PR; and on a release tag, `binaries-darwin` checks
every architecture slice of the built binaries. GitHub-hosted runners only go back to `macos-15`, so
CI doesn't run `sq` on older macOS (see [`scripts/compat/`](../scripts/compat/README.md)).

### macOS signing and notarization

macOS Gatekeeper blocks a binary downloaded with a browser unless it's signed with an Apple
Developer ID certificate and notarized, which means Apple has scanned it. `binaries-darwin` does
both on a release tag, through the `notarize:` block in `.goreleaser-darwin.yml`. It runs during
`goreleaser build`, so `publish` archives binaries that are already signed. Homebrew makes its own
builds of `sq`, so this doesn't affect it.

The binaries are signed as `Developer ID Application: Neil O'Toole (KY4LAGE98R)`. The five
`MACOS_*` secrets are in the [secrets inventory](#secrets-inventory). Without `MACOS_SIGN_P12`, as in
a local build, GoReleaser skips signing.

Notarization requires the hardened runtime, which restricts what a process can do. `sq` needs an
exception, in [`packages/macos/sq.entitlements`](../packages/macos/sq.entitlements):

| Entitlement                  | Why `sq` needs it                                                             |
| ---------------------------- | ----------------------------------------------------------------------------- |
| `disable-library-validation` | DuckDB extensions aren't signed by our team. Without this, they fail to load. |

A new dependency that generates code or loads libraries may need another one. For example,
`wazero`, which `sq` no longer uses, needs `allow-unsigned-executable-memory`: without it, macOS
kills `sq` on arm64. Keep comments out of the entitlements file, because it's embedded in the
signature as is.

GoReleaser fails if Apple rejects a binary or takes over 18 minutes, but not if a missing secret
makes it skip signing or notarization. So
[`scripts/check-darwin-signature.sh`](../scripts/check-darwin-signature.sh) then checks each binary's
signature, team, hardened runtime, timestamp, entitlements and notarization, and that it starts.

If `binaries-darwin` fails, `publish` doesn't run, so there's no GitHub release and no package
[channel](#channels) is updated. The [Docker images](#docker-images) don't wait for it, so they may
already be public, including `latest`:

- If Apple's notary service was slow or [down](https://developer.apple.com/system-status/), rerun
  the job. If a secret was wrong, correct it first. The Docker images are still right.
- If the fix needs a commit, cancel the run, wait for its publishing jobs to stop, and release the
  fix as the next patch version. Keep the failed tag: a published tag is never moved. If the failed
  release had a new JSON Schema revision, see
  [Recovering from a failed schema release](./RELEASING.md#recovering-from-a-failed-schema-release).

Apple can't attach its notarization ticket to a bare binary, so Gatekeeper looks it up online the
first time the binary runs. To check a published binary on a Mac:

```shell
codesign --verify --check-notarization -R=notarized -vv sq
```

The certificate expires every year. See
[Renewing the Apple certificate](./RELEASING.md#renewing-the-apple-certificate).

### Channels

| Channel                                                                                                                                     | Config                       | Job               | Secret                                                                      |
| ------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------- | ----------------- | --------------------------------------------------------------------------- |
| GitHub release with archives, packages and checksums, signed and with SLSA provenance ([details](#signed-release-files))                    | `.goreleaser.yml` `release:` | `publish`         | `GH_PAT`                                                                    |
| Scoop bucket (`neilotoole/sq`), deprecated ([#1446](https://github.com/neilotoole/sq/issues/1446))                                          | `.goreleaser.yml` `scoops:`  | `publish`         | `GH_PAT`                                                                    |
| apk, deb, rpm, archlinux packages                                                                                                           | `.goreleaser.yml` `nfpms:`   | `publish`         | `SQ_RPM_SIGNING_KEY`, `SQ_RPM_SIGNING_PASSPHRASE`                           |
| Gemfury (deb, called [`sqio`](./RELEASING.md#the-sqio-deb), and rpm)                                                                        | `.goreleaser.yml` `gemfury:` | `publish`         | `FURY_TOKEN`                                                                |
| AUR (`sq-bin`)                                                                                                                              | `.goreleaser.yml` `aurs:`    | `publish`         | `AUR_PRIVATE_KEY`                                                           |
| `ghcr.io/neilotoole/sq` and `docker.io/neilotoole/sq` (linux/amd64 and linux/arm64 image index, cosign-signed, SLSA provenance + SPDX SBOM) | `.goreleaser-docker.yml`     | `docker-publish*` | `GITHUB_TOKEN` (ghcr.io); `DOCKER_USERNAME`, `DOCKER_PASSWORD` (Docker Hub) |

### JSON Schema release checks

On a tag, `release-verify` checks the candidate against upstream release history before
the full database matrix runs. Local and tag verification both check that the comparison
can be generated. The job log and summary show changes since the previous published
collection, skipping unpublished tags. Publication verifies the candidate again and
rebuilds `dist-jsonschema/sq-jsonschema.tar`. GoReleaser includes it in the release and in
`checksums.txt`. The separate `verify-schema-asset` job downloads the published archive
and verifies its size and checksum. Retry that job independently for a transient
download failure.

### Signed release files

`checksums.txt` lists every archive and package GoReleaser uploads to the GitHub release, so
signing it covers them all. It doesn't list `install.sh`, which is attached separately (see
[`install.sh`](./RELEASING.md#installsh)), or the source archives GitHub adds to every release,
so neither the signature nor the provenance covers those.

- **Signature.** `publish` signs `checksums.txt` with keyless cosign (`signs:` in
  `.goreleaser.yml`) and uploads `checksums.txt.sigstore.json` with the other files. The bundle
  holds the signature, a short-lived certificate naming `main.yml` at the release tag, and the
  transparency log entry. GoReleaser signs before it creates the release, so a Sigstore outage
  fails `publish` before anything is published; rerun it.
- **The `.rpm` packages.** GoReleaser also signs these with our own GPG key (`nfpms:` in
  `.goreleaser.yml`), because `rpm` and `dnf` check for that. Before it publishes anything, it runs
  [`scripts/check-rpm-signature.sh`](../scripts/check-rpm-signature.sh) on each of them
  (`before_publish:`), which fails if one isn't signed with
  [the key that we publish](../site/static/package-signing-key.asc). The private key is in the
  `release` environment, which only jobs running on a `v*` tag can use. See
  [The .rpm signing key](./RELEASING.md#the-rpm-signing-key).
- **Provenance.** `release-provenance` runs after `publish`. It checks the signature, then
  attests SLSA build provenance for each file in `checksums.txt` with
  `actions/attest-build-provenance`, and verifies one archive as a user would. A failure leaves
  the release as published, and no other job waits for it; rerun the job.

To verify a release by hand, with cosign v3 or later and a logged-in `gh` (`gh attestation verify`
reads the attestations API):

```shell
v=X.Y.Z
gh release download "v$v" --repo neilotoole/sq --pattern checksums.txt \
  --pattern checksums.txt.sigstore.json --pattern "sq-$v-linux-amd64.tar.gz" &&
  cosign verify-blob checksums.txt --bundle checksums.txt.sigstore.json \
    --certificate-oidc-issuer https://token.actions.githubusercontent.com \
    --certificate-identity "https://github.com/neilotoole/sq/.github/workflows/main.yml@refs/tags/v$v" &&
  sha256sum --check --ignore-missing checksums.txt &&
  gh attestation verify "sq-$v-linux-amd64.tar.gz" --repo neilotoole/sq \
    --signer-workflow neilotoole/sq/.github/workflows/main.yml --source-ref "refs/tags/v$v"
```

### Docker images

On a release tag such as `v0.58.1`, `docker-publish` and `docker-publish-full` build two multi-platform
indexes of `linux/amd64` and `linux/arm64` for `ghcr.io/neilotoole/sq`.
The slim variant uses `v0.58.1` and `latest`. The full variant uses `v0.58.1-full`
and `full`. Each release leg signs the index with keyless cosign, attests SLSA build
provenance against the index, and scans each platform digest with Syft. It attests
each platform's SPDX SBOM to that platform digest. `docker-publish-hub` mirrors
slim to `docker.io/neilotoole/sq` by digest and `docker-publish-hub-full` mirrors
full. Each mirror job signs its index and attests the same platform SBOMs.
Only the mirror jobs use Docker Hub credentials.

Each registry serializes updates to the floating tag for a variant.
[`scripts/docker-publish.sh`](../scripts/docker-publish.sh) enforces these rules:

- A version tag is built or copied only when a lookup confirms it is missing.
  Reruns reuse the image for that release and variant. Conflicting tags fail the job.
- `latest` and `full` move only after verification, only for the highest `vX.Y.Z`
  Git tag, and only if the current floating tag is absent or points at an image
  of that release or an older one.
- Version tags become public when pushed. Floating tags move after verification.

ClickHouse's `<release>-full-source` companion is required on each registry before
publishing the corresponding full image there. It contains the tagged ClickHouse
source, its pinned submodules, and instructions for rebuilding with modified
LGPL libraries. Keep each source tag available while its full image is available.
Use the [source notice](../packages/docker/clickhouse-sources.md) to locate it.

[`scripts/publish-clickhouse-source.sh`](../scripts/publish-clickhouse-source.sh) publishes the
companion on ghcr.io, and `docker-publish-hub-full` copies it by digest. Cloning and packing
ClickHouse takes over 15 minutes, so the script reuses an archive when it can:

- A rerun keeps the release's own source tag.
- A new release looks up the newest earlier release that has an archive. The archive's
  `io.sq.packaging-revision` annotation names the `sq` commit it was published for. If the inputs
  below are the same at that commit and at `HEAD`, the script uploads only a new manifest, which
  points at the existing archive and names the new release's commit.
- If an input has changed, there is no earlier archive, its inputs can't be determined, or its
  manifest isn't what the script expects, the script clones and packs ClickHouse.
- A registry error fails the step. It is never treated as a missing archive.

The inputs are:

- The `clickhouse` entry in `packages/docker/cli-tools.json`. The other tools' pins don't count.
- `packages/docker/clickhouse-relink.md`
- `packages/docker/build-clickhouse-from-source.sh`
- `packages/docker/licenses/clickhouse/`
- `scripts/publish-clickhouse-source.sh` itself, so the next release after any edit to the script
  does a full pack.

If you make something else affect the archive, add it to `pack_inputs` in the script.
`scripts/publish-clickhouse-source_test.sh` covers these cases with a stubbed `regctl`, and runs in
`make lint-script-tests` and the `lint` job.

The [Docker CLI installer](../packages/docker/alpine-cli-tools-install.sh) downloads
full-image archives using the versions and checksums in
[`cli-tools.json`](../packages/docker/cli-tools.json). The release job uses the
same pins to add the standalone ClickHouse and DuckDB packages to the full
platform SBOMs before attesting them. These SBOMs record the versions and source
revisions of ClickHouse's statically linked LGPL libraries, including its copy of
MariaDB Connector/C. The full build compares the DuckDB version reported by `sq`
with the standalone CLI. The release canary checks file compatibility.

The images are first built for a release on the tag, so
[`docker-smoke.yml`](../.github/workflows/docker-smoke.yml) builds them on a PR that touches
`packages/docker/**`, `.goreleaser-docker.yml`, the Linux GoReleaser configs, or the workflow and
its scripts. It builds `sq` from the PR merge commit with the release's Linux GoReleaser configs, as
a snapshot with the OSS distribution. It also runs GoReleaser Pro's `goreleaser check`, which needs
no key, on `.goreleaser-docker.yml`. Then, like `docker-publish`, it uses Buildx on an amd64 runner,
with `linux/arm64` under QEMU. One job per variant and platform runs
[`scripts/docker-smoke-build.sh`](../scripts/docker-smoke-build.sh), which assembles the build
context from `.goreleaser-docker.yml` (the Dockerfile and its `extra_files`), builds the target and
loads it into the runner. The script reproduces or tracks the rest of the config, such as the binary
paths, build flags and platforms, rather than rendering GoReleaser's templates. It compares the
config with a copy embedded in the script and fails if they differ. The comparison ignores the image
names and tags, and the Dockerfile path and `extra_files`, which the script reads. So when you
change the rest of the config, update the script's build to match, then its embedded copy. The job
then runs the canary's checks in [`scripts/docker-smoke-test.sh`](../scripts/docker-smoke-test.sh)
against it. The workflow has a read-only token and pushes nothing. It catches a failed pinned
download, APK install or DuckDB version check before the tag. It doesn't cover signing, SBOMs or the
registry steps.

PR lint uses `go list -m` to compare the Docker DuckDB pin with the selected Go
wrapper and both Linux engine modules. When updating a DuckDB dependency,
including in a Dependabot PR, update the CLI archive pins and notices if the
engine version changes.

When changing an archive pin, use the tagged GitHub release digests for Databricks and DuckDB
or the upstream SHA-512 files for ClickHouse. Refresh the versioned [notices](../packages/docker/licenses/)
when updating Databricks or DuckDB. For Databricks, use `go version -m` on both Linux binaries
to identify the linked module versions, then include the upstream `NOTICE`, module and Go
runtime license texts, and embedded asset licenses. For DuckDB, review the tagged source
licenses, the bundled extensions, and their data licenses. The build requires a notice file
matching each selected version.

Both variants install Alpine's signed `yq-go` APK from the
[checked-in mirror](../packages/docker/apk/). Update both APKs and their SHA-256
pins together. Use `go version -m` on the new executables from both architectures
to refresh the module and Go runtime notices for that package revision. When
bumping ClickHouse, update its source and binary pins and check the
`lgpl_libraries` pins and license files against the release's linked libraries.

### `test-install`, the post-publish canary

[`test-install.yml`](../.github/workflows/test-install.yml) installs the just-published release
from each channel (the Docker image from both registries; `install.sh` on Ubuntu, Fedora, Rocky,
Alpine, Arch via pacman and yay, Void Linux and Nix; Windows Scoop) and checks that `sq version`
reports the tag. The `install.sh` jobs run the copy attached to the tag's release (see
[`install.sh`](./RELEASING.md#installsh)). The Docker legs run on native amd64 and arm64 runners
and check both variants with [`scripts/docker-smoke-test.sh`](../scripts/docker-smoke-test.sh),
which `docker-smoke.yml` also runs on PRs. They verify `yq` and `sqlite3` in each, and check
that the full image's clients start and its DuckDB CLI can read a database that
`sq` creates. Void, Nix and Scoop only check that `sq` runs,
since their packages are updated by others after a release. Homebrew (a homebrew-core formula)
and the deprecated `neilotoole/sq` Scoop bucket aren't tested.

`main.yml` calls it five times. The `test-install` job checks the package channels
after `publish`. Each registry and variant has its own Docker call after its
publisher or mirror job. A failure on one variant cannot skip the other
variant's canaries or the package checks
([#1439](https://github.com/neilotoole/sq/issues/1439)), and each check runs as soon as what it
checks is live. A red `test-install` job is a live incident to fix forward, not a held release. A
manual dispatch runs every job.

### `test-install-sh`, `install.sh` before release

[`test-install-sh.yml`](../.github/workflows/test-install-sh.yml) runs the checked-out `install.sh`
in containers, so a change is tested before it ships with a release
([#1625](https://github.com/neilotoole/sq/issues/1625)). A `cases` job lists the cases from
[`scripts/test-install-sh.sh`](../scripts/test-install-sh.sh) `--list`, and the `test` job runs one
leg per case, so adding a case to the script adds a leg.

Each case starts from a fresh container and runs `install.sh` as a user would. The cases cover each
package manager path except paru, an older or newer release already installed, an install from the
old `fury.io` [address](#package-repos), our repo or GitHub being unreachable, and a wrong signing
key, and they check that `install.sh` never installs Sequoia, the distros' own `sq`, nor replaces
it. With apt, yum, apk, pacman and xbps, if Sequoia is installed, `install.sh` must stop before it
changes anything. With apt, it must also stop if our old package, `sq`, is installed. A case where
`install.sh` must fail also checks for the expected error, so it can't pass by failing for another
reason. See the script for the cases.

Most cases install from the real package repos, not this checkout's build, so they also catch
changes on the repos' side, which is what the weekly run is for. Right after a release, until the
repos have it, the version checks fail.

Most `apt-*` cases use a local copy of our apt repo instead, which
[`scripts/test-apt-repo/repo.py`](../scripts/test-apt-repo/repo.py) serves as `pkg.sq.io`. They
cover how an older install, whose package is called `sq`, moves to
[`sqio`](./RELEASING.md#the-sqio-deb), with `apt upgrade` or with the steps that `install.sh`
prints, on Debian 12 and 13, and Ubuntu 22.04, 24.04 and 26.04. They need the repo as it was before,
during and after the rename. CI doesn't cover Debian 11 or testing. To run a case on another image,
set `SQ_TEST_IMAGE`, for example to `debian:testing`.

Run a case locally with `scripts/test-install-sh.sh CASE` (Docker required; the Arch images are
amd64 only). `docker pull` the image first to test the current one.

### Package repos

`install.sh` sets up our apt and yum repos from `https://pkg.sq.io/apt/` and
`https://pkg.sq.io/yum/`. [Gemfury](https://gemfury.com) hosts them. `pkg.sq.io` is a Gemfury custom
domain: a CNAME record, in the `sq.io` zone in Route 53, that points to Gemfury, which also issues
and renews the certificate. It redirects `.deb` downloads to a host of its own.

**Treat these addresses as permanent.** They're in the package manager config of everyone who ran
`install.sh`. If we move to another host, it must serve the same paths, and be signed with the same
key, or existing installs stop getting updates.

Before v0.62.0, `install.sh` used `https://apt.fury.io/neilotoole/` and
`https://yum.fury.io/neilotoole/`. They serve the same packages, and must keep working for those who
haven't run `install.sh` since.

[`pkg-repos.yml`](../.github/workflows/pkg-repos.yml) runs
[`scripts/check-pkg-repos.sh`](../scripts/check-pkg-repos.sh) daily. It checks that the certificate
isn't about to expire, that `pkg.sq.io` serves the same packages and keys as the `fury.io`
addresses, that the metadata is signed with our key, that the newest packages can be downloaded, and
that the newest `.rpm` is signed.
If it fails:

1. Run the script locally, in case the failure was temporary. During a release, the two addresses
   can differ for a moment.
2. Check the CNAME record with `dig pkg.sq.io CNAME`, and the domain's status on the Gemfury
   dashboard.
3. If it can't be fixed soon, change `install.sh` back to the `fury.io` addresses, and
   [replace the released copy](./RELEASING.md#installsh).

Two keys are involved. Gemfury holds the one that signs the repo metadata. The `.rpm` packages are
signed by the release job, with [a key of our own](./RELEASING.md#the-rpm-signing-key). `install.sh`
doesn't tell `dnf` to check that one yet
([#2630](https://github.com/neilotoole/sq/issues/2630)).

If the key for the metadata changed, `apt update` fails for everyone who ran `install.sh` on Debian or
Ubuntu, because they have a copy of the old key. Get Gemfury to sign with the old key again. If
that's not possible, they have to rerun `install.sh`. Don't change `key_fingerprint` in the script
just to make the check pass.

During an outage, `install.sh` fails without changing the repo config, because it tries the address
with a temporary config first. Users who already moved to `pkg.sq.io` keep a working `sq`, and can
use `apt` and `dnf` for other packages. They get no updates of `sq` until `pkg.sq.io` is back, or
until they run an `install.sh` that uses another address.

### `repology`, downstream package versions

Most packages of `sq` are maintained by others, and catch up with a release days to months later.
[`repology.yml`](../.github/workflows/repology.yml) runs
[`scripts/repology-check.sh`](../scripts/repology-check.sh) weekly
([#1559](https://github.com/neilotoole/sq/issues/1559)). It compares `sq`'s
[Repology](https://repology.org/api/v1/project/sq) entry with our releases, using
[`.github/repology.json`](../.github/repology.json), the list of repositories to track.

A tracked package counts as behind once the first release newer than its version is more than
`graceDays` (14) old. The report also flags a tracked repository that stops listing `sq`, and any
listed repository that isn't in the config. Frozen stable branches (`alpine_3_*`,
`nix_stable_*`) are never flagged.

The report goes to the job summary. On master the script also keeps one issue ("Downstream
packages are behind the latest sq release", label `packaging`) in step with it, commenting when a
package is newly flagged, since editing a body notifies no one. Closing the issue or removing a
package from `tracked` doesn't silence it; add it to `ignored` with a reason. A PR or a dispatch
from another branch writes only the summary. Packages being behind doesn't fail the run; only
the check itself breaking does.

Run it locally with `scripts/repology-check.sh` (needs `curl`, `jq` and `gh`). The hermetic
`scripts/repology-check_test.sh` runs in `make lint-script-tests` and the `lint` job.

## Quality, security, supply chain

- **Format** (`format.yml`): `dprint check` and `biome lint` (see the
  [inventory](#workflow-inventory)). The `pre-commit` hook runs `dprint check` on staged files,
  so this workflow is the backstop. It also checks the newest `CHANGELOG.md` section's
  [release notes](#release-notes), so the PR that finalizes a release catches an undefined
  `[#N]` before the tag.
- **CodeQL** (`codeql.yml`, `codeql-site.yml`): results land in the repository's Security tab.
  On a PR, new alerts also show on the PR's changed lines. GitHub finds them by comparing the PR's
  results with its base branch's, so both workflows run on every PR: with one missing, it can't
  tell which alerts are new. Both are advisory, so an alert, or a false positive, doesn't block a merge.
- **Dependency Review** (`dependency-review.yml`): flags vulnerable or license-problematic
  dependency changes on PRs. No advisories are allow-listed.
- **OSV Scanner ignore file** (`site/osv-scanner.toml`): advisories that don't affect the site
  build, each with a reason. OSV Scanner, and OpenSSF Scorecard's Vulnerabilities check, apply the
  file only to the manifests in its own directory, so it covers `site/bun.lock` but not `go.mod`.
  Its entries expire, so they come back for review (see [`site/AGENTS.md`](../site/AGENTS.md)).
- **Dependabot** (`.github/dependabot.yml`): weekly for Go modules (the `sq` module and the
  `tools/*` modules), root Bun packages, `site/` Bun packages, Dockerfiles, and GitHub Actions
  pins. Triage with the [`sq-dependabot`](../.agents/skills/sq-dependabot/) maintainer skill.
- **Release provenance**: see [Signed release files](#signed-release-files) and
  [Docker images](#docker-images).

## Coverage

[`db-scheduled.yml`](../.github/workflows/db-scheduled.yml) calls both coverage workflows in
parallel. Both check out the triggering event's commit and use its SHA for their Codecov uploads.
Codecov merges the reports for the README badge, and both suites use `-coverpkg=./...`.

| Source                    | Flag          | Measures                                                    |
| ------------------------- | ------------- | ----------------------------------------------------------- |
| `coverage.yml`            | `nightly`     | the full suite with no external engine, so their tests skip |
| `db-integration.yml` legs | `db-<engine>` | the full suite against one live engine, per leg             |

To run both suites manually, dispatch `db-scheduled.yml` with `mode=bookends` (the default) or
`mode=all`. The caller queues overlapping runs on the same ref, up to 100 pending, and lets the
active run finish. This moves concurrency control from the standalone coverage suite to the whole
scheduled workflow. The two coverage workflows run as sibling jobs within that group. The Monday
Databricks and BigQuery calls still use their own groups and run without coverage instrumentation.

`carryforward` in [`codecov.yml`](../codecov.yml) remains a fallback for missing flags. The PR
and release calls of `db-integration.yml` run the suite without coverage instrumentation.

`codecov.yml` ignores the generated ANTLR parsers (`drivers/sqlite3/sqlparser/sqlite`,
`libsq/ast/internal/slq`), which would otherwise be a third of all measured lines. Coverage is
never a gate and never runs on PRs.

### What the figure does not see

- **Version-specific code between the bookends.** The nightly DB legs test each engine's oldest
  and newest tag only. A single "added in version X" check is still covered on both sides (see
  `supportsCastAsDouble` in `drivers/mysql/metadata.go`). Code taken only by a middle version is
  measured by the Monday all-versions run, then drops out when the next nightly uploads its
  `db-<engine>` flags to a newer commit.
- **Which way a condition went.** Go coverage counts statements, so
  `return semver.Compare(v, "v8.0.17") >= 0` is covered whichever way it evaluates. Cross-version
  correctness comes from the all-versions runs, not from the coverage figure.
- **Code built only for other platforms.** Coverage runs on Linux, where files such as
  `libsq/core/termz/termz_windows.go` aren't compiled. They are absent from the report rather
  than counted as missed.

## Fuzzing

The `libsq` functions that parse user-supplied strings have Go native fuzz tests (`testing.F`,
[#1537](https://github.com/neilotoole/sq/issues/1537)). `libsq` is meant to be usable as a
library, so these parsers must return a result or an error for any input string, never panic or
hang. Each target checks that, plus the function's own invariants:

| Package                 | Target                       | Checks, beyond no panic                                                                       |
| ----------------------- | ---------------------------- | --------------------------------------------------------------------------------------------- |
| `libsq/ast`             | `FuzzParse`                  | SLQ: an AST or an error; the `Inspector` queries libsq runs on a parsed query                 |
| `libsq/ast`             | `FuzzParseCatalogSchema`     | `catalog.schema` round-trips when re-quoted                                                   |
| `libsq/ast`             | `FuzzJoinQueryArgs`          | joining query args matches re-lexing the whole query for each arg                             |
| `libsq/source/location` | `FuzzParse`                  | no password, token or secret param in `ParseFields` errors, redacted or stripped output       |
| `libsq/source/location` | `FuzzLoc`                    | no password in a `Loc`'s `String`, `Display`, `Short` or `Stripped`                           |
| `libsq/source/location` | `FuzzParsePostgres`          | a Postgres location that pgx accepts is read the same way by `sq`                             |
| `libsq/source/location` | `FuzzParseURL_SQLServer`     | a SQL Server URL that go-mssqldb accepts is read the same way by `sq`                         |
| `libsq/source/location` | `FuzzParseURL_MySQL`         | the same, for MySQL, dburl and go-sql-driver                                                  |
| `libsq/source/location` | `FuzzParseURL_ClickHouse`    | the same, for ClickHouse and clickhouse-go                                                    |
| `libsq/source/location` | `FuzzParseURL_Oracle`        | the same, for Oracle and go-ora                                                               |
| `libsq/source/location` | `FuzzParseURL_NetURL`        | the same, for the URLs of rqlite, Cassandra, Databricks and files, and Go's `net/url`         |
| `libsq/source/location` | `FuzzParseSQLServerKeywords` | the same, for a SQL Server keyword string and go-mssqldb                                      |
| `libsq/source/location` | `FuzzRegisterSecrets`        | no part of a Postgres password in text that quotes the location, once it's scrubbed           |
| `libsq/source/location` | `FuzzRegisterSecrets_URL`    | the same, for SQL Server, MySQL, ClickHouse and Oracle                                        |
| `libsq/source`          | `FuzzHandle`                 | validators agree; specific diagnoses; `ParseTableHandle` output round-trips                   |
| `libsq/source`          | `FuzzSuggestHandle`          | the handle suggested for any location is valid and not taken                                  |
| `libsq/core/secret`     | `FuzzPlaceholders`           | `${scheme:path}` parsers agree; `Escape` round-trips and yields no placeholders               |
| `libsq/core/secret`     | `FuzzExpand`                 | fails exactly on parse errors; a resolved userinfo value survives URL parsing intact          |
| `libsq/core/sqlsplit`   | `FuzzSplitter`               | SQLite scripts: always ends; returns all of the script, in order, except gaps                 |
| `libsq/core/sqlsplit`   | `FuzzSplitter_DuckDB`        | the same, for DuckDB                                                                          |
| `libsq/core/sqlsplit`   | `FuzzSplitter_Postgres`      | the same, for Postgres, with the data of `COPY ... FROM STDIN`                                |
| `libsq/core/sqlsplit`   | `FuzzSplitter_MySQL`         | the same, for MySQL and MariaDB, with `DELIMITER`                                             |
| `libsq/core/sqlsplit`   | `FuzzSplitter_ClickHouse`    | the same, for ClickHouse, with the data of `INSERT ... FORMAT`                                |
| `libsq/core/sqlsplit`   | `FuzzSplitter_Cassandra`     | the same, for Cassandra, with batches                                                         |
| `libsq/core/sqlsplit`   | `FuzzSplitter_Oracle`        | the same, for Oracle, with `/` lines                                                          |
| `libsq/core/sqlsplit`   | `FuzzSplitter_Databricks`    | the same, for Databricks                                                                      |
| `libsq/core/sqlsplit`   | `FuzzSplitter_BigQuery`      | the same, for BigQuery                                                                        |
| `libsq/core/sqlsplit`   | `FuzzSplitter_SQLServer`     | SQL Server scripts, split at `GO` lines: batches come in order, and none can be split further |
| `libsq/core/stringz`    | `FuzzStringLiteral`          | SLQ string literal encoding round-trips                                                       |
| `libsq/core/stringz`    | `FuzzParseBool`              | round-trips                                                                                   |
| `libsq/core/timez`      | `FuzzParseTime`              | round-trips; `ParseDateOrTimestampUTC` agrees with the parser it delegates to                 |
| `libsq/core/datasize`   | `FuzzParseString`            | round-trips; `Opt.Process` accepts exactly what `ParseString` accepts                         |
| `libsq/core/options`    | `FuzzOptProcess`             | `Get` agrees on raw and processed values; processing again changes nothing                    |

Each target sits next to the table test it is seeded from, sharing that test's case table, so
`go test` runs every seed as an ordinary test case on every PR. Only the scheduled **Fuzz**
workflow runs the fuzzing engine: [`scripts/fuzz.sh`](../scripts/fuzz.sh) finds every `Fuzz*`
under `./libsq` with `go test -list` (skipping the vendored go-udiff copy) and runs each for five
minutes. The engine's corpus (`GOCACHE/fuzz`) is cached between runs, even when a target fails,
so each week continues where the last left off. A manual dispatch takes the time per target as an
input; targets run one after another.

`make fuzz` runs the same script locally, one minute per target; `FUZZTIME=10s make fuzz`
shortens it. To fuzz one target:

```sh
go test -run '^$' -fuzz '^FuzzParse$' -fuzztime 2m ./libsq/ast
```

When a target fails, Go writes the input to `<package>/testdata/fuzz/<FuzzName>/`, and the
workflow uploads the new files as the `fuzz-failures` artifact. Copy the file into the same path
in a checkout and `go test` on that package reproduces the failure. Commit the file with the fix:
from then on it runs as a regression case in every `go test`.

To add a target, put the `Fuzz*` function in the package that owns the parser, next to its table
test, and seed it from that table. The script and the workflow pick it up without changes.

## SLQ parse corpus

[`slq-corpus.yml`](../.github/workflows/slq-corpus.yml) regenerates and tests
[`slq_corpus.json`](../libsq/ast/testdata/slq_corpus.json) on `master` every Monday and on manual
dispatch. If it changes, the workflow opens or updates a PR from `chore/regenerate-slq-corpus`.
Review new errors and changes to existing parse results before merging.

Set the `SLQ_CORPUS_PR_TOKEN` Actions secret to a fine-grained personal access token scoped to
`neilotoole/sq` with **Contents: Read and write** and **Pull requests: Read and write**. This token
lets the workflow open the PR and lets the usual PR checks start automatically.

## Site CI

Changes under `jsonschema/` also trigger Site CI. A preview stages the checkout's
collection. Production assembles published revisions from the release tags and reads
development schemas from `origin/master`. Site Links (nightly) runs
`jsonschemer site verify --nightly` to check the live schemas, aliases and revision inventory.
It also checks that both `/jsonschema` and `/jsonschema/` redirect to `/docs/jsonschema/`
with HTTP 302.

Site CI runs the Bun script tests, checks internal links and builds the Hugo site.
It also runs `make lint-shell-site` to check the site's shell scripts. It never deploys.
Production deploys go through GitHub Actions and the Netlify CLI only. Netlify's own git integration
is disabled. Both publish workflows call `site-publish-netlify.yml`. See
[`site/README.md`](../site/README.md) and [`site/AGENTS.md`](../site/AGENTS.md).

## Maintainer guide

### Changing a workflow

- `lint` runs actionlint over every workflow file on every PR that isn't docs-only (see `changes`
  above), which includes any PR that changes a workflow. To run the same check before pushing,
  install it (`brew install actionlint`) and run this from the repo root:

  ```bash
  shellcheck_bin="$(.devcontainer/shellcheck.sh --print-path)"
  actionlint -shellcheck "$shellcheck_bin" -ignore 'unexpected key "queue" for "concurrency" section'
  ```

  `--print-path` installs ShellCheck before actionlint starts its parallel checks.
  Without the `-ignore`, actionlint fails on the `concurrency.queue` keys, which it doesn't
  support yet.
- dprint formats YAML. Run `bunx dprint fmt .github/workflows/<file>` before committing; the
  `pre-commit` hook will otherwise reject it.
- Every workflow sets `permissions: contents: read` at the top level. Grant any other scope on the
  job that needs it, not on the whole workflow. A job-level block replaces the top-level one, so
  list `contents: read` there too if the job checks out the repo or reads it through the API. A job
  that calls a reusable workflow can't pass on more than its own permissions, so if a called job
  needs a new scope, grant it on the calling job as well. Otherwise the run fails when it starts.
- `lint` downloads a pinned actionlint release and checks its SHA-256. Dependabot doesn't track it,
  so bump the version and checksum together in `main.yml`.
- `GORELEASER_VERSION` is set in both `main.yml` and `docker-smoke.yml`. `lint` fails if they
  differ, so bump them together.
- Update the ShellCheck version and archive digests together in
  [`.devcontainer/shellcheck.sh`](../.devcontainer/shellcheck.sh) and update the version in the
  [development guide](./DEVELOPER.md#development-tools).
- [`tools/vacuum/vacuum.sh`](../tools/vacuum/vacuum.sh) downloads the Vacuum version in
  `tools/vacuum/go.mod`. When Dependabot bumps it, update the archive digests in the script, or
  `lint` fails with a checksum mismatch.
- Every action is pinned to a full commit SHA with a version comment, such as
  `actions/checkout@<sha> # v7.0.1`, including GitHub-owned ones. A tag can be moved to other
  code; a commit SHA can't. Dependabot moves the SHA and the comment together. Pin a new action the
  same way: look up the commit with `gh api repos/<owner>/<repo>/commits/<tag> --jq .sha`.
- Dockerfile base images are pinned by tag and digest (`alpine:3.25@sha256:...`). Docker pulls by
  the digest and ignores the tag, so change both together. Use the digest of the multi-platform
  index, from `docker buildx imagetools inspect <image>:<tag>`, not a single-platform one.
  Dependabot's weekly check proposes a new digest when the image behind a tag has been rebuilt, so
  the published image picks up Alpine patch releases through those PRs, not on its own.
- A change to `db-*.yml` (except `db-databricks.yml` and `db-bigquery.yml`, which are not part of
  the container matrix), the matrix scripts or `sakila-db.json` triggers `db-pr.yml` with every
  engine at bookends. A change to `db-databricks.yml` or `db-bigquery.yml` triggers that workflow
  instead. So the PR that changes the machinery is its own smoke test.
- Test a change from a branch with `gh workflow run <file> --ref <branch>`. A new workflow can
  only be dispatched once it is on the default branch.

### Reusable-workflow gotchas, learned the hard way

- In a `workflow_call` workflow, `inputs.<name>` is empty when the same file is run via
  `workflow_dispatch`; read `github.event.inputs.<name>` as a fallback (`db-integration.yml`
  does `inputs.x || github.event.inputs.x`).
- A job output containing a value GitHub has masked as a secret is silently dropped. That is
  why the DSN is looked up at runtime in the `test` job and never passes through the matrix.
- `workflow_dispatch` inputs with a non-empty default cannot express "blank means skip"; the
  per-engine inputs default to `""` for that reason.
- `db-integration.yml`'s `setup` fails on an empty selection rather than skipping, so a caller
  that might select nothing (`db-pr.yml`) must guard the call with an `if`.
- A `uses:` job can carry `if:` and `needs:` but not `steps:`; put logic in a preceding job.
- A called workflow can't have more permissions than the job that calls it. `db-bigquery.yml` needs
  `id-token: write`, so its calling jobs grant it.
- A called workflow sees no repository secrets unless the caller passes them. `db-scheduled.yml`
  passes `CODECOV_TOKEN` explicitly to both `coverage.yml` and `db-integration.yml`.
- `github.event.inputs.<name>` is empty on a cron trigger, so a workflow with two schedules
  tells them apart by matching `github.event.schedule` against the cron string, as
  `db-scheduled.yml` does for its weekly run.

### Secrets inventory

| Secret                                                              | Used by                                                                                                          | For                                                                                                                                                           |
| ------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `GH_PAT`                                                            | `binaries-*`, `publish`                                                                                          | GoReleaser: release and bucket pushes                                                                                                                         |
| `GORELEASER_KEY`                                                    | `binaries-*`, `publish`, `docker-publish`, `docker-publish-full`                                                 | GoReleaser Pro                                                                                                                                                |
| `MACOS_SIGN_P12`, `MACOS_SIGN_PASSWORD`                             | `binaries-darwin`                                                                                                | Apple Developer ID certificate and private key, as a base64 `.p12`, and its password                                                                          |
| `MACOS_NOTARY_KEY`, `MACOS_NOTARY_KEY_ID`, `MACOS_NOTARY_ISSUER_ID` | `binaries-darwin`                                                                                                | App Store Connect team key for notarization, as a base64 `.p8`, and its IDs                                                                                   |
| `FURY_TOKEN`                                                        | `publish`                                                                                                        | Gemfury upload                                                                                                                                                |
| `SQ_RPM_SIGNING_KEY`, `SQ_RPM_SIGNING_PASSPHRASE`                   | `publish`                                                                                                        | The GPG key that signs the `.rpm` packages, and its passphrase. In the `release` environment (see [The .rpm signing key](./RELEASING.md#the-rpm-signing-key)) |
| `AUR_PRIVATE_KEY`                                                   | `publish`                                                                                                        | AUR package push                                                                                                                                              |
| `GITHUB_TOKEN` (built in)                                           | `docker-publish*`, `release-provenance`; as `github.token` in `db-pr.yml`, `repology.yml` and the site workflows | ghcr.io login and pull; release download and attestation; PR file listing; site data fetch; site GitHub card data; Repology tracking issue                    |
| `CODECOV_TOKEN`                                                     | `coverage.yml` and `db-integration.yml`, passed in by `db-scheduled.yml`                                         | Codecov upload                                                                                                                                                |
| `NETLIFY_AUTH_TOKEN`, `NETLIFY_SITE_ID`                             | `site-publish-netlify.yml`                                                                                       | production deploy                                                                                                                                             |
| `SITE_DATA_PUSH_TOKEN`                                              | `site-data-nightly.yml`                                                                                          | push the data commit to master                                                                                                                                |
| `SLQ_CORPUS_PR_TOKEN`                                               | `slq-corpus.yml`                                                                                                 | open and update the [SLQ parse corpus refresh PR](#slq-parse-corpus)                                                                                          |
| `DOCKER_USERNAME`, `DOCKER_PASSWORD`                                | `docker-publish-hub`, `docker-publish-hub-full`                                                                  | Docker Hub login: image push and attestation referrers                                                                                                        |
| `SQ_TEST_SRC__SAKILA_DBX`                                           | `db-databricks.yml`                                                                                              | Databricks workspace location with a scoped access token (see [Databricks](#databricks))                                                                      |

`db-bigquery.yml` has no secret: see [BigQuery](#bigquery).

### Adding a release channel

Add the block to `.goreleaser.yml` (see the existing `scoops:`, `nfpms:`, `gemfury:`, `aurs:`
entries), add any secret to `publish`'s `env:` in `main.yml`, run
`make goreleaser-verify-config`, and add a `test-install.yml` job that installs from the new
channel and checks `sq version`.

## What gates what

Two [rulesets](https://github.com/neilotoole/sq/rules) protect `master`:

- `master` requires one approving review from a code owner (stale reviews dismissed), resolved
  conversations and one status check, `ci-ok`. Other red checks, such as Format or the DB legs,
  don't block a merge: they are a signal to the reviewer, not a lock.
- `master-history` blocks force pushes and deleting the branch. Nobody can bypass it.

[`CODEOWNERS`](../.github/CODEOWNERS) names the code owners. The repo owner owns everything. The
primary maintainer of sq.io is also a code owner of `site/` (except the `.rpm` signing key), so
either of them can approve a PR that changes only `site/`. Any other PR needs the repo owner's
approval. Authors can't approve their own PRs, so the repo owner has to bypass the ruleset to merge
their own changes outside `site/`.

Both can bypass the `master` ruleset, for example to merge their own PR with
`gh pr merge --squash --admin`. This also bypasses `ci-ok`, so check CI first.

- The repo owner, as the only admin, can bypass it on any PR or push.
- The primary site maintainer can bypass it on PRs, but can't push directly to `master`. GitHub
  can't limit a bypass to a path. Use this one only on PRs that change nothing outside `site/`.

Require `ci-ok`, not the jobs it sums up. A required check that never reports blocks the PR, and a
path-filtered workflow such as `DB integration (PR)` never reports on a PR outside its paths.
`ci-ok` reports on every PR because Main Pipeline has no PR path filter; the `changes` job does
the skipping inside the workflow. To gate a PR on another Main Pipeline job, add it to `ci-ok`'s
`needs:`.

On the release path, `publish`, `docker-publish`, and `docker-publish-full` depend on `lint`,
`release-verify`, `release-scripts`, `test-nix`, `test-windows-full`, their respective `binaries-*`
jobs, `db-release`, `db-release-databricks` and `db-release-bigquery`. Each Docker Hub mirror
depends on the GHCR job for its variant. `test-race`, `release-provenance`, the `test-install` jobs
and the site publish gate nothing.

## Troubleshooting

- **`lint` fails on Go import grouping.** Run `make fmt` and commit. Build, vet and golangci-lint
  do not catch this; only the `fmt-go-imports.sh` step does.
- **`test-race` fails with `WARNING: DATA RACE`.** The report shows two stacks: the access that
  raced and the earlier one it conflicts with. Fix the race; don't skip the test (see the flaky-test
  rule in [`AGENTS.md`](../AGENTS.md#flaky-tests)). The failing test is often the victim, not the
  cause: [#1510](https://github.com/neilotoole/sq/issues/1510)'s `getOutputConfig` race surfaced in
  a `drivers/xlsx` test. Reproduce with `make test-race`, or `go test -race -run <Test> ./<pkg>/`.
- **`Format` or the pre-commit hook fails.** Run `bunx dprint fmt` on the file. Do not chase
  markdownlint; dprint is the gate.
- **A DB leg dies with "no space left on device".** Compare the `Check disk space` log, which shows
  both free space and free inodes, with the numbers in
  [The `test` job, step by step](#the-test-job-step-by-step). If the runner started with much less
  room, raise the threshold in that step or add a directory to its `rm` list. If it started with
  about 89 GB and 18.4M inodes free, something in the job now writes far more than before.
- **One DB leg is red and the rest are green.** Rerun that leg alone:
  `gh run rerun <run-id> --failed`. `fail-fast` is off, so the others are not affected.
- **`Wait for DB healthy` fails.** The step prints the pull and start log first. "failed to pull
  or start" or "did not pull and start within ten minutes" means the image never ran: the log
  shows each pull attempt and any `docker run` error. "did not become healthy" or "exited (or
  dead) during startup" means the engine ran but didn't come up, and the step prints the
  container's `docker logs`.
  Oracle can legitimately take over a minute; the health wait allows five.
- **Tests fail against a DB that was healthy.** The `DB container log` step prints the last 300
  lines of the server's log.
- **Image pull is rate-limited.** Images are pulled from `ghcr.io/sakiladb`, which has no
  anonymous rate limit. If a leg is pulling from Docker Hub, the `SAKILADB_REGISTRY` env in
  `db-integration.yml` has been changed.
- **`setup` says `unknown selector`.** A dispatch input has a typo. Valid selectors are listed
  under [The selection grammar](#the-selection-grammar).
