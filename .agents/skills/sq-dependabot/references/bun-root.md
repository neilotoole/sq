# Root dev tooling (bun, `/`)

The root [`package.json`](../../../../package.json) holds the repo-wide dev
tooling: `dprint` (formats Go, markdown, JSON, YAML, TOML, CSS and site JS) and
`@biomejs/biome` (lints site JS). Branches `dependabot/bun/<package>-<version>`;
`dependabot/bun/site/...` is the site, not this file.

## Risk

`dprint` is still `0.x`, so its version number says little about risk. Judge
both tools by their output instead:

| Outcome after the bump                                    | Action           |
| --------------------------------------------------------- | ---------------- |
| `make fmt-check` and `bunx biome lint` report nothing new | Roll up          |
| Files reformatted, or new lint findings                   | Hold; its own PR |
| Biome major                                               | Hold; its own PR |

A formatter or linter bump that rewrites files or reports new findings needs
its own PR, so the reformatting can be reviewed and reverted apart from the
other bumps.

## Apply and check

Use the pinned Bun (`BUN_VERSION` in [`site/netlify.toml`](../../../../site/netlify.toml),
also `bun-version` in [`format.yml`](../../../../.github/workflows/format.yml)):

```bash
bun install            # at the repo root, regenerates bun.lock
make fmt-check         # dprint check, read-only; must report nothing
bunx biome lint        # also part of make lint
```

The dprint **plugins** are pinned by URL in [`dprint.json`](../../../../dprint.json),
and Dependabot does not bump them; a `dprint` bump leaves them as they are.

PR CI runs the [Format](../../../../.github/workflows/format.yml) workflow
(`dprint check` and Biome) on every PR, so a red Format job on the roll-up
usually points at this bump.
