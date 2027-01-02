# Releasing & CHANGELOG

Maintainers update [`CHANGELOG.md`](../CHANGELOG.md) when preparing a release.
Contributors [suggest entries in PR descriptions](./PULL_REQUESTS.md#pr-description)
and leave the file unchanged.

## CHANGELOG conventions

[`CHANGELOG.md`](../CHANGELOG.md) follows
[Keep a Changelog](https://keepachangelog.com/en/1.0.0/) and
[Semantic Versioning](https://semver.org/spec/v2.0.0.html); see that spec for
the baseline format.

**Scope.** Cover changes to the `sq` CLI and core libraries that affect users.
Site-only changes need no entry.

### Unreleased section

When preparing a release, collect the suggested entries from PRs included in the release.
Compare them with the commits since the last release, including direct commits, reverts
and follow-ups. Check what actually ships and fill in missing notes. Fold fixes to a feature
that has never shipped into its original entry.

Create or update `## Unreleased` at the top of the file. Use the following subsection order
and omit empty subsections.

```markdown
## Unreleased

### Added

### Changed

### Fixed

## [v0.48.5] - 2025-01-19
```

**Optional preamble.** For larger releases, or when several changes benefit from additional
context, consider adding a short preamble immediately below the release heading, before the
first subsection. Use it to highlight significant themes, explain related changes or draw
attention to breaking changes and upgrade considerations. A GitHub `[!IMPORTANT]` or `[!NOTE]`
callout works well here.

Most releases won't need a preamble.

When the notes are ready, replace `## Unreleased` with `## [vX.Y.Z] - YYYY-MM-DD` and add
the version comparison link. Leave out `## Unreleased` between releases unless there are
notes in progress.

### `sq` conventions

Beyond the Keep a Changelog baseline:

- **Markers** at the start of an entry: ☢️ breaking change, 🔒 security fix, 🐥 beta
  feature, 👉 important callout within entry text.
- **Mark security fixes with 🔒. Don't add a "Security" section.** Put the entry in `Fixed` or
  `Changed` as usual, ahead of the unmarked entries, and say who is affected. Use 🔒 only when a
  released version of `sq` put someone's data, credentials or system at risk. It isn't for new
  security features, or for dependency updates that fix a flaw `sq` wasn't exposed to.
- **The top of the file is for readers.** Its legend explains ☢️, 🔒, 🐥 and 🫡. Keep instructions
  for writing entries on this page.
- **Some versions have no entry**, such as `v0.18.1`. That usually means there was a problem with the
  release process, not a change to `sq`.
- **Put issue and PR references first** in each entry, including nested ones, after any marker and
  followed by a colon. Add their link definitions at the bottom of the file. Use fenced code blocks
  with language hints (`shell`, `sql`, `json`, …), indented two spaces when nested under a list item:

  ```markdown
  - [#338]: The [`having`](https://sq.io/docs/query#having) function is now implemented.

    $ sq '.payment | group_by(.customer_id) | having(sum(.amount) > 200)'
  ```

  ```markdown
  [#338]: https://github.com/neilotoole/sq/issues/338
  ```

- **Group related changes** by what users can do. For a consolidated entry, put a bold feature name
  after the references, as in `- ☢️ [#2527], [#2537]: **sq diff**.` If each nested bullet has its own
  references, the parent needs none. Keep breaking changes and upgrade instructions visible. Link to
  the docs for details.
- **Credit contributors and issue reporters** once per relevant entry. For one person, append
  `(🫡: [@user](https://github.com/user))` to the bullet describing their change. For several
  people, list their linked handles in the last nested bullet, separated by commas.

  ```markdown
  - [#1797], [#1814]: **Remote files**. Fixed duplicate downloads and hangs.
    - 🫡: [@khoipn21](https://github.com/khoipn21), [@jaden2dev](https://github.com/jaden2dev)
  ```

- **Link to sq.io documentation.** Link the first mention of each `sq` command
  (e.g. [`sq inspect`](https://sq.io/docs/inspect)) in a release section to its documentation
  on sq.io. Repeat links where they help readers navigate, especially in longer release notes.
  Link flags and configuration options where helpful.
- **Version links** at the bottom compare against the previous tag
  (`[vX.Y.Z]: https://github.com/neilotoole/sq/compare/vA.B.C...vX.Y.Z`); the
  first release in a sequence links to its release tag
  (`[v0.15.2]: https://github.com/neilotoole/sq/releases/tag/v0.15.2`).
- Present tense for features ("Adds…"), past tense for fixes ("Fixed…"), in US English.

## The `next` label

Maintainers use the [`next`](https://github.com/neilotoole/sq/labels/next) label to identify
issues and PRs targeted for the next release. Before tagging a release, maintainers review
any remaining open items and either complete them or remove the label to defer them.

An item gets `next` if it is one of:

- **Security**: a vulnerability in `sq` or in a dependency it uses.
- **A serious bug**: a regression, silently wrong results or data loss, or a hang or crash on a
  common path. A long-standing bug counts as much as a new one.
- **Part of unreleased work**: it completes or fixes something on `master` that hasn't been
  released, or it changes user-facing behavior (flags, output, errors, config) along with another
  `next` item, so the changes ship together.

Apply the label to both the issue and the PR that closes it. Maintainers can label contributor
PRs and drafts if they plan to review or finish them for the next release. A PR being small
and ready to merge isn't enough to warrant the label. Docs-only changes don't need it either.

Apply `next` to a tracking issue only if the entire scope is targeted for the next release.
Consider each sub-issue separately. For example, leave the label off documentation planned
for a later release.

Between releases, the label's state says where an item stands:

| State          | Meaning                                   |
| -------------- | ----------------------------------------- |
| Open, `next`   | Targeted for the next release             |
| Closed, `next` | On `master`, waiting for the next release |

An item closed without shipping, such as one closed as not planned or as a duplicate, loses the
label when it's closed.

## Preparing the JSON Schemas

Use the checkout to be released. Make sure local tags are current and the GitHub CLI
can read releases. The schema tool checks upstream Git tags and published GitHub Releases.
Missing history blocks preparation. These commands leave tagging and publication to you.

1. Run `make jsonschema-release VERSION=vX.Y.Z` with the intended release number. Repeat
   after any changes. The CHANGELOG can still be in progress.
2. Review the comparison printed during preparation. It compares the candidate with
   the previous published release. The full report is in `dist-jsonschema/comparison.md`.
   Use `dist-jsonschema/comparison-inspect.md` for the structural changes in the
   [`sq inspect` changelog](#updating-the-inspect-changelog).
   Both reports link to permanent revision URLs. Links for a new revision work after
   publication. Preparation replaces the reports on each run. Leave both files out of
   Git and the release assets.
3. Check the generated schemas, catalog and `jsonschema/revisions.json`. Review the archive
   at `dist-jsonschema/sq-jsonschema.tar`. Prepare releases in increasing version order.
   A release, including a patch, introduces a new revision when the generated schema or
   catalog bytes change. If they match the previous published release, reuse its revision
   and archive. Published revisions are immutable. Each tagged revision stays reserved
   even if publication fails.
4. Commit the prepared files and run `make release-verify VERSION=vX.Y.Z` on the exact
   commit to tag. Check the release notes separately.
   A stale candidate requires another preparation. A tagged release is read-only.
   Local and tag verification both require a successful comparison. The
   `release-verify` job shows the full comparison in the Actions run summary.

A report with no structural changes can still accompany a new revision. Preparation
compares the schema and catalog files byte for byte, including descriptions and examples,
when deciding whether to reuse the previous revision.

### Updating the inspect changelog

For each release that changes `sq inspect`, add an entry at the top of the
[inspect changelog](../site/content/en/docs/inspect/changelog/index.md). Give it a permanent
anchor such as `## v0.58.0 {#v0-58-0}`. If PRs have already added changes under
`## Unreleased {#unreleased}`, change that heading, and all the anchors in the entry, to the
version's instead.
Each release is a collapsible box, and only the latest starts open: add `open` to the new entry's
`<details>`, and remove it from the previous one.
Link both schema catalogs by revision. Check changes that don't affect the schema, including SQL
expressions, text headings and individual `--dbprops` keys and value types. Keep the field
references focused on current behavior.

#### Inspect changelog entry format

The page helps users find the changes that affect their scripts. Keep it short: leave out causes,
background and changes that users won't notice.

- **Box.** Put each entry in a `<details>` element, with the version heading and the gist in its
  `<summary>`. Keep the blank lines, or Hugo won't render the Markdown inside. Don't use the
  `details` shortcode, which breaks the `[#1234]` links and "On this page".

  ```markdown
  <details>
  <summary>

  ## Unreleased {#unreleased}

  Column defaults changed on MySQL, and some Postgres views that failed are now listed.

  </summary>

  ### [Tables](/docs/inspect/table) {#unreleased-tables}

  - ☢️ **MySQL: `default_value` of a string now has quotes**, so `G` is now `'G'`. ([#1888])

  </details>
  ```

- **Gist.** Say in two to four short sentences what changed and on which databases. It's all that
  readers see of a closed box, so name the fields and values: "`row_count` is now `null`, not `-1`", not
  "row counts changed". Leave out links and what to do.
- **Sections.** Group the changes by the part of the output they affect, in this order: "General",
  "Source", "Tables", "Database properties", "Catalogs", "Schemata", "Text output" and "Diagrams".
  "General" is for changes that affect several parts. Leave out empty sections. If there are many
  changes to columns, put them in their own "Columns" section before "Tables", grouped by database.
- **Headings.** Link each heading to its reference page, if it has one, and give it an anchor that
  starts with the version's, as in `### [Tables](/docs/inspect/table) {#v0-58-0-tables}`. The
  automatic anchor would include the link's path.
- **JSON Schema.** At release, end the entry with a "JSON Schema" section. Start with whether there's
  a new revision, and then say whether the fields and types in `sq inspect` output changed. If they
  did, tell people who use the schemas to update. Link to the new and previous revisions.
- **Opening line.** Add one only if several bullets depend on it, for example to explain a field. Start
  "Database properties" with the commands that the changes affect, and if there are SQLite changes,
  say that those also affect document sources.
- **Bullets.** Write one bullet per change. Start with the change in bold: the database, then the
  field or flag, and what it does now. A reader who skims only the bold text should know whether the
  change affects them. Then say what it did before, if that isn't clear, and what to do about it, in
  about 30 words. Leave edge cases to the field reference or the PR. End with a link to the PR. Say
  "now" for new behavior, so it doesn't read as background.
- **Several databases.** If the same change affects several databases, write one bullet for all of
  them, even if it came from several PRs.
- **Breaking changes.** Put ☢️ at the start of a bullet if the change can break a script, and list
  those bullets first in each group.
- **Before and after.** If a change is hard to describe, show what readers got before and what they
  get now, in a sentence or a small table. Describe the output, not what `sq` does to produce it.
  Take the values from real runs of both versions.
- **Tables.** Use a table for several changes that only replace one value with another, as for the
  Postgres type names in `v0.58.1`.
- **Examples.** Add a code example only if a sentence can't explain the change.

#### Steps for each release

1. Compare the **previous published binary** with a fresh candidate on the same fixtures.
   With the verified `v0.57.0` binary in `scratch/before/sq`, run these commands from the root.

   ```sh
   make build jsonschemer
   site/examples/inspect/capture-changes.sh scratch/before/sq dist/sq
   ```

   The script needs Docker and jq. It starts [Sakila](SAKILA.md) containers one at a time
   on temporary loopback ports and gives each binary a temporary home, config and cache.
   Each run records fixtures, commands, versions, JSON, schemas and selected verbose text
   in a new directory under `dist-jsonschema/inspect-examples/`. Pass a third argument to
   change that location.
   It validates each successful `sq inspect` JSON response against that binary's schema.
   Check the saved Oracle catalog error on `v0.57.0` and compare the MySQL and MariaDB
   query results with and without the integer override.
   Add fixtures for new behavior. Use the captures to check each bullet. If an entry needs an
   example, copy a short excerpt, preserving omitted fields, nulls and zeros. Leave raw captures
   out of Git.
2. Include a JSON Schema comparison only if the structure of the JSON changed: a field was added,
   removed or renamed, or its type or allowed values changed. To find out, run the comparison with
   the previous tag and the expected revision number.

   ```sh
   page=site/content/en/docs/inspect/changelog
   dist/jsonschemer diff v0.57.0 --command inspect --markdown |
     bun site/scripts/inspect-changelog.js --preview rev2 > "$page/v0.58.0.diff.md"
   ```

   If the file says "No structural changes", delete it, and say in the entry's "JSON Schema"
   section that the fields and types haven't changed. Otherwise, include it at the end of that section, with `{{< readfile file="v0.58.0.diff.md" required="true" >}}`.
   Use a new filename for each release. Keep past fragments and excerpts unchanged.
   Set `preview_revision: rev2` in the page's front matter and use the planned permanent
   URLs in the Markdown. On a `dev` checkout Hugo links that revision to the development
   files until the inventory includes it. Check that the current links open the staged
   files on the preview host and historical links open sq.io. If the checkout retains the
   previous numbered revision, use that number for both the preview and catalog links.
3. After [schema preparation](#preparing-the-json-schemas), check the preview against the
   actual report. Substitute the version being released throughout.

   ```sh
   page=site/content/en/docs/inspect/changelog
   bun site/scripts/inspect-changelog.js < dist-jsonschema/comparison-inspect.md \
     > dist-jsonschema/inspect.diff.md
   diff -u "$page/v0.58.0.diff.md" dist-jsonschema/inspect.diff.md
   ```

   If you left out the comparison, check that `inspect.diff.md` says "No structural changes"
   instead. Review any difference. Use the output from the release report for the committed fragment
   and check that the two catalog links match the report. A reused revision can have changes
   to values or text output even when the comparison has no tables.
4. Keep the breaking change summary in `CHANGELOG.md` short and link directly to the release
   section, e.g. `https://sq.io/docs/inspect/changelog/#v0-58-0`. Before tagging, run
   `make -C site ci` and check that the link lands on the right heading in the site preview.
   After publication, open the same link on sq.io and verify both permanent catalog links
   and the before and after schemas in any comparison tables.

### First publication and integration

The first collection, `rev1`, shipped in `v0.57.0` from a branch based on `v0.56.1`.
Preserve that tag and its ancestry. Before the next release, integrate the branch into
`master` and verify that the site build includes both the published and development schemas.

After integration, run [Site Publish (dispatch)](../site/README.md#publishing-json-schemas)
from the `v0.57.0` tag once to populate `dev/` from `origin/master`. This keeps the
published documentation at `v0.57.0`. Check the catalog and schemas under `rev1/`,
`v0.57.0/`, `latest/` and `dev/`. Wait for `v0.58.1` before deploying from `master`.
Its installer redirect requires an `install.sh` release asset that `v0.57.0` lacks.

### Recovering from a failed schema release

For a transient failure before publication, check which channels already published.
Retry the original tag only while it is still the highest tag. If an unpublished
release must be replaced, cancel its workflow and wait for every publishing job to
stop. Keep the failed tag. To supersede an unpublished revision, prepare a higher
patch in the same series, for example
`make jsonschema-release VERSION=v0.58.1 SUPERSEDE=v0.58.0`. The original revision
number stays reserved.

After publication, verify the downloadable archive with
`bash scripts/verify-schema-asset.sh vX.Y.Z`. For a transient download failure, rerun
the `verify-schema-asset` job. Preserve published tags, assets and schema history.
Resolve a manifest mismatch before preparing another release.

## Release procedure

Releases are cut by pushing a `v*` tag. A maintainer:

1. **Reviews open issues and PRs labeled [`next`](#the-next-label).**

   ```shell
   gh search issues --repo neilotoole/sq --label next --state open --include-prs
   ```

   Complete each item or remove the label to defer it. Before tagging, rerun the command
   to confirm that no open items still carry the label.
2. **Regenerates the generated site docs** from a build of `master`, so sq.io matches the release.
   With that build first on `PATH` (`make build` writes it to `dist/sq`), run in `site/`:

   ```shell
   bun run gen:cmd-help
   bun run gen:inspect-examples
   ```

   `gen:inspect-examples` needs the sakiladb containers. If either changes any file, merge those
   changes, and any `/docs/inspect/*` snippet updates they call for, before tagging.
3. **Regenerates the SLQ parse corpus.** Review any open [weekly refresh PR](./CI.md#slq-parse-corpus).
   To pick up queries added since the last refresh, run from the repository root on `master`:

   ```shell
   go test ./libsq/ast/ -run TestParse_Corpus -update
   ```

   Review the diff for [`slq_corpus.json`](../libsq/ast/testdata/slq_corpus.json), paying particular
   attention to new errors and changes to existing parse results. Merge any corpus update before tagging.
4. **[Prepares the JSON Schemas](#preparing-the-json-schemas) and finalizes the CHANGELOG.** [Collect and check the PR suggestions](#unreleased-section).
   Group related changes, highlight breaking changes and credit contributors and reporters.
   Add any upgrade instructions users need. Follow the [entry conventions](#sq-conventions).
   Set the version heading and comparison link, then merge the prepared schemas and `CHANGELOG.md` into
   `master`.
5. **Verifies the release commit.** After the merge, update local `master` from the repository
   root and check which commit you're about to tag.

   ```shell
   git switch master
   git pull --ff-only origin master
   git status --short --branch
   git log -1 --oneline
   ```

   Confirm that the working tree is clean and `HEAD` includes the merged CHANGELOG update.
   Review any commits that landed afterward. If the notes need changes, merge those changes
   and repeat this step. Preview the release notes and check that they cover what will ship.

   ```shell
   scripts/release-notes.sh vX.Y.Z
   make release-verify VERSION=vX.Y.Z
   ```

   `make release-verify` also fails if [`sqio`](#the-sqio-deb) isn't public in our apt repo.

6. **Tags the verified commit and pushes the tag.** Use the version as the tag message.

   ```shell
   git tag -a vX.Y.Z -m vX.Y.Z
   git push origin vX.Y.Z
   ```

   Push only the tag: `git push --tags` would also push any other local tags.

   To ship an urgent fix from the last release instead of `master`, see
   [Patch releases](#patch-releases).
7. **Removes `next` from what shipped**, once the release is published. A closed item keeps the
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
[`scripts/release-notes.sh`](../scripts/release-notes.sh).
The tag run fails early if the section is missing or uses an
`[#N]` reference with no link definition at the bottom of `CHANGELOG.md`.

Pushing the tag triggers the release path of the **Main Pipeline**
([`main.yml`](../.github/workflows/main.yml)). It runs the full suites, every SQL engine at every
supported version, Databricks and BigQuery. The GoReleaser builds don't wait for the tests.
`publish` and the Docker image jobs each start once the builds and tests they need have passed, and
the post-publish install checks follow. When the GitHub release is published, sq.io redeploys. For
the job-by-job detail, see [`CI.md`](./CI.md#on-a-release-tag).

### Release asset names

Scoop's `main` bucket, the channel the install docs recommend on Windows, packages our release
zip. Its [`sq.json`](https://github.com/ScoopInstaller/Main/blob/master/bucket/sq.json)
autoupdates from `sq-$version-windows-amd64.zip`, expects `sq.exe` at the root of the zip, and
verifies the zip against `checksums.txt`. Renaming the zip or `checksums.txt`, or moving `sq.exe`
inside the zip, breaks Windows updates, and nothing on our side fails. If a change to
`.goreleaser.yml` does any of these, open a PR against
[ScoopInstaller/Main](https://github.com/ScoopInstaller/Main) to update the manifest's
`autoupdate` block when the release ships.

### The sqio .deb

Debian and Ubuntu have an unrelated package called `sq`
([Sequoia](https://sequoia-pgp.org/), an OpenPGP tool), so since v0.63.0 our `.deb` is called `sqio`
([#2569](https://github.com/neilotoole/sq/issues/2569)). The command is still `sq`, and the packages
for other systems keep that name.

`install.sh` also tells apt to prefer our `sqio`, in case Debian or Ubuntu ever packages `sq` under
that name. Debian policy wouldn't let their package have a command called `sq`, so if an upgrade
switched someone to it, their `sq` command would disappear.

If the name `sq` is taken on another platform, use `sqio` there too. Don't raise our version, for
example with an epoch, to win over the other package.

Our apt repo (Gemfury) also has an empty package called `sq`, version `0.63.0`, which depends on
`sqio`. It moves people who installed an older release from our repo, when they next run
`apt upgrade`. `install.sh` doesn't replace the old package. If any `sq` of ours is installed, even
the empty one, it stops and explains how to switch. For the upgrade to keep working:

- **Never publish another `.deb` called `sq`** with version `0.63.0` or higher. `sqio` conflicts
  with every `sq` except the empty one, so apt would leave those people on their old version.
- **Don't delete the empty package**, even if something is wrong with it or `sqio`. Publish a fixed
  `sqio` instead. People who last ran `install.sh` before v0.58.0 have an apt pin that doesn't block
  Sequoia, so without the empty package, a later `apt full-upgrade` could replace `sqio` with
  Sequoia.
- **Don't change `0.63.0`** in [`packages/apt/sq/control`](../packages/apt/sq/control) or in
  `overrides.deb` in `.goreleaser.yml`. `TestDebPackage` checks that they match.

We uploaded the empty package by hand on the day of v0.63.0. Releases don't publish it again, but
the tests of `install.sh` still build it, with
[`scripts/build-apt-sq.sh`](../scripts/build-apt-sq.sh).

Gemfury makes a new package private until someone changes it. `make release-verify` and the release
workflow run [`scripts/check-apt-repo.sh`](../scripts/check-apt-repo.sh), which fails if `sqio`
isn't public, because `install.sh` would then have nothing to install.

Before v0.63.0, we uploaded an empty `sqio` `0.0.1`, to make the name public. We deleted it once
v0.63.0 was out.

### Renewing the Apple certificate

The macOS binaries are [signed and notarized](./CI.md#macos-signing-and-notarization) with an Apple
Developer ID certificate that lasts about a year. The current one expires on **January 28, 2028**.
Once it expires, `binaries-darwin` fails, and only the Docker images can be released. Binaries that
are already signed keep working, because their signatures are timestamped.

The Apple Developer Program membership also has to be renewed every year.

A few weeks before the certificate expires, the Apple account holder:

1. Creates a certificate signing request in Keychain Access: **Certificate Assistant > Request a
   Certificate From a Certificate Authority**, saved to disk.
2. Creates a **Developer ID Application** certificate from it on Apple's
   [certificates page](https://developer.apple.com/account/resources/certificates/add), and installs
   the downloaded `.cer` in the login keychain. Don't revoke the old certificate: that would stop
   the binaries it signed from running.
3. Exports the certificate and its private key together from Keychain Access as a
   password-protected `.p12`, kept outside the repo. The old and new certificates have the same name,
   so check that this is the new one. Homebrew's `openssl` can't read the file, so use the system's:

   ```shell
   /usr/bin/openssl pkcs12 -in ~/.private_keys/sq-developer-id.p12 -nokeys -clcerts \
     | /usr/bin/openssl x509 -noout -enddate
   ```

4. Tests it with a local build, which Apple notarizes. Run this from the repo root. It needs
   GoReleaser Pro and the notarization key, a `.p8` file. The key's two IDs are on the
   [App Store Connect API page](https://appstoreconnect.apple.com/access/integrations/api):

   ```shell
   (
     printf 'p12 password: '; read -rs MACOS_SIGN_PASSWORD; echo
     export MACOS_SIGN_PASSWORD
     export MACOS_SIGN_P12="$(base64 -i ~/.private_keys/sq-developer-id.p12)"
     export MACOS_NOTARY_KEY="$(base64 -i ~/.private_keys/AuthKey_<key-id>.p8)"
     export MACOS_NOTARY_KEY_ID=<key-id> MACOS_NOTARY_ISSUER_ID=<issuer-id>
     goreleaser build --snapshot --clean --single-target -f .goreleaser-darwin.yml &&
       scripts/check-darwin-signature.sh dist-darwin/*/*/sq
   )
   ```

5. Updates the secrets. This stops if it can't read the `.p12`, because `gh` would save an empty
   secret. The last command prompts for the `.p12` password:

   ```shell
   (
     p12="$(base64 -i ~/.private_keys/sq-developer-id.p12)" && [ -n "$p12" ] &&
       printf '%s' "$p12" | gh secret set MACOS_SIGN_P12 -R neilotoole/sq &&
       gh secret set MACOS_SIGN_PASSWORD -R neilotoole/sq
   )
   ```

6. Updates the expiry date above.

The notarization key doesn't expire, but Apple only lets you download it once. If the `.p8` file is
lost, create a new team key with the **Developer** role on the App Store Connect API page, update
`MACOS_NOTARY_KEY` (the `.p8` file, base64-encoded), `MACOS_NOTARY_KEY_ID` and
`MACOS_NOTARY_ISSUER_ID`, and then revoke the old key.

### The .rpm signing key

Since v0.64.0, the release job signs the `.rpm` packages with a GPG key of our own
([#2630](https://github.com/neilotoole/sq/issues/2630)). Without a signature, `rpm -i` refuses the
package on Fedora 45 and later. The `.deb` packages aren't signed, because `apt` only checks the
signature of the repo.

| What                       | Where                                                                                                                                        |
| -------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------- |
| Fingerprint                | `0F498F79EAE1DCC08BAE025F2EED1528503DD05F`                                                                                                   |
| Public key                 | [`site/static/package-signing-key.asc`](../site/static/package-signing-key.asc), served at `https://sq.io/package-signing-key.asc`           |
| Private key and passphrase | `SQ_RPM_SIGNING_KEY` and `SQ_RPM_SIGNING_PASSPHRASE`, in the `release` [environment](https://github.com/neilotoole/sq/settings/environments) |
| Backup                     | The repo owner's password manager, with the revocation certificate                                                                           |

**Treat the address of the public key as permanent.** People import the key from there. It's on
`sq.io`, not `pkg.sq.io`, which points to the host of our repos: anyone who broke into that host could
otherwise replace both the packages and the key. For the same reason, never give the host the private
key. The file name doesn't mention `.rpm`, so that the key can also sign our repos if we ever host
them ourselves.

The key doesn't expire, so there's nothing to renew. Only replace it if it's lost or someone else may
have it. Everyone who imported the old key then has to import the new one. The repo owner:

1. Creates the key in a new, empty folder, away from their own GPG keys. It must be RSA: Rocky Linux
   8 and Amazon Linux 2 can't install packages signed with an Ed25519 key. `gpg` prompts for a
   passphrase:

   ```shell
   export GNUPGHOME="$(mktemp -d)" GPG_TTY="$(tty)"
   gpg --quick-generate-key "sq package signing key (https://sq.io)" rsa4096 sign never
   gpg --armor --export > "$GNUPGHOME/public.asc"
   gpg --armor --export-secret-keys > "$GNUPGHOME/private.asc"
   ```

2. Backs up the passphrase, `private.asc` and the `.rev` file in `openpgp-revocs.d`.
3. Updates the secrets. The second command prompts for the passphrase:

   ```shell
   gh secret set SQ_RPM_SIGNING_KEY -R neilotoole/sq --env release < "$GNUPGHOME/private.asc" &&
     gh secret set SQ_RPM_SIGNING_PASSPHRASE -R neilotoole/sq --env release
   ```

4. Replaces the public key in `site/static`, and the fingerprint in
   [`scripts/check-rpm-signature.sh`](../scripts/check-rpm-signature.sh) and its test, above, and in
   the [install docs](../site/content/en/docs/install/other.md).
5. Deletes the folder: `rm -r "$GNUPGHOME"`, then `unset GNUPGHOME`.

Packages that are already out keep the old signature, so the daily
[check of our repos](./CI.md#package-repos) fails until the next release.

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

`install.sh` isn't listed in `checksums.txt`, so replacing it doesn't leave a stale checksum. For
the same reason, the release's [signature and provenance](./CI.md#signed-release-files) don't
cover it.

### No prereleases

`sq` does not cut prerelease tags (`-rc.1`, `-dev` and the like). Every release tag is a plain
`vX.Y.Z`, and CI is not set up for anything else. For example, the Docker jobs verify the image
signature against a `vX.Y.Z` tag identity, so a prerelease tag would fail `docker-publish`, and
the per-platform GoReleaser builds take the version from the tags at `HEAD`, so a prerelease and
a final tag on the same commit could ship binaries stamped with the wrong version. If `sq` ever
starts doing prereleases, rework CI for them first, in its own issue and PR.

### Docker images

The slim and full images and their floating tags (`latest` and `full`) are
described in [`CI.md`](./CI.md#channels). If a release
fails:

- **Rerun the failed jobs** for a transient failure (a registry timeout, a rate limit). A rerun
  resumes where the job stopped, and reuses a version tag that already holds this release's
  image rather than rebuilding it. Rerun the failed Docker Hub job for the affected variant.
  Until it succeeds, the registries can point that variant's floating tag at different releases.
- **Cut a patch release** if the failure persists, or if the image under a version tag is wrong.
  A published version tag is never repaired in place.

A rerun uses the workflow as it was at the tag, so rerunning a tag cut before the `dockers_v2`
flow runs that tag's old workflow, which rebuilds the image and can move tags.

## Patch releases

A patch release ships one urgent fix, usually a security fix, without shipping everything else
that has landed on `master` since the last release. It is cut from the last release's tag, not
from `master`, and bumps only the patch number. It contains the fix, its tests, a CHANGELOG
entry, and nothing else, unless something else is needed to build or release it (see
[The tag runs its own workflows](#the-tag-runs-its-own-workflows)). Patch only the latest
release: older release lines are not maintained (see
[`SECURITY.md`](../SECURITY.md#supported-versions)).

For patches that ship schemas, follow [Preparing the JSON Schemas](#preparing-the-json-schemas)
before tagging.

### Procedure

The example is v0.56.1, which was cut from v0.56.0 to fix
[GHSA-5vj5-xhhw-85m6](https://github.com/neilotoole/sq/security/advisories/GHSA-5vj5-xhhw-85m6).
A security fix differs in several places, including before step 1 and after step 6: see
[Security fixes](#security-fixes).

1. **Branch from the last release's tag and cherry-pick the fix**, plus any CI fix the tag's
   workflows need. Keep the fix's author and `Signed-off-by`. If it doesn't apply cleanly,
   resolve it minimally rather than pulling in other changes from `master`.

   ```shell
   PREV=v0.56.0 NEXT=v0.56.1
   git fetch origin --tags
   git switch -c release/v0.56.x "$PREV"
   git cherry-pick -x <fix-commit>
   ```

2. **Add the CHANGELOG section**: `## [v0.56.1] - YYYY-MM-DD` above the previous release's
   section, with a `### Fixed` entry and the comparison link at the bottom
   (`[v0.56.1]: https://github.com/neilotoole/sq/compare/v0.56.0...v0.56.1`). For a security
   fix, mark the entry 🔒, link the advisory instead of an `[#N]` issue, and credit the
   reporter. Commit it as `CHANGELOG: v0.56.1`.
3. **Test and lint locally**: `make test-short` and `make lint`, or whatever the targets are at
   that tag. Confirm that the new test fails with the fix reverted, and that
   `git diff --stat "$PREV"..HEAD` touches only the files you expect.
4. **Run the full CI on the branch** (not for a security fix):

   ```shell
   git push origin release/v0.56.x
   gh workflow run main.yml --ref release/v0.56.x
   gh workflow run db-scheduled.yml --ref release/v0.56.x -f mode=all
   gh workflow run db-databricks.yml --ref release/v0.56.x
   gh workflow run db-bigquery.yml --ref release/v0.56.x
   ```

   Pushing the branch starts no workflows by itself. `--ref` runs the workflows as they are on the
   release branch, which are the ones the tag will run. A dispatched `main.yml` run is the full
   suite on every platform but builds and publishes nothing, and `mode=all` tests every container
   engine at every supported version, as `db-release` does. Neither runs Databricks or BigQuery,
   which gate the release as `db-release-databricks` and `db-release-bigquery`, so dispatch
   `db-databricks.yml` and `db-bigquery.yml` too (skip either one if the release tag predates it, as
   v0.56.0 predates both). Tag only once every run is green.
5. **Tag and push the tag**, which starts the normal [release pipeline](#release-procedure).
   Then delete the remote release branch, if you pushed it; the tag keeps its commits reachable.

   ```shell
   git tag -a "$NEXT" -m "$NEXT"
   git push origin "$NEXT"
   git push origin --delete release/v0.56.x
   ```

   A failure on the tag run blocks the release, but the tag is already public, and a published
   tag is never repaired in place. Rerun a flaky job (as `db-release / test oracle:23` was for
   v0.56.1); after a real failure, fix it and cut the next patch release.
6. **Bring the fix and the CHANGELOG section to `master`**, so the next release includes both.
   Put the patch's section above the previous release and below `## Unreleased` if present.

### The tag runs its own workflows

A tag runs `.github/workflows` as they were at that tag's commit, so a patch cut from `v0.56.0`
runs v0.56.0's release pipeline, with no CI fixes merged since. Check how the last release's tag
run went. If a job failed for a reason that has since been fixed on `master`, cherry-pick that CI
fix too (step 1), and say so in the PR or advisory. For v0.56.1 this was
[#1453](https://github.com/neilotoole/sq/pull/1453): without it, `docker-publish` would have
failed at `Generate SBOM` as it did for v0.56.0. Test flakes fixed only on `master` can also
recur, so expect to rerun a failed job.

Before tagging, compare the live redirects with `site/static/_redirects` on the patch branch.
If the JSON Schema redirect is live but the branch predates it, carry the rule into the patch
along with its cache policy in `site/netlify.toml` if needed. The tag's `jsonschemer` may
also predate the redirect check, so a successful deployment can still remove the redirect.

### After the release

- **sq.io**: Site Publish (release)
  ([`site-publish-release.yml`](../.github/workflows/site-publish-release.yml)) deploys the site
  from the patch tag, which rolls back any site changes published from `master` since the last
  release. If the JSON Schema redirect was live, verify that `/jsonschema` and `/jsonschema/`
  still return HTTP 302 to `/docs/jsonschema/` and that `/jsonschema/latest/schemacatalog.json`
  still serves JSON directly. To restore site changes, rerun
  [Site Publish (dispatch)](../.github/workflows/site-publish-dispatch.yml) from `master`
  only when its entire site is ready to publish.
- **`install.sh`**: the patch release attaches the tag's `install.sh`, and `sq.io/install.sh`
  serves the latest release's copy. If `install.sh` has fixes on `master` that should stay live,
  replace the asset as described in [`install.sh`](#installsh).
- **`next` label**: remove it only from the items the patch contains. Work on `master` that the
  patch doesn't include keeps its label until the release that ships it.

### Security fixes

Security fixes follow [`SECURITY.md`](../SECURITY.md) and stay private until the tag is pushed,
which rules out CI before the tag: the release branch is never pushed, since that would disclose
the fix before there is a release to upgrade to, and the advisory's temporary private fork runs
no CI (see
[Collaborating in a temporary private fork](https://docs.github.com/en/code-security/tutorials/fix-reported-vulnerabilities/collaborate-in-a-fork)).
So the tag run is the patch's first CI, and a failure there blocks the release after the fix is
already public. Differences from the [procedure](#procedure):

- Develop and review the fix in the advisory's temporary private fork, not in a public branch or
  pull request.
- At step 3, test beyond `make test-short`: run `make test` (the full suite) and `make lint`,
  and `make test` again with the `sakiladb` container up for each driver the fix touches.
  `source <(./sakila-start-local.sh postgres)` starts one engine and exports its envar (see
  [Running external engines locally](./SAKILA.md#running-external-engines-locally)).
- Skip step 4. Pushing the tag is what discloses the fix, so do the remaining steps soon after.
- At step 6, once the GitHub release is published, merge the advisory's pull request into
  `master` from the advisory page.
- Then fill in the advisory (affected `<= vX.Y.Z`, patched `vX.Y.Z+1`, CWE, severity, credit)
  and publish it, requesting a CVE if you want one. GitHub deletes the temporary fork on
  publish, and later adds the advisory to the GitHub Advisory Database, which feeds Dependabot
  and the Go vulnerability database.
- If the advisory has a CVE, check that the affected and patched versions are in the NIST CPE
  dictionary, and request any that are missing. See [CPE dictionary entries](./CPE.md).

A low-severity issue that doesn't warrant an advisory can be fixed in the open, in the next
regular release, with a CHANGELOG `Fixed` entry marked 🔒.
