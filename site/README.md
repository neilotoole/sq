# sq.io website

This directory is the source for the [sq.io](https://sq.io) website inside the
[sq](https://github.com/neilotoole/sq) monorepo (`site/`). It hosts documentation for the
[`sq`](https://github.com/neilotoole/sq) CLI.

This site is built using:

- [Hugo](https://gohugo.io) site generator
- Its own theme, in plain CSS (see [Theme](#theme))
- [Bun](https://bun.sh) tooling
- [Netlify](https://www.netlify.com) hosting

Production publishes to [sq.io](https://sq.io) are **manual** (workflow dispatch) or
**automatic on stable sq releases**. Merging `site/**` to `master` runs Site CI only.
See [CI Workflow](#ci-workflow) below.

## Contributing

Open an [issue](https://github.com/neilotoole/sq/issues) or submit a [pull request](https://github.com/neilotoole/sq/pulls)
against [`neilotoole/sq`](https://github.com/neilotoole/sq) in this monorepo.

### 1. Clone the monorepo and enter this directory

```bash
git clone https://github.com/neilotoole/sq.git && cd sq/site
```

### 2. Install dependencies

On Windows, use Windows Subsystem for Linux (WSL) or the
[dev container](../docs/DEVELOPER.md#dev-container). The lychee installer supports
Linux and macOS only.

From this directory (`site/`), use the **Makefile**:

```bash
make deps
```

`make deps` checks for Bun 1.4 or later, then runs `bun install`. An older Bun can't read
`bun.lock` and drops the `overrides` in `package.json`, so check your version before running
`bun install` directly.

### 3. Make changes and test locally

```bash
# Dev server at http://localhost:1313 (may take a minute to come up; be patient)
make site-local
# same as: bun start

# Run the script tests and check internal links
make site-test
# same as: bun run test:ci

# Optional: Docker smoke checks against a containerized dev server (:8080)
make smoke-test

# Run the script tests and check internal and external links
make site-test-full
# same as: bun run test:full

# Production build to public/
make site-build
# same as: bun run build

# Build a local preview with the checkout's current JSON Schemas
bun run build:local
```

Verify local tooling (Bun, Hugo, Netlify CLI, jq, curl): `make check`.

**Netlify API credentials** (maintainers only, for `make site-netlify-validate`):

```bash
cp .env.example .env
# Edit .env — see .env.example for where to get each value
make check-netlify
```

`check-netlify` runs `scripts/checkenv.bash --merge` against `.env` (sync keys
from `.env.example`, then validate; no interactive prompts).
`.env` is gitignored; never commit it.

One-shot check matching **Site CI** (`deps` → test → build): `make ci`.

**Netlify deploy-preview validate** (Dependabot Full mode / Layer B):

Check out the **PR branch** at its current head (`gh pr checkout <n>`) with a
**clean** working tree before validating — Layer B uploads the local `site/`
tree, not GitHub’s PR ref.

```bash
make check-netlify                        # once per machine / after editing site/.env
export MESSAGE="PR #573 dependabot shx"   # optional
make site-netlify-validate
```

Same variables as [Site Publish (dispatch)](../.github/workflows/site-publish-dispatch.yml)
GitHub Actions secrets.

Runs `netlify-cli deploy --build --context deploy-preview` and polls the
Netlify API until `state=ready`. See
[`.agents/skills/sq-dependabot/`](../.agents/skills/sq-dependabot/).

### Site testing

Think of site testing as two layers:

1. **Stable checks (must pass on PRs)**
   `make ci` runs `make site-test`, which runs `bun run test:ci`. It runs the Bun tests in
   `scripts/` and checks internal links against a temporary local build. Run
   `bun run test:scripts` for the script tests alone. The Hugo tests use a preview URL
   to catch links that accidentally point to production.

2. **External link crawl (informational on PRs)**
   GitHub Actions also runs a full `bun run lint:links` crawl after `make ci`.
   That step is configured as **non-fatal** because third-party sites can be
   slow, flaky, or rate-limit automated requests even when your change is fine.

If you want the full external crawl locally, use `make site-test-full` (or
`bun run lint:links`).

`bun run test` runs the script tests and the full link crawl. PR CI uses `bun run test:ci`
via `make site-test`.

### 4. Submit a Pull Request

Create a PR in [`neilotoole/sq`](https://github.com/neilotoole/sq/pulls) with your changes under `site/`.

## Content Style Guide

Follow the [repository terminology](../AGENTS.md#terminology) when writing for sq.io.

### Alerts

Use Hugo alert shortcodes to highlight important information:

```gotemplate
{{< alert icon="👉" >}}
This is an important note for the reader.
{{< /alert >}}
```

## Development

### CI Workflow

The project uses GitHub Actions and Netlify for continuous integration:

| Trigger                             | Action                                                                                                                        |
| ----------------------------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| Push or PR to `master` or `develop` | `.github/workflows/site-ci.yml` runs `make ci` on `site/**` or `jsonschema/**` changes, plus an informational full link crawl |
| Pull request                        | Netlify deploy preview (when configured)                                                                                      |
| Stable GitHub release (`vX.Y.Z`)    | `.github/workflows/site-publish-release.yml` builds, deploys to [sq.io](https://sq.io), and runs post-deploy smoke checks     |
| Manual `workflow_dispatch`          | `.github/workflows/site-publish-dispatch.yml` publishes docs or dependency changes before the next release                    |
| Daily schedule / manual             | `.github/workflows/site-links-nightly.yml` runs an external link crawl and verifies published schemas                         |
| Daily schedule / manual             | `.github/workflows/site-data-nightly.yml` refreshes `data/github.toml`; push triggers Site CI only (no production deploy)     |
| Hourly schedule / manual            | `.github/workflows/site-link-cards.yml` updates the [GitHub link card](#github-link-cards) data, without a deploy             |

Merging to `master` with changes under `site/**` or `jsonschema/**` runs Site CI (lint, build, artifact
validation) but does **not** update production. Netlify's git integration remains
suppressed via `[context.production] ignore = "exit 0"` in `netlify.toml` — production
deploys go through GitHub Actions + the Netlify CLI
([`site-publish-netlify.yml`](../.github/workflows/site-publish-netlify.yml)).

For a manual publication, run **Site Publish (dispatch)** on `master` and enter
`DEPLOY`. The one bootstrap exception is the `v0.57.0` tag, to refresh the development
schemas after integration while keeping the released documentation. Follow the
[first publication procedure](../docs/RELEASING.md#first-publication-and-integration)
before deploying from `master` for the first time after v0.57.0. Never run a production
workflow from a ref predating JSON Schema support. Use deploy previews for branches.
A stable GitHub release triggers **Site Publish (release)** automatically. Both workflows
require the `NETLIFY_AUTH_TOKEN` and `NETLIFY_SITE_ID` repo secrets.
The GitHub `production` environment must not require manual approval or publish stalls.

Netlify still provides deploy previews for every PR with Lighthouse audits for
performance, accessibility, best practices, and SEO. Before merging, click
through to the deploy preview (e.g.,
the deploy-preview URL from the PR checks) to verify your changes look
correct.

### Repository setup (maintainers)

The `site/` tree was imported from the former
[`sq-web`](https://github.com/neilotoole/sq-web) repository as a flat add; prior
history remains in the archived `sq-web` repo.

**Netlify:** the production site uses repository **`neilotoole/sq`**, **base
directory** `site`, and the committed [`netlify.toml`](netlify.toml). Re-link the
repo in Netlify if needed, and confirm deploy previews and the
[`/version`](https://sq.io/version) endpoint (redirect to `version.json`) still
resolve.

**Branch protection:** Site CI is advisory: don't merge a `site/` PR with it red, but
don't make it a required check. It runs only on PRs that touch `site/**` or the site
workflows, so as a required check it would block every other PR. The only required check
is Main Pipeline's `ci-ok`; see [What gates what](../docs/CI.md#what-gates-what).

### Build-time data & nightly refresh

The header's **version badge** and **GitHub star count** are computed at build time rather than
fetched in the browser. `scripts/gen-site-data.js` fetches the latest `sq` release and the repo
star count and writes `site/data/github.toml`; it also writes `static/version.json` (served at
[`/version`](https://sq.io/version) via a redirect). The header template renders those values. The
generator runs during `prebuild` (so every `bun run build` / `make site-build` refreshes them), and
the committed `data/github.toml` is the offline / fetch-failure fallback — a GitHub hiccup never
fails a build.

The nightly [`site-data-nightly.yml`](../.github/workflows/site-data-nightly.yml) workflow (07:00
UTC) keeps `data/github.toml` current in `master`. When it commits a change, Site CI runs on
`master` (build only — no production deploy until manual dispatch or the next stable release).

The `master` [ruleset](../docs/CI.md#what-gates-what) requires a PR, and only repo admins can bypass
it to push directly. That push therefore authenticates with the **`SITE_DATA_PUSH_TOKEN`** repo
secret, a fine-grained PAT owned by a repo admin (Contents: read/write on `neilotoole/sq`). Keep
the token scoped to this repo only, and prefer an expiration or periodic rotation (it is currently
set without one). Revoke it if leaked, or if this workflow is removed.

### GitHub link cards

Hovering over a link to a GitHub issue or PR shows a card with its title, state, author and date.
[`link-hovercard`](https://github.com/neilotoole/link-hovercard) shows the cards. It's an npm
package, and its GitHub Action collects the data. The browser gets the data from sq.io and never
contacts GitHub:

1. Each hour, [`site-link-cards.yml`](../.github/workflows/site-link-cards.yml) looks up every issue
   and PR that `content/` and `layouts/` link to on `master`. It replaces the only commit on the
   `site-link-hovercard` branch with the result, `cards.json`. If a run fails, the last file stays.
   GitHub skips many scheduled runs, so the real gap is often several hours. To update the cards now,
   start the workflow by hand.
2. A rewrite in `static/_redirects` serves that file at `/link-hovercard/cards.json`.
3. Each site build saves a copy as `/link-hovercard-saved/cards.json`. The page uses it if:
   - it can't load `/link-hovercard/cards.json`
   - a link is on the released site but no longer on `master`
   - the entry in `/link-hovercard/cards.json` is one that the released script can't show

If neither file has a card for a link, the link works without one. An issue or PR that's no longer
available on GitHub has a `null` entry in `/link-hovercard/cards.json`, and gets no card.

A local build has no `/link-hovercard/cards.json`, so it uses the saved copy. `make site-local`
doesn't fetch one unless you set `SQ_SITE_OFFLINE=0`. To see cards for links you've just added,
write the copy yourself from `site/`, and it will be used until the next build that isn't offline.
Don't use `bunx`, which can download and run a different version:

```bash
GITHUB_TOKEN=$(gh auth token) node_modules/.bin/link-hovercard \
  --out static/link-hovercard-saved content layouts
```

### Commands

Prefer **`make`** from this directory for install, test, and production build (see `Makefile`).
In **Common.make**, `make build` builds the **Docker** image, not the Hugo site;
use **`make site-build`** for a normal production build to `public/`.

| Make target                  | Bun equivalent                       | Description                                           |
| ---------------------------- | ------------------------------------ | ----------------------------------------------------- |
| `make check`                 | —                                    | Verify Bun, Hugo, Netlify CLI, jq, curl               |
| `make check-netlify`         | —                                    | `make check` + `checkenv` on `.env`                   |
| `make deps`                  | (Bun 1.4+ check, then `bun install`) | Install dependencies and pinned Hugo/lychee binaries  |
| `make deps-links`            | (sequence)                           | Install only dependencies needed by link checks       |
| `make site-local`            | `bun scripts/dev-server.js`          | Hugo dev server                                       |
| `make screencap-terminal`    | (script)                             | Open Ghostty for screenshots and recordings on macOS  |
| `make smoke-test`            | (script)                             | Docker smoke checks (`validate-build.sh --start`)     |
| `make site-test`             | `bun run test:ci`                    | Script tests and internal links                       |
| `make site-test-full`        | `bun run test:full`                  | Script tests and full link crawl                      |
| `make site-build`            | `bun run build`                      | Production site → `public/`                           |
| `make ci`                    | (sequence below)                     | `deps`, then `site-test`, then `site-build` (CI)      |
| `make site-netlify-validate` | —                                    | Netlify deploy-preview build + API poll (`NETLIFY_*`) |

See [Terminal screenshots and recordings](./scripts/screencap/README.md) for the Ghostty setup,
window sizes, and capture instructions.

Other **package.json** scripts (call with `bun run …`):

| Command                        | Description                                                    |
| ------------------------------ | -------------------------------------------------------------- |
| `bun run preview`              | Build and serve locally at http://localhost:1313               |
| `bun run gen:cmd-help`         | Regenerate command help files in `content/en/docs/cmd/`        |
| `bun run gen:inspect-examples` | Regenerate the full `sq inspect` output in `examples/inspect/` |

### Regenerating Command Documentation

The `gen:cmd-help` script (`./content/en/docs/cmd/generate-cmd-help.sh`) regenerates the `.help.txt`
files in `content/en/docs/cmd/`. These files contain the help text for each `sq` command and are
included in the documentation pages. It runs the `sq` on `PATH`.

Regenerate them in the same PR as any change to a command's flags, usage or help text.

### Regenerating inspect output examples

The `gen:inspect-examples` script (`./examples/inspect/generate.sh`) regenerates the full
`sq inspect` output files in `examples/inspect/`, which the `/docs/inspect/*` reference pages link
to from each YAML example. It runs `sq` from `PATH` or the binary named by `SQ`. Start the
sakiladb Postgres, MySQL and SQL Server containers first. The script uses Docker and `jq` to
start its own ClickHouse container. It creates the time zone examples in that container and a
temporary DuckDB file, then removes both.

Regenerate them in the same PR as any change to what `sq inspect` outputs, then update any page
snippet that no longer matches its file.

The [inspect changelog](content/en/docs/inspect/changelog/index.md) has its own
[paired captures](../docs/RELEASING.md#updating-the-inspect-changelog). Its historical
excerpts and comparison tables stay unchanged when you regenerate current examples.

For the pre-release checks, see
[`docs/RELEASING.md`](../docs/RELEASING.md#release-procedure).

### Previewing JSON Schemas

From `site/`, run `bun run build:current` to build into `public/` and then copy the
checkout's current JSON Schema collection. Pass Hugo options through, for example
`bun run build:current -- -b "$DEPLOY_PRIME_URL"` for a preview with its own base URL.
`bun run build:local` uses localhost, and `bun run build:preview` includes drafts and
future content. `bun run preview` also serves the localhost build.

The staging script copies the inventory to `jsonschema/revisions.json` and the current command
schemas, global schemas and catalog to `jsonschema/<REVISION>/` without changing their bytes.
`make site-local` stages into the gitignored `.generated/` directory before starting Hugo.
Restart the server after regenerating schemas. `make run` and `make run-detached` mount the
checkout's `jsonschema/` read-only at `/jsonschema` and stage it inside the container.

The shared `bun run build` and the build step in `make ci` leave `public/jsonschema/` for
production assembly. See the [JSON Schema contributor docs](../docs/JSONSCHEMA.md) for the
collection's source files and generation commands.

Use `{{< jsonschema "driver/driver-ls" >}}` in Markdown to render a site-relative link to
the schema's canonical path. Give the shortcode a path under `jsonschema/cmd/` and omit the
`.schema.json` suffix. The link text is "JSON Schema", unless you give other text as a second
argument. A missing schema or invalid canonical `$id` fails the Hugo build.

The [JSON Schema guide](content/en/docs/jsonschema/index.md) uses
`{{< jsonschema-catalog "sq ls" "sq src" >}}` to list the commands in
`jsonschema/schemacatalog.json`. The parameters choose the rows of the table. The shortcode links to
the pages of the other commands below it, so a newly supported command appears without an edit.
The shortcode also writes the text above the table, which depends on whether
`jsonschema/REVISION` is a published revision or `dev`.
For each row, the shortcode replaces the trailing `--json` in the catalog name with
`--jsonschema`, so readers can print the JSON Schema without running the command.

### Publishing JSON Schemas

After Hugo finishes, the production workflow builds `jsonschemer` and runs
`site build` with the pinned development commit. It reconstructs each published collection
from its original release tag and checks links, release history and the live inventory.
Netlify receives that verified tree without rebuilding. Both `/jsonschema` and `/jsonschema/`
redirect to [the guide](https://sq.io/docs/jsonschema/) with HTTP 302. Application versions
and `latest` use HTTP 200 rewrites. The development snapshot uses the matching revision when
possible.

The workflow rejects a stale release event or an unpublished numbered development revision.
After a failure, leave the published release and tags intact. Resolve the discrepancy or wait
for the pending revision to be published or withdrawn, then retry an eligible deployment.
The [tool guide](../tools/jsonschemer/README.md) covers verification and recovery.

### Link Checking

Link checking uses [lychee](https://github.com/lycheeverse/lychee). `bun install`
downloads the version pinned in `package.json` as a checksummed release binary;
Rust and Cargo are not required.

- **Stable / PR-blocking (`test:ci`)** uses `lint:links:internal`, which checks a
  generated Hugo build in lychee's offline mode.
- **Full crawl (`lint:links`)** follows third-party links too. This is useful,
  but inherently more flaky.

Some sites (e.g., StackOverflow) block automated crawlers, returning 403 errors
in CI. Host exclusions and the external status policy live in `lychee.toml`.
External 403, 429, and 5xx responses are tolerated; dead links such as 404 and
410 remain fatal.

`check-links.sh` builds into `.serve-lint`, stages the current JSON Schema collection,
maps generated `https://sq.io` URLs back to that directory, and invokes lychee with either
`internal` or `full` scope. Both scopes check current schema links and exempt remapped
links to historical revisions and production aliases. In a development build, the inspect
changelog's `preview_revision` setting tells Hugo to link that revision to `dev` until the
revision appears in `revisions.json`. Links to the staged collection use the preview origin,
including when preparing a numbered revision. Older revisions stay on sq.io. The nightly workflow uses
`make deps-links` so unrelated package lifecycle scripts cannot prevent the crawl from starting.

## Redirects

- You can use the Hugo [alias](https://gohugo.io/content-management/urls/#aliases) mechanism to
  maintain an old path that will redirect to the new path.
- If you need a redirect that's not associated with Hugo content, add an entry to
  the [`static/_redirects`](./static/_redirects) file. This is what the site uses to
  redirect [sq.io/install.sh](https://sq.io/install.sh) to the `install.sh` attached to the latest
  GitHub release.

## Misc

### Theme

Every page uses one theme, with no CSS framework. Hugo joins the files in
[`assets/css/theme/`](assets/css/theme) in filename order into one stylesheet, and bundles the scripts in
[`assets/js/`](assets/js).

#### Change the color

Set `accent` in [`params.toml`](config/_default/params.toml) to `green`, `red`, `blue` or `black`. Each
has a light and a dark version.

To compare them on the local server, add `?accent=blue` to a URL. The choice lasts until you close the
tab. To build the site in another color without editing the file, set `HUGO_PARAMS_ACCENT=blue`.

#### Where things are

| Path                                                | What it holds                                                                          |
| --------------------------------------------------- | -------------------------------------------------------------------------------------- |
| [`10-tokens.css`](assets/css/theme/10-tokens.css)   | Colors, type sizes, corner radii and spacing. Other files use these variables          |
| [`50-code.css`](assets/css/theme/50-code.css)       | Code blocks, their syntax colors, and terminal recordings                              |
| [`layouts/partials/theme/`](layouts/partials/theme) | The top bar, footer, docs page, "On this page" rail and search dialog                  |
| [`assets/images/sq.svg`](assets/images/sq.svg)      | The `sq` mark, for the home page and the top bar. The site's icon has the same letters |
| [`assets/js/palette.js`](assets/js/palette.js)      | The search dialog                                                                      |
| [`assets/js/docs-rail.js`](assets/js/docs-rail.js)  | Marks the current section in the rail                                                  |
| [`data/docs_nav.toml`](data/docs_nav.toml)          | The groups and order of the docs pages, for the search dialog and `/docs`              |
| [`assets/js/roll.js`](assets/js/roll.js)            | Rolls the home page's query from one source to the next                                |
| [`data/formats.toml`](data/formats.toml)            | The query and logos on the home page, and the example for each logo                    |
| [`static/fonts/vendor/`](static/fonts/vendor)       | The fonts, [Geist and Geist Mono](https://vercel.com/font), with their license         |

#### Find a page

On a docs page, the rail on the right lists the sections of that page. A page with fewer than two
sections doesn't have a rail. To go to another page, press ⌘K, Ctrl+K or `/`. The dialog lists every docs
page by group, and searches the pages and their sections. It loads its index, `search.json`, the first
time it opens.

The front page of the docs, `/docs`, shows the same groups, with each page's `description`. Its layout is
[`layouts/docs/home.html`](layouts/docs/home.html). Docs pages don't end with links to the previous and
next pages. If a page has an obvious next step, link to it in the text.

A section with `section_nav: true` in its `_index.md`, such as `/docs/inspect`, also shows its pages as
tabs under the title.

#### The home page

The home page is Markdown. The `hero`, `formats`, `feature` and `block` shortcodes in
[`layouts/shortcodes/`](layouts/shortcodes) lay it out, and a comment at the top of each one says how to
use it.

The `formats` shortcode shows one query, a row of logos, and an example for the logo that you point at or
choose. The query's source rolls from one logo to the next. At the logos that are on the left of one of the
`pairs` in the same file, it shows a join instead. They're next to each other in the row, so the joins come
one after another. It waits while you point at the section, and while the "`sq` in action" recording below it
is playing, so that one thing moves at a time.

To add a logo, add an entry to `items` in [`data/formats.toml`](data/formats.toml), and put its logo in
[`assets/images/logos/`](assets/images/logos) as an SVG that uses `currentColor`. Use the same query as the
other examples, and its real output. The query rolls to the entry's `handle`, `table` and `option`, and the
build fails if they don't match the example. The terminal fits 19 lines, and scrolls if there are more.

The database logos are from [Simple Icons](https://simpleicons.org), except the `rqlite` logo, which is
from [rqlite.io](https://rqlite.io). They're trademarks of their owners.

### Asciinema

The site makes use of [asciinema](https://asciinema.org) via
the [gohugo-asciinema](https://github.com/cljoly/gohugo-asciinema) Hugo module.

Typically, casts are stored in `./static/casts`. To include a cast, use this shortcode:

```gotemplate
{{< asciicast src="/casts/home-quick.cast" poster="npt:0:20" rows=10 speed=1.5 idleTimeLimit=3 >}}
```

- `poster="npt:0:20"` specifies that the "poster" or cover image should be taken from 0m20s into the
  cast.
- Add `autoPlay="true"` if the cast should start immediately. This is usually not the case.

If you see this problem:

```shell
Error: Error building site: "content/en/_index.md:9:1": failed to extract shortcode: template for shortcode "asciicast" not found
```

It probably means that the hugo module cache is out of whack. Run `make deps` and try again.

## Documentation

- [Netlify](https://docs.netlify.com/)
- [Hugo](https://gohugo.io/documentation/)

## Communities

- [sq discussions](https://github.com/neilotoole/sq/discussions)
- [Netlify Community](https://community.netlify.com/)
- [Hugo Forums](https://discourse.gohugo.io/)

## Acknowledgements

- Special thanks to [Netlify](https://www.netlify.com), who provide
  free hosting for [sq.io](https://sq.io) via
  their [open source program](https://www.netlify.com/open-source/).
- The site began with the [Doks theme](https://github.com/h-enk/doks), and some of its layouts remain.
- A bunch of stuff has been lifted from the [Docsy theme](https://www.docsy.dev).

[![Deploys by Netlify](https://www.netlify.com/v3/img/components/netlify-dark.svg)](https://www.netlify.com)
