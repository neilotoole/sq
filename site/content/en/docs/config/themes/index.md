---
title: Themes
description: Color themes for sq's output.
lead: ""
draft: false
images:
  - sq_config_theme_browse.png
weight: 1047
toc: true
url: /docs/config/themes
---

A theme sets the colors and text attributes of `sq`'s output: table headers, JSON keys, `null`
values, SQL keywords, diff lines, progress bars, and so on. Choose one of the built-in themes, or
[customize one](#customizing-a-theme).

## Choosing a theme

List the themes with [`sq config theme ls`](/docs/cmd/config-theme-ls). The active theme is
marked with `*`.

```shell
$ sq config theme ls
NAME            SOURCE    DARK/LIGHT
default*        built-in  same
catppuccin      built-in  separate
contrast        built-in  separate
darcula         built-in  separate
github          built-in  separate
gruvbox         built-in  separate
nord            built-in  dark only
rose-pine-dark  built-in  dark only
rose-pine-dawn  built-in  light only
solarized       built-in  separate
tokyonight      built-in  separate
```

To try the themes out, use [`sq config theme browse`](/docs/cmd/config-theme-browse). It lists
the themes next to a preview of `sq`'s output in the highlighted one: a table, JSON, SQL and a
diff. Press `enter` to use the highlighted theme, or `q` to quit without changing anything.

![sq config theme browse, with the github theme highlighted: the theme list on the left, and on the right the theme's details and a table, JSON, SQL and diff in its colors](sq_config_theme_browse.png)

Set the theme with [`sq config theme set`](/docs/cmd/config-theme-set), which is the same as
`sq config set theme`. To use a theme for one command, use the `--theme` flag.

```shell
# Use the high-contrast theme from now on
$ sq config theme set contrast

# Use the nord theme for this command only
$ sq --theme nord inspect @sakila
```

To see a theme's colors, use [`sq config theme show`](/docs/cmd/config-theme-show). It lists each
element's style and, when the theme doesn't set the element itself, where the style came from: a
parent theme, another element, or both. In a color terminal it also prints sample output with the
theme applied.

| Theme                         | What it looks like                                                                           |
| ----------------------------- | -------------------------------------------------------------------------------------------- |
| `default`                     | `sq`'s standard colors, in your terminal's own palette, on any background                    |
| `contrast`                    | High contrast: no faint text, bright colors on dark backgrounds, strong colors on light ones |
| [`solarized`][solarized]      | Solarized Dark, and Solarized Light on light backgrounds                                     |
| [`gruvbox`][gruvbox]          | gruvbox dark and light                                                                       |
| [`catppuccin`][catppuccin]    | Catppuccin Mocha, and Latte on light backgrounds                                             |
| [`tokyonight`][tokyonight]    | Tokyo Night, and Tokyo Night Day on light backgrounds                                        |
| [`github`][github]            | GitHub's dark and light syntax colors                                                        |
| [`darcula`][darcula]          | JetBrains Darcula, and IntelliJ Light on light backgrounds                                   |
| [`nord`][nord]                | Nord. Designed for dark backgrounds only                                                     |
| [`rose-pine-dark`][rose-pine] | Rosé Pine Moon's colors, for dark backgrounds only                                           |
| [`rose-pine-dawn`][rose-pine] | Rosé Pine Dawn, for light backgrounds only                                                   |

[solarized]: https://ethanschoonover.com/solarized/
[gruvbox]: https://github.com/morhetz/gruvbox
[catppuccin]: https://catppuccin.com/palette/
[tokyonight]: https://github.com/folke/tokyonight.nvim
[github]: https://primer.style/foundations/color
[darcula]: https://www.jetbrains.com/help/idea/user-interface-themes.html
[nord]: https://www.nordtheme.com
[rose-pine]: https://rosepinetheme.com/palette/

The same output with `default`, then with `solarized`:

![A table of actors in the default theme: cyan ids, green names and faint gray dates](sq_theme_default.png)

![The same table in the solarized theme: magenta ids, olive names and teal dates](sq_theme_solarized.png)

## Dark and light mode

Most themes have separate colors for dark and light mode. `sq` asks the terminal for its background
color, and picks the matching mode. If it can't tell, it uses dark mode. If `sq` picks the wrong
one, or your terminal is slow to answer, set the [`theme.mode`](/docs/config#thememode) option to
`dark` or `light`.

```shell
$ sq config set theme.mode light
```

`default` uses the same colors in dark and light mode, as `jq` does, and leaves the rest to your
terminal's palette. For colors chosen for light mode, use `contrast`, or one of the themes with
`separate` dark and light colors. A theme with one mode only, such as `nord`, always uses that
mode.

## Color depth

`default` and `contrast` use your terminal's 16 named colors (such as `blue`), so their colors come
from your terminal's color scheme and match the rest of your terminal. The other themes' colors
are set by the theme, the same in any terminal. Those themes need a terminal with 256 colors or
more: a truecolor terminal shows their colors as they are, a 256-color one approximates them, and
on a 16-color terminal they fall back to `default`. `sq config theme show` and the theme browser
say which kind a theme is, and what your terminal does with it, on its `Colors` line. If your
terminal supports truecolor but `sq` doesn't detect it, set `COLORTERM=truecolor`.

Themes only change colors. Whether output is colored at all is unchanged: see
[`--monochrome`, `NO_COLOR` and `FORCE_COLOR`](/docs/output#no_color-and-force_color).

## Customizing a theme

A theme of your own can change as much or as little as you like, and start from any theme. A
theme is a YAML file, `<name>.yml` (or `.yaml`), in the `themes` directory of your
[config dir](/docs/config#location). This one, `~/.config/sq/themes/personal.yml`, starts from
`solarized` and makes table headers yellow:

```yaml
# yaml-language-server: $schema=https://sq.io/jsonschema/latest/theme.schema.json
title: Personal
description: Yellow headers.
extends: solarized
styles:
  header: { fg: yellow, attrs: [bold] }
```

```shell
$ sq config theme set personal
```

`extends` names the theme to start from, and anything your theme doesn't set comes from it.
Without `extends`, a theme starts from `default`.

The elements most often changed are `header`, `key`, `string`, `number`, `null`, `diff.insertion`
and `diff.deletion`. `sq config theme show -v` lists every element, with its current style.

While you edit, `sq config theme browse` previews your theme: press `r` to read the theme files
again. If `$EDITOR` (or `$SQ_EDITOR`) is set, press `e` on your theme to open it in your editor;
the browser reads the themes again when you close it. Until you have a theme of your own, the
browser lists `none yet` under `user`; highlight it and press `c` to create `personal.yml` in the
`themes` directory, starting from the theme you use.

The browser includes the first line of the example in new themes. Add that line to an
existing theme to get suggestions for element names, colors and attributes in editors
that use the YAML language server, including VS Code with the YAML extension. The URL
tracks the latest release. For offline editing or to match a particular installation,
[save a local copy of the JSON Schema for themes](/docs/cmd/jsonschema-theme).

For the file format, every element, and how `sq` decides which style applies, see
[Themes](https://github.com/neilotoole/sq/blob/master/docs/THEMES.md) in `sq`'s developer docs.
