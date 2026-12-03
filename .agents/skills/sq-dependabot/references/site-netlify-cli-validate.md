# Netlify CLI validate (Layer B)

`make site-netlify-validate` deploys the **current `site/` tree** to Netlify
using the **deploy-preview** context and Netlify's remote build (`--build`).
This catches failures that `make ci` and stale GitHub checks miss.

## When to run

| Situation                        | Layer B                   |
| -------------------------------- | ------------------------- |
| Audit                            | No                        |
| T0 or T1 bump, Layer A green     | Optional                  |
| T2 and above, or Layer A unclear | **Required** before merge |

## Prerequisites

1. PR branch checked out at **`headRefOid`** (`gh pr checkout <n>`); **clean**
   working tree (uncommitted `site/` changes validate the wrong tree).
2. `cd site && make ci` already passed (recommended).
3. `site/.env` filled from `.env.example` (see
   [tool-bootstrap.md](site-tool-bootstrap.md)).
4. `bash .agents/skills/sq-dependabot/scripts/check-tools.sh --netlify` or `make check-netlify`

## Command

From `site/`:

```bash
export MESSAGE="PR #573 dependabot shx"   # optional
make site-netlify-validate
```

Implementation: [`site/scripts/netlify-deploy-validate.sh`](../../../../site/scripts/netlify-deploy-validate.sh)

## Behavior

1. `bun x netlify-cli deploy --build --context deploy-preview --message "..." --json`
2. Parse `deploy_id` from JSON (CLI exit code alone is not trusted).
3. Poll `https://api.netlify.com/api/v1/sites/{SITE_ID}/deploys/{deploy_id}` until
   `state` is `ready`, or fail on `error` / `rejected` / timeout (~2.5 min).

Stdout includes `Deploy ID`, `Deploy URL`, and final `state=ready`.

## Degraded path (no `site/.env`)

Without a filled `site/.env`, do not run `merge-next.sh`. You may still:

- Rely on Layer A (the deploy preview green on the current `headRefOid`)
- Run `make ci` locally

Document in the verdict that Layer B was skipped and merge is manual.

## Not in Site CI

- `site-netlify-validate` is **not** wired into `site-ci.yml` (secrets + duplicate
  build cost). Skill and Makefile only.

Production publish (deploy-preview vs `--prod`) shares poll logic via
[`netlify-deploy-poll.sh`](../../../../site/scripts/netlify-deploy-poll.sh);
production upload uses [`site-publish-netlify.yml`](../../../../.github/workflows/site-publish-netlify.yml).
