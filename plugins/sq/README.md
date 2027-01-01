# `sq` agent skill

This plugin teaches AI coding agents to use [`sq`](https://sq.io), the command-line data wrangler.
`sq` queries SQL databases and data files with SLQ, a jq-like language, or with native SQL, and
writes the results as text, JSON, CSV, Excel and more, or into another database.

With the skill loaded, an agent knows how to:

- add and manage sources and their `@handles`, including credentials kept out of the config file
- write SLQ and native SQL queries, including joins across sources
- pick an output format, and use the JSON Schemas for scripting
- inspect, diff and copy tables and databases
- work with each supported database (Postgres, MySQL, SQL Server, SQLite, DuckDB, ClickHouse,
  Oracle, rqlite, Databricks, BigQuery and Cassandra) and file format (CSV, TSV, JSON, Excel and
  Parquet)

## Requirements

The skill needs the `sq` CLI on your `PATH`. See [Install](https://sq.io/docs/install/).

## Install

The marketplace is now `sq`. For a new install, use `sq@sq` even if older instructions say
`sq@sq-io`.

**Already installed `sq@sq-io`?** Skip the install commands below. In Claude Code, keep using
`sq@sq-io` for updates. Installing `sq@sq` as well would give you two copies. In Codex,
[switch marketplaces](#update-an-existing-codex-installation) to keep getting updates.

### Claude Code

```shell
claude plugin marketplace add neilotoole/sq --sparse .claude-plugin plugins
claude plugin install sq@sq
```

### Codex

```shell
codex plugin marketplace add neilotoole/sq --sparse .claude-plugin --sparse plugins
codex plugin add sq@sq
```

See [Agent Skills](https://sq.io/docs/agent-skills/) for other install routes and how each
one updates. You can also install the skill that matches your `sq` version with `sq skill install`.

## Update an existing Codex installation

If you installed `sq@sq-io`, Codex stops updating the plugin because the marketplace name changed.
Remove the old plugin and marketplace, then add them again under the new name.

```shell
codex plugin remove sq@sq-io
codex plugin marketplace remove sq-io
codex plugin marketplace add neilotoole/sq --sparse .claude-plugin --sparse plugins
codex plugin add sq@sq
```

## What the plugin runs

Apart from its manifest and icon, the plugin is Markdown instructions: no hooks, MCP servers or
scripts. It doesn't run anything, send data anywhere or fetch anything itself.

The instructions tell the agent how to run `sq` commands on your machine. Those commands connect to
the data sources you configure, read or write the files you name, and use your `sq` config and
cache directories. `sq` looks up its latest release on GitHub only with `sq version --check`, or if
you've turned on the [`version.notify`](https://sq.io/docs/cmd/version#notices) option. With that
option, it checks at most once a day, and only when it runs in a terminal, as agent commands usually
don't.

## License

MIT. Source: [`plugins/sq/`](https://github.com/neilotoole/sq/tree/master/plugins/sq) in the
[`neilotoole/sq`](https://github.com/neilotoole/sq) repository.
