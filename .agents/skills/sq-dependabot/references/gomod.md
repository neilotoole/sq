# Go modules (gomod)

Two `gomod` entries in [`.github/dependabot.yml`](../../../../.github/dependabot.yml):

- **`/`**, the sq module. Branches `dependabot/go_modules/<module>-<version>`.
- **`/tools/*`**, the isolated tool modules described in
  [`tools/README.md`](../../../../tools/README.md): `betteralign`, `golangci-lint`,
  `goimports-reviser`, `tparse`. Only the tool itself is allowed, not its
  dependencies. Branches `dependabot/go_modules/tools/<name>/...`.

`github.com/xo/dburl` is ignored on purpose (#1348): `usql` v0.21.6 needs a
`dburl` API that later `dburl` releases removed, so `dburl` moves only when
`usql` moves. Never bump `dburl` on its own. A `usql` bump is **high** risk; the
same PR removes the `ignore` entry once `usql` is past v0.21.6.

## Risk

| Level  | Examples                                                                                                                             | Action                    |
| ------ | ------------------------------------------------------------------------------------------------------------------------------------ | ------------------------- |
| Low    | Patch or minor of an indirect or test-only module; `tparse`, `betteralign`                                                           | Roll up                   |
| Medium | Patch or minor of a direct runtime module; any DB driver library; `golangci-lint`                                                    | Roll up with extra checks |
| High   | Major, including a `0.x` minor (semver allows breaking changes there); a `replace` change; `usql`; `duckdb-go` across a DuckDB minor | Hold; its own PR          |

## DB driver libraries: PR CI does not test them

A driver library bump changes only `go.mod` and `go.sum`. The DB integration
legs in [`db-pr.yml`](../../../../.github/workflows/db-pr.yml) trigger on
`drivers/**`, and server-backed tests skip without their `SQ_TEST_SRC__*`
envar, so green PR checks and `make test-short` never run the new library
against a database. Dispatch the legs for the engine yourself, on the pushed
roll-up branch:

| Module                                       | Engines (dispatch inputs)          |
| -------------------------------------------- | ---------------------------------- |
| `github.com/jackc/pgx/v5`                    | `postgres`                         |
| `github.com/go-sql-driver/mysql`             | `mysql`, `mariadb`                 |
| `github.com/microsoft/go-mssqldb`            | `sqlserver`                        |
| `github.com/ClickHouse/clickhouse-go/v2`     | `clickhouse`                       |
| `github.com/sijms/go-ora/v2`                 | `oracle`                           |
| `github.com/rqlite/gorqlite`                 | `rqlite`                           |
| `github.com/databricks/databricks-sql-go/v2` | None: dispatch `db-databricks.yml` |
| `cloud.google.com/go/bigquery`               | None: dispatch `db-bigquery.yml`   |

```bash
gh workflow run db-integration.yml --ref <branch> -f mysql=bookends -f mariadb=bookends
gh run list --workflow db-integration.yml --branch <branch> --limit 3
```

`bookends` is the newest and oldest tested tag. Link the finished run in the PR
body. `go-ora` and `gorqlite` are pinned to commits (pseudo-versions); a bump to
either is a deliberate maintainer change, not a Dependabot one.

The embedded engines, `github.com/mattn/go-sqlite3` and
`github.com/duckdb/duckdb-go/v2`, run in PR CI on Linux and macOS. Both are CGo,
and `test-windows-full` only runs on a PR that touches `drivers/`, `libsq/files/`,
`libsq/core/ioz/lockfile/`, the shell completion code, `.github/workflows/main.yml` or
`scripts/go-test-shard.sh`, so dispatch Main Pipeline to cover Windows:

```bash
gh workflow run main.yml --ref <branch>
```

`duckdb-go` moves its `duckdb-go-bindings` and `libduckdb` modules in lockstep;
`go get github.com/duckdb/duckdb-go/v2@<version>` handles that (see the comment
in `go.mod`).

## Tool modules

| Tool                | Check after the bump                                                                                                                                                                                                                                                                                 |
| ------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `golangci-lint`     | `make lint` passes. CI's lint job pins its own copy through `GOLANGCI_LINT_VERSION` in [`main.yml`](../../../../.github/workflows/main.yml); set it to the same version or local and CI lint diverge. New findings from a new linter version: fix them in the roll-up only if small, otherwise hold. |
| `goimports-reviser` | `make fmt`, then `git status`. If it reorders imports across the tree, hold it for its own PR.                                                                                                                                                                                                       |
| `tparse`            | `cd tools/tparse && go tool tparse -v` prints the new version.                                                                                                                                                                                                                                       |
| `betteralign`       | `make gen` (it runs betteralign on the generated parser), then `git status` shows no change.                                                                                                                                                                                                         |
| `vacuum`            | Update the digests in [`tools/vacuum/vacuum.sh`](../../../../tools/vacuum/vacuum.sh) from the release's `checksums.txt`, then `make jsonschema-lint` passes.                                                                                                                                         |

## Validate

```bash
make test-short
make lint
go mod why -m <module>     # when the go.sum diff pulls in a module you did not expect
```
