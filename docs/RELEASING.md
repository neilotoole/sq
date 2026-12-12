# Releasing & CHANGELOG

How `sq` releases are cut, and the conventions for
[`CHANGELOG.md`](../CHANGELOG.md). Updating the changelog at release time is a
**maintainer** task; as a PR author you generally only add an entry under
`## Unreleased` (and often not even that; see **Scope** below).

## CHANGELOG conventions

[`CHANGELOG.md`](../CHANGELOG.md) follows
[Keep a Changelog](https://keepachangelog.com/en/1.0.0/) and
[Semantic Versioning](https://semver.org/spec/v2.0.0.html); see that spec for
the baseline format.

**Scope:** Entries describe the **`sq` CLI and core libraries** (what ships in
the release binary). Changes that **only** touch [`site/`](../site) (the sq.io
Hugo site) do **not** need a CHANGELOG entry unless a maintainer wants a
release-note line tied to the `sq` product.

### Unreleased section

Work-in-progress accumulates under an `## Unreleased` section at the top of the
file, with `Added` / `Changed` / `Fixed` subsections in that order (omit the
ones you don't use):

```markdown
## Unreleased

### Added

### Changed

### Fixed

## [v0.48.5] - 2025-01-19
```

Add entries under `## Unreleased` as CLI and library changes land. At release
time a maintainer renames it to `## [vX.Y.Z] - YYYY-MM-DD`, drops empty
subsections, and adds the version comparison link. The `## Unreleased` section
should not exist when there is no work-in-progress.

### sq conventions

Beyond the Keep a Changelog baseline:

- **Markers** at the start of an entry: ☢️ breaking change, 🐥 alpha/beta
  feature, 👉 important callout within entry text.
- **Reference issues** at the start of an entry, with link definitions at the
  bottom of the file. Use fenced code blocks with language hints (`shell`,
  `sql`, `json`, …), indented two spaces when nested under a list item:

  ```markdown
  - [#338]: The [`having`](https://sq.io/docs/query#having) function is now implemented.

    $ sq '.payment | group_by(.customer_id) | having(sum(.amount) > 200)'
  ```

  ```markdown
  [#338]: https://github.com/neilotoole/sq/issues/338
  ```

- **Credit contributors** who fixed or reported a change, at the end of the
  entry's main paragraph (before any nested bullets):
  `(🫡: [@user](https://github.com/user))`. Separate several with commas.
- **Link to sq.io docs** for commands, flags, and config options
  (e.g. ``[`config.option`](https://sq.io/docs/config#configoption)``); use
  backticks for bare commands (`` `sq add` ``) and flags (`` `--verbose` ``).
- **Version links** at the bottom compare against the previous tag
  (`[vX.Y.Z]: https://github.com/neilotoole/sq/compare/vA.B.C...vX.Y.Z`); the
  first release in a sequence links to its release tag
  (`[v0.15.2]: https://github.com/neilotoole/sq/releases/tag/v0.15.2`).
- Use **US English** ("honors" not "honours", "color" not "colour"); present
  tense for features ("Adds…"), past tense for fixes ("Fixed…").

## The `next` label

The [`next`](https://github.com/neilotoole/sq/labels/next) label marks issues and PRs that must
ship in the next release. A release isn't tagged while an item labeled `next` is still open. The
maintainer can drop an item from the release; dropping it means removing the label.

An item gets `next` if it is one of:

- **Security**: a vulnerability in `sq` or in a dependency it uses.
- **A serious bug**: a regression, silently wrong results or data loss, or a hang or crash on a
  common path. A long-standing bug counts as much as a new one.
- **Part of unreleased work**: it completes or fixes something on `master` that hasn't been
  released, or it changes user-facing behavior (flags, output, errors, config) along with another
  `next` item, so the changes ship together.

The label goes on both the issue and the PR that closes it. Contributor PRs and drafts can carry
it: labeling one commits the maintainer to reviewing or finishing it for the release. A PR that is
merely small and ready doesn't need the label, since it ships anyway, and neither does a docs-only
change.

A tracking issue gets `next` only when all of it must ship. Its sub-issues are labeled on their own
merits: docs that follow the release, for example, don't get the label.

Between releases, the label's state says where an item stands:

| State          | Meaning                                   |
| -------------- | ----------------------------------------- |
| Open, `next`   | Must be done before the next release      |
| Closed, `next` | On `master`, waiting for the next release |

An item closed without shipping, such as one closed as not planned or as a duplicate, loses the
label when it's closed.

## Release procedure

Releases are cut by pushing a `v*` tag. A maintainer:

1. **Checks the `next` items.** No issue or PR labeled `next` may still be open:

   ```shell
   gh search issues --repo neilotoole/sq --label next --state open --include-prs
   ```

   Finish each one, or drop it from the release by removing the label.
2. **Regenerates the generated site docs** from a build of `master`, so sq.io matches the release.
   With that build first on `PATH` (`make build` writes it to `dist/sq`), run in `site/`:

   ```shell
   bun run gen:cmd-help
   bun run gen:inspect-examples
   ```

   `gen:inspect-examples` needs the sakiladb containers. If either changes any file, merge those
   changes, and any `/docs/inspect/*` snippet updates they call for, before tagging.
3. **Finalizes the CHANGELOG**: renames `## Unreleased` to
   `## [vX.Y.Z] - YYYY-MM-DD`, drops empty subsections, and adds the version
   comparison link at the bottom (per the conventions above).
4. **Tags and pushes** `vX.Y.Z` on `master`, as an annotated tag whose
   message is the version:

   ```shell
   git tag -a vX.Y.Z -m vX.Y.Z
   git push origin vX.Y.Z
   ```

   Push only the tag: `git push --tags` would also push any other local tags.

   To ship an urgent fix from the last release instead of `master`, see
   [Patch releases](#patch-releases).
5. **Removes `next` from what shipped**, once the release is published. A closed item keeps the
   label until the release that contains it, so only the items in this tag lose it: each merged
   PR whose merge commit is in the tag, and the issues it closed. To list those PRs:

   ```shell
   gh pr list --label next --state merged --limit 200 --json number,mergeCommit \
     --jq '.[] | "\(.number) \(.mergeCommit.oid)"' |
   while read -r n sha; do
     git merge-base --is-ancestor "$sha" vX.Y.Z && echo "#$n"
   done
   ```

The GitHub release body is generated from the version's CHANGELOG section by
[`scripts/release-notes.sh`](../scripts/release-notes.sh). To preview it, run
`scripts/release-notes.sh vX.Y.Z`. The tag run fails early if the section is missing or uses an
`[#N]` reference with no link definition at the bottom of `CHANGELOG.md`.

Pushing the tag triggers the release path of the **Main Pipeline**
([`main.yml`](../.github/workflows/main.yml)): the full test suites run, every SQL engine is
tested at every supported version (`db-release`), and Databricks is tested
(`db-release-databricks`), then
per-platform [GoReleaser](https://goreleaser.com) builds
(`.goreleaser-*.yml`) produce the binaries, `publish` cuts the GitHub release,
`docker-publish` builds the image and pushes it to `ghcr.io`, then `docker-publish-hub`
copies that exact image to Docker Hub, and `test-install`, `test-install-docker-ghcr` and
`test-install-docker-hub` smoke-test the published artifacts as a post-publish canary. When the
GitHub release is published,
[`site-publish-release.yml`](../.github/workflows/site-publish-release.yml) auto-deploys [sq.io](https://sq.io).

For the job-by-job detail of that pipeline (fast loop vs. full suites, what
gates `publish`), see [`docs/CI.md`](./CI.md#on-a-release-tag).

### Release asset names

Scoop's `main` bucket, the channel the install docs recommend on Windows, packages our release
zip. Its [`sq.json`](https://github.com/ScoopInstaller/Main/blob/master/bucket/sq.json)
autoupdates from `sq-$version-windows-amd64.zip`, expects `sq.exe` at the root of the zip, and
verifies the zip against `checksums.txt`. Renaming the zip or `checksums.txt`, or moving `sq.exe`
inside the zip, breaks Windows updates, and nothing on our side fails. If a change to
`.goreleaser.yml` does any of these, open a PR against
[ScoopInstaller/Main](https://github.com/ScoopInstaller/Main) to update the manifest's
`autoupdate` block when the release ships.

### `install.sh`

[sq.io/install.sh](https://sq.io/install.sh) redirects
([`site/static/_redirects`](../site/static/_redirects)) to
`https://github.com/neilotoole/sq/releases/latest/download/install.sh`: the `install.sh` that
GoReleaser attaches to each release (`release.extra_files` in `.goreleaser.yml`). So a change to
`install.sh` reaches users with the next release, not when it merges. GoReleaser uploads it while
the release is still a draft, so `latest` never points at a release without it. Renaming or
dropping that asset breaks the install command.

Four checks cover it:

- Before a release, `test-install-sh.yml` runs the checked-out `install.sh` in containers, on
  every PR that changes it (see [`docs/CI.md`](./CI.md#test-install-sh-installsh-before-release)).
- `test-install` runs the `install.sh` attached to the tag's own release
  (`releases/download/<tag>/install.sh`), not `sq.io/install.sh`. The site is published by a
  separate workflow that may not have finished when `test-install` runs, and `latest` can be a
  different release when a job is rerun.
- Site Publish checks that the `/install.sh` target in `_redirects` resolves before it deploys, so
  a publish can't point the install command at a missing file. This is what stops a manual publish
  while the latest release has no `install.sh`.
- The post-deploy smoke check (`site/scripts/smoke-production.sh`) checks that `sq.io/install.sh`
  returns the redirect from `_redirects`, with `max-age=0`, and that it ends in a shell script.

To fix a broken `install.sh` without cutting a release, merge the fix, then replace the asset on
the latest release:

```shell
gh release upload vX.Y.Z install.sh --clobber -R neilotoole/sq
```

`install.sh` isn't listed in `checksums.txt`, so replacing it doesn't leave a stale checksum.

### No prereleases

sq does not cut prerelease tags (`-rc.1`, `-dev` and the like). Every release tag is a plain
`vX.Y.Z`, and CI is not set up for anything else. For example, the Docker jobs verify the image
signature against a `vX.Y.Z` tag identity, so a prerelease tag would fail `docker-publish`, and
the per-platform GoReleaser builds take the version from the tags at `HEAD`, so a prerelease and
a final tag on the same commit could ship binaries stamped with the wrong version. If sq ever
starts doing prereleases, rework CI for them first, in its own issue and PR.

### Docker images

The image is built once, for `linux/amd64` and `linux/arm64`, and pushed to `ghcr.io/neilotoole/sq`
as `:vX.Y.Z`. After it is signed, attested and verified there, `latest` moves, and the same image
is copied by digest to Docker Hub, which gets the same verification and `latest` step. Only the
multi-arch tags exist: there are no per-architecture tags. `latest` moves only for the highest
release tag, so releasing or rerunning an older version never rolls it back.

If a release fails:

- **Rerun the failed jobs** for a transient failure (a registry timeout, a rate limit). A rerun
  resumes from where the job stopped. It never rebuilds or overwrites a version tag that already
  exists: it checks that the existing image is this release's and reuses it. A Docker Hub failure
  reruns `docker-publish-hub` alone, without touching the ghcr.io image.
- **Cut a patch release** if the failure persists, or if the image under a version tag is wrong.
  A published version tag is never repaired in place.

A rerun uses the workflow as it was at the tag, so rerunning a tag cut before this flow was
introduced runs that tag's old workflow, which rebuilds the image and can move tags.

The `latest` tag on ghcr.io and Docker Hub can differ, for example after a Docker Hub
failure, until the Hub job is rerun. Only the version tags are guaranteed to match.

## Patch releases

A patch release ships one urgent fix, usually a security fix, without shipping everything else
that has landed on `master` since the last release. It is cut from the last release's tag, not
from `master`, and bumps only the patch number, from vX.Y.Z to vX.Y.Z+1. It contains the fix, its
tests, a CHANGELOG entry, and nothing else, unless something else is needed to build or release
it (see **The tag runs its own workflows** below).

Patch only the latest release. Older release lines are not maintained (see
[`SECURITY.md`](../SECURITY.md#supported-versions)).

In outline:

1. Branch from the last release's tag.
2. Cherry-pick the fix, plus any CI fix the tag's workflows need.
3. Add the patch's CHANGELOG section.
4. Test and lint the branch locally.
5. For a non-security patch, push the branch and run the full CI on it. A security patch skips
   this and is tested more thoroughly locally instead (see [Security fixes](#security-fixes)).
6. Push the tag, which starts the release pipeline.
7. Bring the fix and the CHANGELOG section to `master`.
8. For a security fix, publish the advisory.

The details below use v0.56.1 as an example, which was cut from v0.56.0 to fix
[GHSA-5vj5-xhhw-85m6](https://github.com/neilotoole/sq/security/advisories/GHSA-5vj5-xhhw-85m6).

### Procedure

These steps cover outline steps 1 to 7.

#### a. Build the release commit locally

Work on a branch from the last release's tag:

```shell
PREV=v0.56.0 NEXT=v0.56.1
git fetch origin --tags
git switch -c release/v0.56.x "$PREV"
git cherry-pick -x <fix-commit>
```

Keep the fix's author and `Signed-off-by`. If the fix doesn't apply cleanly, resolve it
minimally rather than pulling in other changes from `master`.

#### b. Add the CHANGELOG section

Add a `## [v0.56.1] - YYYY-MM-DD` section above the previous release's section, with a
`### Fixed` entry and the comparison link at the bottom
(`[v0.56.1]: https://github.com/neilotoole/sq/compare/v0.56.0...v0.56.1`). For a security fix,
link the advisory instead of an `[#N]` issue, and credit the reporter. Commit it as
`CHANGELOG: v0.56.1`.

#### c. Test and lint the branch

Run `make test-short` and `make lint`, or whatever the targets are at that tag. Confirm that the
new test fails with the fix reverted, and that `git diff --stat "$PREV"..HEAD` touches only the
files you expect. A security patch needs more than this, since it gets no CI before the tag (see
[Security fixes](#security-fixes)).

#### d. Run the full CI on the branch

For a non-security patch, push the branch and dispatch the full CI on it:

```shell
git push origin release/v0.56.x
gh workflow run main.yml --ref release/v0.56.x
gh workflow run db-scheduled.yml --ref release/v0.56.x -f mode=all
```

`--ref` runs the workflows as they are on the release branch, which are the ones the tag will
run. A dispatched `main.yml` run is a full run: `lint`, `test-nix` on Linux and macOS without
`-short`, and `test-windows-full`. Its binary builds, `db-release`, `publish` and `docker-publish`
run only on a `v*` tag, so nothing is built or published. `db-scheduled.yml` with `mode=all` runs
every DB engine at every supported version, the same set as `db-release`. Pushing the branch
starts no workflows by itself. Tag only once both runs are green.

Skip this step for a security patch: its branch is never pushed (see
[Security fixes](#security-fixes)).

#### e. Tag and push the tag

```shell
git tag -a "$NEXT" -m "$NEXT"
git push origin "$NEXT"
```

Pushing the tag starts the normal release pipeline (see [Release procedure](#release-procedure)).
For a non-security patch, then delete the remote release branch. The tag keeps its commits
reachable:

```shell
git push origin --delete release/v0.56.x
```

On the tag, `publish` waits for `lint`, the full test suite (`test-nix` on Linux and macOS
without `-short`, and `test-windows-full`), the binary builds, and `db-release` (every DB engine
at every supported version). `docker-publish` waits for the same jobs, except the macOS and
Windows builds. So a failure blocks the release, but the tag is already public, and a published
tag is never repaired in place. A flaky job can be rerun, as `db-release / test oracle:23` was for
v0.56.1. After a real failure, fix it and cut the next patch release. Step d keeps that rare for a
non-security patch. For a security patch, the tag run is the first CI it gets.

#### f. Bring the fix and the CHANGELOG section to `master`

This way the next release includes both. Put the patch's section below `## Unreleased` and above
the previous release. For a security fix, this is the advisory's pull request (see below).

### The tag runs its own workflows

A tag runs `.github/workflows` as they were at that tag's commit, so a patch cut from `v0.56.0`
runs v0.56.0's release pipeline, with no CI fixes merged since. Check how the last release's tag
run went. If a job failed for a reason that has since been fixed on `master`, cherry-pick that CI
fix too (outline step 2), and say so in the PR or advisory. For v0.56.1 this was
[#1453](https://github.com/neilotoole/sq/pull/1453): without it, `docker-publish` would have
failed at `Generate SBOM` as it did for v0.56.0. Test flakes fixed only on `master` can also
recur, so expect to rerun a failed job.

### After the release

- **sq.io**: Site Publish (release)
  ([`site-publish-release.yml`](../.github/workflows/site-publish-release.yml)) deploys the site
  from the patch tag, which rolls back any site changes published from `master` since the last
  release. If `master`'s site had moved on, rerun Site Publish (dispatch)
  ([`site-publish-dispatch.yml`](../.github/workflows/site-publish-dispatch.yml)) from `master`.
- **`install.sh`**: the patch release attaches the tag's `install.sh`, and `sq.io/install.sh`
  serves the latest release's copy. If `install.sh` has fixes on `master` that should stay live,
  replace the asset as described in [`install.sh`](#installsh).
- **Docker**: `latest` moves to the patch, since it's the highest version tag. Nothing extra is
  needed.
- **`next` label**: remove it only from the items the patch contains. Work on `master` that the
  patch doesn't include keeps its label until the release that ships it.

### Security fixes

Security fixes follow [`SECURITY.md`](../SECURITY.md) and stay private until the tag is pushed.
That rules out CI before the tag:

- The release branch is never pushed. Pushing a branch to the public repo discloses the fix, and
  so the vulnerability, before there is a release for users to upgrade to.
- The advisory's temporary private fork runs no CI. GitHub doesn't let integrations or status
  checks access temporary private forks (see
  [Collaborating in a temporary private fork](https://docs.github.com/en/code-security/tutorials/fix-reported-vulnerabilities/collaborate-in-a-fork)).

So the tag run is the patch's first CI, and a failure there blocks the release after the fix is
already public. Test the branch thoroughly locally in Procedure step c, beyond `make test-short`:

- `make test`, the full suite without `-short`.
- `make lint`.
- The DB tests for each driver the fix touches, by running `make test` with that engine's
  `sakiladb` container up. `source <(./sakila-start-local.sh postgres)` starts one engine and
  exports its envar (see
  [Running external engines locally](./SAKILA.md#running-external-engines-locally)).
- Confirm that the new test fails with the fix reverted.

#### a. Develop the fix in the private fork

Develop and review the fix in the advisory's temporary private fork, not in a public branch or
pull request.

#### b. Build, test and tag the patch

Build, test and tag the patch as above (outline steps 1 to 4 and 6), testing locally as described
above and skipping Procedure step d. Pushing the tag is what discloses the fix, so do the
remaining steps soon after.

#### c. Merge the advisory's pull request

Once the GitHub release is published, merge the advisory's pull request into `master` from the
advisory page.

#### d. Publish the advisory

Fill in the advisory: affected `<= vX.Y.Z`, patched `vX.Y.Z+1`, CWE, severity, and credit.
Then publish it, requesting a CVE if you want one. GitHub deletes the temporary fork on
publish, and later adds the advisory to the GitHub Advisory Database, which feeds Dependabot
and the Go vulnerability database.

A low-severity issue that doesn't warrant an advisory can be fixed in the open, in the next
regular release, with a CHANGELOG `Fixed` entry.
