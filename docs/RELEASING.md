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

## Release procedure

Releases are cut by pushing a `v*` tag. A maintainer:

1. **Finalizes the CHANGELOG**: renames `## Unreleased` to
   `## [vX.Y.Z] - YYYY-MM-DD`, drops empty subsections, and adds the version
   comparison link at the bottom (per the conventions above).
2. **Tags and pushes** `vX.Y.Z` on `master`, as an annotated tag whose
   message is the version:

   ```shell
   git tag -a vX.Y.Z -m vX.Y.Z
   git push origin vX.Y.Z
   ```

   Push only the tag: `git push --tags` would also push any other local tags.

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
