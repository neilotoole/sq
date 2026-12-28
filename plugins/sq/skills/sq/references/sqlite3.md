# SQLite (`sqlite3` driver)

Local file-based [SQLite](https://www.sqlite.org/) databases. Driver type in `sq driver ls`: **`sqlite3`**.

**Canonical docs:** [SQLite driver](https://sq.io/docs/drivers/sqlite/)

## Add a source

Use [`sq add`](https://sq.io/docs/cmd/add) with the path to the `.db` file (relative or absolute). Example:

```shell
sq add ./sakila.db
sq add --driver=sqlite3 ./sakila.db
```

`sq` can usually [detect](https://sq.io/docs/detect/#driver-type) SQLite files; use `--driver=sqlite3` if needed.

**Connection string form** with prefix `sqlite3://` and optional [parameters](https://github.com/mattn/go-sqlite3#connection-string):

```shell
# Read/write, but don't create the file if it's missing.
sq add 'sqlite3://sakila.db?mode=rw'

# Read-only: any write fails.
sq add 'sqlite3://sakila.db?mode=ro'

# Read a file that another process has locked.
sq add 'sqlite3://cookies.sqlite?immutable=1' --handle @cookies
```

With `mode=ro`, `mode=rw` or `immutable=1`, the file must already exist.

`sq sql` opens the file read-write unless you pass `--readonly` (`--ro`), which refuses all writes.

## Create a new empty database

```shell
sq add --driver=sqlite3 hello.db
```

Then create its tables with a SQL script, if you have one:
`sq sql --src @hello --script schema.sql`.

## Notes

- SQLite implements the full optional driver feature set for `sq`.
- Extension support is documented on [sq.io](https://sq.io/docs/drivers/sqlite/) (early access); some features may require [`sq sql`](https://sq.io/docs/cmd/sql).
