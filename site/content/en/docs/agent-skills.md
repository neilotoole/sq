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

The `sq` [Agent Skill](https://agentskills.io/) teaches AI coding assistants, such as Claude Code,
Codex and Cursor, to use `sq`. With it, you can ask for data in plain English, and the assistant
writes and runs the `sq` commands.

## Install the skill {#install-the-skill}

[Install `sq`](/docs/install) first, then run:

```shell
$ sq skill install --global
```

This works offline, and installs the skill for all your projects. To install it only for the project
in the current directory, leave out `--global`. For more options, see
[`sq skill install`](/docs/cmd/skill-install).

After you upgrade `sq`, run the same command again, so that the skill matches your version.

## Try it

Start a new session with your assistant, and ask for some data:

```text
Use sq to show the 10 longest films in sakila.db
```

The assistant loads the skill when you mention `sq`. To load it yourself in Claude Code, start your
request with `/sq`, or with `/sq:sq` if you installed the plugin.

{{< alert icon="👉" >}}
The assistant runs `sq` on your computer, with the same access to your data as you. It can change
data as well as read it. For an important database, add a source that uses a read-only login.
{{< /alert >}}

## Other ways to install

These install the same skill. Use only one, or your assistant may load two copies.

Except for the GitHub CLI, which uses the latest release, they install the skill from `sq`'s
development branch. It can describe features that your version of `sq` doesn't have yet.

### Claude Code plugin

```shell
$ claude plugin marketplace add neilotoole/sq --sparse .claude-plugin plugins
$ claude plugin install sq@sq

# To update
$ claude plugin marketplace update sq
$ claude plugin update sq@sq
```

### Codex plugin

Codex updates the plugin automatically.

```shell
$ codex plugin marketplace add neilotoole/sq --sparse .claude-plugin --sparse plugins
$ codex plugin add sq@sq
```

### Skills CLI

The [Skills CLI](https://skills.sh/docs/cli) supports many assistants, and asks which to install for.

```shell
$ npx skills add neilotoole/sq --skill sq --global

# To update
$ npx skills update sq
```

### GitHub CLI

[`gh skill`](https://cli.github.com/manual/gh_skill) is a preview feature of the GitHub CLI.

```shell
$ gh skill install neilotoole/sq sq --scope user

# To update
$ gh skill update sq
```

If you installed the skill this way from `sq` v0.57.0 or earlier, `gh skill update` says that it's up
to date, even though it isn't. Run the install command again with `--force`.

### If you installed the plugin as `sq@sq-io` {#sq-io}

The plugin used to have this name. In Claude Code, keep using it. To update, run:

```shell
$ claude plugin marketplace update sq-io
$ claude plugin update sq@sq-io
```

In Codex, the plugin no longer gets updates under this name. Remove it, then
[install it again](#codex-plugin):

```shell
$ codex plugin remove sq@sq-io
$ codex plugin marketplace remove sq-io
```
