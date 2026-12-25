---
name: sq-dependabot
description: >-
  Use when handling Dependabot pull requests on neilotoole/sq in any ecosystem:
  Go modules (go.mod, tools/*), Bun (repo root or site/bun.lock), Dockerfiles
  (.devcontainer, site, packages/docker) or GitHub Actions pins. Use for clearing the
  weekly batch of dependency PRs, rolling bumps into one PR, or triaging a
  single failing Dependabot PR or Netlify deploy preview.
license: MIT
compatibility: >-
  Requires gh CLI (authenticated), the Go toolchain, Bun at the version pinned
  in site/netlify.toml, make and jq. Netlify CLI validation of site/ changes
  needs NETLIFY_AUTH_TOKEN and NETLIFY_SITE_ID in site/.env.
metadata:
  internal: "true"
  author: Todd Papaioannou
  homepage: https://sq.io
  version: "1.0.0"
---

# sq-dependabot

Maintainer workflow for the Dependabot PRs configured in
[`.github/dependabot.yml`](../../../.github/dependabot.yml).

Dependabot opens one PR per package (there are no `groups:`), so a weekly batch
is several PRs across ecosystems. They are **not** merged one at a time. The
batch is rolled into one maintainer PR that applies every bump with the
project's own tools; the Dependabot PRs then close because `master` already has
their versions. [#1413](https://github.com/neilotoole/sq/pull/1413) and
[#1472](https://github.com/neilotoole/sq/pull/1472) are the model.

| Mode          | What you do                                      | Writes                  |
| ------------- | ------------------------------------------------ | ----------------------- |
| **Audit**     | Discover, classify, verdict per PR               | None                    |
| **Roll-up**   | Audit, then one branch + PR with every bump      | Branch, PR; merge asked |
| **Single PR** | Validate and merge one Dependabot PR as it is    | Merge, with consent     |
| **Debug**     | A Dependabot PR or deploy preview is red; triage | None                    |

Default to **Audit**. Do **Roll-up** when the user asks to clear, bump or merge
the batch. Do **Single PR** only when the user names one PR to merge as it is.

## 1. Discover and classify

```bash
gh pr list --repo neilotoole/sq --author 'app/dependabot' --state open \
  --json number,title,headRefName,mergeable,statusCheckRollup
```

Classify by `headRefName`, never by title. A title such as "bump
golangci-lint-action" matches a `go` filter but is an Actions PR. Check the
prefixes in this order, because the first two overlap the ones after them:

| Branch prefix                  | Ecosystem                                 | Reference                             |
| ------------------------------ | ----------------------------------------- | ------------------------------------- |
| `dependabot/go_modules/tools/` | Go tool module (`tools/<name>`)           | [gomod.md](references/gomod.md)       |
| `dependabot/bun/site/`         | sq.io site (`site/bun.lock`)              | [site.md](references/site.md)         |
| `dependabot/go_modules/`       | Go, the `sq` module (`go.mod`)            | [gomod.md](references/gomod.md)       |
| `dependabot/bun/`              | Root dev tooling (dprint, Biome)          | [bun-root.md](references/bun-root.md) |
| `dependabot/docker/`           | Dev container, site, published `sq` image | [docker.md](references/docker.md)     |
| `dependabot/github_actions/`   | Workflow `uses:` pins                     | [actions.md](references/actions.md)   |

For each PR, read its ecosystem reference and record the version change, the
bump type (patch, minor, major), and the risk level the reference gives.
Confirm the touched files with `gh pr diff <n> --name-only`.

Each PR gets one of three outcomes:

- **Roll up:** the reference rates it low or medium and its extra checks pass.
- **Hold:** the reference says hold, or a check failed (a red Netlify preview, a
  failing install test). It stays out of the roll-up and stays open, with the
  reason in the verdict and in the roll-up PR's "Not included" list.
- **Close:** the PR no longer applies: the dependency is gone from the repo, or
  a newer Dependabot PR for the same dependency replaces it. Close it with a
  one-line reason.

## 2. Roll up

Branch from current `master`:

```bash
git fetch origin master
git checkout -b chore/dependabot-bumps-$(date +%Y-%m-%d) origin/master
```

Apply each bump with the tool that owns the file. Do not cherry-pick
Dependabot's commits or hand-merge lockfiles: each Dependabot branch rewrote the
same lockfile from a different base.

| Ecosystem | Apply                                                                                                                                                                                                                     |
| --------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Go, `sq`  | `go get <module>@<version> && go mod tidy`                                                                                                                                                                                |
| Go, tool  | `cd tools/<name> && go get <module>@<version> && go mod tidy`                                                                                                                                                             |
| Bun, site | If Dependabot changed the `package.json` specifier, set the same one, then `cd site && bun install`. If it changed only `bun.lock`, run `cd site && bun update <package>`; a plain `bun install` keeps the locked version |
| Bun, root | Same, at the repo root                                                                                                                                                                                                    |
| Docker    | Copy the whole `FROM` ref (`tag@sha256:...`) from the Dependabot diff; a new tag with the old digest still builds the old image                                                                                           |
| Actions   | Copy the new `uses:` ref (a SHA plus its `# vX` comment) from the Dependabot diff to every place the action is used                                                                                                       |

Before any `bun install`, check that `bun --version` equals `BUN_VERSION` in
[`site/netlify.toml`](../../../site/netlify.toml). Another Bun version rewrites
`bun.lock` beyond the bump.

Then compare your diff with each Dependabot PR's (`gh pr diff <n>`). The version
in `go.mod`, `package.json` or the workflow must match. Extra indirect changes
from `go mod tidy` are expected; list them in the PR body.

## 3. Validate

Every roll-up runs these. Capture each exit status; a pipe such as
`make test-short | tail` hides a failure.

```bash
make test-short
make lint
cd site && make ci     # when site/ changed
```

Then run the extra checks each ecosystem reference lists. Two matter most,
because the PR's own checks do not cover them:

- A DB driver module bump (`pgx`, `go-sql-driver/mysql`, `go-mssqldb`,
  `clickhouse-go`, ...) is not tested against its database by PR CI. Dispatch
  the DB integration legs for that engine; see [gomod.md](references/gomod.md).
- A `site/` bump is proven by the Netlify deploy preview, not by Site CI alone;
  see [site.md](references/site.md).

## 4. Open the PR

Use the title `Bump Dependabot dependencies (<date>)`. Leave `CHANGELOG.md` unchanged.
Follow the [PR guidelines](../../../docs/PULL_REQUESTS.md#submitting-a-pr) and the
[PR template](../../../.github/pull_request_template.md). Include a table for each ecosystem,
report the checks you ran and adjust the
[suggested CHANGELOG entry](../../../docs/PULL_REQUESTS.md#pr-description)
if a bump changes what users see. Check each box only after completing that step.

```markdown
## What changes and why?

Rolls up the N open Dependabot PRs into one change.

### Go modules

| Module                           | From   | To     | Supersedes |
| -------------------------------- | ------ | ------ | ---------- |
| `github.com/go-sql-driver/mysql` | 1.10.2 | 1.11.0 | #1470      |
| `github.com/ryboe/q`             | 1.0.26 | 1.1.0  | #1471      |

`go mod tidy` drops the indirect `kr/pretty`, which `q` 1.1.0 no longer pulls in.

### Site dev dependencies

| Package | From | To | Supersedes |
| ------- | ---- | -- | ---------- |

`bun.lock` was regenerated with the pinned Bun (`BUN_VERSION` in `netlify.toml`).

### Not included

- #1505 (`netlify-cli` 27.20.1 to 27.21.0): deploy preview fails at install; stays open.

## How did you check it?

- `make test-short`: pass
- `make lint`: pass
- `site/` `make ci`: pass
- DB integration, mysql + mariadb bookends: <run link>

## Suggested CHANGELOG entry

None (dependency updates with no user-visible changes).

## Checklist

- [ ] I read the [pull request guidelines].
- [ ] I checked open and recently merged PRs for similar work and explained any overlap above.
- [ ] I reviewed the whole diff and can explain the change and respond to feedback.
- [ ] I allowed edits by maintainers (required for PRs from forks).

[pull request guidelines]: https://github.com/neilotoole/sq/blob/master/docs/PULL_REQUESTS.md
```

## 5. Merge and close

Merge only when the user asks. The roll-up is the maintainer's own PR, and
`master` requires a review its author cannot give, so once the PR's checks
pass on the current head (`ci-ok` is the only required one, so also check the
ones the ecosystem reference lists, such as Site CI):

```bash
gh pr merge <n> --squash --admin --delete-branch --match-head-commit <headRefOid>
```

After the merge, Dependabot closes each PR whose dependency is now current
("Looks like X is up-to-date now"). Close any that are still open after its
next run with a one-line comment, `Superseded by #<n>.` Leave held PRs open.

## Single PR

Validate the PR as its ecosystem reference says, on its current head, then:

```bash
gh pr review <n> --approve --body "<what you validated>"
gh pr merge <n> --squash --delete-branch --match-head-commit <headRefOid>
```

For `site/` PRs, [`scripts/merge-next.sh`](scripts/merge-next.sh) runs the
whole sequence. Another PR on the same lockfile then needs
`@dependabot rebase`; see [single-pr-merge.md](references/single-pr-merge.md).

## Verdict (Audit)

```markdown
## Dependabot PR #NNN: <package> <from> to <to>

- **Ecosystem / bump:** gomod | bun-site | bun-root | docker | actions; patch | minor | major
- **Risk:** <level from the ecosystem reference>, because ...
- **PR CI:** pass | fail (job, cause) | release-only (not exercised)
- **Extra checks needed:** DB legs for <engine> | Netlify preview | none
- **Verdict:** roll up | hold (reason) | close (reason)
```

## References

- [gomod.md](references/gomod.md): Go modules, tool modules, DB driver dispatch
- [bun-root.md](references/bun-root.md): root dev tooling (dprint, Biome)
- [docker.md](references/docker.md): dev container, site and published image bases
- [actions.md](references/actions.md): GitHub Actions pins
- [site.md](references/site.md): sq.io site entry point (Netlify Layers A and B)
- [site-risk-tiers.md](references/site-risk-tiers.md),
  [site-high-risk-packages.md](references/site-high-risk-packages.md)
- [site-ci-and-checks.md](references/site-ci-and-checks.md),
  [site-netlify-cli-validate.md](references/site-netlify-cli-validate.md),
  [site-netlify-build-debug.md](references/site-netlify-build-debug.md),
  [site-tool-bootstrap.md](references/site-tool-bootstrap.md)
- [single-pr-merge.md](references/single-pr-merge.md): one-at-a-time merges and
  recovery
- [`docs/CI.md`](../../../docs/CI.md): which jobs run on a PR
