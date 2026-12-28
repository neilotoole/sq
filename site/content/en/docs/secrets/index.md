---
title: Secrets
description: Keep passwords out of sq's config file, and out of its output.
lead: ""
draft: false
images: []
weight: 1320
toc: true
url: /docs/secrets
---

By default, [`sq add`](/docs/cmd/add) saves a source's password as plain text in the
[config file](/docs/config#location), `sq.yml`. On macOS and Linux, `sq` creates that file so that
only your user can read it. But the password is still easy to leak: for example, if you commit the
file to git, or copy it to another computer.

Instead, you can keep the password in your operating system's keyring, an environment variable
(_envar_), a file, or 1Password. `sq.yml` then contains only a placeholder, and `sq` gets the
password when it connects.

Wherever the password is, `sq` [hides it](#redaction) in its output.

<span id="overview"></span>

## Choose where to keep it

<div class="wide-table">

| Where                  | Placeholder                  | Good for                                     |
| ---------------------- | ---------------------------- | -------------------------------------------- |
| [OS keyring](#keyring) | `${keyring:sales_pw}`        | Your own computer                            |
| [Envar](#env)          | `${env:SALES_PW}`            | CI, which can usually set envars for you     |
| [File](#file)          | `${file:/run/secrets/sales}` | Docker and Kubernetes, which mount secrets   |
| [1Password](#op)       | `${op://Private/sales/dsn}`  | Passwords that you already keep in 1Password |

</div>

You can use a different one for each source.

## Keyring

A keyring is where your operating system keeps passwords, encrypted. It's unlocked when you log in.
`sq` works with [Keychain][keychain] on macOS, [Credential Manager][cred-mgr] on Windows, and the
[Secret Service][secret-svc] on Linux, such as [GNOME Keyring][gnome-keyring] or
[KWallet][kwallet]. A Linux server or container often has no keyring: use an [envar](#env) or a
[file](#file) there.

[keychain]: https://support.apple.com/guide/keychain-access/welcome/mac
[cred-mgr]: https://learn.microsoft.com/en-us/windows/win32/secauthn/credential-manager
[secret-svc]: https://specifications.freedesktop.org/secret-service-spec/latest/
[gnome-keyring]: https://wiki.gnome.org/Projects/GnomeKeyring
[kwallet]: https://apps.kde.org/kwalletmanager5/

### Add a source

Use `--store keyring`. With `-p`, `sq` prompts for the password, so it doesn't end up in your shell
history:

```shell
$ sq add postgres://alice@db.acme.com/sales --handle @sales_db -p --store keyring
Password: [ENTER]
@sales_db  postgres  ${keyring:j2k7m3pxtz}
```

`sq` saves the whole location in the keyring, not only the password. In `sq.yml`, the location is a
placeholder with the ID of the keyring entry, `j2k7m3pxtz`:

```yaml
- handle: "@sales_db"
  driver: postgres
  location: ${keyring:j2k7m3pxtz}
```

To check that `sq` can get the password and connect, use [`sq ping`](/docs/cmd/ping):

```shell
$ sq ping @sales_db
@sales_db      13ms  pong
```

To always use the keyring when you add a source with a password, set
[`secrets.store`](/docs/config#secretsstore):

```shell
$ sq config set secrets.store keyring
```

### Move existing passwords

If `sq.yml` already has passwords in it, [`sq config keyring
migrate`](/docs/cmd/config-keyring-migrate) moves them to the keyring. It shows you what it will
do, and asks before it changes anything:

```shell
$ sq config keyring migrate --all
HANDLE     STATUS   DETAIL
@sales_db  migrate  ${keyring:<new-id>}
Proceed with migration? [y/N] y
HANDLE     STATUS    DETAIL
@sales_db  migrated  ${keyring:j2k7m3pxtz}
```

### Keep only the password in the keyring

If the whole location is in the keyring, `sq ls -v` can't show you which server a source connects
to. You see only the placeholder:

```shell
$ sq ls -v
HANDLE     ACTIVE  DRIVER    LOCATION               OPTIONS
@sales_db  active  postgres  ${keyring:j2k7m3pxtz}
```

To see the server and the user name too, keep only the password in the keyring.

First, save the password with [`sq config keyring create`](/docs/cmd/config-keyring-create). You
don't need to open Keychain Access or a similar app: `sq` adds the entry to your OS keyring for
you. Choose any name for it, such as `sales_pw`:

```shell
$ sq config keyring create sales_pw -p
Password: [ENTER]
```

Then add the source, with a placeholder where the password would be:

```shell
$ sq add 'postgres://alice:${keyring:sales_pw}@db.acme.com/sales' --handle @sales_db
@sales_db  postgres  alice@db.acme.com/sales
```

The single quotes stop your shell from replacing the `${…}` itself.

Now `sq ls -v` shows everything except the password:

```shell
$ sq ls -v
HANDLE     ACTIVE  DRIVER    LOCATION                                  OPTIONS
@sales_db  active  postgres  postgres://alice:xxxxx@db.acme.com/sales
```

If several sources have the same password, they can all use `${keyring:sales_pw}`. When the password
changes, you then update it in only one place.

### Change a password

If only the password is in the keyring, update its keyring entry:

```shell
$ sq config keyring update sales_pw -p
Password: [ENTER]
```

If you used `--store keyring` or `migrate`, the keyring entry contains the whole location, and not
only the password. So type the whole location at the prompt, with the new password in it, such as
`postgres://alice:NEW_PASSWORD@db.acme.com/sales`. If the password has special characters,
[encode them](#url-encoding).

```shell
$ sq config keyring update j2k7m3pxtz -p
Password: [ENTER]
```

### Clean up

[`sq rm`](/docs/cmd/rm) removes a source, but not its keyring entry, because something else might
still use the entry: another source, or another [config directory](/docs/config#location). You might
also want it for a source that you add later.

To see your keyring entries, and which sources use them, run
[`sq config keyring ls`](/docs/cmd/config-keyring-ls):

```shell
$ sq config keyring ls
STATUS      PATH        HANDLE     DRIVER
referenced  sales_pw    @sales_db  postgres
orphan      j2k7m3pxtz
```

A keyring entry is an _orphan_ if no source in your config uses it. If you don't need it anymore,
delete it with [`sq config keyring rm`](/docs/cmd/config-keyring-rm). To delete all the orphans at
once, use [`sq config keyring prune`](/docs/cmd/config-keyring-prune).

If you have more than one config directory, check the list before you prune. They all share your
user account's single keyring, but `sq` checks only the current config. So a keyring entry that's an
orphan here could still be in use by another config.

<span id="env"></span>

## Envars

`${env:NAME}` loads the value of the environment variable `NAME`. It can be part of the location:

```yaml
location: postgres://alice:${env:SALES_PW}@db.acme.com/sales
```

Or all of it:

```yaml
location: ${env:SALES_DB_LOCATION}
```

The envar then contains the whole location. For example:

```text
postgres://alice:hunter2@db.acme.com/sales
```

You can use more than one, and not only for secrets. Here, `DB_CLUSTER` chooses the server:

```yaml
location: postgres://alice:${env:SALES_PW}@${env:DB_CLUSTER}.db.acme.com/sales
```

If `DB_CLUSTER` is `east`, `sq` connects to `east.db.acme.com`.

`sq` doesn't save the envar's value: it reads it each time that it connects. So the envar must
already be set wherever you run `sq`. For example, if you set it with `export` in one terminal, it
isn't set in another terminal, or in a cron job. If it's missing, `sq`
[can't connect](#if-a-secret-cant-be-found).

<span id="file"></span>

## Files

`${file:PATH}` loads the contents of the file at `PATH`:

```yaml
location: postgres://alice:${file:/run/secrets/sales_pw}@db.acme.com/sales
```

If the file ends with a newline, `sq` leaves it out.

The path can start with `~/`, for your home directory. If you give `sq add` a relative path, it
saves the absolute path. If you edit `sq.yml` yourself, a relative path is an error.

A file URL also works, if it has no host: `${file:///run/secrets/sales_pw}`.

<span id="op"></span>

## 1Password

`${op://VAULT/ITEM/FIELD}` loads the value of a field in 1Password. It's 1Password's own
[secret reference](https://developer.1password.com/docs/cli/secret-reference-syntax/), so a section
name works too: `${op://VAULT/ITEM/SECTION/FIELD}`.

```yaml
location: postgres://alice:${op://Private/sales/password}@db.acme.com/sales
```

`sq` gets the value from 1Password's command-line tool, `op`. **You need to install `op` yourself:**
it doesn't come with `sq`, and it's separate from the 1Password app. Follow 1Password's
[instructions](https://developer.1password.com/docs/cli/get-started/) to install it and sign in.
Then check that you have version 2 or later:

```shell
$ op --version
2.43.0
```

After that, `sq` runs `op` for you when it connects. It asks for each field only once in each
command, so you don't get several prompts for the same one.

If the field contains the whole location, you can paste the reference that you copy from 1Password:

```shell
$ sq add 'op://Private/sales/dsn' --handle @sales_db
@sales_db  postgres  ${op://Private/sales/dsn}
```

If the field contains only the password, this is an error, because `sq` can't tell which database
it's for. Put the placeholder in a location instead, as in the first example.

`sq` only reads from 1Password. To save a password there, use 1Password or `op`.

## Placeholders

A placeholder can be any part of a location, or all of it. A location can have several placeholders,
of different types:

```yaml
location: postgres://alice:${keyring:sales_pw}@${env:DB_CLUSTER}.db.acme.com/sales
```

Put the whole secret in the placeholder. `sq` can show text that's right next to a placeholder,
because it can't tell that it's part of the secret.

<span id="verifying-a-source"></span>

### If a secret can't be found

`sq` needs the secret to connect to the source. If the secret is missing, any command that connects
fails, and prints an error that says which placeholder is the problem. For example, if the envar
`SALES_PW` isn't set:

```shell
$ sq ping @sales_db
@sales_db        0s  fail  resolve secrets for @sales_db: resolve ${env:SALES_PW}: secret not found
```

`sq add` fails in the same way. To add a source before its secret exists, use both `--driver` and
`--skip-verify`:

```shell
$ sq add 'postgres://alice:${env:SALES_PW}@db.acme.com/sales' --handle @sales_db --driver postgres --skip-verify
@sales_db  postgres  alice@db.acme.com/sales
```

### URL encoding

In a URL, characters such as `@`, `:` and `/` have a special meaning. Whether you need to encode
them depends on where the placeholder is:

- **The user or password** (`postgres://alice:${env:SALES_PW}@…`): save the real password. `sq`
  encodes it. If you encode it too, the password is wrong.
- **Anywhere else, or the whole location:** `sq` uses the value as it is. If it's part of a URL,
  encode it yourself. For example, a password of `a@b` is `a%40b`.

If you type the password at `sq add`'s `-p` prompt, `sq` always encodes it for you.

### Literal dollar signs

In a location, `$$` means one `$`. You need it only if the password itself has `$$` in it. A single
`$`, as in `p$ssw0rd`, is fine as it is.

```yaml
# The password is pa$$word
location: postgres://alice:pa$$$$word@db.acme.com/sales
```

This is only for a password that's in the location. If you type it at the `-p` prompt, or it comes
from a placeholder, use the real password.

`sq` had no placeholders before v0.54.0. If your config is older than that, `sq` changes `$` to
`$$` where it's needed, when it [upgrades](/docs/config#upgrades) the file.

<span id="redaction"></span>

## How `sq` hides passwords

When `sq` shows a location, it shows the password as `xxxxx`. To see the password, use `--reveal`:

```shell
$ sq ls -v
HANDLE     ACTIVE  DRIVER    LOCATION                                  OPTIONS
@sales_db  active  postgres  postgres://alice:xxxxx@db.acme.com/sales

$ sq ls -v --reveal
HANDLE     ACTIVE  DRIVER    LOCATION                                    OPTIONS
@sales_db  active  postgres  postgres://alice:hunter2@db.acme.com/sales
```

To always show passwords, set [`secrets.reveal`](/docs/config#secretsreveal) to `true`.

<span id="substitution"></span>
<span id="reveal-vs-expand"></span>

### Expanding placeholders

If the location has a placeholder, `--reveal` shows the placeholder, and not the password. To get
the value from the keyring, envar, file or 1Password, use `--expand`. The value is still hidden,
unless you use `--reveal` too.

This is what `sq ls -v` shows if [only the password](#keep-only-the-password-in-the-keyring) is in
the keyring:

<div class="wide-table">

| Flags               | Location                                                 |
| ------------------- | -------------------------------------------------------- |
| (none)              | `postgres://alice:xxxxx@db.acme.com/sales`               |
| `--reveal`          | `postgres://alice:${keyring:sales_pw}@db.acme.com/sales` |
| `--expand`          | `postgres://alice:xxxxx@db.acme.com/sales`               |
| `--expand --reveal` | `postgres://alice:hunter2@db.acme.com/sales`             |

</div>

And if the whole location is in the keyring:

<div class="wide-table">

| Flags               | Location                                     |
| ------------------- | -------------------------------------------- |
| (none)              | `${keyring:j2k7m3pxtz}`                      |
| `--reveal`          | `${keyring:j2k7m3pxtz}`                      |
| `--expand`          | `postgres://alice:xxxxx@db.acme.com/sales`   |
| `--expand --reveal` | `postgres://alice:hunter2@db.acme.com/sales` |

</div>

Both flags work with any command that shows a location, such as [`sq src`](/docs/cmd/src), [`sq
ls`](/docs/cmd/ls) and [`sq inspect`](/docs/cmd/inspect). For [`sq ping`](/docs/cmd/ping), use them
with `--json` or `--yaml`, because its text output doesn't have the location.

If `--expand` can't get a value, `sq` shows the location as it does without the flag, so that one
missing secret doesn't stop you from listing your other sources.

To see one keyring entry, use [`sq config keyring get`](/docs/cmd/config-keyring-get) with
`--reveal`.

### What else is hidden

It's not only the password. `sq` also hides:

- Parameters that are secret, such as Postgres's `sslpassword` or DuckDB's `s3_secret_access_key`.
- The user in an HTTP URL, because it can be an access token.
- The whole location, if `sq` can't tell which part is the password.

For Postgres, `sq` hides the value of every parameter, unless it knows that it's safe to show. So
you can see `xxxxx` for something that isn't secret, such as `options` here:

```shell
$ sq ls -v
HANDLE     ACTIVE  DRIVER    LOCATION                                                                OPTIONS
@sales_db  active  postgres  postgres://alice:xxxxx@db.acme.com/sales?sslmode=require&options=xxxxx
```

### Errors and logs

`sq` also hides passwords and secret parameters in errors and logs, including errors from the
database or from a tool such as `pg_dump`. `--reveal` doesn't change that.

An ordinary word can be hidden too, if it's the same as a hidden value. For example, if a Postgres
location has `role=reader`, but that role doesn't exist, the error is `role "xxxxx" does not
exist`.

`sq` can't recognize every form of a secret, so check a log before you share it.

<span id="on-sq-config-export"></span>

## Export your config

[`sq config export`](/docs/cmd/config-export) prints your config, so that you can back it up. It
doesn't hide passwords: a password that's in `sq.yml` is in the export too. On macOS and Linux, if
`--output` creates a new file, only your user can read it. A file that's already there keeps its
permissions.

A placeholder stays as it is. The export doesn't have what's in your keyring, so on another
computer, you'd need to create those entries again. To put the real values in the export instead,
use `--expand`:

```shell {output=yaml}
$ sq config export | grep '@sales_db' -A2
  - handle: "@sales_db"
    driver: postgres
    location: postgres://alice:${keyring:sales_pw}@db.acme.com/sales

$ sq config export --expand | grep '@sales_db' -A2
  - handle: "@sales_db"
    driver: postgres
    location: postgres://alice:hunter2@db.acme.com/sales
```

If a secret can't be found, `--expand` is an error, so you don't get an export that's missing some
of your passwords. If a value has a `$`, the export can have [`$$`](#literal-dollar-signs) instead,
so that it works as an `sq.yml` file.

<span id="threat-model"></span>

## What the keyring protects

The keyring protects your passwords if somebody gets a copy of `sq.yml`: from a git repo, a backup
or a stolen file.

It doesn't protect them from:

- **Programs that you run, including malware.** Once your keyring is unlocked, they can usually
  read it, as `sq` does.
- **Output that you share.** With `--reveal`, or `sq config export --expand`, passwords can end up
  in a CI log or a screen recording.
- **A program that can read `sq`'s memory.** `sq` has the password in memory while it's connected.

If you need more than that, such as passwords that expire, use a secret manager. `sq` can read its
secrets through an [envar](#env) or a [file](#file), or directly from [1Password](#op).
