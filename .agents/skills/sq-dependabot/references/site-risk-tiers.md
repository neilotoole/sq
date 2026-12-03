# Site risk tiers

Classify every `site/` bump before deciding whether it joins the roll-up.

## T0: trivial

- Patch bumps to dev-only helpers (`shx`, `serve`, `watch`, `exec-bin`)
- Lockfile-only churn with an identical resolved tree (rare; check the diff)

**Validation:** `make ci`; Netlify preview green.

## T1: low

- Minor or patch bumps to build helpers with no config change (`@babel/*`,
  `postcss`, `postcss-cli`, `autoprefixer`)
- A PR that touches only `site/package.json` and `site/bun.lock` for one direct
  dependency

**Validation:** `make ci`; Layer A.

## T2: medium (read the changelog)

- `netlify-cli`, `@netlify/plugin-lighthouse`, `netlify-plugin-submit-sitemap`
- `hugo-installer` (a postinstall that downloads Hugo, so it can fail Netlify's
  install stage the way `netlify-cli` does)
- `esbuild`, `katex` (both `0.x`, where a minor can break)
- `asciinema-player` (loads in the browser; check the preview's CSP)

**Validation:** `make ci`; Layer A with the Lighthouse scores; Layer B; consider
`make site-lighthouse`.

## T3: high (hold; its own PR)

- `bootstrap` or `@fullhuman/postcss-purgecss` majors (purgecss can strip CSS
  that pages need)
- Anything that needs a change under `site/config/`, `site/layouts/` or the
  build scripts

**Action:** leave it out of the roll-up. It needs a focused PR with a visual
check of the preview.

## T4: critical (manual QA)

- Image pipeline (`@hyas/images`)
- Search (`flexsearch`)

**Action:** hold for manual QA on the deploy preview, visual and Lighthouse.
See [site-high-risk-packages.md](site-high-risk-packages.md).

## Lessons

- Site CI **pass** does not mean the Netlify preview passes (install stage,
  plugins, the `DEPLOY_PRIME_URL` build).
- External link crawl failures in Site CI are usually informational; see
  [site-ci-and-checks.md](site-ci-and-checks.md).
