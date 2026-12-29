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

`migrate` moves the location of each source that has a password or other secret in it, such as an
access token. That's anything that [`sq ls -v`](/docs/cmd/ls) hides. It skips the other sources, for
one of these reasons:

- **`no secret to migrate`:** for example, the location is the path of a file, or a URL with no
  password.
- **`already has a placeholder`:** so you can run `migrate` again after you add more sources.
- **`has both a secret and a placeholder`:** `migrate` puts the whole location in one keyring entry,
  and `sq` doesn't look for placeholders inside an entry, so the placeholder would stop working. To
  move only the secret, see
  [Keep only the password in the keyring](/docs/secrets#keep-only-the-password-in-the-keyring).
- **`malformed location`**, **`invalid postgres location`** or **`malformed placeholder syntax`:** the
  output also says what's wrong.
- **`file path isn't absolute, or has .. in it`:** the location of a SQLite or DuckDB source was edited
  by hand, and could stop working if it moved to the keyring. It must have the full path of the file,
  as in `sqlite3:///data/sales.db`.

If a skipped source has a secret, the secret stays in `sq.yml`, so `migrate` always lists the
source. It lists the others only if you use `-v` or, for JSON output, `--dry-run`.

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

The output lists the sources that will migrate, and any that have a secret but can't. To see all of
the skipped sources, add `-v`. If there's nothing to migrate, `sq` says so and makes no changes:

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
