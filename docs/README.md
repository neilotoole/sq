# `sq` contributor documentation

These guides cover developing, testing and releasing [`sq`](../README.md).

Looking for installation instructions, commands or query syntax?
See the [`sq` user documentation](https://sq.io).

## Getting started

- **[Pull requests](./PULL_REQUESTS.md)** explains how to check for overlapping work,
  prepare your changes and submit a PR.
- **[Example PR](./EXAMPLE_PR.md)** shows before-and-after output, test results and a suggested
  CHANGELOG entry.
- **[Agent instructions](../AGENTS.md)** explain repository conventions for AI coding assistants.

## Development

- **[Local development](./DEVELOPER.md)** covers prerequisites, tools, Makefile targets,
  Git hooks and the dev container.
- **[Architecture](./ARCHITECTURE.md)** maps the core types, interfaces and their relationships.
- **[JSON Schemas](./JSONSCHEMA.md)** covers command output, validation and schema revisions.
- **[Driver development](./DRIVERS.md)** covers implementing and testing data source drivers.
- **[Source locations](./LOCATIONS.md)** explains how `sq` reads a source's location, and which
  parts of it can be shown.
- **[SLQ grammar](./GRAMMAR.md)** explains the query language, the parser and how to edit the grammar.
- **[Themes](./THEMES.md)** covers the theme element reference and adding a built-in theme or a
  new themeable element.
- **[Models](../tools/ml/README.md)** covers the tools in `tools/ml` that train and evaluate the model
  that detects header rows. Start with the [tutorial](../tools/ml/TUTORIAL.md).
- **[Website](../site/README.md)** covers developing, testing and publishing sq.io.

## Testing, CI and releases

- **[Test databases (Sakila)](./SAKILA.md)** covers the sample dataset, database fixtures
  and Docker images used in `sq` tests.
- **[Continuous integration](./CI.md)** covers GitHub Actions, integration tests and
  release automation.
- **[Releasing](./RELEASING.md)** explains how to prepare the CHANGELOG, cut releases and publish
  patches.
- **[CPE dictionary entries](./CPE.md)** explains how to check for and request NIST CPE entries
  for new releases.
