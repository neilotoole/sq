# sq.io site (bun, `/site`)

Dependabot PRs on branches `dependabot/bun/site/...` touch
[`site/package.json`](../../../../site/package.json) and `site/bun.lock`. The site is
Hugo plus a Bun toolchain, deployed by Netlify.

Site CI passing does not mean the Netlify build passes. Netlify runs its own
install (with its own cache), build plugins and the deploy-preview build
command, so a `site/` bump is proven by two layers:

| Layer | What                                                                 | When                                |
| ----- | -------------------------------------------------------------------- | ----------------------------------- |
| **A** | The Netlify deploy preview on the PR, green on its current head      | Always                              |
| **B** | `make site-netlify-validate`: a Netlify CLI deploy of the local tree | T2 and above, or Layer A is unclear |

## 1. Tools

```bash
bash .agents/skills/sq-dependabot/scripts/check-tools.sh            # gh auth, site deps, make check
bash .agents/skills/sq-dependabot/scripts/check-tools.sh --netlify  # plus site/.env for Layer B
```

`check-tools.sh` runs `make deps` in `site/` when `netlify-cli` is missing
from `node_modules` (needs network; `SKIP_SITE_DEPS=1` skips it). `make deps`
checks for Bun 1.4 or later before installing. Layer B uses
`bun x netlify-cli`; a global or Homebrew `netlify` does not replace it.
Details: [site-tool-bootstrap.md](site-tool-bootstrap.md).

## 2. Risk

Classify each PR with [site-risk-tiers.md](site-risk-tiers.md) and check the
package against [site-high-risk-packages.md](site-high-risk-packages.md). T0 to
T2 roll up; T3 and T4 hold for their own PR.

## 3. Validate

From `site/`, on the roll-up branch (or the PR branch for a single PR):

```bash
bun --version   # must equal BUN_VERSION in site/netlify.toml
make ci         # deps, site-test (internal links), site-build, site-validate-artifact
```

`make ci` matches Site CI. It is necessary, not sufficient. What it does and
does not cover: [site-ci-and-checks.md](site-ci-and-checks.md).

## 4. Layer A: the deploy preview

On the pushed PR:

1. `gh pr view <n> --json headRefOid,statusCheckRollup`
2. `gh pr checks <n>`: the Netlify checks (`netlify/sq-web/deploy-preview`,
   Header rules, Redirect rules, Pages changed) are green on the current
   `headRefOid`. Pending: poll for about 5 minutes. Do not assume.
3. T1 and above: read the `@netlify/plugin-lighthouse` scores in the deploy
   summary.

A Dependabot PR with a red preview is a **hold**: leave it out of the roll-up.
Triage it with
`bash .agents/skills/sq-dependabot/scripts/debug-netlify-pr.sh <n>` (needs
`site/.env`) and [site-netlify-build-debug.md](site-netlify-build-debug.md).
Without `site/.env`, use `gh pr checks <n>` for the deploy link and ask the
maintainer to paste the deploy log from the Netlify UI. A red preview on the
roll-up PR itself blocks the merge.

## 5. Layer B: Netlify CLI deploy

From `site/`, with a clean tree at the PR head and `site/.env` filled in:

```bash
export MESSAGE="PR #NNN dependabot <package>"   # optional
make site-netlify-validate
```

Without `site/.env`, skip Layer B and say so in the verdict. See
[site-netlify-cli-validate.md](site-netlify-cli-validate.md).

## Verdict fields

Add these to the verdict in [SKILL.md](../SKILL.md#verdict-audit) for a site PR:

```markdown
- **Tier:** T0 to T4
- **Netlify preview (A):** check state on <headRefOid>
- **Netlify CLI (B):** deploy_id, state | skipped (no site/.env)
- **Lighthouse:** perf/a11y/bp/seo vs master, or N/A
```

## After merge

Merging does **not** update <https://sq.io>. Production publishes on a stable sq
release ([Site Publish (release)](../../../../.github/workflows/site-publish-release.yml))
or by manual [Site Publish (dispatch)](../../../../.github/workflows/site-publish-dispatch.yml).
Say so when a bump should go live before the next release.
