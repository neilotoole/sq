# GitHub Actions pins (github-actions)

Bumps to `uses:` pins under
[`.github/workflows/`](../../../../.github/workflows/). Branches
`dependabot/github_actions/<owner>/<action>-<version>`.

Two pin styles are in use:

- **GitHub-owned actions** (`actions/*`, `github/codeql-action`) are pinned by
  tag, e.g. `actions/checkout@v7`.
- **Third-party actions** are pinned by full commit SHA with a trailing tag
  comment, e.g. `docker/login-action@8aa5831... # v4`. Dependabot moves the SHA
  and the comment together; confirm the new comment names the tag the new SHA
  points to.

An action is often used in several workflows (`actions/checkout` in about two
dozen places). The bump must change every use.

## Risk

| Level  | Examples                                                                                                                | Action                                                                    |
| ------ | ----------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------- |
| Low    | Patch or minor from a publisher already in the workflows (`actions/`, `docker/`, `golangci/`, `goreleaser/`, `github/`) | Roll up                                                                   |
| Medium | Major (`v4` to `v5`); an action used only in release or publish jobs                                                    | Read the release notes; check `with:` inputs; roll up if they still match |
| High   | New publisher; SHA and `# vX` comment disagree; a third-party action moving from a SHA to a tag or branch               | Hold; manual review                                                       |

A major bump can rename or remove `with:` inputs. Read the release notes and
check every `with:` block that uses the action.

## Release-only jobs

PR CI runs `lint`, `test-nix`, `test-windows-smoke` and the Format workflow.
Jobs gated on a release tag (`binaries-*`, `publish`, `docker-publish`, the
GoReleaser, `docker/login`, `sbom-action` and `cosign-installer` steps) are
skipped on a PR, so a green roll-up does not exercise those actions. For them,
rely on the release notes and the publisher; say "release-only (not exercised)"
in the verdict.

The exception is a bump that also touches
[`docker-smoke.yml`](../../../../.github/workflows/docker-smoke.yml), which then runs
on the PR. It exercises `goreleaser/goreleaser-action` (Pro install for
`goreleaser check`, OSS snapshot build), `docker/setup-qemu-action` and
`docker/setup-buildx-action`. Login, push, signing and SBOMs stay release-only.

`golangci/golangci-lint-action` takes its linter version from
`GOLANGCI_LINT_VERSION` in `main.yml`, not from the action; see
[gomod.md](gomod.md#tool-modules).

## Check

- `gh pr checks <n>`: the `lint` job runs `actionlint` over the workflows.
- `make fmt-check`: dprint formats workflow YAML, and `actionlint` does not check
  dprint style.
