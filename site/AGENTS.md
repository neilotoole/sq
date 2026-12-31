# AGENTS.md (site/)

Conventions specific to the sq.io website under `site/`. Repo-wide rules in
[AGENTS.md](../AGENTS.md) still apply here.

## Project Overview

This is the source for the sq.io website under `site/` in the
[sq](https://github.com/neilotoole/sq) monorepo. It is a Hugo-based documentation site
for the `sq` CLI tool, uses the Doks theme and Bun tooling, and is deployed on Netlify.

**Tech Stack:**

- Hugo 0.139.2+ (extended version) - static site generator
- Bun 1.4+ - JavaScript runtime and package manager
- Doks theme (Hugo theme for documentation sites)
- Netlify for hosting and CI/CD

## Development Commands

### Local Development

```bash
# Install dependencies (includes Hugo via hugo-installer). Checks for Bun 1.4+ first.
make deps

# Start local dev server at http://localhost:1313
# Note: May take 1+ minute to start, be patient
make site-local
# or
bun start

# Build production site (output to ./public)
make site-build
# or
bun run build

# One-shot CI-equivalent check (deps -> test -> build)
make ci

# Build and preview locally
bun run preview
```

### Linting and Testing

Site CI runs the Bun tests under `scripts/` and checks internal links with lychee.

```bash
make site-test        # script tests and internal links (bun run test:ci)
make site-test-full   # + external link crawl (bun run test:full)
bun run test:scripts  # script tests only, including Hugo link rendering
bun run lint:links:internal   # the internal check directly
```

Formatting and JS linting are handled **repo-wide**, not by site scripts.
Markdown, JSON, YAML, TOML, SCSS/CSS, Go, and site JS are formatted by
**dprint**, and site JS is linted by **Biome**. Run these from the repo root:

```bash
make fmt      # dprint fmt (plus Go imports)
make lint     # golangci-lint, shellcheck, dprint check, Biome
```

The repo-root [`Format`](../.github/workflows/format.yml) workflow gates this.

### Content Generation

```bash
# Regenerate sq command help documentation
# Requires sq CLI to be installed and in PATH
bun run gen:cmd-help

# Regenerate syntax highlighting CSS (Chroma themes)
bun run gen:syntax-css

# Regenerate the full sq inspect output in examples/inspect/
# Requires sq and the sakiladb containers
bun run gen:inspect-examples
```

The `/docs/inspect/*` output reference pages link each YAML example to the full output it was
trimmed from, in [`examples/inspect/`](examples/inspect/). Regenerate those files in the same PR as
any change to what `sq inspect` outputs, then update any page snippet whose values changed. dprint
skips `examples/`, so the files stay byte-for-byte `sq` output.

Keep historical excerpts and generated comparisons in
[`inspect/changelog/`](content/en/docs/inspect/changelog/index.md) separate from the current
examples. Follow the [release guide](../docs/RELEASING.md#updating-the-inspect-output-changelog)
when adding a release.

## Architecture

### Content Organization

**Content structure:**

- `content/en/docs/` - Main documentation in English
  - `cmd/` - Auto-generated command documentation (see below)
  - `drivers/` - Database driver docs
  - `output/` - Output format docs
  - `jsonschema/` - JSON Schema guide and catalog
  - `inspect/` - Inspect command docs
  - `config/` - Configuration docs
  - `query/` - Query Guide, joins, functions and segment order
  - `_index.md` (the Overview page, at `/docs`), `install/` - Key landing pages

**Hugo modules:**

- Uses `cj.rs/gohugo-asciinema` module for embedded terminal recordings
- Module defined in `go.mod`, cached by Hugo

### Command Documentation System

The `content/en/docs/cmd/` directory contains auto-generated help text for sq commands:

1. **Generation script:** `content/en/docs/cmd/generate-cmd-help.sh`
   - Runs `sq help <command> --all` for each reference and `sq --help` for the overview
   - Outputs to `.help.txt` files (e.g., `add.help.txt`, `driver-ls.help.txt`)
   - Also generates config option help in `./options/*.help.txt`

2. **Markdown integration:** Corresponding `.md` files include the help text via Hugo shortcodes.
   Each page opens with a short intro (what the command does, with a link to the guide that
   covers it), followed by any sections of its own, and ends with `## Reference` holding the
   help text.

3. **Regeneration:** Run `bun run gen:cmd-help` in the same PR as any change to a command's flags,
   usage or help text (requires sq installed)

### Layouts and Templates

- `layouts/_default/` - Base templates
- `layouts/shortcodes/` - Custom shortcodes for documentation
  - Includes asciinema player shortcode for terminal recordings
- `layouts/partials/` - Reusable template partials

### Assets Pipeline

- `assets/scss/` - SCSS stylesheets compiled by Hugo Pipes
- `assets/js/` - JavaScript bundled with esbuild
- `static/` - Static assets served as-is
  - `static/casts/` - Asciinema terminal recordings (.cast files)
  - `static/_redirects` - Netlify redirects (e.g., sq.io/install.sh)

### Configuration

Hugo configuration is split by environment:

- `config/_default/` - Base config (config.toml, params.toml, menus, etc.)
- `config/development/` - Static mount for the current schemas staged in `.generated/`
- `config/production/` - Production overrides
- `config/next/` - Staging/next environment

### Syntax Highlighting

Uses Hugo's built-in Chroma (not highlight.js):

- Themes: Nord (light and dark modes)
- Generation: `generate-syntax-css.sh` creates SCSS files
- Output: `assets/scss/components/_syntax.scss` and `_syntax-dark.scss`
- Overrides: `assets/scss/common/_custom.scss`, because the generator overwrites its output files

### Link Checking

`check-links.sh`:

1. Builds a fresh site with Hugo into `.serve-lint`
2. Stages the checkout's current JSON Schemas in that build
3. Maps generated `https://sq.io` URLs back to the local build
4. Runs the package.json-pinned lychee binary against every generated HTML file
5. Reads shared request policy and host exclusions from `lychee.toml`

See [Previewing JSON Schemas](README.md#previewing-json-schemas) for the shortcode,
local build commands, and Docker mount.

Two scopes, selected via `LYCHEE_SCOPE` (or a `full`/`internal` argument):

- `internal` (`bun run lint:links:internal`): only checks pages and assets served
  by the generated site. Stable, no network dependency; this is what `make ci`
  and PR gating use.
- `full` (`bun run lint:links`, the default): also follows third-party external
  links. Used by the nightly [`Site Links`](../.github/workflows/site-links-nightly.yml)
  workflow. To keep "red" meaningful despite flaky third parties, it downgrades
  `403`/`429`/`5xx` responses (genuine `404`/`410`/network errors stay fatal).
  Lychee handles per-request timeouts, retries, and per-host throttling.

`bun install` downloads lychee as a checksummed release binary. The pin is
`otherDependencies.lychee` in `package.json`; update that value and the platform
checksums in `scripts/install-lychee.sh` together. Rust and Cargo are not required.

## CI/CD Workflow

**Triggers and actions:**

- Push or PR to `master` or `develop` with changes under `site/**`, `jsonschema/**` or the
  [Site CI and publishing workflows](../.github/workflows/site-ci.yml) →
  GitHub Actions runs `make ci` (lint, build, artifact validation). PRs also get a Netlify
  deploy preview.
- Stable GitHub release (`vX.Y.Z`, not pre-release) →
  [`site-publish-release.yml`](../.github/workflows/site-publish-release.yml) deploys to
  https://sq.io and runs post-deploy smoke checks
- Manual [`Site Publish (dispatch)`](../.github/workflows/site-publish-dispatch.yml)
  on `master` (or `v0.57.0` for the bootstrap refresh). Requires `NETLIFY_AUTH_TOKEN` and
  `NETLIFY_SITE_ID`.
- Nightly ([`site-data-nightly.yml`](../.github/workflows/site-data-nightly.yml), 07:00 UTC)
  regenerates `site/data/github.toml`; a push triggers Site CI only (no deploy).
  Requires `SITE_DATA_PUSH_TOKEN` (admin PAT with Contents read/write).
- Hourly ([`site-link-cards.yml`](../.github/workflows/site-link-cards.yml)) updates the data for
  the [cards on GitHub links](#cards-on-github-links), on the `site-link-hovercard` branch. It
  doesn't deploy the site.

**Third-party scripts and CSP:** when adding scripts in
[`layouts/partials/head/custom-head.html`](layouts/partials/head/custom-head.html), update
`Content-Security-Policy` in [`netlify.toml`](netlify.toml) in the same PR.

**Netlify configuration** (`netlify.toml`):

- Build command: `bun run build:current` for deploy previews. Production Git builds are disabled.
- Publish directory: `public`
- Plugins: Lighthouse audits, sitemap submission
- Deploy previews run Lighthouse against the deployed URL. Scores appear in the build log and
  Netlify's deploy summary; no report page is published to the site.
- Netlify automatically detects `bun.lock` and uses `bun install`
- `BUN_FLAGS = "--force"` makes that install reinstall every dependency. Netlify restores a
  per-branch `node_modules` cache, and installing a newer `bun.lock` over a stale tree can leave
  nested dependencies missing, which crashes the install stage (#1210). Despite the flag's
  description, `--force` still resolves from `bun.lock` and does not float to newer in-range
  versions.

### Lighthouse

Two separate runners produce Lighthouse scores, and they only agree if kept aligned:

- **Deploy previews:** `@netlify/plugin-lighthouse` audits the deployed preview URL. It runs
  `onSuccess`, after the deploy, using the lighthouse version it depends on.
- **Locally:** `make site-lighthouse` builds the production site, serves it with gzip/brotli, and
  audits `http://localhost:8090`.

`lighthouse` reaches `node_modules` as a dependency of `@netlify/plugin-lighthouse`, and
`overrides` in `package.json` pins it so the plugin and the harness always run the same version.
When bumping that plugin, move the override with it, or local numbers stop predicting preview
numbers.

The other `overrides` entries force patched versions where a parent package pins a version with
known vulnerabilities (#1964). `puppeteer-core` 13.7.0, which Lighthouse 9 uses, pins `ws` 8.5.0
and `tar-fs` 2.1.1 exactly, and `hugo-installer` asks for `semver` `7.3.x`. Each override is
nested under that parent and stays within the major version the parent asks for. Keep them
nested: a top-level override applies to every copy of the package in the tree, including copies
that need a different major version. The `puppeteer-core` key names version 13.7.0 because the
Lighthouse plugin's newer Puppeteer also uses `puppeteer-core`; if Lighthouse moves to another
version, the override stops applying. When a dependency bump makes one unnecessary (check with
`bun why <package>`), remove it, or it can hold back a later fix.

`osv-scanner.toml` lists the advisories in `bun.lock` that remain after the overrides. Each one
needs input the build never gives the package, such as a crafted archive or an
attacker-controlled glob pattern, and has no fix inside the version range its dependents accept.
OSV Scanner and OpenSSF Scorecard read the file only because it sits next to `bun.lock`. Each
entry expires on its `effectiveUntil` date and then shows up again. When it does, check that the
reason still holds before moving the date, and remove entries that a dependency bump has fixed.
Don't add an entry for an advisory that the build could actually trigger; fix or override it.

The harness runs `node_modules/.bin/lighthouse`. Do not switch it back to `bunx lighthouse`: bunx
prefers the local binary but silently falls back to the registry's latest from any other
directory, and the versions are not interchangeable. The same page scored SEO 93 under 9.6.3 and
69 under 13.4.1, because the single failing audit (`is-crawlable`) was reweighted from 1-of-15 to
4-of-11. Accessibility went from 54 audits to 76, and the PWA category was removed in v12.

Even at matching versions, a local run does not reproduce a production score, by design:

- The plugin passes `skipAudits: ['is-crawlable']` when auditing a deploy URL, because Netlify
  injects `x-robots-tag: noindex` on previews. The harness serves without that header, so the
  audit passes on its own merits instead of being skipped.
- Local runs see no Netlify headers (no CSP, no `netlify.toml` caching rules) and no CDN latency.
- Third-party scripts behave differently from `localhost`. Measured the same day on 9.6.8:
  Best Practices was 100 locally and 92 on `https://sq.io`, because the analytics beacon logs a
  console error under a headless browser against the real origin but not against the local server.

So use the harness for relative comparisons, not to predict the number a deploy preview reports.

The plugin's `full-config` is not a distinct configuration: in 9.6.8 it is
`{extends: 'lighthouse:default', settings: {}}`, so the harness's default-config mobile run
already matches it.

## Content Style Guide

### Example handles

Groups are optional, so don't suggest that a handle needs one. Use a single name, such as
`@sales_db`, in an example that introduces handles or adds a first source, and throughout the
Overview and Tutorial pages.

Elsewhere, group related sources under one name, with the database after the slash: `@sakila/pg`,
`@sakila/my`, `@sakila/sl3`. Use a standalone handle such as `@actor` for an independent file. Don't
add a source called `@sakila`: `sq` then refuses `@sakila/pg`, because a handle and a group can't
share a name.

The home page and the `sq explore` page still use older handles, to match their recordings and
screenshots. So does some of `sq`'s help text (`cmd/*.help.txt`), which is generated from the Go
code: don't edit those files by hand.

When you change a handle on a page, change it in all of the page's commands, output and
screenshots. The `@sakila_*` handles in the Go tests are separate, and stay as they are.

### Commands and their output

Put a command and its output in one `shell` block, and start each command with `$`. If the output is
YAML, JSON or a diff, add an `output` label so that it gets its own colors:

````markdown
```shell {output=yaml}
$ sq inspect @sakila/pg --overview --yaml
handle: "@sakila/pg"
```
````

Without the label, output is plain text. The label applies to all the output in the block, and can
name any language that Hugo highlights. `layouts/_default/_markup/render-codeblock-shell.html` does
the coloring. It works only on `shell` blocks, not `sh`.

A command can continue on the next line after a backslash, `|`, `||` or `&&`, inside quotes, or in a
heredoc. Any other line below a command is output, until the next `$`. So give every command a `$`,
and don't show output that has a line starting with `$`.

Start a command with `$` even when the block shows no output, and in a
`{{< tab codelang="shell" >}}` tab. Leave it out only for text that isn't a command to run, such as
usage syntax, and for a multi-line script such as an `if`, `while` or `case`, which the hook can't
treat as one command.

The site's copy button copies only the commands.

In prose, put `stdin`, `stdout` and `stderr` in code format.

### Right-hand TOC

Every docs page shows the right-hand "On this page" TOC, so the layout is the same from
page to page. Set `toc: true` in the front matter of a new page, even a short one such as a
command page whose only heading is "Reference". Don't set `toc: false`.

Section pages (`_index.md`) render through `layouts/docs/list.html`, which shows the TOC only
when the page sets `toc: true`. Set it on any section page with headings, such as
`/docs/drivers`.

### Mermaid diagrams

A `mermaid` code block becomes a diagram, as it does on GitHub:

````markdown
```mermaid
flowchart LR
  A[CSV] --> B[(Scratch DB)]
```
````

The browser draws it, in the site's light or dark theme. Only a page with a diagram loads
[Mermaid](https://mermaid.js.org), which adds about 225 KB for a simple flowchart or ER diagram. If
the block has a syntax error, the build still succeeds, but the page shows the source and logs an
error to the browser console. So look at each new diagram in the local site.

To show the source instead, nest the block in a `markdown` block, as above.

### Cards on GitHub links

A link to a GitHub issue or PR, in any public repo, shows a preview card when a reader hovers over
it or tabs to it. Write an ordinary Markdown link. A new link gets its card within a few hours of
reaching `master`. [`link-hovercard`](https://github.com/neilotoole/link-hovercard) shows the cards,
and `assets/js/link-cards.js` sets it up. See [GitHub link cards](README.md#github-link-cards) for
where the data comes from.

### Asciinema Terminal Recordings

Include terminal recordings using the asciicast shortcode:

```gotemplate
{{< asciicast src="/casts/filename.cast" theme="monokai" poster="npt:0:20" rows="10" speed="1.5" idleTimeLimit="3" >}}
```

- Store casts in `static/casts/`
- `poster="npt:0:20"` sets cover image at 20 seconds
- Usually do NOT set `autoPlay="true"`

**Module cache issue:** If you see "shortcode 'asciicast' not found", run `make deps` to
refresh Hugo modules.

### Alerts

Use Hugo alert shortcodes for callouts:

```gotemplate
{{< alert icon="👉" >}}
Important note for readers.
{{< /alert >}}
```

## Redirects

- **Hugo aliases:** Use Hugo's `alias` front matter for content-based redirects
- **Static redirects:** Add entries to `static/_redirects` for non-content redirects
  (Netlify format)
  - Automatically appended to `public/_redirects` during build

## Important Notes

- **Hugo version:** Extended version required (specified in package.json otherDependencies)
- **Bun version:** Requires Bun 1.4+. Bun 1.4 writes a `bun.lock` format that earlier versions
  can't read; an older Bun ignores the lockfile, re-resolves, and drops the nested `overrides`.
  Bun doesn't enforce `engines` in `package.json`, so `make deps`, `make deps-links` and
  `make check` check the version.
- **Build time:** Initial local server start can take 1+ minute
- **Command help:** The `gen:cmd-help` script requires the `sq` CLI installed locally
- **Module cache:** Run `make deps` if Hugo module issues occur
- **Lockfile:** Project uses `bun.lock` (text-based lockfile, introduced in Bun 1.2+) for
  dependency management
