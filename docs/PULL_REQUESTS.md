# Pull requests

## Before starting work on a PR

### Concurrent pull requests

Until you've had three PRs merged into `sq`, you can have **up to three PRs open at a time**,
including drafts. GitHub lifts the limit automatically after your third merge. Contributors
with write access are exempt.

This gives maintainers time to review your work and lets you apply feedback to later PRs.
If you're planning a series of related changes, please discuss it with a maintainer first.

### Check for work in progress

A recent merge may already solve the problem. If someone else is working on a similar
change, coordinating early can save you both time.

- **Search for similar work.** Check open PRs and recent merges, even if you don't have
  an issue number.
- **Check the issue.** If there's a related issue, review its assignees, labels and recent
  comments. Look under **Development** in the sidebar for linked branches and PRs.
- **Coordinate with other contributors.** If someone appears to be working on the same problem,
  consider commenting on the issue or PR to see how you might collaborate. If the work appears
  stalled, offer to help or take it over.
- **Explain any overlap.** If you submit a PR that overlaps with an existing PR, link to it
  and briefly explain how your approach differs or builds on the existing work.

### Set up your development environment

- **Check the prerequisites.** See the [developer guide](./DEVELOPER.md) for development
  tools, local setup and the [dev container](./DEVELOPER.md#dev-container).
- **Initialize your clone.** Run `make init` once after cloning the repository to install
  dependencies and activate Git hooks. Run `make help` to see the available targets.
- **Create your branch.** Follow the [branch naming conventions](#git-branch-naming).
- **Working on [sq.io](https://sq.io)?** Start with [`site/README.md`](../site/README.md).
- **Using an AI coding assistant?** See [`AGENTS.md`](../AGENTS.md) for repository conventions
  and [agent setup](../AGENTS.md#agent-setup).

### Git branch naming

Choose a prefix based on the type of change.

- `feature/` for a new capability or enhancement
- `fix/` for a bug fix
- `chore/` for maintenance, dependency updates, CI, tooling or documentation-only housekeeping

After the prefix, write a short description in kebab case. If the branch addresses a GitHub
issue, put `gh`, the issue number and a hyphen before the description.

| GitHub issue | Example branch name            |
| ------------ | ------------------------------ |
| None         | `feature/add-csv-preview`      |
| #914         | `fix/gh914-nightly-link-check` |
| #928         | `chore/gh928-update-gofumpt`   |

## Commit messages

- **Start with a verb.** Use the imperative mood to describe what changed, for example
  `Preserve leading zeros when reading CSV files`.
- **Keep the subject short.** Aim for 70 characters or fewer.
- **Explain why.** If the reason for the change isn't obvious, explain it in the commit body.

[Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/) prefixes such as
`fix:`, `feat:` and `chore:` are unnecessary for both commit subjects and PR titles.

Maintainers generally squash-merge PRs. You don't need to squash your commits before
submitting a PR.

## Submitting a PR

See the [example PR](./EXAMPLE_PR.md) for a before-and-after comparison,
test results and a suggested CHANGELOG entry.

- [Check for overlapping work](#check-for-work-in-progress) again before submitting your PR.
- Make sure your branch merges cleanly into the latest `master` on
  [neilotoole/sq](https://github.com/neilotoole/sq). Resolve any merge conflicts before
  submitting your PR.
- Add tests for any new functionality or bug fix (see [Tests](#tests)).
- Run the [relevant checks](#tests) and report the results.
- Follow the [PR template](../.github/pull_request_template.md), including when using the CLI.
  Include a suggested CHANGELOG entry in the [PR description](#pr-description).
- If you're adding a driver, complete the
  [driver ship checklist](./DRIVERS.md#driver-ship-checklist) in the same PR.

### Maintainer edits

PRs from forks must allow maintainers to push to the PR branch. We use this to merge in `master`,
resolve conflicts and make small fixes. This is a requirement, and CI fails without it.

- **Keep "Allow edits and access to secrets by maintainers" selected.** It's in the sidebar of
  your PR. `gh pr create` allows edits unless you pass `--no-maintainer-edit`.
- **Submit from a fork in your personal account.** GitHub doesn't offer this setting for forks
  owned by an organization, so we can't accept PRs from them.

We don't review or merge PRs that don't allow maintainer edits. If the setting is still off 7 days
after you open the PR, we'll close it. Once edits are allowed, ask us to reopen it.

### PR title

Follow the same conventions as for [commit subjects](#commit-messages).
Describe what the whole PR accomplishes so readers can understand it without opening the PR.

- `Fix integer precision loss when reading JSON files`
- `Add support for SQLite vector columns`
- `Use 1-based column positions for SQLite and rqlite`
- `Document how to configure Postgres connections`

Avoid generic titles such as `Bug fix`, `Update documentation` or `Fix #1234`.
Put issue references in the [PR description](#pr-description).

### PR description

- **Explain what changes and why.** Describe the problem and how your change addresses it.
  Use `Fixes #123` if the PR resolves the issue or `Part of #123` if work remains.
- **Link to related work.** Mention any open PRs that overlap with yours or that yours depends
  on. Consider linking to issues, PRs or discussions that give reviewers useful context, such as
  a tracking issue or an earlier fix. Use `Related to #456` or briefly explain the connection,
  as in the [example PR](./EXAMPLE_PR.md).
- **Show the difference.** For user-facing changes, show the same command and its output under
  **Before** and **After**. Include the original version or commit, any sample input needed to
  reproduce the result and only the relevant output. Remove both sections if a comparison
  wouldn't help explain your change.
- **Report your test results.** Describe [how you tested the change](#tests), what passed or
  failed and anything you couldn't test.
- **Suggest a CHANGELOG entry.** Leave
  [`CHANGELOG.md`](https://github.com/neilotoole/sq/blob/master/CHANGELOG.md) unchanged.
  Briefly describe what changes for users and flag any breaking changes or security fixes. The
  CHANGELOG [marks security fixes with 🔒](./RELEASING.md#sq-conventions) and has no "Security"
  section. If no entry is needed, write `None` and explain why, for example
  `None (site docs only)`. At release time, maintainers use your suggestion to write the
  `CHANGELOG.md` entry.
- **Complete the checklist.** Review the entire diff and check each box only after completing
  that step. Be prepared to explain the change and respond to feedback.

### Tests

- **Add automated tests.** For new functionality and bug fixes, add Go tests alongside the
  code they cover. Follow the [test conventions](../AGENTS.md#testing) in `AGENTS.md`.
- **For bug fixes, include a regression test.** Verify that it fails without the fix and
  passes with it. Identify the test in your PR description.
- **Run the tests locally.** Run `make test` if possible. If you can't run the full suite,
  run `make test-short` and any relevant focused tests.
- **Report your results.** List the commands you ran, their results and anything you
  couldn't test.
- **Changing documentation?** For documentation-only changes, describe what you verified.
  For work on [sq.io](https://sq.io), follow the [site checks](../site/README.md).

### CI

Submitting a PR or pushing changes to it triggers CI. The files you change determine
which additional checks run, such as database integration tests.

**First-time contributors** need a maintainer to approve CI workflow runs for PRs
submitted from forks. If your checks are awaiting approval, no action is required
on your part.

See [what runs on a PR](./CI.md#on-a-pull-request).

### AI attribution

If you used an AI tool for a contribution, we encourage a short note in the PR
description naming the tool and what it helped with. Commit-level attribution,
including `Co-authored-by` trailers, is welcome. Attribution is optional.
