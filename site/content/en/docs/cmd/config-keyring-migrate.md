---
title: "sq config keyring migrate"
description: "Migrate inline-credential sources to the keyring"
group: config
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/config-keyring-migrate
---

Part of the [`sq config keyring`](/docs/cmd/config-keyring) command group;
see [Secrets](/docs/secrets) for the broader picture.

This is the one keyring command that you're likely to need. It moves plaintext credentials from
`sq.yml` to the OS keyring. For each source, it:

1. Saves the full location (the connection string, including credentials) to a new keyring entry.
2. Replaces the source's `location` in `sq.yml` with a placeholder, `${keyring:<id>}`.

The source's `driver` field stays the same.

## Back up your config first

`migrate` rewrites `sq.yml` in place and keeps no backup of its own. Before a
real run, export your current config so you can restore it if anything looks
wrong:

```shell
$ sq config export -o sq.bak.yml
```

[`sq config export`](/docs/cmd/config-export) copies the config exactly, including the inline
credentials that `migrate` is about to move.

To get a copy with every secret resolved, add `--expand`. This is useful before you move to a
machine whose keyring won't have these entries, but it writes every secret in plaintext:

```shell
$ sq config export --expand -o sq.bak.yml
```

## What gets migrated

Name a single source by handle, or pass `--all` for the whole collection:

```shell
$ sq config keyring migrate @sakila/pg
$ sq config keyring migrate --all
```

Sources with nothing to move are skipped automatically, each with its reason
shown in the output (skips are hidden unless you pass `-v`):

- File or document sources with no embedded credentials, such as CSV, SQLite,
  or Excel: `no credentials to migrate`.
- A connection URL that carries no password: `no password to migrate`.
- A location that already uses a `${...}` placeholder, so re-runs are
  idempotent: `already has a placeholder`.
- A malformed location or placeholder, surfaced rather than stamped into the
  keyring: `malformed location: <reason>` or
  `malformed placeholder syntax: <reason>`.

## Preview, then confirm

Every run targets either a single source by handle or the whole collection with
`--all`. Two flags control how it behaves, and both work with either target:

- `--dry-run` previews the plan and changes nothing (mints no IDs, writes
  nothing).
- `--yes` skips the confirmation prompt, for non-interactive use.

### `--dry-run`: preview without changes

```shell
# Preview a single source
$ sq config keyring migrate @sakila/pg --dry-run

# Preview the whole collection
$ sq config keyring migrate --all --dry-run
```

The output lists only the sources that will migrate. To see the skipped sources too, and why they're
skipped, add `-v`. If there's nothing to migrate, `sq` says so and makes no changes:

```text
HANDLE            STATUS   DETAIL
@sakila/pg        migrate  ${keyring:<new-id>}
@sakila/local/pg  migrate  ${keyring:<new-id>}
```

### The confirmation prompt and `--yes`

A real run prints the same plan, then prompts before changing anything:

```text
Proceed with migration? [y/N]
```

Answer `y` or `yes` to go ahead. To cancel, answer `n` or `no`, or press `enter`. Canceling changes
nothing and exits non-zero, so a script can tell a declined migration from a completed one. Any
other answer, or no input at all, is an error and also exits non-zero.

In scripts, use `--yes` to skip the prompt:

```shell
# Migrate one source without prompting
$ sq config keyring migrate @sakila/pg --yes

# Migrate everything without prompting
$ sq config keyring migrate --all --yes
```

JSON output (`--json`) is non-interactive: it skips both the preview and the
prompt and applies directly, so `--yes` is implied.

## How changes are applied

A migration either succeeds for every eligible source or changes nothing. `sq` writes the keyring
entries, then saves `sq.yml` once for the whole batch. If any step fails, `sq` deletes the keyring
entries it wrote, leaves `sq.yml` untouched and exits non-zero.

A config lock stops other `sq` processes from interfering while `migrate` runs.

## Reference

{{< readfile file="config-keyring-migrate.help.txt" code="true" lang="text" >}}
