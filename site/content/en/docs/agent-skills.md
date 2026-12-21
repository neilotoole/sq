---
title: "Agent Skills"
description: >-
  Install the sq Agent Skill for Claude Code, Cursor, and other assistants that
  support the Agent Skills format.
lead: ""
draft: false
images: []
weight: 1025
toc: true
url: /docs/agent-skills
---

The **sq** [Agent Skill](https://agentskills.io/) helps coding assistants use an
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
[Updating](#updating)). Install it only once per agent: a Claude Code plugin plus a copy from
`npx skills` or `gh skill` loads two skills, `sq:sq` and `sq`, which can be at different versions.

### `npx skills` (recommended)

```shell
npx skills add neilotoole/sq --skill sq
```

The [Skills CLI](https://skills.sh/docs/cli) installs the skill for more than 20 agents, and asks
which ones. It installs from the default branch, `master`. The repository also holds skills for
`sq` maintainers; `--skill sq` installs only the one for using `sq`.

### Claude Code plugin

[Claude Code](https://code.claude.com/docs/en/plugins) installs the skill as the plugin `sq` from
the marketplace `sq-io`, which the repository defines in
[`.claude-plugin/marketplace.json`](https://github.com/neilotoole/sq/blob/master/.claude-plugin/marketplace.json).

```shell
claude plugin marketplace add neilotoole/sq --sparse .claude-plugin plugins
claude plugin install sq@sq-io
```

`--sparse` limits Claude Code's copy of the repository to the two directories the plugin needs,
about 1 MB instead of over 300 MB. The installed plugin is about 80 KB either way. Inside a
session, the same steps are `/plugin marketplace add neilotoole/sq` and `/plugin install sq@sq-io`;
run `/reload-plugins` if the skill doesn't appear. The skill is named `sq:sq`.

### Codex plugin

[Codex](https://developers.openai.com/codex) reads the same marketplace:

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
the skill from the latest `sq` release rather than `master`. Name your agent with `--agent`;
`gh skill install --help` lists the values. Without `--agent`, a non-interactive install targets
GitHub Copilot. `--scope user` installs the skill for every project; the default, `project`,
installs it into the current repository. Add `--pin` and a release tag for a specific release.
`gh skill` has no uninstall command, so delete the installed `sq` directory to remove the skill.

### Cursor and other editors

Follow your editor’s documentation for **Agent Skills** or **project skills** paths. The payload is
the same tree as `plugins/sq/skills/sq/` in this repository; only the install location differs by
product and version. `npx skills` supports most editors, so it's usually the easiest route.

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

| Route              | Installs from             | Update with                                                                    |
| ------------------ | ------------------------- | ------------------------------------------------------------------------------ |
| `npx skills`       | `master`                  | `npx skills update`                                                            |
| Claude Code plugin | `master`, when you update | `claude plugin marketplace update sq-io`, then `claude plugin update sq@sq-io` |
| Codex plugin       | `master`, when you update | `codex plugin marketplace upgrade`                                             |
| `gh skill`         | The latest `sq` release   | `gh skill update`                                                              |
| Manual copy        | Whatever you copied       | Copy it again                                                                  |

Claude Code doesn't update plugins from third-party marketplaces such as `sq-io` on its own. To
have it update the skill automatically, run `/plugin`, open the **Marketplaces** tab, select
`sq-io` and turn on auto-update.

`gh skill update` finds the skill by its path in the repository, and the skill moved from
`skills/sq/` to `plugins/sq/skills/sq/` after `sq` v0.57.0. If you installed it from v0.57.0 or
earlier, `gh skill update` won't find newer versions. Once a later release is out, run
`gh skill install` again with `--force` and the same `--agent` and `--scope`.

Upgrade the `sq` binary separately, with your package manager. The skill and the CLI are versioned
independently, and the skill describes the latest `sq`, so an older `sq` may lack features the
skill mentions.

## Example

![Skill Screenshot](/images/sq_skill.png)

## FAQ

### Does the skill replace reading the docs?

No. It steers assistants toward this website and `sq --help` output.

### Do I need the skill to use sq?

No. It is optional context for AI-assisted workflows.

### Air-gapped or offline?

Copy `skills/sq/` from a release archive, or `plugins/sq/skills/sq/` from a
clone; you do not need `npx` if you install manually.

### Can I use a fork?

Yes. Point `npx skills add` and marketplace URLs at your fork’s GitHub URL or
local path.
