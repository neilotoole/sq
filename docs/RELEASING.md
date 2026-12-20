# Releasing & CHANGELOG

How `sq` releases are cut, and the conventions for
[`CHANGELOG.md`](../CHANGELOG.md). Updating the changelog at release time is a
**maintainer** task; as a PR author you generally only add an entry under
`## Unreleased` (and often not even that; see **Scope** below).

## Preparing the JSON Schemas

Use the checkout to be released. Make sure local tags are current and the GitHub CLI
can read releases. The schema tool checks upstream Git tags and published GitHub Releases.
Missing history blocks preparation. These commands leave tagging and publication to you.

1. Run `make jsonschema-release VERSION=v0.57.0` with the intended release number. Repeat
   after any changes. The CHANGELOG can still be in progress.
2. Check the generated schemas, catalog and `jsonschema/revisions.json`. Review the archive
   at `dist-jsonschema/sq-jsonschema.tar`. Prepare releases in increasing version order.
   Once a series has shipped schemas, its patches reuse the same revision and archive.
   A new series can introduce a new revision. Each tagged revision stays reserved even
   if publication fails.
3. Commit the prepared files and run `make release-verify VERSION=v0.57.0` on the exact
   commit to tag. This branch checks the schemas independently of the CHANGELOG.
   A stale candidate requires another preparation. A tagged release is read-only.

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
file, with `Fixed` / `Changed` / `Added` subsections in that order (omit the
ones you don't use):

```markdown
## Unreleased

### Fixed

### Changed

### Added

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

Pushing a stable `vX.Y.Z` tag starts the release. Complete these steps in order.

1. [Prepare the JSON Schemas](#preparing-the-json-schemas) in the release checkout.
   Run preparation again if any inputs change.
2. **Finalize the CHANGELOG**. Rename `## Unreleased` to `## [vX.Y.Z] - YYYY-MM-DD`.
   If there is no unreleased section, add the new release above the previous one.
   Drop empty subsections and add the version comparison link at the bottom.
3. Commit the release files and run `make release-verify VERSION=vX.Y.Z` on that commit.
4. Tag and push the verified commit as `vX.Y.Z`. Normally this is on `master`.
   For the first schema release, `v0.57.0`, use the release branch based on `v0.56.1`.

Pushing the tag triggers the release path of the **Main Pipeline**. Lint and
`release-verify` gate the full database matrix and publication. The publish job
rebuilds and verifies `dist-jsonschema/sq-jsonschema.tar` and refreshes release history.
Immediately before GoReleaser runs, both publishing jobs require the workflow tag to
match the checkout and be the highest upstream application tag by SemVer. A higher
tag blocks publication even if it has no GitHub Release.

The GitHub Release contains `sq-jsonschema.tar` and its entry in `checksums.txt` for
every schema-enabled release, including patches that reuse a revision. CI downloads
both files and checks the archive size and SHA-256 against the tagged manifest. The
installer smoke tests follow publication. A stable GitHub Release also triggers
the site publish workflow. See [CI](./CI.md#on-a-release-tag).

### First publication and integration

Release v0.57.0 from the branch based on v0.56.1. It introduces rev1 and the
`v0.57.0` and `latest` aliases. The next feature release, v0.58.0, is planned
from `master` with rev2.

1. Verify the GitHub archive and checksum, installer and production site. Check all
   21 schemas against the tagged files through `rev1/`, `v0.57.0/` and `latest/`
   under `https://sq.io/jsonschema/`. The initial upload can omit `dev/`.
2. Until verification and integration are complete, hold new release tags and
   production deployments from `master`. Each stable tag after v0.56.1 must include
   the schema collection. A site deployment without schema assembly can remove
   the published URLs. Ordinary development and previews can continue.
3. Integrate the release branch into `master` and regenerate the development collection.
   Use [Site Publish (dispatch)](../site/README.md#publishing-json-schemas) from the
   **v0.57.0 tag** for the one-time refresh. This keeps the released documentation
   and takes only the development collection from `origin/master`. Verify `dev/`
   and confirm that the nightly schema check is enabled on `master`.

### Recovering from a failed release

- For a transient failure before publication, retry the original tag while it is
  still eligible. The publish jobs repeat the upstream tag check on every attempt.
  Check whether any channels already published before retrying.
- If an unpublished release must be replaced, cancel its workflow and wait for
  every publishing job to stop before creating a replacement. Keep the failed tag.
  If it reserved a new schema revision, explicitly supersede it with a higher patch
  in the same release series. For example, prepare v0.57.1 with
  `make jsonschema-release VERSION=v0.57.1 SUPERSEDE=v0.57.0`. The original revision
  number stays reserved. If this replaces the first schema release, change the
  [manual refresh exception](../.github/workflows/site-publish-dispatch.yml) to
  the replacement tag before tagging it. Verify the replacement and use its tag
  for the one-time refresh.
- If the first GitHub Release succeeds but the site fails before upload, retry the
  site workflow from that same tag and verify it before creating another release.
  A later release makes the original deployment stale and cannot assume an empty site.
- If the post-publication check fails, the release is already public and the site
  workflow may have started. From the published tag's checkout, run
  `bash scripts/verify-schema-asset.sh vX.Y.Z` to distinguish a transient download
  failure from missing or incorrect assets. Preserve public tags, published releases
  and schema history. Resolve any asset failure before treating the release as verified.
  A manifest mismatch for a published revision also blocks later preparation.
