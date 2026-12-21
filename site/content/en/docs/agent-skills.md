---
title: "Agent Skills"
description: >-
  Install the sq Agent Skill for Claude Code, Codex, Cursor, and other assistants
  that support the Agent Skills format.
lead: ""
draft: false
images: []
weight: 1025
toc: true
url: /docs/agent-skills
---

The `sq` [Agent Skill](https://agentskills.io/) helps coding assistants use an
already-installed `sq` CLI: SLQ and native SQL, `@` handles, output formats,
[JSON Schemas](/docs/jsonschema) for scripting, `inspect`, `diff`, and `tbl`, plus
driver-specific notes under `references/`. It does **not** install the `sq` binary:
[install `sq` first](/docs/install), then [add the skill](#install-the-skill) to your
assistant.

Canonical sources live in the GitHub repository under
[`plugins/sq/skills/sq/`](https://github.com/neilotoole/sq/tree/master/plugins/sq/skills/sq/)
(`SKILL.md` and `references/*.md`).

## Prerequisites

- `sq` on your `PATH` from a normal [install](/docs/install).
- Verify the CLI:

```shell
sq --version
sq help
sq driver ls
```

## Install the skill {#install-the-skill}

Pick one route. Each installs the same skill, but they track different versions of it (see
[Updating](#updating)). Install it only once per agent: a Claude Code or Codex plugin plus a copy
from `npx skills` or `gh skill` loads two skills, `sq:sq` and `sq`, which can be at different
versions.

### `npx skills` (recommended)

```shell
npx skills add neilotoole/sq --skill sq --global
```

The [Skills CLI](https://skills.sh/docs/cli) installs the skill for more than 20 agents. It needs
Node.js 22.20 or later, and installs from the default branch, `master`. `--global` installs the
skill for all your projects; without it, the skill goes into the current project only. Add `--agent`
to name the agents instead of choosing them at a prompt. The repository also holds skills for `sq`
maintainers; `--skill sq` installs only the one for using `sq`.

### Claude Code plugin

[Claude Code](https://code.claude.com/docs/en/plugins) installs the skill as the plugin `sq` from
the marketplace `sq-io`, which the repository defines in
[`.claude-plugin/marketplace.json`](https://github.com/neilotoole/sq/blob/master/.claude-plugin/marketplace.json).

```shell
claude plugin marketplace add neilotoole/sq --sparse .claude-plugin plugins
claude plugin install sq@sq-io
```

`--sparse` keeps Claude Code's copy of the repository to about 1 MB instead of over 300 MB, by
leaving out the directories the plugin doesn't need. The installed plugin is about 80 KB either way.
Inside a session, `/plugin marketplace add neilotoole/sq` and `/plugin install sq@sq-io` do the same
without `--sparse`, so they copy the whole repository; run `/reload-plugins` if the skill doesn't
appear. The skill is named `sq:sq`.

### Codex plugin

[Codex](https://developers.openai.com/codex/plugins) reads the same marketplace:

```shell
codex plugin marketplace add neilotoole/sq --sparse .claude-plugin --sparse plugins
codex plugin add sq@sq-io
```

As with Claude Code, the `--sparse` flags are optional and keep the copy of the repository small.
The skill is named `sq:sq`.

### GitHub CLI

```shell
gh skill install neilotoole/sq sq --agent claude-code --scope user
```

[`gh skill`](https://cli.github.com/manual/gh_skill), a preview feature of the GitHub CLI, installs
the skill from the latest `sq` release rather than `master`. It needs a GitHub login
(`gh auth login`), even though the repository is public. Name your agent with `--agent`;
`gh skill install --help` lists the values. Without `--agent`, a non-interactive install targets
GitHub Copilot. `--scope user` installs the skill for every project; the default, `project`,
installs it into the current repository. Add `--pin` and a release tag for a specific release;
`gh skill update` skips a pinned skill. `gh skill` has no uninstall command, so delete the installed
`sq` directory to remove the skill.

### Cursor and other editors

`npx skills` and `gh skill` both install for Cursor and most other editors; pass `--agent cursor`,
for example. For an editor they don't support, copy the skill manually.

### Manual copy

Copy the
[`plugins/sq/skills/sq/`](https://github.com/neilotoole/sq/tree/master/plugins/sq/skills/sq)
directory into your agent’s skills location (see your tool’s Agent Skills documentation
for the expected directory layout), or open
[`SKILL.md`](https://github.com/neilotoole/sq/blob/master/plugins/sq/skills/sq/SKILL.md) and
follow its headings.

## Usage

Once installed, assistants should treat the skill as **progressive
disclosure**:

- Start from `SKILL.md` for command summaries and links into
  [sq.io](https://sq.io/) docs.
- Load driver-specific files under `references/` when the task names a
  database or file format (see the table in `SKILL.md`).

The skill intentionally defers to **`sq help`**, **`sq <cmd> --help`**, and
[sq.io](https://sq.io/) rather than duplicating full reference material.
For the raw source, see
[`SKILL.md` on GitHub](https://github.com/neilotoole/sq/blob/master/plugins/sq/skills/sq/SKILL.md).

## Updating {#updating}

| Route              | Installs from           | Update with                                                              |
| ------------------ | ----------------------- | ------------------------------------------------------------------------ |
| `npx skills`       | `master`                | `npx skills update sq`                                                   |
| Claude Code plugin | `master`                | `claude plugin update sq@sq-io`                                          |
| Codex plugin       | `master`                | Automatic when Codex starts, or `codex plugin marketplace upgrade sq-io` |
| `gh skill`         | The latest `sq` release | `gh skill update sq`                                                     |
| Manual copy        | Whatever you copied     | Copy it again                                                            |

Codex refreshes the `sq-io` marketplace and its plugins in the background each time it starts. The
other routes keep the version you installed until you update. Claude Code updates the plugin only
when its version changes.

Claude Code doesn't update plugins from third-party marketplaces such as `sq-io` on its own. To
have it update the skill automatically, run `/plugin`, open the **Marketplaces** tab, select
`sq-io` and turn on auto-update. After an update from the shell, run `/reload-plugins` or start a
new session to load the new version.

`gh skill update` finds the skill by its path in the repository, and the skill moved from
`skills/sq/` to `plugins/sq/skills/sq/` after `sq` v0.57.0. If you installed it from v0.57.0 or
earlier, `gh skill update` won't find newer versions, and reports the skill as up to date. Once a
later release is out, run `gh skill install` again with `--force` and the same `--agent` and
`--scope`.

Upgrade the `sq` binary separately, with your package manager. The skill and the CLI are versioned
independently, and the skill describes the latest `sq`, so an older `sq` may lack features the
skill mentions.

## Example

![Skill Screenshot](/images/sq_skill.png)

## FAQ

### Does the skill replace reading the docs?

No. It steers assistants toward this website and `sq --help` output.

### Do I need the skill to use `sq`?

No. It is optional context for AI-assisted workflows.

### Air-gapped or offline?

Copy `skills/sq/` from a release archive, or `plugins/sq/skills/sq/` from a
clone; you do not need `npx` if you install manually.

### Can I use a fork?

Yes. Replace `neilotoole/sq` with your fork's `owner/repo` in any of the install commands.
