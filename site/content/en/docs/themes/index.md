---
title: Themes
description: Color themes for sq's output, and how to write your own.
lead: ""
draft: false
images: []
weight: 1047
toc: true
url: /docs/themes
---

A theme sets the colors and text attributes of `sq`'s output: table headers, JSON keys, `null`
values, SQL keywords, diff lines, progress bars, and so on. `sq` ships with built-in themes, and
you can write your own.

## Choosing a theme

List the themes with [`sq config theme ls`](/docs/cmd/config-theme-ls). The active theme is
marked with `*`.

```shell
$ sq config theme ls
NAME        SOURCE    DARK/LIGHT  COLORS
default*    built-in  same        16
catppuccin  built-in  separate    256 (truecolor for full fidelity)
contrast    built-in  separate    16
darcula     built-in  separate    256 (truecolor for full fidelity)
github      built-in  separate    256 (truecolor for full fidelity)
gruvbox     built-in  separate    256 (truecolor for full fidelity)
nord        built-in  dark only   256 (truecolor for full fidelity)
solarized   built-in  separate    256 (truecolor for full fidelity)
tokyonight  built-in  separate    256 (truecolor for full fidelity)
```

To try the themes out, use [`sq config theme browse`](/docs/cmd/config-theme-browse). It lists
the themes next to a preview of `sq`'s output in the highlighted one: a table, JSON, SQL and a
diff. Press enter to use the highlighted theme, or `q` to quit without changing anything. While
you're writing a theme, press `r` to read the theme files again and see your changes. Until you
have a theme of your own, the list shows `none yet` under `user`; highlight it to see where theme
files go.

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

| Theme        | What it looks like                                                                           |
| ------------ | -------------------------------------------------------------------------------------------- |
| `default`    | `sq`'s standard colors, in your terminal's own palette, on any background                    |
| `contrast`   | High contrast: no faint text, bright colors on dark backgrounds, strong colors on light ones |
| `solarized`  | Solarized Dark, and Solarized Light on light backgrounds                                     |
| `gruvbox`    | gruvbox dark and light                                                                       |
| `catppuccin` | Catppuccin Mocha, and Latte on light backgrounds                                             |
| `tokyonight` | Tokyo Night, and Tokyo Night Day on light backgrounds                                        |
| `github`     | GitHub's dark and light syntax colors                                                        |
| `darcula`    | JetBrains Darcula, and IntelliJ Light on light backgrounds                                   |
| `nord`       | Nord. Designed for dark backgrounds only                                                     |

`default` and `contrast` use your terminal's 16 colors (named colors such as `blue`), so they
follow whatever palette your terminal is set to. The others use exact hex colors.

## Dark and light backgrounds

Most themes have separate colors for dark and light backgrounds. `sq` asks the terminal for its
background color, and picks the matching colors. If the terminal doesn't answer, `sq` uses the
`COLORFGBG` envar if it's set, and otherwise assumes a dark background. `sq` doesn't ask when its
output isn't a terminal, such as when it's piped; `sq config theme ls -v` shows how the background
was decided.

`default` uses the same colors on any background, as `jq` does, and leaves the rest to your
terminal's palette. For colors chosen for light backgrounds, use `contrast` or one of the
palette themes.

To skip the query, set the [`theme.background`](/docs/config#themebackground) option to `dark` or
`light`.

```shell
$ sq config set theme.background light
```

A theme with colors for one background only, such as `nord`, always uses that background.

If the terminal is slow to answer, `sq` waits up to one second and then prints:

```text
sq: terminal background detection timed out after 1s
```

Setting `theme.background` avoids the wait.

## Color depth

Hex colors need a terminal with 256 colors or more. `sq` works out the terminal's color depth
from the `COLORTERM` and `TERM` envars (and on Windows, from the console). On a 256-color
terminal, hex colors are converted to the nearest of the 256 colors. On a 16-color terminal, a
theme that uses hex colors falls back to `default`.

If your terminal supports truecolor but `sq` doesn't detect it, set `COLORTERM=truecolor`.

Themes only change colors. Whether output is colored at all is unchanged: see
[`--monochrome`, `NO_COLOR` and `FORCE_COLOR`](/docs/output#no_color-and-force_color).

## Writing a theme

A theme is a YAML file in the `themes` directory of your [config dir](/docs/config#location),
named `<name>.yml`. Theme names use lowercase letters, digits and hyphens. A theme with the same
name as a built-in theme takes its place; `default` is reserved.

This theme, `~/.config/sq/themes/mine.yml`, builds on `nord`:

```yaml
description: Bold underlined headers, italic nulls.
extends: nord

dark:
  styles:
    header: { fg: "#ebcb8b", attrs: [bold, underline] }
    "null": { attrs: [italic] }
    json.punc.colon: { fg: "#bf616a" }
```

```shell
$ sq config theme show mine
Theme:        mine
Description:  Bold underlined headers, italic nulls.
Source:       /home/alice/.config/sq/themes/mine.yml
Extends:      nord → default
Dark/light:   colors for dark backgrounds only
Colors:       256 (truecolor for full fidelity)
Terminal:     dark background (the theme has colors for one background only), 16 colors

ELEMENT            FROM             STYLE
header                              fg:#ebcb8b attrs:bold,underline
key                nord             fg:#81a1c1
string             nord             fg:#a3be8c
number             nord             fg:#b48ead
bool               nord             fg:#81a1c1
null                                attrs:italic
```

### File format

The top-level keys are:

| Key           | Value                                                    |
| ------------- | -------------------------------------------------------- |
| `title`       | The theme's display name. If omitted, it's the file name |
| `description` | What the theme looks like                                |
| `url`         | Where the theme or its palette comes from                |
| `extends`     | The theme this one builds on. If omitted, it's `default` |
| `styles`      | Element styles for any background                        |
| `dark`        | `styles` for dark backgrounds                            |
| `light`       | `styles` for light backgrounds                           |

Each element's style is a map with up to three keys:

| Key     | Value                                                                                    |
| ------- | ---------------------------------------------------------------------------------------- |
| `fg`    | The foreground color                                                                     |
| `bg`    | The background color                                                                     |
| `attrs` | A list of attributes: `bold`, `faint`, `italic`, `underline`, `reverse`, `strikethrough` |

A color is one of:

- A name: `black`, `red`, `green`, `yellow`, `blue`, `magenta`, `cyan`, `white`, the same with a
  `bright-` prefix (`bright-blue`), or `default`, the terminal's own color. Your terminal's
  palette decides what each name looks like.
- A 256-color index, from `16` to `255`, unquoted.
- A hex color, `"#rrggbb"`, quoted (YAML treats `#` as the start of a comment otherwise).

An empty style, `{}`, means no styling. A style replaces the parent theme's style for that
element as a whole: `header: { bg: blue }` drops the parent's foreground color and attributes.

Write the `null` element as `"null"`, quoted, because a bare `null` is YAML's null value. `sq`
accepts either.

`sq` ships a JSON Schema for theme files. To have your editor check a theme, add this line at the
top, pointing to a copy of
[`theme.schema.json`](https://github.com/neilotoole/sq/blob/master/themes/theme.schema.json):

```yaml
# yaml-language-server: $schema=./theme.schema.json
```

### Problems in a theme

A problem that affects one element, such as an unknown element or an invalid color, drops only
that element's style, and the rest of the theme is used. A problem that affects the whole file,
such as invalid YAML, means the theme isn't used, and `sq` uses `default` instead. Either way,
`sq` never fails a command because of a theme, except when you name a theme with `--theme` that
doesn't exist or can't be read.

`sq config theme set` checks the theme first, and prints the problems it finds:

```shell
$ sq config theme set typo
sq: warning: theme typo: line 2: header: fg: invalid color "Blue"
sq: warning: theme typo: line 3: unknown element "nope"
```

`sq config theme show` lists a theme's problems too.

## Elements

The base elements apply everywhere:

| Element                                                 | Styles                                                        |
| ------------------------------------------------------- | ------------------------------------------------------------- |
| `header`                                                | Column headers                                                |
| `key`                                                   | Keys, such as JSON field names                                |
| `string`, `number`, `bool`, `null`, `datetime`, `bytes` | Values                                                        |
| `duration`                                              | Durations, such as `sq ping` timings                          |
| `unknown`                                               | Values of a type `sq` doesn't recognize                       |
| `punc`                                                  | Punctuation                                                   |
| `handle`, `active`, `location`                          | Source handles, the active source, source locations           |
| `name`                                                  | Table, column and option names                                |
| `tag`                                                   | Markers such as `pk` and `active`                             |
| `muted`, `label`, `hint`                                | Secondary text, labels such as `Version:`, hints and defaults |
| `error`, `error-hilite`, `warning`, `success`           | Messages                                                      |
| `update-available`, `enabled`, `disabled`               | Status                                                        |

Some elements have a fallback: if a theme doesn't style `label`, `sq` uses that theme's `muted`.
`sq config theme show` shows where each style comes from.

### Data kinds

Each [data kind](/docs/detect#kinds) can be styled separately, as a variant of a base element:

| Kind       | Key              |
| ---------- | ---------------- |
| `text`     | `string`         |
| `uuid`     | `string.uuid`    |
| `int`      | `number.int`     |
| `float`    | `number.float`   |
| `decimal`  | `number.decimal` |
| `bool`     | `bool`           |
| `datetime` | `datetime`       |
| `date`     | `datetime.date`  |
| `time`     | `datetime.time`  |
| `bytes`    | `bytes`          |
| `null`     | `null`           |
| `unknown`  | `unknown`        |

A variant falls back to its base element: a theme that sets `number` but not `number.decimal`
styles decimals as numbers.

### Scopes

Prefix an element with a scope to style it in one kind of output only: `json.string` styles
strings in JSON output, and `table.header` styles headers in text output. The scopes are the
output formats `table`, `csv`, `json`, `yaml` and `xml`, and the code scopes `syntax`, `sql`,
`slq` and `mermaid` (`sql`, `slq` and `mermaid` fall back to `syntax`).

Code has its own elements: `syntax.keyword`, `syntax.comment` and `syntax.type`. Code otherwise
uses the base elements, so a theme that sets `string` also styles string literals in SQL. Set
`syntax.string` to style them differently.

The punctuation variants are `punc.quote`, `punc.brace`, `punc.bracket`, `punc.paren`,
`punc.colon`, `punc.comma`, `punc.semicolon`, `punc.dot` and `punc.operator`. Other elements are
`yaml.anchor`, `yaml.alias`, `xml.attr` and `xml.punc.declaration`.

If more than one key matches, the most specific wins, and the scope counts for more than the
variant: for a colon in JSON, `json.punc.colon` beats `json.punc`, which beats `punc.colon`, which
beats `punc`. A key in the `dark` or `light` section beats the same key in `styles`. A theme's own
keys always beat the keys of the theme it extends.

### Diff, progress and stack traces

These element groups style [`sq diff`](/docs/diff) output, progress bars, and stack traces in
verbose errors:

- `diff.command`, `diff.header`, `diff.hunk`, `diff.hunk-comment`, `diff.insertion`,
  `diff.deletion`, `diff.context`
- `progress.bar`, `progress.percent`, `progress.size`, `progress.memory`, `progress.message`,
  `progress.timer`, `progress.waiting`, `progress.warning`, `progress.error`
- `stack.frame`, `stack.error`, `stack.error-type`

They don't pick up base elements: setting `header` doesn't change diff headers.

To list every element key, run `sq config theme show -v`.
