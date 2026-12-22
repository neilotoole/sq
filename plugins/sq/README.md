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
  Oracle, rqlite and Databricks) and file format (CSV, TSV, JSON and Excel)

## Requirements

The skill needs the `sq` CLI on your `PATH`. See [Install](https://sq.io/docs/install/).

## Install

In Claude Code, from your shell:

```shell
claude plugin marketplace add neilotoole/sq --sparse .claude-plugin plugins
claude plugin install sq@sq-io
```

See [Agent Skills](https://sq.io/docs/agent-skills/) for Codex and the other install routes, and
how each one updates. You can also install the skill that matches your `sq` version with
`sq skill install`.

## What the plugin runs

Apart from its manifest and icon, the plugin is Markdown instructions: no hooks, MCP servers or
scripts. It doesn't run anything, send data anywhere or fetch anything itself.

The instructions tell the agent how to run `sq` commands on your machine. Those commands connect to
the data sources you configure, read or write the files you name, and use your `sq` config and
cache directories. `sq version` also checks GitHub for the latest `sq` release.

## License

MIT. Source: [`plugins/sq/`](https://github.com/neilotoole/sq/tree/master/plugins/sq) in the
[`neilotoole/sq`](https://github.com/neilotoole/sq) repository.
