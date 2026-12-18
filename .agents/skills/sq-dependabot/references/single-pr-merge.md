# Single-PR merges and recovery

The usual path is a roll-up PR (see [SKILL.md](../SKILL.md)). Use this when the
user wants one Dependabot PR merged as it is, or when a roll-up step fails.

## Stale-head guard

```bash
gh pr view <n> --json headRefOid,mergeable,statusCheckRollup
```

If checks or the Netlify preview ran against an older SHA than the current
`headRefOid`, wait for checks on the current head or validate again. Merge with
`--match-head-commit <headRefOid>` so a push after your checks makes the merge
fail instead of landing unvalidated code.

## Sequence

1. Validate on the current head, as the ecosystem reference says.
2. `gh pr review <n> --approve --body "<what you validated>"`
3. `gh pr merge <n> --squash --delete-branch --match-head-commit <headRefOid>`
4. If another Dependabot PR edits the same lockfile or workflow, comment
   `@dependabot rebase` on it and wait for fresh checks before merging it.

For `site/` PRs,
[`scripts/merge-next.sh`](../scripts/merge-next.sh) runs steps 1 to 3
(`make ci`, Layer A, Layer B, approve, merge). It refuses to run without
`CONFIRM_MERGE=1`, which you set only after the user agrees:

```bash
gh pr checkout <n>
CONFIRM_MERGE=1 PR=<n> MESSAGE="dependabot <package>" \
  bash .agents/skills/sq-dependabot/scripts/merge-next.sh
```

## Recovery

- **`@dependabot rebase` never reaches `MERGEABLE`** (poll
  `gh pr view <n> --json mergeable` every 10s for about 5 minutes): stop, list
  the PR numbers, and report. Do not skip ahead to a PR with conflicts. Folding
  the remaining bumps into a roll-up avoids the rebase loop entirely.
- **Site CI fails after a rebase:** hold that PR and run `make ci` locally.
- **Netlify preview failed or pending:** do not merge; see
  [site-netlify-build-debug.md](site-netlify-build-debug.md).
- **`site-netlify-validate` failed:** do not merge; compare with the Layer A
  result and fix before re-running from a clean `make ci`.
- **Missing `site/.env`:** copy `site/.env.example`, fill in the tokens, run
  `make check-netlify`. Until then, skip Layer B and say so in the verdict.
- **`checkenv` hangs:** `make check-env` runs non-interactively (`--merge`);
  empty `NETLIFY_*` values fail fast. Fill `site/.env`, do not leave
  placeholders.
- **Merge blocked by review or permissions:** stop and report. A Dependabot PR
  can be approved by the maintainer. Use `--admin` only when the user asks and
  the PR's checks are green, not only the required `ci-ok`.
