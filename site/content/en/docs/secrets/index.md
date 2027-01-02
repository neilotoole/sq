---
title: Secrets
description: Keep passwords out of sq's config file, and out of its output.
lead: ""
draft: false
images: []
weight: 1130
toc: true
url: /docs/secrets
---

A source's [_location_](/docs/concepts#location) tells `sq` where to find the data.
[`sq add`](/docs/cmd/add) saves it in the [config file](/docs/config#location), `sq.yml`. For a
file, it's the path or URL of the file:

```yaml
location: /data/sales.csv
```

For a database, it's the connection string, which often includes a password:

```yaml
location: postgres://alice:hunter2@db.acme.com/sales
```

By default, `sq` saves the password in `sq.yml` as plain text, with the rest of the location. On
macOS and Linux, `sq` creates that file so that only your user can read it. But the password is
still easy to leak: for example, if you commit the file to git, or copy it to another computer.

Instead, you can keep the password in your operating system's keyring, an environment variable
(_envar_), a separate file, 1Password, or a password store such as `pass`. `sq.yml` then contains
only a placeholder, and `sq` gets the password when it connects.

Wherever you keep your secrets, `sq` [hides](#redaction) the ones that it recognizes when it shows
a location.

<span id="overview"></span>
<span id="choosing-a-scheme"></span>

## Where to keep secrets

<div class="wide-table">

| Where                  | Placeholder                      | Good for                                                          |
| ---------------------- | -------------------------------- | ----------------------------------------------------------------- |
| `sq.yml` (the default) | None                             | A database with nothing to protect, such as a local test database |
| [OS keyring](#keyring) | `${keyring:sales_pw}`            | Your own computer                                                 |
| [Envar](#env)          | `${env:SALES_PW}`                | CI, which can usually set envars for you                          |
| [Separate file](#file) | `${file:/run/secrets/sales_pw}`  | Docker and Kubernetes, which mount secrets                        |
| [1Password](#op)       | `${op://Private/sales/password}` | Passwords that you already keep in 1Password                      |
| [`pass`](#pass)        | `${pass://sales/password}`       | Passwords that you keep in pass, gopass or passage                |

</div>

You can use a different one for each source.

Other secret managers, such as HashiCorp Vault or AWS Secrets Manager, can usually put a secret in
an [envar](#env) or a [file](#file), and `sq` can read it from there. If you'd like `sq` to read
from one directly, tell us in [#2496](https://github.com/neilotoole/sq/issues/2496).

## Keyring

A keyring is where your operating system keeps passwords, encrypted. It's unlocked when you log in.
`sq` works with [Keychain][keychain] on macOS, [Credential Manager][cred-mgr] on Windows, and the
[Secret Service][secret-svc] on Linux, such as [GNOME Keyring][gnome-keyring] or
[KWallet][kwallet]. A Linux server or container often has no keyring: use an [envar](#env) or a
[separate file](#file) there.

[keychain]: https://support.apple.com/guide/keychain-access/welcome/mac
[cred-mgr]: https://learn.microsoft.com/en-us/windows/win32/secauthn/credential-manager
[secret-svc]: https://specifications.freedesktop.org/secret-service/latest/
[gnome-keyring]: https://wiki.gnome.org/Projects/GnomeKeyring
[kwallet]: https://apps.kde.org/kwalletmanager5/

<span id="keep-only-the-password-in-the-keyring"></span>

### Add a source

Use `--store keyring`. With `-p`, `sq` prompts for the password, so it doesn't end up in your shell
history:

```shell
$ sq add postgres://alice@db.acme.com/sales --handle @sales_db -p --store keyring
Password: [ENTER]
@sales_db  postgres  alice@db.acme.com/sales
```

`sq` saves the password in the keyring. In `sq.yml`, a placeholder takes its place, with the ID of
the keyring entry, `j2k7m3pxtz`:

```yaml
- handle: "@sales_db"
  driver: postgres
  location: postgres://alice:${keyring:j2k7m3pxtz}@db.acme.com/sales
```

To check that `sq` can get the password and connect, use [`sq ping`](/docs/cmd/ping):

```shell
$ sq ping @sales_db
@sales_db      13ms  pong
```

`--store keyring` also works for a location with another secret in it, such as the access token of a
CSV file on a website, or DuckDB's `s3_secret_access_key` parameter:

```shell
$ sq add 'https://acme.com/sales.csv?token=abc123' --handle @sales_csv --store keyring
@sales_csv  csv  sales.csv
```

If there's more than one secret, each has its own keyring entry. `sq add` gives an error if it can't
tell which part of the location is the secret. That's usually because the password has a special
character in it, such as `/`, that isn't [encoded](#url-encoding).

To always use the keyring when you add a source with a password or other secret, set
[`secrets.store`](/docs/config#secretsstore):

```shell
$ sq config set secrets.store keyring
```

### Move existing passwords

If `sq.yml` already contains passwords or other secrets, use
[`sq config keyring migrate`](/docs/cmd/config-keyring-migrate) to move them to the keyring:

```shell
$ sq config keyring migrate --all
HANDLE       STATUS   DETAIL
@sales_db    migrate  postgres://alice:${keyring:<new-id>}@db.acme.com/sales
@billing_db  migrate  postgres://bob:${keyring:<new-id>}@${env:DB_CLUSTER}.db.acme.com/billing
@hr_db       skip     invalid mysql location: invalid port at byte 15
Proceed with migration? [y/N] y
HANDLE       STATUS    DETAIL
@sales_db    migrated  postgres://alice:${keyring:j2k7m3pxtz}@db.acme.com/sales
@billing_db  migrated  postgres://bob:${keyring:b1j5adn52w}@${env:DB_CLUSTER}.db.acme.com/billing
```

It moves each password or other secret, and leaves the rest of the location in `sq.yml`. For a
database server, a secret is anything that `sq ls -v` [hides](#redaction).

In the URL of a file, such as a CSV file, a param is a secret only if it has a name that's often used
for one, such as `token`, `key` or `sig`. If your URL has a secret in another param, put a
[placeholder](#placeholders) there yourself.

If `sq` can't tell which part of a location is the secret, it lists the source as `skip`, and the
secret stays in `sq.yml`. Here, the location of `@hr_db` is `mysql://carol:hunt/er2@db.acme.com/hr`.
The `/` in the password isn't [encoded](#url-encoding), so `sq` can't read it. Correct the location
with [`sq config edit @hr_db`](/docs/cmd/config-edit), and then run `migrate` again.

Older copies of `sq.yml` still contain the passwords. They can be in git, or in the
[backup](/docs/config#upgrades) that `sq` makes when it upgrades the file. Delete the copies, or
change the passwords.

### Share a password

Sources can share a keyring entry, so when the password changes, you update it in one place. First,
save the password with [`sq config keyring create`](/docs/cmd/config-keyring-create). Choose any
name for it, such as `sales_pw`:

```shell
$ sq config keyring create sales_pw -p
Password: [ENTER]
```

Then add each source, with a placeholder where the password would be:

```shell
$ sq add 'postgres://alice:${keyring:sales_pw}@db.acme.com/sales' --handle @sales_db
@sales_db  postgres  alice@db.acme.com/sales
```

The single quotes stop your shell from replacing the `${…}` itself.

If you've already added a source, use [`sq config edit @sales_db`](/docs/cmd/config-edit) instead.
It opens the source's config in your editor, where you can change the location.

### Change a password

[`sq ls -v`](/docs/cmd/ls) shows the ID of the source's keyring entry:

```shell
$ sq ls -v
HANDLE     ACTIVE  DRIVER    LOCATION                                                  OPTIONS
@sales_db  active  postgres  postgres://alice:${keyring:j2k7m3pxtz}@db.acme.com/sales
```

Update that entry, and type the new password at the prompt:

```shell
$ sq config keyring update j2k7m3pxtz -p
Password: [ENTER]
```

If the password is the user's password in a URL, as here, type the real password. But for
[a few URLs](#encode-the-password), such as one with a Unix socket, you have to encode it. If the
password is anywhere else, type it as the location needs it: see [URL encoding](#url-encoding).

<span id="whole-location"></span>

In `sq` v0.60.0 and earlier, `--store keyring` and `migrate` put the whole location in the keyring.
Such a source still works. In `sq ls -v`, its location is only a placeholder,
`${keyring:j2k7m3pxtz}`. To change its password, update the entry with the whole location, such as
`postgres://alice:NEW_PASSWORD@db.acme.com/sales`. To see what's in the entry now, use
[`sq config keyring get`](/docs/cmd/config-keyring-get) with `--reveal`.

<span id="managing-keyring-entries"></span>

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

- **`referenced`:** a source in your config uses the keyring entry.
- **`orphan`:** no source in your config uses it.
- **`missing`:** a source uses it, but it isn't in the keyring, so that source can't connect.

If you don't need an orphan anymore, delete it with
[`sq config keyring rm`](/docs/cmd/config-keyring-rm).

You can also delete all the orphans at once, but be careful if you have more than one config
directory. They all share your user account's single keyring, but `sq` checks only the current
config, so an orphan here could still be in use by another config. Run `sq config keyring ls` with
each config first. If none of them needs the orphans, use
[`sq config keyring prune`](/docs/cmd/config-keyring-prune). It deletes them without asking, so
preview with `--dry-run` first.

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

If the file ends with a newline, `sq` leaves it out. If it ends with several, `sq` leaves out only
the last one.

The path can start with `~/`, for your home directory. If you give `sq add` a relative path, it
saves the absolute path. If you edit `sq.yml` yourself, a relative path is an error.

You can also write `${file:///run/secrets/sales_pw}`, which means the same path.

<span id="op"></span>

## 1Password

`${op://VAULT/ITEM/FIELD}` loads the value of a field in 1Password. It's 1Password's own
[secret reference](https://www.1password.dev/cli/secret-reference-syntax), so a section
name works too: `${op://VAULT/ITEM/SECTION/FIELD}`.

```yaml
location: postgres://alice:${op://Private/sales/password}@db.acme.com/sales
```

`sq` gets the value from 1Password's command-line tool, `op`. **You need to install `op`
yourself:** it doesn't come with `sq`, and it's separate from the 1Password app. Follow 1Password's
[instructions](https://www.1password.dev/cli/get-started) to install it and sign in.
Then check that you have version 2 or later:

```shell
$ op --version
2.43.0
```

If nobody is there to sign in, such as in CI, use a 1Password
[service account](https://www.1password.dev/service-accounts) instead, and set the
envar `OP_SERVICE_ACCOUNT_TOKEN` to its token.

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

## pass

If you use [pass](https://www.passwordstore.org/), put the entry's path after `pass://`.
For example, if you use `pass show sales/password` to look up the password, write:

```yaml
location: postgres://alice:${pass://sales/password}@db.acme.com/sales
```

You can also keep the whole location in an entry:

```yaml
location: ${pass://sales/dsn}
```

Install `pass` and check that you can decrypt the entry. Give the path to an entry, not a folder.
`sq` runs `pass show -- sales/password` for the first example and reads only the first line.
It reads each entry at most once per invocation. To change a password, use `pass insert`.

To use [gopass](https://www.gopass.pw) or [passage](https://github.com/FiloSottile/passage),
set `SQ_SECRET_PASS_BINARY` to the command name or its full path. Keep `pass://` in the
placeholder. For example:

```shell
export SQ_SECRET_PASS_BINARY=gopass
```

With `gopass`, `sq` runs `gopass show -o -- sales/password`. With `passage`, it runs
`passage show -- sales/password`. If the entry is missing, `sq` reports `secret not found`.
For other errors, such as a locked key, it shows the command's error message.

## Placeholders

A placeholder can be any part of a location, or all of it. A location can have several
placeholders, of different types:

```yaml
location: postgres://alice:${keyring:sales_pw}@${env:DB_CLUSTER}.db.acme.com/sales
```

Put the whole secret in the placeholder. Any part of it that you type next to the placeholder is
saved in `sq.yml` as plain text, unless [`secrets.store`](/docs/config#secretsstore) is `keyring`.

`sq` doesn't look for placeholders inside a placeholder's value. If the value has `${…}` in it,
that's ordinary text.

If a location has any placeholder, you can't use `sq add` with `-p` or `--store`. So, if you use a
placeholder for the server, use one for the password too. If you type the password in the location
instead, `sq` saves it in `sq.yml`, unless [`secrets.store`](/docs/config#secretsstore) is
`keyring`.

<span id="verifying-a-source"></span>
<span id="verifying-placeholders-resolve"></span>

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
  encode it yourself. For example, a password of `a@b` is `a%40b`. In a string of fields, such as
  `host=db password=${env:SALES_PW}`, a value that has a space, a quote or a `;` in it can need
  quotes around it, and a `\` before some characters.

<span id="encode-the-password"></span>

There are some exceptions, where `sq` uses the user and password as they are too. So encode them if
the URL has any of these:

- Several servers, where one has a port and the last doesn't, as in `db1:5432,db2`.
- A Unix socket for the server, as in `postgres://alice:${env:SALES_PW}@%2Fvar%2Frun%2Fpostgresql/sales`.
- A user with a special character that isn't encoded, such as the `^` in `al^ice`.

If you type the password at `sq add`'s `-p` prompt, `sq` always encodes it for you.

### Literal dollar signs

In a location, `$$` means one `$`. That matters only if the location itself contains `$$`, or a
`${` that isn't a placeholder. Write `$$$$` for `$$`, and `$${` for `${`. Any other `$`, as in
`p$ssw0rd`, is fine as it is. In a URL's password, `{` isn't allowed, so write `$%7B` for `${`.

```yaml
# The password is pa$$word
location: postgres://alice:pa$$$$word@db.acme.com/sales
```

If you type the password at the `-p` prompt, or it comes from a placeholder, use the real password.
`sq` takes care of the `$`.

`sq` had no placeholders before v0.54.0. If your config is older than that, `sq` changes `$` to
`$$` where it's needed, when it [upgrades](/docs/config#upgrades) the file.

<span id="redaction"></span>

## How `sq` hides passwords

When `sq` shows a location, it shows the password as `xxxxx`. A placeholder isn't a secret, so `sq`
shows it. If the password is in `sq.yml`, use
`--reveal` to see it:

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

Suppose that the password is in the keyring, so `sq.yml` contains only a placeholder for it:

```yaml
location: postgres://alice:${keyring:sales_pw}@db.acme.com/sales
```

`sq ls -v` shows the placeholder, and not the password. So does `--reveal`, because it shows what's
in `sq.yml`. To see the password, add `--expand`, which replaces each placeholder with its real
value:

<div class="wide-table">

| Command                      | Location that you see                                    |
| ---------------------------- | -------------------------------------------------------- |
| `sq ls -v`                   | `postgres://alice:${keyring:sales_pw}@db.acme.com/sales` |
| `sq ls -v --reveal`          | `postgres://alice:${keyring:sales_pw}@db.acme.com/sales` |
| `sq ls -v --expand`          | `postgres://alice:xxxxx@db.acme.com/sales`               |
| `sq ls -v --expand --reveal` | `postgres://alice:hunter2@db.acme.com/sales`             |

</div>

`--expand` on its own still hides the password. It's more useful for a placeholder that isn't a
secret, such as `${env:DB_CLUSTER}`, or that has the whole location in it.

Both flags work with any command that shows a location, such as [`sq src`](/docs/cmd/src),
[`sq ls`](/docs/cmd/ls) and [`sq inspect`](/docs/cmd/inspect). For [`sq ping`](/docs/cmd/ping), use
them with `--json`, because its text output doesn't have the location.

If a secret is missing, `sq ls --expand` shows that location as it does without `--expand`, so you
can still list your other sources. A command that connects, such as `sq inspect` or `sq ping`,
still [fails](#if-a-secret-cant-be-found).

To see one keyring entry, use [`sq config keyring get`](/docs/cmd/config-keyring-get) with
`--reveal`.

### What else is hidden

It's not only the password. `sq` also hides:

- Parameters that are secret, such as Postgres's `sslpassword` or DuckDB's `s3_secret_access_key`.
- The user in the HTTP URL of a file, because it can be an access token.
- The whole location, if `sq` can't tell which part is the password.

`sq` hides the value of every parameter, unless it knows that it's safe to show. In the HTTP URL of a
file, it hides all of them. So you can see `xxxxx` for something that isn't secret, such
as `options` here:

```shell
$ sq ls -v
HANDLE     ACTIVE  DRIVER    LOCATION                                                                OPTIONS
@sales_db  active  postgres  postgres://alice:xxxxx@db.acme.com/sales?sslmode=require&options=xxxxx
```

`sq` can't recognize every secret. For example, if the path of a URL contains a token, `sq` shows
it. If you use a placeholder for the token, `sq ls -v` shows only the placeholder, but `--expand`
shows the token, even without `--reveal`. So check `sq`'s output before you share it.

### Errors and logs

`sq` also hides passwords and secret parameters in errors and logs, including errors from the
database or from a tool such as `pg_dump`. `--reveal` doesn't change that.

An ordinary word can be hidden too, if it's the same as a hidden value. For example, if a Postgres
location has `role=reader`, but that role doesn't exist, the error is `role "xxxxx" does not
exist`.

`sq` can't recognize every form of a secret, so check a log before you share it.

<span id="on-sq-config-export"></span>

## Export your config

[`sq config export`](/docs/cmd/config-export) makes a copy of your config, so that you can back
it up:

```shell
$ sq config export --output sq-backup.yml
```

It doesn't hide passwords: a password that's in `sq.yml` is in the export too. On macOS and Linux,
only your user can read the exported file, even if the file already existed.

A placeholder stays as it is:

```yaml
location: postgres://alice:${keyring:sales_pw}@db.acme.com/sales
```

The export doesn't have what's in your keyring, so on another computer, you'd need to create those
keyring entries again.

To put the real values in the export instead, use `--expand`:

```shell
$ sq config export --expand --output sq-backup.yml
```

The location then has the password in it:

```yaml
location: postgres://alice:hunter2@db.acme.com/sales
```

The export contains your sources' passwords as plain text, so delete it when you've finished with
it.

If a secret is missing, `sq config export --expand` fails, so you don't get an export without some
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
secrets through an [envar](#env) or a [file](#file), or directly from [1Password](#op) or
[`pass`](#pass).
