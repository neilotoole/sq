# Site high-risk packages

Notes for T2 and above. Check the PR title and the `site/bun.lock` diff against
this list.

## `@hyas/images` (T4)

- Build-time image processing; can change dimensions, formats and page weight.
- Hold. Check key doc pages and images on the deploy preview.

## `flexsearch` (T4)

- Client-side search and the index build.
- Try the site search on the preview before merging.

## `netlify-cli` (T2; can fail Layer A while Site CI passes)

- A site devDependency, so a bump runs the **new** package's `postinstall`
  during Netlify's `bun install`.
- If the preview fails at **Install dependencies**, reproduce with
  `cd site && bun install` on the branch, then see
  [site-netlify-build-debug.md](site-netlify-build-debug.md).
- Historical example: #621 (v26.0.2) failed its postinstall on Netlify's Node 22.
  The site has since moved to 27.x.

## `hugo-installer` (T2)

Its postinstall downloads the Hugo binary pinned in `otherDependencies.hugo`.
Same failure class as `netlify-cli`: a break shows up in Netlify's install
stage.

## Netlify plugins (T2)

- `@netlify/plugin-lighthouse`: a failing plugin fails the preview even when
  `make ci` passes.
- A plugin bump may change the `lighthouse` it wants. `site/package.json` pins
  `lighthouse` to 9.6.8 through `overrides`, so `make site-lighthouse` runs what
  Netlify runs. Move the override to match, or it silently holds the plugin on
  the older Lighthouse. Scores are not comparable across Lighthouse majors.
- `site/package.json` also overrides `ws` and `tar-fs` under `puppeteer-core@13.7.0`, and `semver`
  under `hugo-installer`, to patched versions. After a `hugo-installer` or Lighthouse plugin
  bump, check with `cd site && bun why <package>` whether each override is still needed. Keep
  overrides nested under the parent that needs them; see `site/AGENTS.md`.
- `site/osv-scanner.toml` ignores advisories that the site build can't trigger. OSV Scanner
  doesn't flag an entry that no longer matches, so after a bump, list what `bun.lock` still
  matches with `osv-scanner scan source --config /dev/null -L site/bun.lock`, and remove
  entries for advisories that are gone.
- `netlify-plugin-submit-sitemap`: aimed at production, but its hooks still run
  on previews; watch the build log.

## Hugo (not a Dependabot bump)

Hugo is pinned in two places: `otherDependencies.hugo` in `site/package.json`
(installed by `hugo-installer`) and `HUGO_VERSION` in `site/netlify.toml`.
Dependabot does not bump either; a Hugo upgrade is a maintainer PR that moves
both. Hugo modules live in `site/go.mod`, which Dependabot does not cover.

## Lychee (not a Dependabot bump)

Lychee is a pinned release binary (`otherDependencies.lychee`), not a Bun
package. Upgrading it means updating every platform checksum in
`site/scripts/install-lychee.sh` in the same PR.

## Lint and formatting

Site JS lint (Biome) and formatting (dprint) are root dev tooling; see
[bun-root.md](bun-root.md). `site/package.json` carries no linter or formatter.

## When in doubt

Classify as T2 at least, run Layer A and B, and hold until the maintainer has
looked at the preview.
