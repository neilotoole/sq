# Vendored `zsh-syntax-highlighting`

The [capture shell](../../zsh/.zshrc) uses this plugin to highlight commands without
loading plugins from the contributor's home directory.

- Upstream [zsh-users/zsh-syntax-highlighting](https://github.com/zsh-users/zsh-syntax-highlighting)
- Release [0.8.0](https://github.com/zsh-users/zsh-syntax-highlighting/tree/0.8.0)
  at `db085e4661f6aafd24e5acb5b2e17e4dd5dddf3e`
- [Source archive](https://codeload.github.com/zsh-users/zsh-syntax-highlighting/tar.gz/refs/tags/0.8.0)
  SHA-256 `5981c19ebaab027e356fe1ee5284f7a021b89d4405cc53dc84b476c3aee9cc32`
- [BSD-3-Clause license](./COPYING.md)

## Updating

1. Download the release archive and compare its SHA-256 with an independent source such as
   the [Homebrew formula](https://formulae.brew.sh/formula/zsh-syntax-highlighting).
2. Check the upstream Makefile's install target. Replace the runtime files with unmodified
   copies from the archive, preserving their paths. For 0.8.0 these are `.version`,
   `.revision-hash`, `zsh-syntax-highlighting.zsh`, and all seven
   `highlighters/*/*-highlighter.zsh` files. Refresh `COPYING.md` and remove obsolete files.
3. Update the release, commit, and checksum above. Review the upstream changes before
   launching the shell. Check both a single-line command and a multiline SLQ query using
   `make -C site screencap-terminal` from the repo root.
