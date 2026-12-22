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
[Updating](#updating)). Install it only once per agent. A Claude Code or Codex plugin plus a
standalone copy loads two skills, `sq:sq` and `sq`, which can be at different versions.

### From your `sq` binary (recommended)

[`sq skill install`](/docs/cmd/skill-install) copies the skill built into the `sq` on your
`PATH`. It works offline and matches the commands and flags your binary supports.

```shell
# Install for the project in the current directory
sq skill install

# Or install for all your projects
sq skill install --global
```

By default, the command writes both directories below. Use `--agent` to choose just one.

| Agent                          | Destination          | Flag                                                  |
| ------------------------------ | -------------------- | ----------------------------------------------------- |
| Codex, Cursor and other agents | `.agents/skills/sq/` | `--agent agents`, `--agent codex` or `--agent cursor` |
| Claude Code                    | `.claude/skills/sq/` | `--agent claude-code`                                 |

With `--global`, the paths start in your home directory. If you set the `CLAUDE_CONFIG_DIR`
envar, the global Claude Code copy goes in `$CLAUDE_CONFIG_DIR/skills/sq/`.

To read the skill first, run [`sq skill`](/docs/cmd/skill). Use `sq skill sqlite3` to read the
SQLite reference or [`sq skill ls`](/docs/cmd/skill-ls) to see the available topics. Add `-v`
to see file paths.

After upgrading `sq`, run the same install command again. [`sq skill status`](/docs/cmd/skill-status)
tells you which version wrote each copy and whether the files still match. Keep the
`.sq-skill.json` file with the skill. It records the version and a checksum so `sq` can detect
local edits. The command leaves other installers' lock files alone.

If you installed the skill another way, remove that copy with the original tool before switching.
`sq` warns if it finds the plugin in the agent's plugin cache, under any marketplace name. It
leaves the plugin in place.
To uninstall a copy installed by `sq`, delete the `sq/` directory shown by `sq skill status` for
that scope.

### `npx skills`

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
the marketplace `sq`, which the repository defines in
[`.claude-plugin/marketplace.json`](https://github.com/neilotoole/sq/blob/master/.claude-plugin/marketplace.json).
If you already have the plugin as `sq@sq-io`, skip these commands, or you'll have two copies; see
[If you installed the plugin as `sq@sq-io`](#sq-io).

```shell
claude plugin marketplace add neilotoole/sq --sparse .claude-plugin plugins
claude plugin install sq@sq
```

`--sparse` keeps Claude Code's copy of the repository to about 1 MB instead of over 300 MB, by
leaving out the directories the plugin doesn't need. The installed plugin is about 130 KB either
way. Inside a session, `/plugin marketplace add neilotoole/sq` and `/plugin install sq@sq` do the
same without `--sparse`, so they copy the whole repository; run `/reload-plugins` if the skill
doesn't appear. The skill is named `sq:sq`.

### Codex plugin

[Codex](https://developers.openai.com/codex/plugins) reads the same marketplace. If you already
have the plugin as `sq@sq-io`, see [If you installed the plugin as `sq@sq-io`](#sq-io) instead.

```shell
codex plugin marketplace add neilotoole/sq --sparse .claude-plugin --sparse plugins
codex plugin add sq@sq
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
| `sq skill install` | Your `sq` binary        | Repeat `sq skill install` with the same flags after upgrading `sq`       |
| `npx skills`       | `master`                | `npx skills update sq`                                                   |
| Claude Code plugin | `master`                | `claude plugin marketplace update sq`, then `claude plugin update sq@sq` |
| Codex plugin       | `master`                | Automatic when Codex starts, or `codex plugin marketplace upgrade sq`    |
| `gh skill`         | The latest `sq` release | `gh skill update sq`                                                     |
| Manual copy        | Whatever you copied     | Copy it again                                                            |

Codex refreshes the `sq` marketplace and its plugins in the background each time it starts. The
other routes keep the version you installed until you update. Claude Code updates the plugin only
when its version changes, and `claude plugin update` reports the plugin as up to date until
`claude plugin marketplace update` has fetched the new version.

Claude Code doesn't update plugins from third-party marketplaces, such as this one, on its own. To
have it update the skill automatically, run `/plugin`, open the **Marketplaces** tab, select
`sq` and turn on auto-update. After an update from the shell, run `/reload-plugins` or start a
new session to load the new version.

`gh skill update` finds the skill by its path in the repository, and the skill moved from
`skills/sq/` to `plugins/sq/skills/sq/` after `sq` v0.57.0. If you installed it from v0.57.0 or
earlier, `gh skill update` won't find newer versions, and reports the skill as up to date. Once a
later release is out, run `gh skill install` again with `--force` and the same `--agent` and
`--scope`.

Upgrade the `sq` binary separately with your package manager. A skill installed from GitHub
may describe features your version of `sq` lacks.

### If you installed the plugin as `sq@sq-io` {#sq-io}

Before plugin version 1.2.11, the marketplace was named `sq-io`.

- **Claude Code:** nothing to do. Claude Code keeps the name the marketplace had when you added it,
  so the plugin stays `sq@sq-io` and keeps updating. Use `sq-io` and `sq@sq-io` in place of `sq`
  and `sq@sq` in the commands on this page.
- **Codex:** the plugin stops updating, and `codex plugin marketplace upgrade` reports that the
  marketplace name `sq` doesn't match the configured `sq-io`. Remove the old plugin and
  marketplace, then add them again:

  ```shell
  codex plugin remove sq@sq-io
  codex plugin marketplace remove sq-io
  codex plugin marketplace add neilotoole/sq --sparse .claude-plugin --sparse plugins
  codex plugin add sq@sq
  ```

## Example

![Skill Screenshot](/images/sq_skill.png)

## FAQ

### Does the skill replace reading the docs?

No. It steers assistants toward this website and `sq --help` output.

### Do I need the skill to use `sq`?

No. It is optional context for AI-assisted workflows.

### Air-gapped or offline?

Run `sq skill install` offline. For older versions, copy `skills/sq/` from a release archive
or `plugins/sq/skills/sq/` from a clone.

### Can I use a fork?

Yes. Build `sq` from your fork and run `sq skill install`, or replace `neilotoole/sq` with your
fork's `owner/repo` in the GitHub install commands.
