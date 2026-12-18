# Site tool bootstrap

Run before validating or merging a `site/` bump. **Stop** if any required check
fails and install or authenticate before continuing.

## Required tools

- **GitHub CLI:** `gh api user` (authenticated). Always.
- **Site tools:** `cd site && make check`. To validate or merge.
- **Netlify env:** `cd site && make check-netlify`. Layer B only.

### Agents and fresh checkouts

`check-tools.sh` runs `make deps` in `site/` when `bun x netlify-cli` is not
available (common in sandboxes without `node_modules`). `make deps` checks for Bun 1.4 or
later, then runs `bun install`. Requires network access.

- **Do not rely on `brew install netlify-cli` alone:** `make check` and
  `make site-netlify-validate` require `bun x netlify-cli` (lockfile devDependency).
  A global/brew `netlify` on PATH does not satisfy the check.
- `SKIP_SITE_DEPS=1`: skip the automatic `make deps` when deps are already present.
- **Cursor / agent sandbox:** `make check` runs `bun x netlify-cli`. If `check-tools.sh`
  fails after `make deps`, re-run with permissions that allow executing
  `site/node_modules` binaries (not only `brew install netlify-cli`).

## Netlify credentials (Layer B only)

Maintainers store credentials in **`site/.env`** (gitignored). Template:
**`site/.env.example`** (committed).

```bash
cd site
cp .env.example .env
# Edit .env; see "Getting tokens" below
make check-netlify    # tools + checkenv.bash --merge validates .env (non-interactive)
```

`make site-netlify-validate` loads `.env` automatically after `check-netlify`
passes.

Same variables as [Site Publish (dispatch)](../../../../.github/workflows/site-publish-dispatch.yml)
and [Site Publish (release)](../../../../.github/workflows/site-publish-release.yml)
GitHub Actions secrets. Never commit `.env`.

### Getting tokens (Netlify UI)

You need deploy rights on the **sq.io** Netlify site. UI login alone does not
set shell variables: create these two values:

1. **`NETLIFY_AUTH_TOKEN`**
   - [Netlify: User settings, Applications, Personal access tokens](https://app.netlify.com/user/applications#personal-access-tokens)
   - **New access token**, then copy the token once (shown only at creation).
   - Use a token that can deploy to the sq.io site (your Netlify team).

2. **`NETLIFY_SITE_ID`**
   - [Netlify dashboard](https://app.netlify.com/): select the **sq.io** site, then
     **Site configuration**, **General**, **Site ID** (UUID, not the site URL
     slug). The CLI may show an internal name such as `sq-web`; the UUID must
     match this site (badge in [`site/README.md`](../../../../site/README.md)).
   - Or from `site/`: `bun x netlify-cli link` (select the sq.io site), then
     `bun x netlify-cli status` (shows site id).

Paste both into `site/.env`, then `make check-netlify`.

## One-liner (repo root)

```bash
bash .agents/skills/sq-dependabot/scripts/check-tools.sh
bash .agents/skills/sq-dependabot/scripts/check-tools.sh --netlify
```

Or:

```bash
gh api user -q .login
cd site && make check
cd site && make check-netlify
```

## Install hints

- **gh:** [cli.github.com](https://cli.github.com/): `brew install gh`;
  `gh auth login`. `check-tools.sh` sets `GH_PAGER=cat` so a shell
  `PAGER=less` does not pause at `(END)` mid-run.
- **Bun:** [bun.sh](https://bun.sh); use the version pinned in `site/netlify.toml` /
  [site-ci.yml](../../../../.github/workflows/site-ci.yml)
- **Netlify CLI:** `cd site && make deps` then `bun x netlify-cli --version`
  (not brew-only for Layer B)
- **Failed preview debug:** `bash .agents/skills/sq-dependabot/scripts/debug-netlify-pr.sh <pr>`
- **checkenv:** `site/scripts/checkenv.bash` (via `make check-env --merge`)

## Working directory

- `gh` commands: **repository root** (`sq/`)
- `make ci`, `make site-netlify-validate`: **`site/`** on the PR branch
