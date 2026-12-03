# Netlify build debugging (Layer A failures)

Use when `netlify/sq-web/deploy-preview` or a Netlify sub-check (Header rules,
Pages changed, Redirect rules) fails on a PR that touches `site/`. Site CI (its
`build` job) can still be green: Netlify's install and build are a separate
path.

## Quick triage (PR number)

From repo root (requires `site/.env` with `NETLIFY_*` and `gh` auth):

```bash
bash .agents/skills/sq-dependabot/scripts/debug-netlify-pr.sh <pr>
```

Manual equivalent is below.

## 1. Collect deploy id from GitHub

```bash
export GH_PAGER=cat
gh pr checks <pr>   # non-zero if any check failed
gh pr view <pr> --json headRefOid,statusCheckRollup
```

- Open the Netlify check link (e.g. `app.netlify.com/.../deploys/<deploy_id>`).
- Copy **`deploy_id`** (24-char hex) from the URL or checks output.
- Confirm **`headRefOid`** matches the SHA Netlify built (stale-head guard).

## 2. Netlify API: deploy summary (CLI)

From `site/` with credentials loaded:

```bash
cd site
set -a && . ./.env && set +a

DEPLOY_ID="<from checks URL>"
bun x netlify-cli api getDeploy --data "{\"deploy_id\":\"${DEPLOY_ID}\"}"
```

Read these fields first:

| Field           | Meaning                         |
| --------------- | ------------------------------- |
| `state`         | `ready` / `error` / `building`  |
| `error_message` | One-line failure (often enough) |
| `commit_ref`    | Should match PR `headRefOid`    |
| `context`       | `deploy-preview` for PRs        |
| `review_id`     | PR number when Git-integrated   |

Example (**PR #621**): `state: error`, `error_message`:

`Failed during stage 'Install dependencies': dependency_installation script returned non-zero exit code: 1`

## 3. Netlify API: build record

`getDeploy` includes `build_id`. Fetch build metadata:

```bash
BUILD_ID="<from getDeploy.build_id>"
bun x netlify-cli api getSiteBuild --data "{\"build_id\":\"${BUILD_ID}\"}"
```

Check `error` and `deploy_state`.

The full deploy log is **not** available through the Netlify CLI or API: the log
endpoints return 404. Ask the maintainer to paste the log from the Netlify UI
(the check link, then **Deploy log**). Install-stage errors are often visible
only there.

## 4. Local reproduction (install vs Hugo build)

Checkout the PR and mirror Netlify's first step (`bun install` in `site/`):

```bash
gh pr checkout <pr>
cd site
bun install          # fails here if remote "Install dependencies" failed
make ci              # only if install succeeds
```

Netlify preview config: [`site/netlify.toml`](../../../../site/netlify.toml)
(`BUN_VERSION`, `NODE_VERSION`, `[context.deploy-preview]` command).

**Important:** `netlify-cli` is a **devDependency** of `site/`. A PR that bumps
`netlify-cli` runs the **new** package's `postinstall` during `bun install` on
Netlify and locally. A broken CLI release can fail before Hugo ever runs.

## 5. Layer B comparison

If Layer A failed but you need to test the tree anyway (after fixing install):

```bash
cd site
make site-netlify-validate   # uses current checkout + remote build
```

Layer B can pass when Layer A failed on an older SHA: always compare `commit_ref`
/ `headRefOid`.

## 6. Verdict hints for the agent

| `error_message` pattern                                                        | Likely cause                                       | Action                                                                                                                                                                     |
| ------------------------------------------------------------------------------ | -------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Install dependencies` / exit code 1                                           | `bun install` / postinstall                        | Ask for the deploy log; reproduce `cd site && bun install` on PR branch                                                                                                    |
| Install crash, nested dependency missing, "Saved lockfile" absent from the log | Stale Netlify `node_modules` cache (#1210, #1184)  | Check `BUN_FLAGS = "--force"` is still in `site/netlify.toml` (#1216); "Saved lockfile" in the log is its fingerprint. A fresh local `bun install` will not reproduce this |
| `execa` / `Named export` in deploy log                                         | `netlify-cli` postinstall + wrong `execa` in graph | See case study #621; prefer hold over blind `overrides`                                                                                                                    |
| `Building site` / Hugo                                                         | `bun run build`                                    | Reproduce `make ci`; ask for the deploy log                                                                                                                                |
| Plugin / Lighthouse                                                            | `@netlify/plugin-lighthouse`                       | Ask for the plugin section of the deploy log; compare `make ci`                                                                                                            |
| Unknown / empty                                                                | Stale check or transient                           | Re-run deploy; confirm `headRefOid`                                                                                                                                        |

## Case study (historical): PR #621, `netlify-cli` 25 to 26

- **Symptom:** Layer A failed; Site CI green.
- **`getDeploy.error_message`:** Install dependencies stage failed.
- **Netlify deploy log (authoritative):** Node **v22.13.1**, Bun **1.3.13**,
  during `netlify-cli` postinstall:

  ```text
  @netlify/config/lib/env/git.js: import { execa } from 'execa';
  SyntaxError: Named export 'execa' not found. The requested module 'execa' is a
  CommonJS module ...
  error: postinstall script from "netlify-cli" exited with 1
  ```

  `@netlify/config` expects ESM named exports; the resolved `execa@5` is CJS.

- **Local repro:** Run `cd site && bun install` on the PR branch. Outcome can
  differ by Node version (e.g. pass on Node 26, fail on Netlify's Node 22).
  Always trust the **deploy log** over a single local run.

- **Netlify AI "fix" (`overrides.execa: ^8.0.1`):** May unblock
  `@netlify/config` on Node 22 but can break `netlify-cli`'s own
  `import execaLib from 'execa'` postinstall on other Node versions. Treat as
  experimental; verify with a fresh `bun.lock` on the PR branch and a new
  deploy preview before merging.

- **Conclusion:** a broken `netlify-cli@26` install graph, not a Hugo or site
  bug. It was held until Netlify shipped a fixed CLI; the site is on 27.x now.
  The lesson stands: do not merge on green Site CI alone.

## gh + curl helpers

```bash
# Deploy poll (same as site-netlify-validate)
curl -fsS -H "Authorization: Bearer ${NETLIFY_AUTH_TOKEN}" \
  "https://api.netlify.com/api/v1/sites/${NETLIFY_SITE_ID}/deploys/${DEPLOY_ID}"
```

Use `jq` for `state`, `error_message`, `commit_ref`.
