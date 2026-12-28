---
title: Themes
description: Color themes for sq's output.
lead: ""
draft: false
images:
  - sq_config_theme_browse.png
weight: 1311
toc: true
url: /docs/config/themes
---

A theme sets the colors of `sq`'s output: table headers, JSON keys, `null` values, SQL keywords,
diff lines, progress bars, and so on. Choose one of the built-in themes, or
[make your own](#customizing-a-theme).

For example, here's the same output with the `default` theme, and then with `solarized`:

![A table of actors in the default theme: cyan ids, green names and faint gray dates](sq_theme_default.png)

![The same table in the solarized theme: magenta ids, olive names and teal dates](sq_theme_solarized.png)

## Choosing a theme

The easiest way to choose a theme is to look through them in the theme browser:

```shell
$ sq config theme browse
```

![sq config theme browse, with the github theme highlighted: the theme list on the left, and on the right the theme's details and a table, JSON, SQL and diff in its colors](sq_config_theme_browse.png)

The [theme browser](/docs/cmd/config-theme-browse) lists the themes on the left. On the right, it
previews `sq`'s output in the highlighted theme. Press `enter` to use that theme, or `q` to quit
without choosing one.

The theme browser needs a terminal that shows color. Anywhere else, use
[`sq config theme show`](/docs/cmd/config-theme-show) to see the details of one theme.

If you already know which theme you want, set it with
[`sq config theme set`](/docs/cmd/config-theme-set). To use a theme for just one command, add the
`--theme` flag:

```shell
# Use the high-contrast theme from now on
$ sq config theme set contrast

# Use the nord theme for this command only
$ sq --theme nord inspect @sakila/pg
```

These are the built-in themes. To list them in the terminal, along with any that you've made, use
[`sq config theme ls`](/docs/cmd/config-theme-ls).

| Theme                      | What it looks like                                                                           |
| -------------------------- | -------------------------------------------------------------------------------------------- |
| `default`                  | `sq`'s standard colors, in your terminal's own palette, on any background                    |
| `contrast`                 | High contrast: no faint text, bright colors on dark backgrounds, strong colors on light ones |
| [`solarized`][solarized]   | Solarized Dark, and Solarized Light on light backgrounds                                     |
| [`gruvbox`][gruvbox]       | gruvbox dark and light                                                                       |
| [`catppuccin`][catppuccin] | Catppuccin Mocha, and Latte on light backgrounds                                             |
| [`tokyonight`][tokyonight] | Tokyo Night, and Tokyo Night Day on light backgrounds                                        |
| [`github`][github]         | GitHub's dark and light syntax colors                                                        |
| [`darcula`][darcula]       | JetBrains Darcula, and IntelliJ Light on light backgrounds                                   |
| [`nord`][nord]             | Nord. Designed for dark backgrounds only                                                     |
| [`rose-pine`][rose-pine]   | Rosé Pine Moon's colors on dark backgrounds, and Rosé Pine Dawn on light ones                |

[solarized]: https://ethanschoonover.com/solarized/
[gruvbox]: https://github.com/morhetz/gruvbox
[catppuccin]: https://catppuccin.com/palette/
[tokyonight]: https://github.com/folke/tokyonight.nvim
[github]: https://primer.style/foundations/color
[darcula]: https://www.jetbrains.com/help/idea/user-interface-themes.html
[nord]: https://www.nordtheme.com
[rose-pine]: https://rosepinetheme.com/palette/

## Dark and light mode

If the colors are hard to read, `sq` may be using dark mode colors on a light background, or the
other way around. Set the [`theme.mode`](/docs/config#thememode) option to match your terminal:

```shell
$ sq config set theme.mode light
```

Usually you don't need to do this, because `sq` asks the terminal for its background color. If it
can't tell, it uses dark mode. Setting `theme.mode` also helps if your terminal is slow to answer.
To go back to asking the terminal, set it to `auto`.

Two themes don't change with the mode:

- `default` has the same colors in both modes. If they're hard to read on a light background, try
  `contrast`.
- `nord` only has colors for dark mode.

To see a theme's colors for the other mode, press `m` in the theme browser. Your terminal's
background stays the same, so some of the colors can be hard to read there.

## Color depth

`default` and `contrast` use your terminal's own color scheme, so they work in any color terminal.
The other themes set their own colors, so what you see depends on your terminal:

| Your terminal supports | What you see                         |
| ---------------------- | ------------------------------------ |
| Truecolor              | The theme's exact colors             |
| 256 colors             | The closest match for each color     |
| 16 colors              | The `default` theme's colors instead |

To check yours, look at the `Colors` and `Terminal` lines in `sq config theme show`:

```shell
$ sq config theme show nord
[...]
Colors:       set by the theme, approximated in 256 colors
Terminal:     dark mode (the theme has one mode only), 256 colors
```

If your terminal supports truecolor but `sq` doesn't detect it, set the `COLORTERM` envar:

```shell
$ export COLORTERM=truecolor
```

A theme doesn't turn color on or off. For that, see
[`--monochrome`, `NO_COLOR` and `FORCE_COLOR`](/docs/output#no_color-and-force_color).

## Customizing a theme

To make your own theme, start from an existing one and change the parts you want.

If you don't have a theme of your own yet, the theme browser can create one:

1. Run `sq config theme browse`.
2. Under `user`, highlight `none yet`.
3. Press `c`. This creates `personal.yml`, which starts from the theme you use now.
4. Press `e` to open the file in your editor. This needs the `$EDITOR` or `$SQ_EDITOR` envar.
5. When you're happy with the preview, press `enter` to use your theme.

You can also write the file yourself. A theme is a YAML file, `<name>.yml` (or `.yaml`), in the
`themes` directory of your [config dir](/docs/config#location). This one,
`~/.config/sq/themes/personal.yml`, starts from `solarized` and makes table headers yellow:

```yaml
# $schema: https://sq.io/jsonschema/latest/theme.schema.json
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

Under `styles`, each element, such as `header`, can have:

| Key     | What it sets         | Example                    |
| ------- | -------------------- | -------------------------- |
| `fg`    | The text color       | `fg: yellow`               |
| `bg`    | The background color | `bg: "#073642"`            |
| `attrs` | Text attributes      | `attrs: [bold, underline]` |

- **Colors** can be a name, or a six-digit hex color in quotes, such as `"#073642"`. The names are
  `black`, `red`, `green`, `yellow`, `blue`, `magenta`, `cyan` and `white`, or any of these with
  `bright-` in front, such as `bright-blue`. Your terminal's color scheme decides how they look. Use
  `default` for your terminal's normal text or background color.

  You can also use a number from `16` to `255`, without quotes, from the
  [256-color palette](https://en.wikipedia.org/wiki/ANSI_escape_code#8-bit).
- **Attributes** are `bold`, `faint`, `italic`, `underline`, `reverse` and `strikethrough`.

What you set for an element replaces its whole style. For example, if you set only `bg` for
`header`, it loses the text color and attributes from the theme that yours starts from.

### Different colors for dark and light mode

The `styles` at the top level of the file apply in both modes. To set a style for just one mode, put
it in a `dark` or `light` section. The file that the theme browser creates usually has both:

```yaml
dark:
  styles:
    header: { fg: yellow, attrs: [bold] }
light:
  styles:
    header: { fg: default, attrs: [bold, underline] }
```

If an element is in one of these sections and also in the top-level `styles`, the section wins. So
if you change a style and nothing happens, check whether the element is also in a `dark` or `light`
section.

If you start from a theme with one mode only, such as `nord`, put all of your styles in the section
for that mode. Otherwise, when your terminal is in the other mode, your theme gets the rest of its
colors from `default` instead.

### Finding what to change

Good elements to start with are `header`, for table headers, `key`, for JSON and YAML keys, and
`string`, `number` and `null`, for values.

To see more, use [`sq config theme show`](/docs/cmd/config-theme-show). It lists a theme's main
elements, with the style of each one. If the style comes from somewhere else, such as the theme that
yours starts from, it says where. Add `-v` to list every element, or `--mode light` to see the light
mode colors. In a color terminal, it also prints some sample output.

```shell
$ sq config theme show personal
```

<span id="more-about-themes"></span>For what each element is, and how `sq` decides which style applies,
see the [full theme reference](https://github.com/neilotoole/sq/blob/master/docs/THEMES.md) on GitHub.

### Previewing your theme

Keep the theme browser open to preview your theme while you edit it:

- The preview updates when you save the theme file. If `sq` can't read the file, the theme browser
  shows what's wrong.
- Press `m` to switch between your theme's dark and light mode colors.
- Press `e` to open your theme in your editor. The preview updates when you close the editor.
- Press `d` to delete your theme's file. The theme browser asks you to confirm. If you're using the
  theme, `sq` goes back to `default`.

If just one of your changes has no effect, it may have a mistake, such as a misspelled element or
color. `sq` ignores that style, and uses the rest of the theme. To see the problem, run
`sq config theme show`:

```shell
$ sq config theme show personal
[...]
Problems:
  personal: line 6: header: fg: invalid color "yelow"
```

### Suggestions in your editor

The first line of the [example](#customizing-a-theme) tells your editor which elements, colors and
attributes it can suggest. The theme browser adds this line to the theme that it creates.

The YAML language server recognizes `# $schema:` comments from [version 1.22.0][yaml-ls]
onward. With an older version, use the longer form below. If your theme already uses it,
you can keep it.

```yaml
# yaml-language-server: $schema=https://sq.io/jsonschema/latest/theme.schema.json
```

[yaml-ls]: https://github.com/redhat-developer/yaml-language-server/blob/main/CHANGELOG.md#1220

The URL always points to the latest release. To work offline, or to match the version you have
installed, [save a local copy of the JSON Schema for themes](/docs/cmd/jsonschema-theme).
