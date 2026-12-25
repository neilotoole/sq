---
title: "Agent Skills"
description: >-
  Install the sq Agent Skill for Claude Code, Codex, Cursor, and other assistants
  that support the Agent Skills format.
lead: ""
draft: false
images: []
weight: 1330
toc: true
url: /docs/agent-skills
---

The `sq` [Agent Skill](https://agentskills.io/) teaches coding assistants how to use `sq`. It
covers:

- Queries, in both SLQ and native SQL
- Sources and their `@` handles, with notes for each database and file format
- Commands such as `inspect`, `diff` and `tbl`
- Output formats, and [JSON Schemas](/docs/jsonschema) for scripting

The skill doesn't include `sq` itself. [Install `sq`](/docs/install) first, then [add the skill](#install-the-skill) to your assistant.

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

After upgrading `sq`, run the same install command again. To see which version of `sq` wrote each
copy, and whether its files have changed since, run [`sq skill status`](/docs/cmd/skill-status).

Keep the `.sq-skill.json` file that comes with the skill. It records the version and a checksum, so
that `sq` can detect local edits.

If you installed the skill another way, remove that copy with the original tool before switching.
`sq` warns if it finds the plugin in the agent's plugin cache, under any marketplace name. It
leaves the plugin in place.

To uninstall a copy installed by `sq`, delete the `sq/` directory shown by `sq skill status` for
that scope.

### `npx skills`

```shell
npx skills add neilotoole/sq --skill sq --global
```

The [Skills CLI](https://skills.sh/docs/cli) installs the skill for more than 20 agents, from the
repository's default branch, `master`. It needs Node.js 22.20 or later.

- `--global` installs the skill for all your projects. Without it, the skill goes into the current
  project only.
- `--skill sq` installs only the skill for using `sq`. The repository also has skills for `sq`
  maintainers.
- `--agent` names the agents to install for. Without it, you choose them at a prompt.

### Claude Code plugin

[Claude Code](https://code.claude.com/docs/en/plugins) installs the skill as the plugin `sq` from
the marketplace `sq`, which the repository defines in
[`.claude-plugin/marketplace.json`](https://github.com/neilotoole/sq/blob/master/.claude-plugin/marketplace.json).

If you [already installed `sq@sq-io`](#sq-io), keep using that name. Running these commands
would install a second copy.

```shell
claude plugin marketplace add neilotoole/sq --sparse .claude-plugin plugins
claude plugin install sq@sq
```

The skill is named `sq:sq`.

`--sparse` leaves out the directories that the plugin doesn't need, so Claude Code's copy of the
repository is about 1 MB instead of over 300 MB. The installed plugin is about 130 KB either way.

You can also install the plugin inside a Claude Code session, but this copies the whole repository:

```text
/plugin marketplace add neilotoole/sq
/plugin install sq@sq
```

If the skill doesn't appear, run `/reload-plugins`.

### Codex plugin

[Codex](https://developers.openai.com/codex/plugins) reads the same marketplace. If you already
installed `sq@sq-io`, [switch marketplaces](#sq-io) to keep getting updates.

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

[`gh skill`](https://cli.github.com/manual/gh_skill) is a preview feature of the GitHub CLI. It
installs the skill from the latest `sq` release, not from `master`. You need to log in with `gh auth
login`, even though the repository is public.

- `--agent` names your agent. For the possible values, see `gh skill install --help`. Without
  `--agent`, a non-interactive install targets GitHub Copilot.
- `--scope user` installs the skill for all your projects. The default, `project`, installs it into
  the current repository.
- `--pin` with a release tag installs that release. `gh skill update` skips a pinned skill.

To remove the skill, delete the installed `sq` directory. `gh skill` has no uninstall command.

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

The skill points to `sq help` and [sq.io](https://sq.io/) for details. For a complete
list of flags, use `sq help <cmd> flags`.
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

### Codex plugin updates

Codex refreshes the `sq` marketplace and its plugins in the background each time it starts. With the
other routes, you keep the version you installed until you update it.

### Claude Code plugin updates

Run both commands in the table. `claude plugin update` can't see a new version until `claude plugin
marketplace update` has fetched it. Then run `/reload-plugins`, or start a new session, to load the
new version.

Claude Code doesn't update plugins from third-party marketplaces, such as this one, on its own. To
turn on automatic updates, run `/plugin`, open the **Marketplaces** tab, select `sq` and turn on
auto-update.

### GitHub CLI updates

If you installed the skill with `gh skill` from `sq` v0.57.0 or earlier, `gh skill update` reports
it as up to date even though it isn't. The skill has since moved within the repository, and `gh
skill update` looks in the old place. Run `gh skill install` again with `--force`, and the same
`--agent` and `--scope`.

### Keep `sq` up to date too

Upgrade the `sq` binary separately with your package manager. A skill installed from GitHub
may describe features your version of `sq` lacks.

### If you installed the plugin as `sq@sq-io` {#sq-io}

The marketplace name changed from `sq-io` to `sq` in plugin version 1.2.14.

- **Claude Code** keeps the name the marketplace had when you added it. You don't need to
  reinstall. Update with `claude plugin marketplace update sq-io` followed by
  `claude plugin update sq@sq-io`.
- **Codex** stops updating the plugin. `codex plugin marketplace upgrade` reports that the new
  name `sq` doesn't match the configured name `sq-io`. Remove the old plugin and marketplace,
  then add them again.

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

No. It directs assistants to this website and the installed version of `sq help`.

### Do I need the skill to use `sq`?

No. It is optional context for AI-assisted workflows.

### Air-gapped or offline?

Run `sq skill install` offline. For older versions, copy `skills/sq/` from a release archive
or `plugins/sq/skills/sq/` from a clone.

### Can I use a fork?

Yes. Build `sq` from your fork and run `sq skill install`, or replace `neilotoole/sq` with your
fork's `owner/repo` in the GitHub install commands.
