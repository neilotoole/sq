# CI

How sq's continuous integration works, for two readers: contributors who want to know what
runs on their pull request and what a release does, and maintainers who need to change it.
The local development loop (Makefile targets, hooks, the inner loop) is in
[`DEVELOPER.md`](./DEVELOPER.md); the release procedure is in [`RELEASING.md`](./RELEASING.md).

## The 30-second version

- A pull request gets a fast loop: lint, the Go suite with `-short` on Linux and macOS, a
  Windows smoke suite, a formatting gate, and a dependency review. Four to five minutes.
- Every merge to master also runs the suite under the race detector, which is too slow for the
  PR loop.
- Touch a database driver and the PR also runs that engine's integration legs, against the
  newest and oldest supported versions.
- Touch `drivers/`, `libsq/files/`, `libsq/core/ioz/lockfile/`, the shell completion code
  (`cli/complete*`) or `.github/workflows/main.yml` and the PR also runs the full Windows suite,
  about eight minutes. File handling is where Windows-only bugs have slipped past the smoke suite,
  and the smoke suite doesn't run the file-locking tests at all.
- Every night the full suite runs against every SQL engine at both version bookends; every
  week against every supported version.
- A `v*` tag runs everything, including every engine at every version, and only then publishes
  and smoke-tests the installers.

## Workflow inventory

All workflows live in [`.github/workflows/`](../.github/workflows).

| Workflow                    | File                        | Trigger                                                                                                                                                                                                           | Purpose                                                                                                                                                    | Gates                                              |
| --------------------------- | --------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------- |
| Main Pipeline               | `main.yml`                  | PR, push `master`, tag `v*`, nightly 09:17 UTC, dispatch                                                                                                                                                          | Build, test, lint; on tags build, publish and canary the release                                                                                           | `publish`, `docker-publish`, `docker-publish-hub`  |
| Format                      | `format.yml`                | push `master`/`develop` or PR touching formatted file types                                                                                                                                                       | `dprint check`, Biome, CHANGELOG release notes check                                                                                                       | nothing (advisory)                                 |
| Dev Container               | `devcontainer.yml`          | push/PR on `.devcontainer/**`, `Makefile`; weekly; dispatch                                                                                                                                                       | Build the dev container; `make gen`, `lint`, `test-short` in it                                                                                            | nothing                                            |
| Dependency Review           | `dependency-review.yml`     | PR, ignoring `**.md`, `sq.json` and `.github/**`                                                                                                                                                                  | Flags risky dependency changes                                                                                                                             | nothing (advisory)                                 |
| DB integration              | `db-integration.yml`        | `workflow_call`, dispatch                                                                                                                                                                                         | One job per engine:version, `go test ./...` against a live container                                                                                       | callers decide                                     |
| DB integration (scheduled)  | `db-scheduled.yml`          | 04:00 UTC daily except Monday, Mon 05:00 UTC, dispatch                                                                                                                                                            | Every engine at bookends nightly, every version weekly, with coverage                                                                                      | nothing                                            |
| DB integration (PR)         | `db-pr.yml`                 | PR touching `drivers/**` or the DB machinery                                                                                                                                                                      | That engine's bookends, or every engine's for machinery changes                                                                                            | nothing (advisory)                                 |
| DB integration (Databricks) | `db-databricks.yml`         | PR touching `drivers/databricks/**`, the DB machinery, `go.mod`/`go.sum` or the fixture's dependencies; nightly 04:30 UTC except Monday; `workflow_call` from the Monday 05:00 UTC run and release tags; dispatch | Builds a per-run Sakila catalog in a hosted Databricks workspace; runs the driver and the shared suites (`./drivers/databricks/... ./libsq/... ./cli/...`) | release (as `db-release-databricks`); else nothing |
| Coverage                    | `coverage.yml`              | nightly 09:37 UTC, dispatch                                                                                                                                                                                       | Full suite with coverage, uploaded to Codecov                                                                                                              | nothing                                            |
| Fuzz                        | `fuzz.yml`                  | Sun 02:41 UTC, dispatch                                                                                                                                                                                           | Runs each `libsq` fuzz target; see [Fuzzing](#fuzzing)                                                                                                     | nothing                                            |
| CodeQL                      | `codeql.yml`                | tag `v*`, nightly 10:36 UTC, dispatch                                                                                                                                                                             | Go security analysis                                                                                                                                       | nothing                                            |
| CodeQL site                 | `codeql-site.yml`           | push/PR on `site/**`, Fri 11:00 UTC                                                                                                                                                                               | JavaScript security analysis for the site                                                                                                                  | nothing                                            |
| Test Install                | `test-install.yml`          | `workflow_call`, dispatch                                                                                                                                                                                         | Installs the published release on eight platforms (eleven legs)                                                                                            | nothing (post-publish canary)                      |
| Test install.sh             | `test-install-sh.yml`       | push/PR on `install.sh` or its test, Wed 08:41 UTC, dispatch                                                                                                                                                      | Runs the checked-out `install.sh` in containers, one job per case                                                                                          | nothing                                            |
| Repology check              | `repology.yml`              | PR on its script or config, Thu 08:53 UTC, dispatch                                                                                                                                                               | Reports downstream packages behind the latest release                                                                                                      | nothing                                            |
| Site CI                     | `site-ci.yml`               | push/PR on `site/**`                                                                                                                                                                                              | Lint and build the site (`make ci`)                                                                                                                        | nothing                                            |
| Site Publish (dispatch)     | `site-publish-dispatch.yml` | dispatch, type `DEPLOY`                                                                                                                                                                                           | Manual production publish                                                                                                                                  | n/a                                                |
| Site Publish (release)      | `site-publish-release.yml`  | stable release published                                                                                                                                                                                          | Auto-publish sq.io                                                                                                                                         | n/a                                                |
| Site Publish to Netlify     | `site-publish-netlify.yml`  | `workflow_call`                                                                                                                                                                                                   | Shared build, upload, post-deploy smoke                                                                                                                    | n/a                                                |
| Site data (nightly)         | `site-data-nightly.yml`     | daily 07:00 UTC, dispatch                                                                                                                                                                                         | Refresh `site/data/github.toml`                                                                                                                            | n/a                                                |
| Site Links (nightly)        | `site-links-nightly.yml`    | daily 07:15 UTC, dispatch                                                                                                                                                                                         | External link crawl                                                                                                                                        | n/a                                                |

"Gates" means a `needs:` edge that stops a later job. Master has no required status checks (see
[What gates what](#what-gates-what)), so on a PR every workflow is advisory in the strict sense;
"gates" in this table is about the release path.

## What runs when

### On a pull request

```mermaid
flowchart TD
  PR[pull_request] --> main["Main Pipeline<br/>lint · test-nix ×2 (-short) · test-windows-smoke"]
  PR -->|"drivers/**, libsq/files/**, libsq/core/ioz/lockfile/**, cli/complete* or main.yml"| twf["Main Pipeline<br/>test-windows-full"]
  PR --> dep[Dependency Review]
  PR -->|formatted file types| fmt[Format]
  PR -->|"drivers/** or DB machinery"| dbpr["DB integration (PR)<br/>select → db-integration"]
  PR -->|".devcontainer/** or Makefile"| dc[Dev Container]
  PR -->|"site/**"| site[Site CI]
  PR -->|"site/**"| cqs[CodeQL site]
  PR -->|"install.sh or its test"| tis[Test install.sh]
  PR -->|"Repology check or its config"| rep["Repology check<br/>report only"]
```

Main Pipeline skips PRs that touch only `**.md`, `sq.json` or `site/**`: a docs edit does not
need a Go build, and `sq.json` is the Scoop manifest, which the release itself updates. Those
PRs are not unchecked, though. Format runs on every Markdown, Go, JSON, YAML, TOML, SCSS, CSS
and JS change, precisely so that doc-only and site-only changes still meet a formatting gate, and
`site/**` changes get Site CI and CodeQL site. Dependency Review ignores `.github/**` as well,
so a workflow-only PR skips it.

Pushing again to the same PR cancels the in-flight Main Pipeline run: its `concurrency` group is
keyed on workflow, event and ref, with `cancel-in-progress` evaluated to true for anything that
is neither `master` nor a `v*` tag. Master merges and release tags therefore always run to
completion. On master the group is keyed on the commit instead of the ref. A group holds one
running and one pending run, and a newer run replaces the pending one even without
`cancel-in-progress`, so with one group for master, a burst of merges skipped a commit. `db-pr.yml` cancels superseded runs too, unconditionally, since it only ever runs on
a pull request.

`db-pr.yml` computes its selection from the PR's changed files (see
[DB integration](#db-integration)) rather than from a hand-maintained path list: the engine names
come from the keys of `.github/sakila-db.json`, which are the `drivers/<engine>/` directory
names, except where an entry's `driver` field names another driver's directory (`mariadb` has
`"driver": "mysql"`, so a `drivers/mysql/` change selects both `mysql` and `mariadb`). A PR
touching only an embedded driver such as `drivers/duckdb/` matches the `drivers/**` trigger, selects no external engine, and then skips the run job, which is why an embedded-only
change shows the workflow as green with nothing under it. Selection is computed over the PR's
whole diff against its base, the same set GitHub's `paths:` filter uses, so every push to a PR
that touches a driver re-runs that driver's legs; `cancel-in-progress` keeps only the newest run
alive.

### On merge to master

Main Pipeline runs the same fast loop it runs on a PR (lint, `test-nix` with `-short` on Linux
and macOS, `test-windows-smoke`), but without cancel-on-push: every commit that lands on master
is tested to completion. It also runs `test-race`, which PRs skip (see
[Main Pipeline](#main-pipeline)).

Format, Site CI, CodeQL site and Test install.sh run if their paths changed. Nothing else runs
on a master merge: no DB integration, no coverage, no CodeQL for Go. Master relies on the nightly
schedule for everything expensive, which is a deliberate trade of "known good within a day" for a
merge queue that stays minutes rather than tens of minutes long.

### Nightly and weekly

All times UTC.

| Time                      | Workflow                    | What                                                                              |
| ------------------------- | --------------------------- | --------------------------------------------------------------------------------- |
| 02:41 Sunday              | Fuzz                        | each `libsq` fuzz target for five minutes                                         |
| 04:00 daily except Monday | DB integration (scheduled)  | every engine at bookends, with coverage to Codecov                                |
| 04:30 daily except Monday | DB integration (Databricks) | the Databricks tests against the hosted workspace (see [Databricks](#databricks)) |
| 05:00 Monday              | DB integration (scheduled)  | every engine at every version, with coverage; also calls the Databricks workflow  |
| 06:23 Tuesday             | Dev Container               | build image; run gen, lint, `-short` tests                                        |
| 07:00 daily               | Site data (nightly)         | refresh `site/data/github.toml`, commit if changed                                |
| 07:15 daily               | Site Links (nightly)        | lychee external link crawl                                                        |
| 08:41 Wednesday           | Test install.sh             | every `install.sh` case, against the package repos as they are now                |
| 08:53 Thursday            | Repology check              | downstream packages behind the latest release; updates the tracking issue         |
| 09:17 daily               | Main Pipeline               | full suite (no `-short`) on Linux, macOS, Windows; also with `-race` on Linux     |
| 09:37 daily               | Coverage                    | full suite with coverage to Codecov                                               |
| 10:36 daily               | CodeQL                      | Go analysis                                                                       |
| 11:00 Friday              | CodeQL site                 | JavaScript analysis                                                               |

The nightly skips Monday, because the weekly run an hour later is a superset of it (the same
legs plus every intermediate version). The Monday 05:00 run is the same workflow; `db-scheduled.yml` distinguishes
them by matching `github.event.schedule` against the weekly cron string, because
`github.event.inputs.mode` is empty on a cron trigger.

### On a release tag

```mermaid
flowchart LR
  tag["push tag v*"] --> lint & tnix[test-nix full] & twin[test-windows-full] & bdar[binaries-darwin] & bamd[binaries-linux-amd64] & barm[binaries-linux-arm64] & bwin[binaries-windows] & dbr["db-release<br/>every engine × every version"] & dbd["db-release-databricks"]
  lint & tnix & twin & bdar & bamd & barm & bwin & dbr & dbd --> publish
  lint & tnix & twin & bamd & barm & dbr & dbd --> docker[docker-publish]
  publish --> ti[test-install]
  docker --> hub[docker-publish-hub]
  docker --> tidg[test-install-docker-ghcr]
  hub --> tidh[test-install-docker-hub]
  publish -. GitHub release published .-> sp["Site Publish (release)"]
  tag --> cq[CodeQL]
```

`publish` cuts the GitHub release with GoReleaser, its body generated from `CHANGELOG.md`, and
pushes to every channel: archives and
checksums, the Scoop bucket, the nfpm packages, Gemfury and the AUR (see
[Release](#release)).

`docker-publish` is a sibling of `publish`, not downstream of it, so the image ships with the
release rather than being withheld by an unrelated install-test failure. It shares most of
`publish`'s gates, minus the darwin and windows binary builds, which it does not consume.

`docker-publish-hub` runs after `docker-publish` and copies the exact image it pushed to Docker
Hub, so a Docker Hub failure leaves the ghcr.io image published and verified.

`test-install` runs after `publish`, `test-install-docker-ghcr` after `docker-publish`, and
`test-install-docker-hub` after `docker-publish-hub`, so each runs once the artifacts it checks
are published, whether or not the other publish jobs have finished. None gates anything: what it
checks is already live, so a failure means users are already affected. They are three calls of
the same `test-install.yml`, split so that a Docker failure can't skip the package checks
([#1439](https://github.com/neilotoole/sq/issues/1439)).
Treat a red `test-install` or `test-install-docker-*` job as an incident to fix forward, not
as a release that can be held back.

The site auto-publishes on the `release: published` event, but only for stable releases: the job
in `site-publish-release.yml` requires a `v`-prefixed tag name and rejects prereleases and
drafts. CodeQL for Go also runs on the tag, as part of release validation.

### Manual dispatch

| Workflow                       | Inputs                                                       | Use it to                                                                              |
| ------------------------------ | ------------------------------------------------------------ | -------------------------------------------------------------------------------------- |
| Main Pipeline                  | none                                                         | run the full suite against a branch                                                    |
| DB integration (scheduled)     | `mode: bookends \| all`                                      | every engine, at bookends or every version                                             |
| DB integration                 | one input per engine, comma-separated selectors; blank skips | specific engines and versions, e.g. `postgres=all`, or `postgres=10 mysql=8 rqlite=10` |
| Coverage, CodeQL, Test Install | none                                                         | on demand                                                                              |
| Test install.sh                | none                                                         | test a branch's `install.sh`                                                           |
| Repology check                 | none                                                         | check downstream packages, e.g. a few days after a release                             |
| Site Publish (dispatch)        | `confirm: DEPLOY`, optional message                          | publish sq.io from a branch or tag before a release                                    |
| Site data, Site Links          | none                                                         | on demand                                                                              |

Dispatch from the Actions tab or `gh workflow run <file> --ref <branch> -f key=value`. Note that
every job in `test-install.yml` carries `if: startsWith(github.ref, 'refs/tags/v')`, so dispatch
it against a release tag; against a branch it starts and skips every job.

## Main Pipeline

[`main.yml`](../.github/workflows/main.yml) is the core Go workflow.

- `test-nix`: `go build` then `go test` on `ubuntu-24.04` and `macos-15`. `FULL_RUN` is true on
  schedule, on `v*` tags and on dispatch; otherwise the run passes `-short`, which skips tests
  marked with `tu.SkipShort` (large-fixture ingest and other slow tests). Tests against the
  external engines are gated by `testh.Helper.Source`, which skips them under `-short`, and also
  whenever the engine's `SQ_TEST_SRC__*` envar is unset. `test-nix` sets no such envar, so the
  external engines only run in the [DB integration](#db-integration) workflow.
  Output goes through `tparse` for a sorted summary. The `macos-15` leg also checks the minimum
  macOS version pin (see [Minimum macOS version](#minimum-macos-version)).
  - `SQ_TEST_NETWORK` is set on the nightly leg only. HTTP test fixtures are otherwise served from
    a local test server (`testh/fixtsrv`), so the suite makes no external fixture fetches. The one
    test that deliberately uses a real remote host, `TestDownloader_liveNetwork`, skips via
    `tu.SkipNoNetwork` unless that envar is true. It is deliberately narrower than `FULL_RUN`:
    release tags run the full suite, and a flaky external fetch must not be able to block a
    release.
- `test-race`: the Go suite under the race detector (`go test -race`), on `ubuntu-24.04` only.
  A racy test usually passes, so without this job races such as #1510 and #1514 went unreported
  until someone ran `-race` by hand. It runs on master merges, the nightly, tags and dispatch,
  but not on PRs: with `-short` it took 6m40s, against 2m38s for the Linux `test-nix` leg and
  4m24s for macOS (measured on #1516), so it would add about two minutes to every PR. Running
  it on every master merge still ties a race to one commit. To run it on a branch, dispatch the
  workflow (`gh workflow run main.yml --ref <branch>`, which runs the full suite) or run
  `make test-race` locally. Same `FULL_RUN` rule as `test-nix`: `-short` on master merges, the
  full suite nightly, on tags and on dispatch. It passes `-count=1`, because setup-go restores
  the build cache, which holds test results, and a cached pass would skip the run. The race
  detector fails a test that races even if its assertions pass, and the `Test output` step
  counts the `WARNING: DATA RACE` reports. It doesn't gate `publish`: a race found at release
  time is fixed forward. It runs only the in-repo engines; the external SQL engines' tests in
  [DB integration](#db-integration) don't use `-race`.
- `test-windows-smoke`: PRs and master merges only. Builds everything (catching CGO/SQLite
  breakage) and runs `./test/smoke/...`. Compiling everything is half the point: it catches
  CGO/SQLite breakage cheaply, while the focused smoke suite keeps the dev loop fast.
- `test-windows-full`: the full Windows suite on schedule, tags and dispatch. It gates
  `publish`. It also runs on a PR that touches `drivers/`, `libsq/files/`,
  `libsq/core/ioz/lockfile/`, the shell completion code (`cli/complete*`) or `main.yml` itself,
  without `-short`, which on Windows saves only about 5% of the test time. The smoke suite
  missed a Windows-only bug in file type detection (#1434), caught only by the nightly, and shell
  completion of file paths depends on the path separator (#372). The `changes` job makes that
  call. It runs on every event, because a skipped job anywhere in `publish`'s needs chain would
  skip `publish` too.
- `lint`: actionlint over the workflow files, shellcheck over `install.sh` and its test
  (`scripts/test-install-sh.sh`), `scripts/fmt-go-imports.sh`, `scripts/check-darwin-minos.sh`, the
  four DB-matrix scripts, the two release notes scripts and the Repology check script, the
  hermetic tests of those scripts, the Go import-grouping check (`scripts/fmt-go-imports.sh`,
  changed files only on a PR, the whole module otherwise), and golangci-lint. Import grouping is
  enforced here because build, vet and golangci-lint do not catch it; run `make fmt` before pushing.
  On a `v*` tag, `lint` first generates the release notes (see [Release notes](#release-notes)), so
  a bad CHANGELOG section fails within seconds, before `db-release` starts.
- `binaries-*`: four per-platform GoReleaser builds on `v*` tags, each with its own config
  (`.goreleaser-darwin.yml`, `-linux-amd64`, `-linux-arm64`, `-windows`), uploaded as
  artifacts. `binaries-darwin` also runs `scripts/check-darwin-minos.sh` on its output (see
  [Minimum macOS version](#minimum-macos-version)).
- `db-release`, `db-release-databricks`, `publish`, `docker-publish`, `docker-publish-hub`,
  `test-install`, `test-install-docker-ghcr`, `test-install-docker-hub`: see
  [Release](#release).

Pinned tool versions live in the `env:` block at the top of the file (`GORELEASER_VERSION`,
`GOLANGCI_LINT_VERSION`, `TPARSE_VERSION`) and `BUILD_TAGS` is the SQLite feature set the file's
`go build` and `go test` steps use. The `binaries-*` jobs take their tags from the per-platform
GoReleaser configs instead. `coverage.yml`, `db-integration.yml` and `fuzz.yml` each set their own
`BUILD_TAGS`. All four workflows must have the same SQLite tags as `BUILD_TAGS` in the `Makefile`,
the build `tags` in the four per-platform GoReleaser configs, and the `go install` line in
`README.md` and the install docs, so that SQLite behaves the same in local builds, CI and releases.

## DB integration

SQL drivers are tested against real databases from the
[`sakiladb`](https://github.com/sakiladb) images. The design is recorded in #1133.

### Topology: one engine per job

Every job starts exactly one engine as a service container and runs `go test ./...` against
it. SQLite and DuckDB are embedded, so every job also has two live embedded sources, which is
how cross-source coverage works: each leg runs {embedded} × {engine} in both directions
(`sakila.CrossSourceDests`). No job ever runs two server engines at once; the tests that used
to need that were rewritten onto embedded handles (#964, #1143).

Why not all engines in one job: a single leg already deletes about 20 GB of preinstalled
toolchains to avoid running out of disk, one runner cannot host seven servers plus a parallel
`go test ./...`, and a shared job loses the ability to name which engine failed. The price is
that the engine-independent part of the suite runs once per leg, which on the runs measured so
far works out at roughly 4x the aggregate compute of one shared job. Wall clock, not aggregate
compute, is what anyone waits on.

```mermaid
flowchart LR
  subgraph dbi["db-integration.yml"]
    setup["setup<br/>build-db-matrix.sh → dedup-db-matrix.sh"] --> test["test (matrix)<br/>one job per engine:tag<br/>service container → wait healthy → go test ./..."]
  end
  sched["db-scheduled.yml<br/>cron or dispatch"] -->|selection| dbi
  pr["db-pr.yml<br/>select job"] -->|selection| dbi
  rel["main.yml<br/>db-release"] -->|selection| dbi
  disp["db-integration.yml<br/>dispatch inputs"] --> dbi
```

### `sakila-db.json` is the source of truth

[`.github/sakila-db.json`](../.github/sakila-db.json) maps each engine to its port, the
`SQ_TEST_SRC__*` envar the test harness reads, the DSN, and the supported `tags`, newest
first. The engine keys are the `drivers/<engine>/` directory names, and `db-pr.yml` depends on
that. An engine served by another engine's driver names that driver's directory in a `driver`
field: `mariadb` is served by `drivers/mysql/`. `port` is the host port the DSN uses. An entry
whose image listens on another port sets it as `container_port`: `mariadb` publishes its 3306 on
3307, so that it can run alongside `mysql` locally. `latest` is a floating tag and is never
listed. The hermetic test `scripts/build-db-matrix_test.sh` fails if `tags` is not newest-first,
if two engines share a port or an envar, or if an entry's driver directory doesn't exist.

To add a version: add the tag to `tags` in the right position. To add an engine: add an entry
and publish a `sakiladb/<engine>` image with a `HEALTHCHECK`. Name the driver directory
`drivers/<engine>/`, or, for an engine served by an existing driver, set `driver` to that
driver's directory name. The scheduled, PR and release paths pick the new engine up automatically
through the `*` expansion; to be able to dispatch it on its own, also add a matching per-engine
`workflow_dispatch` input (and its `INPUT_*` wiring in the `setup` step) to
`db-integration.yml`.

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
`["latest"]`. Any other word fails the `setup` job with
`unknown selector "<word>" for engine <engine>`. Resolution is in
[`scripts/build-db-matrix.sh`](../scripts/build-db-matrix.sh), which also drops exact-string
duplicate tags (first occurrence wins), which is why `bookends` on a single-tag engine is one
leg, not two; then [`scripts/dedup-db-matrix.sh`](../scripts/dedup-db-matrix.sh) drops entries
whose image digest matches an earlier one.

Only `latest` names a floating image, and no scheduled or PR selection uses it. Every other
selector resolves to a tag listed in `sakila-db.json`, so a run doesn't change when sakiladb
publishes a new release under `:latest`. A new release is tested once its tag is added to
`tags`, or by dispatching it by name or as `latest` beforehand.
Dedup is best-effort: if a digest cannot be resolved the entry is kept.

### Scenarios

| Scenario     | Trigger                                        | Selection                   | Legs           |
| ------------ | ---------------------------------------------- | --------------------------- | -------------- |
| Nightly      | 04:00 UTC, not Monday                          | `{"*":["bookends"]}`        | 13             |
| Weekly       | Monday 05:00 UTC                               | `{"*":["all"]}`             | 27             |
| Release      | tag `v*`, gates `publish` and `docker-publish` | `{"*":["all"]}`             | 27             |
| Driver PR    | paths `drivers/<engine>/**`                    | `{"<engine>":["bookends"]}` | 1-2 per engine |
| Machinery PR | DB workflows, matrix scripts, `sakila-db.json` | `{"*":["bookends"]}`        | 13             |
| Ad hoc       | dispatch                                       | as given                    |                |

A driver PR selects every engine that the driver serves: a `drivers/mysql/` change selects
`{"mariadb":["bookends"],"mysql":["bookends"]}`, four legs. Thirteen bookend legs, not
fourteen, because rqlite has one tag. Legs run
in parallel with `fail-fast` off, so the wall clock of a thirteen-leg or twenty-seven-leg run is the
slowest leg plus queueing: about 6 to 8 minutes per leg in practice, most of it setup rather
than tests. The disk cleanup alone costs 55 to 108 seconds, and the largest images (Oracle, SQL
Server) add a multi-minute pull before the first test runs.

### The `test` job, step by step

After checkout and Go setup:

1. `Free disk space`: removes preinstalled toolchains (Android, CodeQL, .NET, GHC, Swift) to
   reclaim inodes and about 20 GB. 55 to 108 seconds on average.
2. `Wait for DB healthy`: polls the service container's Docker healthcheck for up to five
   minutes (60 attempts, 5 seconds apart). Every `sakiladb` image declares one; an image without
   a `HEALTHCHECK` is not waited on. On timeout the step prints the last 100 lines of
   `docker logs` and fails.
3. `Build`, then `Integration tests`: exports the engine's `SQ_TEST_SRC__*` envar from the DSN
   in `sakila-db.json` (looked up at runtime so the credential never travels through job
   outputs, where GitHub's secret masking would drop it) and runs
   `go test -timeout 25m ./...`. Every other engine's envar is unset, so their tests skip via
   `testh.Helper.Source`. The embedded sources need no envar, so the whole SQLite and DuckDB
   suite runs in every leg. When the caller sets the `coverage` input, the run adds
   `-coverpkg=./... -coverprofile=coverage.out`.
4. `Upload coverage to Codecov`: only with the `coverage` input, which only `db-scheduled.yml`
   sets. Uploads the leg's profile with flag `db-<engine>` (see [Coverage](#coverage)).

## Databricks

Databricks is hosted only: there is no `sakiladb/databricks` image, so it is not part of the
container matrix above. [`db-databricks.yml`](../.github/workflows/db-databricks.yml) tests it
against a real workspace instead, using the fixture in
[`drivers/databricks/dbxfixture`](../drivers/databricks/dbxfixture). See
[SAKILA.md](./SAKILA.md#databricks) for how the fixture builds Sakila.

- **Triggers:** nightly at 04:30 UTC except Monday, manual dispatch, and PRs touching
  `drivers/databricks/**`, `go.mod`, `go.sum`, any `db-*.yml` workflow, `.github/sakila-db.json`,
  the `db-matrix` scripts, or the fixture's dependencies that only this workflow runs live
  (`libsq/core/ioz/lockfile/**`, `testh/sakila/**`). It is also a reusable workflow:
  `db-scheduled.yml`'s Monday 05:00 run calls it, and so does `main.yml`'s
  `db-release-databricks` job on a release tag. Its own nightly cron skips Monday, so Monday runs
  once. Fork PRs and Dependabot PRs get no Actions secrets, so the job's `if` skips them
  (Dependabot by the PR's author, so a maintainer re-running one still skips). A new workflow can
  only be dispatched once it is on the default branch.
- **Concurrency:** one run per ref (group `db-databricks-<ref>`). A newer push to a PR cancels the
  running PR run, whose drop step still runs; other events wait for the running one.
- **Per-run catalog:** each run builds a private Sakila copy, catalog
  `sq_test_run_gh<run_id>_<run_attempt>` with schema `sakila`, then drops it in a step that
  runs whatever happened before it, once the secret check has passed (a rejected secret is never
  sent). A failed drop is a warning, not a failure: the next run's sweep removes any
  `sq_test_run_*` catalog older than its age threshold.
- **Steps:** mask the bare access token (`::add-mask::`), build the `dbxfixture` command,
  `check-env --ci` (fails on an empty, malformed or query-bearing secret, or one whose token is
  not exactly the masked text), sweep, test, drop.
  A failed sweep, like a failed drop, is a warning, so it never blocks the tests. Each step has its
  own timeout, and the job's (40 minutes) exceeds their sum, so a slow step
  cannot pre-empt the drop. The test step's `go test -timeout` (12 minutes) is about twice the
  first CI run's test time; the step's own timeout (15 minutes) also covers compiling.
- **Coverage:** `go test -json` runs `./drivers/databricks/...`, `./libsq/...` and `./cli/...`,
  so the shared Sakila suites exercise `@sakila_dbx` like every other engine. Every other
  `SQ_TEST_SRC__*` source is unset in this job. A parent test passes when all of its children
  skip, so a green run alone does not show that anything ran against Databricks.
  [`scripts/assert-go-test-leaves.sh`](../scripts/assert-go-test-leaves.sh) reads the JSON and
  fails unless named leaf tests report `pass`: `drivers/databricks:TestDriverSmoke`, a live SLQ
  join with `@sakila_dbx` as origin and destination (`cli`),
  `libsq/driver:TestGrip_SourceMetadata/@sakila_dbx`, `cli:TestCmdTblCopy/@sakila_dbx`, and an
  `--insert` from `@sakila_dbx` into `@sakila_dbx` (`cli`). It prints only test names and
  actions, never test output, since that can contain secrets.
- **Release gate:** `db-release-databricks` in `main.yml` runs on a `v*` tag and joins `db-release`
  in the `needs` of `publish` and `docker-publish`, so a broken Databricks driver holds a release.
- **Secret:** `SQ_TEST_SRC__SAKILA_DBX`, sq's `databricks://` location
  (`databricks://token:<PAT>@<host>:443/sql/1.0/warehouses/<id>`) with no query string, since the
  workflow appends `?catalog=`. The token is a personal access token scoped to `sql` and
  `unity-catalog` only, with auto-scoping off, so it cannot create tokens, run jobs or call the
  Secrets API.
- **Accepted risk:** scopes limit APIs, not data. Through SQL the token can read and write
  anything its owner can, including the values of any secret scope its owner can read (SQL's
  `secret()` function). The workspace holds only test data, so a leaked token exposes nothing
  beyond Sakila and the test catalogs.

## Release

The procedure (CHANGELOG, tag, push) is in [`RELEASING.md`](./RELEASING.md). This is what the
tag triggers.

### Why six GoReleaser configs

Each platform builds on its own runner (`macos-15` for darwin, `windows-2022` for windows,
`ubuntu-24.04` for linux, with a cross-compiler installed for arm64), using a per-platform
config that does nothing but build the CGO binary with sq's SQLite tags and emit it as a bare
`binary` archive. `publish` downloads all four artifact sets and runs `.goreleaser.yml`, whose
`builder: prebuilt` picks those binaries up rather than rebuilding them, then produces the
archives, checksums, packages and channel pushes. `docker-publish` runs
`.goreleaser-docker.yml` (`dockers_v2`) against the two linux artifact sets. GoReleaser Pro is used
(`GORELEASER_KEY`). `make goreleaser-verify-config` validates the umbrella config, the four
per-platform configs and the docker config locally.

The release itself is `draft: false`, `prerelease: auto`. sq doesn't cut prerelease tags, and CI
is not set up for them (see [No prereleases](./RELEASING.md#no-prereleases)).

### Release notes

[`CHANGELOG.md`](../CHANGELOG.md) is written by hand before the tag, per
[`RELEASING.md`](./RELEASING.md), and the GitHub release body is generated from it.
[`scripts/release-notes.sh`](../scripts/release-notes.sh) takes the tag's section without its
heading, joins each paragraph's wrapped lines (GitHub renders a single newline in a release body
as a line break), and appends the link definitions the section uses, so `[#N]` references
resolve. `publish` passes the result to `goreleaser release --release-notes`. GoReleaser's own
changelog stays unconfigured rather than `disable: true`, which would make it ignore
`--release-notes` too.

The script fails if the tag has no section or the section
references an undefined `[#N]`. It runs in three places: `format.yml` on any Markdown change,
`lint` on the tag, and `publish`. `scripts/release-notes_test.sh` checks it against the
published v0.56.0 and v0.55.0 release bodies.

### Minimum macOS version

The darwin binaries are built with cgo, so clang does the final link, and clang records the build
machine's macOS version as the binary's minimum (`minos` in `otool -l`) unless told otherwise.
`.goreleaser-darwin.yml` pins it to Go's own minimum (13.0 as of Go 1.27) with
`-mmacosx-version-min` in `CGO_CFLAGS`, `CGO_CXXFLAGS` and `CGO_LDFLAGS`. It uses those rather
than the `MACOSX_DEPLOYMENT_TARGET` envar because the cgo flags are part of the Go build cache key:
with the envar, a warm cache reuses C objects compiled for the runner's version.

The binary's `minos` only reflects the final link, not what each object was compiled for, so
`CGO_LDFLAGS` also carries `-Wl,-fatal_warnings`. An object compiled for a newer macOS than 13.0
(a dropped `CGO_CFLAGS` pin, or a prebuilt library such as DuckDB's) makes ld warn, and the
warning fails the build. `-Wl,-no_warn_duplicate_libraries` silences the one harmless warning the
build emits today (a duplicate `-lm`). A future Xcode that adds some other linker warning will also
fail the release build, and the fix is to silence that warning specifically.

`scripts/check-darwin-minos.sh` reads Go's minimum from a pure Go probe binary (Go's own linker
writes it) and checks against it in two places:

- On every run, the `macos-15` leg of `test-nix` ends by running it with
  `--config .goreleaser-darwin.yml`, which checks the config without building `sq`: each of the
  three envars must be assigned exactly once in the file, as a plain env list entry carrying the
  pin (a flag in a comment doesn't count, and a second assignment such as a top-level `env` plus a
  build-level override fails), and `CGO_LDFLAGS` must carry `-Wl,-fatal_warnings`. A Go upgrade
  that raises Go's minimum fails its own PR until the pins are raised to match.
- On a release tag, `binaries-darwin` runs it on the built binaries (every architecture slice), so
  a runner image bump or a config change can't alter the declared minimum silently.

GitHub-hosted runners only go back to `macos-15`, so CI checks the declared minimum but does not
run `sq` on older macOS versions.

### Channels

| Channel                                                                                                                                     | Config                       | Job                                    | Secret                                                                      |
| ------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------- | -------------------------------------- | --------------------------------------------------------------------------- |
| GitHub release with archives and checksums                                                                                                  | `.goreleaser.yml` `release:` | `publish`                              | `GH_PAT`                                                                    |
| Scoop bucket (`neilotoole/sq`), deprecated ([#1446](https://github.com/neilotoole/sq/issues/1446))                                          | `.goreleaser.yml` `scoops:`  | `publish`                              | `GH_PAT`                                                                    |
| apk, deb, rpm, termux.deb, archlinux packages                                                                                               | `.goreleaser.yml` `nfpms:`   | `publish`                              |                                                                             |
| Gemfury (deb and rpm)                                                                                                                       | `.goreleaser.yml` `gemfury:` | `publish`                              | `FURY_TOKEN`                                                                |
| AUR (`sq-bin`)                                                                                                                              | `.goreleaser.yml` `aurs:`    | `publish`                              | `AUR_PRIVATE_KEY`                                                           |
| `ghcr.io/neilotoole/sq` and `docker.io/neilotoole/sq` (linux/amd64 and linux/arm64 image index, cosign-signed, SLSA provenance + SPDX SBOM) | `.goreleaser-docker.yml`     | `docker-publish`, `docker-publish-hub` | `GITHUB_TOKEN` (ghcr.io); `DOCKER_USERNAME`, `DOCKER_PASSWORD` (Docker Hub) |

The image is published by two jobs, each serialized by its own global concurrency group
(`docker-publish-ghcr`, `docker-publish-hub`), so overlapping releases write to a registry one at
a time.

`docker-publish` builds the image with GoReleaser's `dockers_v2`: one multi-platform
`buildx build --push` of `linux/amd64` and `linux/arm64` to `ghcr.io/neilotoole/sq:<tag>`, with no
per-architecture tags. The pushed index holds exactly those two platform manifests (no buildx
attestation manifests). The job then signs the index with keyless cosign (which is why it needs
`id-token: write`), attests SLSA build provenance and an SPDX SBOM against its digest, and
re-reads them with `gh attestation verify` and `cosign verify`. Each attestation is pushed to the
registry as an OCI referrer and recorded in this repo's GitHub attestation store, which is why the
job needs `attestations: write`. Only then does it promote `latest`. This job holds no Docker Hub
credentials.

`docker-publish-hub` is the only job with the Docker Hub secrets. It does not build: it copies
the ghcr.io image by digest to `docker.io/neilotoole/sq:<tag>`, so both registries serve the same
index digest, then signs, attests, verifies and promotes `latest` there the same way. It attests
the SBOM file that `docker-publish` generated, passed between the jobs by artifact ID.

All registry reads and writes go through
[`scripts/docker-publish.sh`](../scripts/docker-publish.sh), which fails closed:

- A lookup of a version tag has three outcomes: found, confirmed missing, or error. Only confirmed
  missing permits a build or copy, and a version tag is never overwritten.
- A rerun resumes. If `<tag>` already exists on ghcr.io, the script checks that it is this
  release's image (the revision and version labels, and the provenance if present) and reuses it
  instead of building again. On Docker Hub, an existing tag at the intended digest is reused, and
  one at any other digest fails the job.
- GoReleaser runs with a single attempt (`retry.attempts: 1`); the script's own loop retries, and
  re-resolves the tag before each write.
- `latest` moves only after that registry's verification passes, only for a `vX.Y.Z` tag that is
  the highest in a fresh `git ls-remote`, and only if the registry's current `latest` is not
  newer. So a rerun of an older release cannot roll `latest` back. A failed lookup or an
  unreadable current `latest` leaves it alone and fails the step. The two registries' `latest`
  can differ, for example after a Docker Hub failure, until the Hub job is rerun; version tags
  cannot.

The version tag is public as soon as the push completes, before verification, on both registries.
Someone who pulls `<tag>` in that window gets an image that could still fail verification.
`latest` has no such window.

These guarantees hold for tags cut after the move to `dockers_v2`. Rerunning a tag cut before it
runs that tag's own, older workflow.

### `test-install`, the post-publish canary

[`test-install.yml`](../.github/workflows/test-install.yml) installs the just-published release
on eight platforms (Docker image from ghcr.io and Docker Hub, `install.sh` on Linux, Alpine,
Arch via pacman and via yay, Void Linux, Nix, Windows Scoop) and checks `sq version` reports the
tag. The `install.sh` jobs run the `install.sh` attached to the tag's release, the file
`sq.io/install.sh` serves once that release is the latest (see
[`docs/RELEASING.md`](./RELEASING.md#installsh)). The `install.sh` job is itself a three-container matrix (Ubuntu, Fedora, Rocky 9), and the
Docker job has one leg per registry, so the eight jobs expand to eleven legs. The Docker legs also
check that the image's `sqlcmd` runs. Homebrew is not tested: `sq` is a homebrew-core formula,
which Homebrew's maintainers bump some time after the release. Void Linux, Nix and Scoop are the
three exceptions to the version check: Void's package is updated by hand, nixpkgs packages a
release some time after it ships, and the Scoop job installs from Scoop's `main` bucket, which
Scoop's Excavator workflow updates by polling our GitHub releases every 4 hours, so it can lag a
release by up to about 4 hours. Those legs only assert that `sq` runs. The Nix leg
runs in `nixos/nix`, a classic install with a `nixpkgs` channel, so it covers the `nix-env` path.
The deprecated `neilotoole/sq` Scoop bucket that `publish` still bumps is not tested.

`main.yml` calls it three times, with the `channels` and `registry` inputs: `test-install`
(`packages`, every job but the Docker one) after `publish`; `test-install-docker-ghcr` (`docker`,
`ghcr.io`) after `docker-publish`; and `test-install-docker-hub` (`docker`, `docker.io`) after
`docker-publish-hub`. So a Docker failure skips only the image check, and a Docker Hub failure
leaves the ghcr.io check alone. None gates anything. A failure here is a live incident, not a
blocked release. A manual dispatch runs every job.

### `test-install-sh`, `install.sh` before release

[`test-install-sh.yml`](../.github/workflows/test-install-sh.yml) runs the checked-out
`install.sh` in containers, so a change is tested before it ships with a release (#1625). It runs
on a PR or a master push that touches `install.sh`, its test script or the workflow, weekly, and
on dispatch. A `cases` job lists the cases from
[`scripts/test-install-sh.sh`](../scripts/test-install-sh.sh) `--list`, and the `test` job runs
one leg per case, so adding a case to the script adds a leg.

Each case starts from a fresh container and runs `install.sh` as a user would
(`/bin/sh -c "$(...)"`). A case that installs `sq` runs it twice, and checks that both runs
succeed and that `sq version` reports the latest release; Void, Nix and Homebrew only check that
`sq` runs, since others update those packages after a release. A case where `install.sh` must fail also checks its output for the expected
error, so it can't pass by failing for some other reason. The cases cover:

- Each package manager path except paru: apt (Ubuntu, Ubuntu 22.04, Debian), yum (Fedora, Rocky 9
  and 8, Amazon Linux 2023), apk, pacman, yay, xbps, Homebrew on Linux, and Nix through `nix-env`
  (not `nix profile`, which flake-only installs use). The Homebrew case runs in an Ubuntu image
  with `/etc/debian_version` hidden, standing in for a distro `install.sh` has no package manager
  for.
- The yum cases check that yum imported our key, which it does only to verify the repo metadata's
  signature (`repo_gpgcheck`). `yum-wrong-key` runs `install.sh` with its `gpgkey` changed to a
  throwaway key: yum must reject our repo's metadata, and not fall back to Fedora's `sequoia-sq`.
- An older and a newer release `.deb` already installed: `install.sh` upgrades the older and keeps
  the newer, and a later `apt-get upgrade` doesn't replace either with Sequoia.
- Sequoia, the distros' own `sq`, already installed (Debian, Fedora), or only unpacked (Debian):
  `install.sh` fails and leaves it alone, and on Debian writes no apt config.
- Our repo unreachable: on Debian, `apt.fury.io` blocked for apt but not for the key download,
  where `apt update` only warns; on Fedora, `yum.fury.io` blocked. `install.sh` fails and installs
  nothing, Sequoia included.

The cases install from the real package repos, not from this checkout's build. So they also
catch a change on the repos' side, which is what the weekly run is for. Right after a release,
until the repos have it, the version checks fail.

Run a case locally with `scripts/test-install-sh.sh CASE` (Docker required). The Arch images are
amd64 only, so run those cases on an amd64 machine. Docker uses a cached image if there is one, so
`docker pull` the image first to test the current one.

### `repology`, downstream package versions

Most packages of `sq` are maintained by others, and catch up with a release days to months
later. [`repology.yml`](../.github/workflows/repology.yml) checks weekly, and on dispatch,
which of them are behind the latest release (#1559). It runs
[`scripts/repology-check.sh`](../scripts/repology-check.sh), which reads sq's entry in the
[Repology API](https://repology.org/api/v1/project/sq) (one request per run) and our releases
from `gh release list`, and compares them using
[`.github/repology.json`](../.github/repology.json), the list of repositories to track.

A tracked package counts as behind once the first release newer than its version is more than
`graceDays` (14) old, so each package has time to catch up after a release. The report flags those
packages, a tracked repository where Repology stops listing an `sq` package, and any repository it
lists that isn't in the config, so a new package gets noticed. Frozen stable branches (`alpine_3_*`,
`nix_stable_*`) are listed but never flagged. Subpackages such as `sq-doc` are skipped.

The report goes to the job summary. On master, the script also keeps one issue, "Downstream packages
are behind the latest sq release" (label `packaging`), in step with it: created or updated while
anything is flagged, closed when nothing is. Editing an issue body notifies no one, so when a
package is newly flagged, the run also comments on the issue; the body carries a hidden list of what
was flagged, for the next run to compare with. The issue is found by its title and its author, the
Actions bot, so `--issue` only runs in Actions. Closing the issue by hand doesn't silence a package,
and neither does removing it from `tracked`, which only makes it unknown: the next run flags it
again. To set a stuck package aside, add it to `ignored` with a reason; the report then lists it in
its own table and never flags it. A run on a PR that changes the script, the config or the workflow,
or a dispatch from another branch, writes only the summary. Packages being behind doesn't fail the
run, since nothing here can fix it; only the check itself breaking does, such as Repology being
unreachable or returning unexpected data.

Run it locally with `scripts/repology-check.sh` (needs `curl`, `jq` and `gh`). The hermetic
`scripts/repology-check_test.sh`, run by `make lint` and the `lint` job, uses saved Repology and
release data and a stub `gh`.

## Quality, security, supply chain

- **Format** (`format.yml`): `dprint check` (Markdown, Go via gofumpt, JSON, YAML, TOML, SCSS,
  CSS, site JS) plus `biome lint` for site JS, on push to `master`/`develop` and on PR whenever
  a formatted file type changes. The `pre-commit` hook activated by `make init` runs
  `dprint check` on staged files, so this workflow is the backstop. It also generates the release
  notes for the newest `CHANGELOG.md` section, so the PR that finalizes a release catches an
  undefined `[#N]` reference before the tag is pushed (`main.yml` skips Markdown-only PRs).
- **CodeQL** (`codeql.yml`, `codeql-site.yml`): scheduled Go and JavaScript analysis; the Go run
  also fires on release tags. Results land in the repository's Security tab.
- **Dependency Review** (`dependency-review.yml`): flags vulnerable or license-problematic
  dependency changes on PRs. One advisory is allow-listed (`GHSA-q7pp-wcgr-pffx`).
- **Dependabot** (`.github/dependabot.yml`): weekly for Go modules (the sq module and the
  `tools/*` modules), root Bun packages, `site/` Bun packages, Dockerfiles, and GitHub Actions
  pins. Triage with the [`sq-dependabot`](../.agents/skills/sq-dependabot/) maintainer skill.
- **Release image provenance**: the published image is cosign-signed and carries SLSA build
  provenance and an SPDX SBOM on both registries, verified in the same job that pushes them.
  See [Channels](#channels).
- **Coverage**: see [Coverage](#coverage).
- **Fuzzing**: see [Fuzzing](#fuzzing).

## Coverage

The Codecov figure (the README badge) merges two sets of uploads, both with
`-coverpkg=./...`:

| Source                                                  | Flag          | Measures                                                    |
| ------------------------------------------------------- | ------------- | ----------------------------------------------------------- |
| `coverage.yml`, 09:37 UTC                               | `nightly`     | the full suite with no external engine, so their tests skip |
| `db-integration.yml` legs, called by `db-scheduled.yml` | `db-<engine>` | the full suite against one live engine, per leg             |

Neither alone is the real number: most server-driver code (`drivers/postgres`, `drivers/mysql`
and so on) is exercised only by tests that skip without their engine. The DB uploads run
at 04:00 and the `nightly` upload at 09:37, so they often land on different master commits (the
07:00 site data refresh commits in between). `carryforward` in [`codecov.yml`](../codecov.yml)
fills in each flag a commit did not receive from the nearest ancestor that did. The PR and
release calls of `db-integration.yml` do not upload.

`codecov.yml` ignores the generated ANTLR parsers (`drivers/sqlite3/sqlparser/sqlite`,
`libsq/ast/internal/slq`), which would otherwise be a third of all measured lines. Coverage is
never a gate and never runs on PRs: the Codecov checks are informational.

### What the figure does not see

- **Version-specific code between the bookends.** The nightly `db-scheduled.yml` legs test each
  engine's oldest and newest tag only. A single "added in version X" check is still covered on
  both sides, because the oldest tag is below X and the newest is above it (see
  `supportsCastAsDouble` in `drivers/mysql/metadata.go`). Code taken only by a middle version is
  measured by the Monday all-versions run, then drops out again when the next nightly DB run
  uploads its `db-<engine>` flags to a newer commit, because carryforward only fills in flags a
  commit did not receive.
- **Which way a condition went.** Go coverage counts statements, so
  `return semver.Compare(v, "v8.0.17") >= 0` is covered whichever way it evaluates, and version
  differences in what the server returns do not show up at all. Cross-version correctness comes
  from the weekly and release all-versions runs, not from the coverage figure.
- **Code built only for other platforms.** Coverage runs on Linux, where files such as
  `libsq/core/termz/termz_windows.go` are not compiled. They are absent from the report rather
  than counted as missed.

## Fuzzing

The `libsq` functions that parse user-supplied strings have Go native fuzz tests (`testing.F`,
[#1537](https://github.com/neilotoole/sq/issues/1537)). `libsq` is meant to be usable as a
library, so these parsers must return a result or an error for any input string, never panic or
hang. Each target checks that, plus the function's own invariants:

| Package                 | Target                   | Checks, beyond no panic                                                              |
| ----------------------- | ------------------------ | ------------------------------------------------------------------------------------ |
| `libsq/ast`             | `FuzzParse`              | SLQ: an AST or an error; the `Inspector` queries libsq runs on a parsed query        |
| `libsq/ast`             | `FuzzParseCatalogSchema` | `catalog.schema` round-trips when re-quoted                                          |
| `libsq/ast`             | `FuzzJoinQueryArgs`      | joining query args matches re-lexing the whole query for each arg                    |
| `libsq/source/location` | `FuzzParse`              | no password or secret query value in `Parse` errors or in redacted output            |
| `libsq/source`          | `FuzzHandle`             | validators agree; specific diagnoses; `ParseTableHandle` output round-trips          |
| `libsq/source`          | `FuzzSuggestHandle`      | the handle suggested for any location is valid and not taken                         |
| `libsq/core/secret`     | `FuzzPlaceholders`       | `${scheme:path}` parsers agree; `Escape` round-trips and yields no placeholders      |
| `libsq/core/secret`     | `FuzzExpand`             | fails exactly on parse errors; a resolved userinfo value survives URL parsing intact |
| `libsq/core/stringz`    | `FuzzStringLiteral`      | SLQ string literal encoding round-trips                                              |
| `libsq/core/stringz`    | `FuzzParseBool`          | round-trips                                                                          |
| `libsq/core/timez`      | `FuzzParseTime`          | round-trips; `ParseDateOrTimestampUTC` agrees with the parser it delegates to        |
| `libsq/core/datasize`   | `FuzzParseString`        | round-trips; `Opt.Process` accepts exactly what `ParseString` accepts                |
| `libsq/core/options`    | `FuzzOptProcess`         | `Get` agrees on raw and processed values; processing again changes nothing           |

Each target sits next to the table test it is seeded from, sharing that test's case table, so
`go test` runs every seed as an ordinary test case on every PR. Only the scheduled **Fuzz**
workflow (`fuzz.yml`, Sunday 02:41 UTC) runs the fuzzing engine: [`scripts/fuzz.sh`](../scripts/fuzz.sh)
finds every `Fuzz*` under `./libsq` with `go test -list` (skipping the vendored go-udiff copy)
and runs each for five minutes. The engine's corpus of interesting inputs (`GOCACHE/fuzz`) is
cached between runs, so each week continues where the last left off. It is saved even when a
target fails. A manual dispatch takes the time per target as an input; targets run one after
another, so the whole run takes that times the number of targets.

`make fuzz` runs the same script locally, one minute per target; `FUZZTIME=10s make fuzz`
shortens it. To fuzz one target:

```sh
go test -run '^$' -fuzz '^FuzzParse$' -fuzztime 2m ./libsq/ast
```

When a target fails, Go writes the input to `<package>/testdata/fuzz/<FuzzName>/`, and the
workflow uploads the new files as the `fuzz-failures` artifact. Copy the file into the same path
in a checkout and `go test` on that package reproduces the failure. Fix the bug and commit the
file with the fix: from then on it runs as a regression case in every `go test`.

To add a target, put the `Fuzz*` function in the package that owns the parser, next to its table
test, and seed it from that table. The script and the workflow pick it up without changes.

## Site CI

The sq.io site under `site/` has its own build (Hugo, Bun) and its own workflows. Site CI lints
and builds on `site/**` changes and never deploys. Production deploys go through GitHub
Actions and the Netlify CLI only; Netlify's own git integration is disabled. Manual publish is
`site-publish-dispatch.yml` (type `DEPLOY`); a stable release auto-publishes via
`site-publish-release.yml`; both call `site-publish-netlify.yml`, which needs
`NETLIFY_AUTH_TOKEN` and `NETLIFY_SITE_ID`. The nightly data refresh pushes to master with
`SITE_DATA_PUSH_TOKEN`. See [`site/README.md`](../site/README.md) and
[`site/AGENTS.md`](../site/AGENTS.md).

## Maintainer guide

### Changing a workflow

- `lint` runs actionlint over every workflow file on every PR. Install it locally
  (`brew install actionlint`) to get the same check before pushing.
- dprint formats YAML. Run `bunx dprint fmt .github/workflows/<file>` before committing;
  the `pre-commit` hook will otherwise reject it.
- Third-party actions are pinned to a commit SHA with a version comment; GitHub-owned actions
  (`actions/*`, `github/codeql-action`) are pinned to a release tag. Dependabot bumps both. Keep
  new actions pinned the same way.
- A change to `db-*.yml` (except `db-databricks.yml`, which is not part of the container matrix),
  the matrix scripts or `sakila-db.json` triggers `db-pr.yml` with every engine at bookends, so
  the PR that changes the machinery is its own smoke test. The same change also triggers
  `db-databricks.yml`.
- Test a change from a branch with `gh workflow run <file> --ref <branch>`; every dispatchable
  workflow accepts a ref.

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
- A called workflow sees no repository secrets unless the caller passes them, so
  `secrets.CODECOV_TOKEN` is empty in `db-integration.yml` unless the `uses:` job has a
  `secrets:` block, as `db-scheduled.yml` does.
- `github.event.inputs.<name>` is empty on a cron trigger, so a workflow with two schedules
  tells them apart by matching `github.event.schedule` against the cron string, as
  `db-scheduled.yml` does for its weekly run.

### Secrets inventory

| Secret                                  | Used by                                                                                                         | For                                                                                                                 |
| --------------------------------------- | --------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------- |
| `GH_PAT`                                | `binaries-*`, `publish`                                                                                         | GoReleaser: release and bucket pushes                                                                               |
| `GORELEASER_KEY`                        | `binaries-*`, `publish`, `docker-publish`                                                                       | GoReleaser Pro                                                                                                      |
| `FURY_TOKEN`                            | `publish`                                                                                                       | Gemfury upload                                                                                                      |
| `AUR_PRIVATE_KEY`                       | `publish`                                                                                                       | AUR package push                                                                                                    |
| `GITHUB_TOKEN` (built in)               | `docker-publish`, `docker-publish-hub`; as `github.token` in `db-pr.yml`, `repology.yml` and the site workflows | ghcr.io login and pull; PR file listing; site data fetch; Repology tracking issue                                   |
| `CODECOV_TOKEN`                         | `coverage`; `db-integration.yml`, passed in by `db-scheduled.yml`                                               | Codecov upload                                                                                                      |
| `NETLIFY_AUTH_TOKEN`, `NETLIFY_SITE_ID` | `site-publish-netlify.yml`                                                                                      | production deploy                                                                                                   |
| `SITE_DATA_PUSH_TOKEN`                  | `site-data-nightly.yml`                                                                                         | push the data commit to master                                                                                      |
| `DOCKER_USERNAME`, `DOCKER_PASSWORD`    | `docker-publish-hub`                                                                                            | Docker Hub login: image push and attestation referrers                                                              |
| `SQ_TEST_SRC__SAKILA_DBX`               | `db-databricks.yml`                                                                                             | Databricks workspace location with a scoped access token; must hold no query string (see [Databricks](#databricks)) |

### Adding a release channel

Add the block to `.goreleaser.yml` (see the existing `scoops:`, `nfpms:`, `gemfury:`, `aurs:`
entries), add any secret to `publish`'s `env:` in `main.yml`, run
`make goreleaser-verify-config`, and add a `test-install.yml` job that installs from the new
channel and checks `sq version`.

## What gates what

Branch protection on `master` requires one approving review (stale reviews dismissed) and no
status checks. A PR with red checks is mergeable. The checks are a signal to the reviewer, not a
lock. Admin enforcement is off, so a maintainer can merge their own PR with
`gh pr merge --squash --admin`. If a path-filtered workflow such as `DB integration (PR)` were
ever made a required check, every PR that does not touch its paths would be blocked waiting for
a check that never runs.

The real gates are `needs:` edges on the release path: `publish` and `docker-publish` will not
run unless `lint`, `test-nix`, `test-windows-full`, the `binaries-*` jobs each consumes and
`db-release` and `db-release-databricks` all succeed, and `docker-publish-hub` needs
`docker-publish`. `test-race` is not in that chain. `test-install`, `test-install-docker-ghcr`, `test-install-docker-hub` and the site
publish are downstream of the publish jobs and gate nothing.

## Troubleshooting

- **`lint` fails on Go import grouping.** Run `make fmt` and commit. Build, vet and golangci-lint
  do not catch this; only the `fmt-go-imports.sh` step does.
- **`test-race` fails with `WARNING: DATA RACE`.** The report shows two stacks: the access that
  raced and the earlier one it conflicts with. Fix the race; don't skip the test (see the
  flaky-test rule in [`AGENTS.md`](../AGENTS.md#flaky-tests)). The failing test is often the
  victim, not the cause: #1510's `getOutputConfig` race surfaced in a `drivers/xlsx` test.
  Reproduce with `make test-race`, or `go test -race -run <Test> ./<pkg>/`.
- **`Format` or the pre-commit hook fails.** Run `bunx dprint fmt` on the file. Do not chase
  markdownlint; dprint is the gate.
- **A DB leg dies with "no space left on device".** The `Free disk space` step should prevent
  it; if it recurs, the runner image has grown and the `rm` list in `db-integration.yml` needs
  another directory.
- **One DB leg is red and the rest are green.** Rerun that leg alone:
  `gh run rerun <run-id> --failed`. `fail-fast` is off, so the others are not affected.
- **`Wait for DB healthy` times out.** `docker logs` for the container are printed in the step.
  Oracle can legitimately take over a minute; the wait allows five.
- **Image pull is rate-limited.** Images are pulled from `ghcr.io/sakiladb`, which has no
  anonymous rate limit, precisely to avoid this. If a leg is pulling from Docker Hub, the
  `SAKILADB_REGISTRY` env in `db-integration.yml` has been changed.
- **`setup` says `unknown selector`.** A dispatch input has a typo. Valid selectors are listed
  under [The selection grammar](#the-selection-grammar).
