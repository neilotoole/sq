# Site CI and checks

What runs on a PR that touches `site/`, and how to read the results.

## Site CI (must pass, though not a required check)

Workflow: [`.github/workflows/site-ci.yml`](../../../../.github/workflows/site-ci.yml),
one `build` job. Locally, from `site/`:

```bash
make ci   # deps, site-test, site-build, site-validate-artifact
```

`site-test` checks internal links only. Formatting and JS lint moved to the repo
root (dprint and Biome) and run in the separate
[Format](../../../../.github/workflows/format.yml) workflow.

`make ci` does **not** run Netlify's install, build plugins or edge functions;
that is what the deploy preview (Layer A) is for.

### Stable vs full link crawl

Site CI is advisory to GitHub: only `ci-ok` is a required check, so GitHub allows
the merge with Site CI red. Don't merge a site bump unless the internal links pass.

| Step                | Command                    | Must pass before merge? |
| ------------------- | -------------------------- | ----------------------- |
| Internal links      | `make site-test` (test:ci) | **Yes**                 |
| External link crawl | `bun run lint:links`       | **No**                  |

External crawl failures are usually third-party sites erroring or timing out
in lychee. If **only** the external crawl failed, confirm `make site-test`
passes and do not hold a T0 or T1 bump for it. See
[site/README.md](../../../../site/README.md#site-testing).

## Netlify deploy preview (Layer A)

- Netlify builds each PR push with `[context.deploy-preview]` in
  [`site/netlify.toml`](../../../../site/netlify.toml):
  `bun run build -- -b $DEPLOY_PRIME_URL`.
- `BUN_FLAGS = "--force"` in the same file makes Netlify reinstall every
  dependency over its restored `node_modules` cache (#1216). Before that, a
  stale cache crashed the install stage (#1210, #1184).
- Previews have served the site's headers and CSP since #1219, so CSP errors on
  a preview are real signals. Netlify's "Header rules" check is not: it passed
  on #1216 while the CSP was being dropped (#1221). To confirm the header, run
  `curl -sI <preview-url> | grep -i content-security-policy`.
- `@netlify/plugin-lighthouse` audits the deployed preview and reports scores in
  the build log and Netlify's deploy summary. It publishes no report page.

## Local Lighthouse (optional)

```bash
cd site && make site-lighthouse
```

`site/package.json` pins `lighthouse` to 9.6.8 through `overrides` (#1223), the
version the Netlify plugin runs, and `make site-lighthouse` runs it from
`site/node_modules`. Do not run `bunx lighthouse` from outside `site/`: that
fetches the latest major (13), whose scores are not comparable with 9.x.

The local server is production-like (gzip, brotli) but is not Netlify's CDN.
Use it for T2 and above when the preview scores are unclear.

## Checks on the head SHA

```bash
gh pr view <n> --json headRefOid,mergeable,statusCheckRollup
gh pr checks <n>
```

Checks that ran against an older SHA than `headRefOid` prove nothing about the
current head.
