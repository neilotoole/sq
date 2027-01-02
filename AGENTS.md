# AGENTS.md

Guidance for AI coding assistants (Claude Code, Copilot, Cursor, Codex, etc.) and
human contributors working in this repo.

Subdirectories add their own conventions on top of these rules:

- [`cli/AGENTS.md`](./cli/AGENTS.md): CLI command conventions
- [`site/AGENTS.md`](./site/AGENTS.md): sq.io website (Hugo/Bun) conventions

> [!IMPORTANT]
> Before making a significant change, review [`docs/README.md`](./docs/README.md)
> and the contributor docs it links to (architecture, drivers, grammar, development, CI,
> Sakila, releasing). Read the ones relevant to your task before you start, and
> if your change makes any of them inaccurate, update them in the same change.

## About `sq`

`sq` is a command-line data wrangler providing jq-style access to structured data sources (eleven
SQL databases: SQLite, rqlite, DuckDB, Postgres, SQL Server, MySQL, ClickHouse, Oracle, Databricks,
Cassandra and BigQuery; and document formats like CSV, JSON and Excel). User docs live at
[sq.io](https://sq.io).

## Key documents

Before making non-trivial changes, read the document most relevant to your
task:

- [`README.md`](./README.md): project overview and user-facing intro.
- [`CONTRIBUTING.md`](./CONTRIBUTING.md) explains how to open an issue or get started on a PR.
- [`docs/PULL_REQUESTS.md`](./docs/PULL_REQUESTS.md) covers preparing, testing and submitting a PR.
- [`docs/EXAMPLE_PR.md`](./docs/EXAMPLE_PR.md) shows a completed PR with before-and-after
  output, test results and a suggested CHANGELOG entry.
- [`docs/README.md`](./docs/README.md): index of the contributor docs under
  [`docs/`](./docs).
- [`docs/ARCHITECTURE.md`](./docs/ARCHITECTURE.md): Mermaid ERD of core types
  (`Source`, `Driver`, `Grip`, `Registry`, `RecordWriter`, etc.).
- [`docs/DRIVERS.md`](./docs/DRIVERS.md): driver development guide (package
  structure, type mapping, the driver ship checklist).
- [`docs/LOCATIONS.md`](./docs/LOCATIONS.md): source locations (using `location.Loc`, the rules for
  masking passwords, the grammar of each driver's locations).
- [`docs/GRAMMAR.md`](./docs/GRAMMAR.md): SLQ query language grammar guide
  (companion to [`grammar/SLQ.g4`](./grammar/SLQ.g4)).
- [`docs/THEMES.md`](./docs/THEMES.md): color themes (the element reference, and adding a
  built-in theme or a themeable element).
- [`docs/DEVELOPER.md`](./docs/DEVELOPER.md) covers prerequisites, development tools,
  Makefile targets, Git hooks and the dev container.
- [`docs/CI.md`](./docs/CI.md): how CI works (what runs on a PR, nightly, and
  on a release tag; the DB integration matrix; the release path).
- [`docs/SAKILA.md`](./docs/SAKILA.md): the Sakila test dataset (`sakiladb`
  images, embedded vs external sources, engine matrix, repo-wide usage).
- [sq.io](https://sq.io): end-user documentation for commands and query
  syntax.

## JSON output changes

When changing JSON output covered by a schema in `jsonschema/`, follow
[JSON Schemas](docs/JSONSCHEMA.md).
Update the source types, comments and generator as needed. Regenerate with `make jsonschema`
and run `make jsonschema-check`. Include the resulting schema and catalog changes. Run
`make jsonschemer-test` and `make jsonschemer-lint` for the separate tool module.

## Common commands

Use the [`Makefile`](./Makefile) for [local development](./docs/DEVELOPER.md#local-development).

`make help` (the default target) lists every target with a one-line
description; each target is documented inline in the `Makefile`.

```bash
make help        # list all targets with descriptions (default target)
make init        # one-time clone setup: install deps + activate git hooks
make deps        # install dev deps (bun packages + Go modules)
make all         # gen + fmt + lint + test + build + install
make test        # run all tests (may require Docker for SQL driver tests)
make test-short  # skip long-running / container-backed tests
make test-race   # -short tests under the race detector (CI: master merges + nightly, not PRs)
make fuzz        # fuzz each libsq parser for FUZZTIME (default 1m); CI: weekly
make fmt         # goimports-reviser (Go imports) + dprint fmt (everything else)
make fmt-check   # dprint check (read-only; verify formatting)
make lint        # golangci-lint + shellcheck + dprint check + biome (site JS)
make build       # build binary to dist/sq
```

Run `make init` once after cloning: it installs dependencies and activates the
repo's git hooks (`.githooks`), including a `pre-commit` hook that runs
`dprint check` on staged files so a formatting slip is caught locally instead
of failing the `Format` CI job. Bypass the hook for one commit with
`git commit --no-verify`.

Driver integration tests for the eight client/server engines (Postgres, MySQL, MariaDB, SQL Server,
ClickHouse, Oracle, rqlite and Cassandra) require the `sakiladb/*` Docker images to be reachable.
Databricks and BigQuery are hosted, not containers. Their tests need a workspace, named by the
`SQ_TEST_SRC__SAKILA_DBX` envar, or a Google Cloud project, named by `SQ_TEST_SRC__SAKILA_BQ`, and
skip without it (see [Databricks](./docs/SAKILA.md#databricks) and
[BigQuery](./docs/SAKILA.md#bigquery) in `docs/SAKILA.md`). Use `make test-short` or
`go test -short ./...` to skip them. The embedded engines, SQLite and DuckDB, use in-repo fixtures
and always run.

## Conventions

### Go linting

Run `make lint` after any change to `*.go` files. Fix all reported issues
before committing. Common lint categories:

- `godot`: comments must end with a period.
- `unused`: unused variables, constants, functions.

Go formatting (gofumpt rules + import ordering) is handled by `make fmt`, not
golangci-lint: `dprint` runs the gofumpt plugin (`modulePath` + `extraRules`)
and `goimports-reviser` orders imports. Run `make fmt` before `make lint`.

Don't wait to be asked; treat `make lint` as part of "done".

### Testing

Prefer `github.com/stretchr/testify` for assertions, and prefer `require`
over `assert`:

- `require.*`: fails fast, stopping the test on first failure. Default
  choice.
- `assert.*`: continues after failure. Use only when you genuinely want to
  report multiple independent failures in one run.

```go
import (
    "testing"

    "github.com/stretchr/testify/require"
)

func TestExample(t *testing.T) {
    result := someFunction()
    require.NotNil(t, result)
    require.Equal(t, expected, result)
}
```

Integration tests that need an external database get it from the test harness
(`th.Source`), which skips the test under `go test -short`, or when the
database's `SQ_TEST_SRC__*` envar is unset. The embedded engines, SQLite and
DuckDB, always run. Call
[`tu.SkipShort(t, true)`](./testh/tu/skip.go) in other long-running tests. See
[`docs/DRIVERS.md`](./docs/DRIVERS.md#test-handles) for driver test handle
conventions.

### Flaky tests

Do not skip a flaky test. Find the root cause and fix that.

A `t.Skip` on an intermittent failure removes the signal and leaves the cause in
place, so it resurfaces against whatever test loses the race next. One Windows
fixture-locking bug surfaced as failures in `TestCmdSLQ_Insert`,
`TestSakilaCrossDatabase` and `TestCmdSQL_ExecMode` on different runs, and two
separate PRs proposed skipping two of those tests. Neither test was the culprit,
and each skip would have silenced one symptom while leaving the bug to surface
elsewhere. The cause was other tests opening the shared DuckDB fixture
read-write, fixed in
[#1199](https://github.com/neilotoole/sq/pull/1199) and
[#1196](https://github.com/neilotoole/sq/pull/1196).

When a test flakes:

1. Read the failure output. The error text names the mechanism, which is often
   unrelated to what the test name suggests.
2. Compare the failing runs. Look for what they share: one OS, one driver, one
   CI leg, a particular pair of tests running concurrently.
3. Trace back to the cause. A test that fails is often the victim rather than
   the culprit.
4. Fix the cause, and add a test that would have caught it.

Gating on a real precondition is not skipping. `tu.SkipShort(t, true)` for tests
that need a live database, and the envar checks behind the driver test handles,
state what the test requires. A skip added because a test sometimes fails states
nothing.

If you cannot fix it in the same change, open an issue with the failure output
and the runs it appeared in. That keeps the test running, so the next failure
adds evidence instead of being silenced.

The [`sq-ci-triage`](.agents/skills/sq-ci-triage/) skill is the procedure for
acting on a red run: what to check before proposing anything, what counts as
proof that a fix works, and where a fix belongs.

### Error handling

Use [`libsq/core/errz`](./libsq/core/errz) for every error produced inside
`sq`. `errz` wrappers attach a stack trace at the call site, which the CLI's
debug output and `%+v` formatting rely on (errz errors implement
`fmt.Formatter`). `errors.Is` / `errors.As` continue to work because `errz`
exposes `Unwrap`.

| Situation                                         | Use                            |
| ------------------------------------------------- | ------------------------------ |
| Brand-new error, plain string                     | `errz.New("...")`              |
| Brand-new error, formatted                        | `errz.Errorf("... %s", x)`     |
| Wrap an existing error                            | `errz.Wrap(err, "context")`    |
| Wrap an existing error, formatted                 | `errz.Wrapf(err, "fmt %s", x)` |
| Annotate an external error with no extra context  | `errz.Err(err)`                |
| Package-level sentinel for `errors.Is` comparison | `errors.New("...")`            |

Sentinels (e.g. `secret.ErrNotFound`, `errz.ErrStop`) intentionally stay on
`errors.New`. Wrapping at package-init would attach a stack trace from
program startup, which is meaningless. Wrap them with `errz` at the point
they're returned.

Errors crossing into `sq` from external libraries (stdlib, third-party
packages) MUST be wrapped at the boundary so the stack trace anchors at the
sq-side caller, not deep inside the external code.

Avoid `fmt.Errorf` and `errors.New` outside sentinel declarations: they
produce stackless errors that surface upstream with no useful trace.

Command-authoring conventions for the `cli` package (including the rule that
every argument-taking command must offer shell completion) live in
[`cli/AGENTS.md`](./cli/AGENTS.md).

### Passing data: prefer explicit signatures over `context.Value`

Don't smuggle values through `context.Context` to avoid a signature or
interface change. `context.Value` is for request-scoped metadata
(cancellation, deadlines, trace/logging IDs), not for data a function needs
to compute its result. If a value materially affects what a function returns
or does, thread it as an explicit parameter (or field), even when that means
changing an exported signature or a driver-interface method. `sq` is pre-v1.0.0,
so such changes are acceptable and expected; reach for the cleaner API rather
than working around the old one.

If a `context.Value`-based approach genuinely seems warranted (it rarely is),
stop and ask before taking that path.

For a worked example of this rule applied, see `SQLDriver.RecordMeta`: its
result-column kind hints are threaded as an explicit parameter rather than
smuggled through `context.Value` (resolved in
[#848](https://github.com/neilotoole/sq/issues/848)).

### Envars

Don't add an `SQ_*` envar for something that a config option or flag can do. A second way to set
the same thing needs its own precedence rules, docs and tests, and the config upgrade can't migrate
it if we rename it.

An envar is fine if `sq` needs the value before config loads or when config can't be read
(`SQ_CONFIG`, `SQ_LOG`), if it follows an established convention (`NO_COLOR`, `EDITOR`), or if it's
only for tests and builds (`SQ_TEST_*`). If you think another case needs one, ask first.

### English spelling

Use US English in all prose: code comments, godoc, user-facing strings,
commit messages, PR descriptions, CHANGELOG entries, and site docs. For
example, "honors" not "honours", "color" not "colour", "behavior" not
"behaviour", "optimize" not "optimise".

### Terminology

- **`sq`**. Always lowercase. In repository documentation and on sq.io, format the project
  name and CLI executable as inline code, including in headings.
- **Postgres**. Prefer "Postgres" to "PostgreSQL" in prose and headings. Preserve "PostgreSQL"
  in official names, quotations, and literal output.
- **Envar** (one word) for an environment variable, not "env var", "env-var",
  or "environment variable". Capitalize as "Envar" in headings and table
  headers, "envar" in running prose.
- **CHANGELOG** for `sq`'s release history, as in "Suggested CHANGELOG entry".
  Use `CHANGELOG.md` for the file and lowercase "changelog" for the general concept.
  Preserve the capitalization of names such as Keep a Changelog.

### Prose style (no AI-isms)

Applies to all written content in this repo: `README.md`, `CHANGELOG.md`,
other root-level markdown, godoc and code comments, commit messages, PR
descriptions, and everything under [`site/`](./site/). Does **not** apply to
code itself (string literals, test fixtures, sample data).

Write like a human contributor, not a generative model. Specifically, avoid:

- **Em dashes** (`—`). Use a period, comma, parentheses, or ": ".
  No en dashes (`–`) for ranges either; use `-` or "to".
- **"Not just X, it's Y"** / "not only X but Y" sloganeering and other
  marketing-style antitheses.
- **Decorative emoji** in prose. GitHub callout admonitions
  (`> [!NOTE]` etc.) are fine when they convey real information.

When in doubt: shorter, plainer, more specific. Concrete nouns and verbs
beat adjectives.

### Markdown

- Wrap lines at 100 characters in Markdown files in the repo, where feasible. This doesn't
  apply to GitHub PR, issue and comment bodies; see
  [PR, issue and comment bodies](#pr-issue-and-comment-bodies).
- Markdown is formatted by `dprint` (the `dprint-plugin-markdown` plugin), the
  same tool that formats the rest of the repo. Format any file you touch and
  verify before committing.

```bash
make fmt        # format everything (markdown included) via dprint
make fmt-check  # verify formatting (read-only)
```

This covers all markdown in the repo (root docs, `plugins/`, and `site/`) under
the single root [`dprint.json`](./dprint.json). There is no separate markdown
linter or per-directory config anymore.

### GitHub Actions workflows

`dprint` also formats workflow YAML (`.github/workflows/*.yml`), JSON, and TOML
via the same `make fmt` / `make fmt-check` as everything else. The
`Format` CI job runs `dprint check` repo-wide and fails on any unformatted file.
`actionlint` validates workflow _syntax_, not dprint _style_, so a workflow can
pass `actionlint` and still fail `Format`. Run `make fmt` on any workflow (or
JSON) file you touch before committing.

### `CHANGELOG.md`

Leave `CHANGELOG.md` unchanged in contributor PRs. Put the
[suggested entry](./docs/PULL_REQUESTS.md#pr-description) in the PR description.
Maintainers write the entries when [preparing a release](./docs/RELEASING.md#release-procedure).

### Generated site docs

Some sq.io content is generated from `sq` itself. Regenerate it in the same PR as the change
that affects it.

| Change                                                                                                                                                                               | Regenerate                                                                                                  |
| ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------- |
| A command's flags, usage or help text (`cli/cmd_*.go`, `cli/flag/`)                                                                                                                  | `bun run gen:cmd-help` in `site/`                                                                           |
| What `sq inspect` outputs (`libsq/source/metadata/`, `libsq/core/sqlz/typeparams.go`, a driver's metadata code such as `drivers/*/metadata.go`, or `cli/output/*/metadatawriter.go`) | `bun run gen:inspect-examples` in `site/`, then update any `/docs/inspect/*` snippet that no longer matches |

If a change to `sq inspect` output could affect a user's script, also add a short bullet under
`Unreleased` in the [inspect changelog](site/content/en/docs/inspect/changelog/index.md). Include
changes to values that leave the schema unchanged. Follow the
[entry format](docs/RELEASING.md#inspect-changelog-entry-format): say what changed and what to do
about it, and leave the cause and background to the PR. Don't add a JSON Schema comparison, which is
decided at release. If there's no `Unreleased` entry, add one above the latest release. Edit published
entries only to correct or clarify them.

Both generators run again before each release. See
[`docs/RELEASING.md`](./docs/RELEASING.md#release-procedure).

### Commits and pull requests

Follow the [branch naming conventions](./docs/PULL_REQUESTS.md#git-branch-naming)
and [commit message guidelines](./docs/PULL_REQUESTS.md#commit-messages).

Before submitting a PR, read the [PR guidelines](./docs/PULL_REQUESTS.md#submitting-a-pr)
and the [example PR](./docs/EXAMPLE_PR.md).
Follow the [PR template](./.github/pull_request_template.md) even when supplying the body
directly with `gh pr create` or another tool.

Follow the [AI attribution guidelines](./docs/PULL_REQUESTS.md#ai-attribution).
Preserve contributor-supplied credit when editing PR descriptions or preparing
squash commit messages.

#### PR, issue and comment bodies

GitHub renders every newline in a PR, issue or comment body as a line break. Write each paragraph
and list item on one line, without wrapping at 72, 80 or 100 columns. Break lines only between
paragraphs, list items and table rows, and inside code blocks.

Write the body to a file and pass it with `--body-file`. Don't reuse a wrapped commit message as
the body (no `gh pr create --fill`). Before you post or edit a body, check that no paragraph is
split across lines.

Line-length rules apply to files in the repo and to commit messages, not to these bodies.

## Drivers

`sq` is driver-oriented: each supported data source type is implemented as a
driver under [`drivers/`](./drivers/). When adding or modifying a driver,
read the
["New driver implementations"](./docs/DRIVERS.md#new-driver-implementations)
guide in [`docs/DRIVERS.md`](./docs/DRIVERS.md). It covers package structure,
type mapping, dialect configuration, test handles, and the SQL-vs-document
driver split.

**Adding a new driver type:** you must complete the
[driver ship checklist](./docs/DRIVERS.md#driver-ship-checklist) in the same
PR, including [`site/content/en/docs/drivers/`](site/content/en/docs/drivers/)
and [`plugins/sq/skills/sq/`](plugins/sq/skills/sq/SKILL.md) (`SKILL.md` driver table plus
`references/{driver}.md`). Do not mark driver work done until those files are
updated; copy an existing `plugins/sq/skills/sq/references/*.md` as a template.

For a visual map of the driver interfaces (`driver.Driver`,
`driver.SQLDriver`, `driver.Grip`, `driver.Registry`) and how they relate to
the rest of the system, see [`docs/ARCHITECTURE.md`](./docs/ARCHITECTURE.md).

## Agent skills (contributors)

This repo ships [Agent Skills](https://agentskills.io/specification) for
**maintainer** workflows. They live under [`.agents/skills/`](.agents/skills/).

| Location                                                 | Audience                                                          |
| -------------------------------------------------------- | ----------------------------------------------------------------- |
| [`.agents/skills/`](.agents/skills/)                     | Contributors (Dependabot triage, etc.)                            |
| [`plugins/sq/skills/sq/`](plugins/sq/skills/sq/SKILL.md) | End users of the `sq` CLI (distribution; not repo auto-discovery) |

Adding a new driver type also requires updating
[`plugins/sq/skills/sq/`](plugins/sq/skills/sq/SKILL.md); see [Drivers](#drivers) and the
[driver ship checklist](./docs/DRIVERS.md#driver-ship-checklist).

The skill lives inside the `sq` plugin directory, [`plugins/sq/`](plugins/sq/), which
the root [`.claude-plugin/marketplace.json`](.claude-plugin/marketplace.json) names as
the plugin source. Claude Code and Codex copy only that directory when they install
the plugin. Codex looks for the skill in `skills/<name>/` inside the plugin and doesn't
follow symlinks, so keep the files there.

When you change anything under `plugins/sq/`, bump `version` in both
[`plugins/sq/.claude-plugin/plugin.json`](plugins/sq/.claude-plugin/plugin.json) and
[`.claude-plugin/marketplace.json`](.claude-plugin/marketplace.json). Claude Code
updates an installed plugin only when its version changes, so without a bump, users
keep the old skill.

### Agent setup

Claude Code reads `AGENTS.md` directly from version 2.1.277 onward. If you keep a
gitignored `CLAUDE.local.md`, set **Project instructions** to `claude-md-and-agents-md`
in `/config` so Claude Code also reads `AGENTS.md`.

Cursor and Codex load [`.agents/skills/`](.agents/skills/) directly. Claude Code uses
[`.claude/skills`](.claude/skills), a symlink to the same directory. On Windows, if
symlinks are unavailable, use WSL,
[install the skills with `npx skills`](#installing-and-verifying-skills-npx-skills) or copy
`.agents/skills` to `.claude/skills`.

### Skills in this repo

| Skill                                              | Use when                                                                                |
| -------------------------------------------------- | --------------------------------------------------------------------------------------- |
| [`sq-dependabot`](.agents/skills/sq-dependabot/)   | Clearing or triaging Dependabot PRs in any ecosystem; rolling a batch into one PR.      |
| [`sq-code-review`](.agents/skills/sq-code-review/) | Reviewing a PR or diff; carries repo conventions a reviewer cannot infer from the diff. |
| [`sq-ci-triage`](.agents/skills/sq-ci-triage/)     | CI is red and you intend to act on it: triage order, proof, and where a fix belongs.    |

`sq-dependabot` covers every entry in [`.github/dependabot.yml`](.github/dependabot.yml):
`gomod` (the `sq` module and the `tools/*` modules), both `bun` manifests (`/` dev tooling and
`/site`), `docker` and `github-actions`.

Invoke explicitly when your agent supports it (e.g. `/sq-dependabot` in Cursor or
Claude Code, `$sq-dependabot` in Codex) or ask to "clear the Dependabot PRs".

### Installing and verifying skills (`npx skills`)

Use the [Skills CLI](https://skills.sh/docs/cli) (no global install required):

```bash
npx skills add <owner/repo> --skill <skill-name>
```

**From this repository on GitHub** (install into your agent’s skill directories):

```bash
npx skills add neilotoole/sq --skill sq-dependabot
npx skills add neilotoole/sq --skill sq-code-review
npx skills add neilotoole/sq --skill sq-ci-triage
```

**From a local checkout** (verify before opening a PR that touches skills):

```bash
npx skills add . -l
npx skills add . --skill sq-dependabot -y
```

The `-l` / `--list` flag prints discoverable skills and descriptions without
installing. Use `-y` to skip prompts in CI or scripts.

The maintainer skills set `internal: "true"` in their `metadata`, so `npx skills` leaves them
out of its listings, its install picker and its "new skills available" tip. Users who install
the `sq` skill aren't prompted to add them. Naming a skill with `--skill` still installs it. Add
`--include-internal` to `-l` to list them. Set the same field on any new maintainer skill.

Optional: set `DISABLE_TELEMETRY=1` to opt out of anonymous Skills CLI
telemetry ([docs](https://skills.sh/docs/cli)).
