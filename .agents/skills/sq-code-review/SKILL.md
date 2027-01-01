---
name: sq-code-review
description: >-
  Use when reviewing a pull request or a diff in the neilotoole/sq repository,
  including a self-review before opening a PR. Carries the repo conventions a
  reviewer cannot infer from the diff itself: errz error handling, prose and
  spelling rules, what lint does and does not catch, test gating, shell
  completion, driver and docs completeness, generated fixtures, and CHANGELOG,
  commit and PR requirements.
license: MIT
metadata:
  internal: "true"
  homepage: https://sq.io
  version: "0.2.0"
---

# sq-code-review

Review code against [`AGENTS.md`](../../../AGENTS.md) and PR descriptions against the
[PR guidelines](../../../docs/PULL_REQUESTS.md#submitting-a-pr).

Spend review effort on what a general-purpose reviewer would miss. Ordinary Go
correctness and nil handling are already covered without this skill. What
follows is repo knowledge that is invisible in a diff.

## Highest-value checks

| Check                       | Flag when                                                                                                                                                                           |
| --------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Em dashes**               | A `—` or `–` appears in prose, godoc, a code comment, markdown, or a YAML comment. Use a period, comma, parentheses, or ": ". Ranges use `-` or "to".                               |
| **US English**              | British spelling in prose or comments: "honours", "colour", "behaviour", "optimise".                                                                                                |
| **Envar**                   | "env var", "env-var" or "environment variable" in prose. The repo term is "envar".                                                                                                  |
| **`godot`**                 | A comment block whose last line does not end with a period.                                                                                                                         |
| **`require` over `assert`** | New test code uses `assert.*` without needing to report several independent failures in one run.                                                                                    |
| **Skipped flaky test**      | A `t.Skip` is added because a test sometimes fails. See [Flaky tests](#flaky-tests).                                                                                                |
| **AI attribution**          | Contributor-supplied credit is dropped. AI attribution is optional.                                                                                                                 |
| **Generated fixtures**      | `site/static/testdata/` is edited by hand. See [Generated fixtures](#generated-fixtures).                                                                                           |
| **`errz`**                  | New code creates or returns an error with `fmt.Errorf` or `errors.New` (outside a package-level sentinel), or returns an external library's error unwrapped. See [Errors](#errors). |
| **`context.Value`**         | A value that changes what a function returns is passed through `context.Value` to avoid changing a signature or interface. Thread it as a parameter.                                |
| **Shell completion**        | A new command, or a new positional argument, has no `ValidArgsFunction` and no completion test. See [`cli/AGENTS.md`](../../../cli/AGENTS.md).                                      |
| **New envar**               | A new `SQ_*` envar does what a config option or flag can do. See [Envars](../../../AGENTS.md#envars) in `AGENTS.md`.                                                                |
| **`Loc.Reveal`**            | The result of a location's `Reveal()`, or a DSN made from it, reaches a log, an error or output. Lint can't see that in the files where it allows `Reveal`.                         |

Those first three do not apply to code itself: string literals, test fixtures
and sample data are exempt. An em dash inside a `testdata` CSV is data, not
prose.

## Errors

Every error produced inside `sq` goes through
[`libsq/core/errz`](../../../libsq/core/errz), which attaches the stack trace
the CLI's debug output relies on.

| Situation                                  | Expect                                         |
| ------------------------------------------ | ---------------------------------------------- |
| New error                                  | `errz.New`, `errz.Errorf`                      |
| Wrapping an error                          | `errz.Wrap`, `errz.Wrapf`                      |
| Error from stdlib or a third-party library | Wrapped at the boundary (`errz.Err` at least)  |
| Package-level sentinel for `errors.Is`     | `errors.New` (correct; wrapped where returned) |

User-facing error messages state the problem only: no suggested remedy, docs
pointer or URL.

## Completeness

A change can be correct and still unfinished. Flag:

- **A new driver type** without the
  [driver ship checklist](../../../docs/DRIVERS.md#driver-ship-checklist): the
  site page under `site/content/en/docs/drivers/`, plus `plugins/sq/skills/sq/SKILL.md` and
  `plugins/sq/skills/sq/references/<driver>.md`.
- **A change under `plugins/sq/`** without a `version` bump in
  `plugins/sq/.claude-plugin/plugin.json` and `.claude-plugin/marketplace.json`.
  Claude Code plugin users only get the new skill when the version changes.
- **A change that makes a contributor doc wrong** (`docs/*.md`, an `AGENTS.md`,
  a skill under `.agents/skills/` or `plugins/`) without updating it in the same
  PR. Behavior changes to a driver often make its
  `plugins/sq/skills/sq/references/` file stale.
- **A change to a command's flags, usage or help text** (`cli/cmd_*.go`,
  `cli/flag/`) without regenerated `site/content/en/docs/cmd/*.help.txt`
  (`bun run gen:cmd-help` in `site/`).
- **A change to what `sq inspect` outputs** (`libsq/source/metadata/`,
  `libsq/core/sqlz/typeparams.go`, a driver's metadata code, or
  `cli/output/*/metadatawriter.go`) without regenerated
  `site/examples/inspect/*.yaml` (`bun run gen:inspect-examples` in `site/`),
  or with `/docs/inspect/*` snippets that no longer match those files.
- **A contributor PR that edits `CHANGELOG.md`.** Ask the author to put the
  [suggested entry](../../../docs/PULL_REQUESTS.md#pr-description) in the PR body.
  When the body is available, check that it describes the user-visible change and flags
  breaking changes, or explains why no entry is needed. A diff alone cannot tell you whether
  the author supplied a suggestion. Never flag an unchanged `CHANGELOG.md` on a contributor PR.

## What lint does and does not catch

`make lint` runs golangci-lint, shellcheck, `dprint check` and biome. It does
**not** catch everything, so these need a human or an agent reviewer:

- **Import grouping.** Enforced by a separate CI step
  (`scripts/fmt-go-imports.sh`). `go build`, `go vet` and golangci-lint all
  pass on wrongly grouped imports. `make fmt` fixes it, and it must be run
  before `make lint`.
- **Prose style.** No linter checks em dashes, US spelling, or "envar".
- **Workflow formatting.** `actionlint` validates workflow syntax, not `dprint`
  style. A workflow can pass `actionlint` and still fail the `Format` CI job.
  Any touched `.yml`, `.json` or `.toml` needs `make fmt`.

## Flaky tests

Do not skip a flaky test; find the root cause and fix it. A `t.Skip` on an
intermittent failure removes the signal and leaves the cause to resurface
against whatever test loses the race next.

Gating on a real precondition is not skipping. These are correct:

- `tu.SkipShort(t, true)` for a test that needs a live database.
- `tu.SkipNoNetwork(t)` for a test that deliberately uses a real remote host.
- The envar checks behind the driver test handles.

Each states what the test requires. A skip added because a test sometimes
failed states nothing. If the cause cannot be fixed in the same change, the PR
should open an issue with the failure output rather than silence the test.

## Generated fixtures

`site/static/testdata/` is generated from the canonical in-repo fixtures by
`go run ./test/fixtures/internal/gentestdata`, and `test/fixtures` guards it
against drift. A PR that edits those files by hand, or that changes a canonical
fixture without regenerating, should be flagged.

Editing a Sakila fixture also changes documented query output, so check whether
`site/content` still matches.

## Test evidence

- A pipe masks a command's exit code. `go test ./... | tail` reports success
  even when the suite fails. Capture the status before piping.
- Server-backed driver tests skip silently under `-short`, and when the
  engine's `SQ_TEST_SRC__*` envar is unset, so "tests pass" from a `-short`
  run, or from a machine without the `sakiladb` containers, proves less than it
  appears to.

## Other conventions

- **Release PRs.** Maintainers edit `CHANGELOG.md` when preparing a release.
  Check those edits against the [release conventions](../../../docs/RELEASING.md#sq-conventions),
  including the first link to each `sq` command, contributor credit and breaking changes.
- **No prereleases.** `sq` never cuts prerelease tags (`-rc.1`, `-dev`), and CI is
  not built for them (see `docs/RELEASING.md`, "No prereleases"). A finding that
  only triggers on a prerelease tag is not a defect; don't report it.
- **Markdown.** Wrap at 100 characters where feasible; `dprint` formats it.
- **Commit messages.** Imperative mood, subject under roughly 70 characters,
  body for the why.
- **Branch names.** `feature/`, `fix/` or `chore/`, plus `gh<ISSUE>-` when a
  GitHub issue is linked.
