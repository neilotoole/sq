# Themes

This guide is the reference for theme files: for writing your own theme, and for contributors
adding a built-in theme or a new themeable element. For choosing a theme, start with
[Themes](https://sq.io/docs/config/themes) on sq.io.

- [Writing a theme](#writing-a-theme)
- [Element reference](#element-reference)
- [How a style is resolved](#how-a-style-is-resolved)
- [Dark and light mode, and color depth](#dark-and-light-mode-and-color-depth)
- [Trying a theme](#trying-a-theme)
- [Contributing](#contributing)

## Writing a theme

A theme is a YAML file in the `themes` directory of your
[config dir](https://sq.io/docs/config#location), named `<name>.yml`. A `.yaml` extension works
too, but if both `<name>.yml` and `<name>.yaml` exist, `sq` uses the `.yml` file. Theme names use
lowercase letters, digits and hyphens. A theme with the same name as a built-in theme takes its
place; `default` is reserved.

A theme without `extends` builds on `default`, so it only needs the elements it changes. To build
on another theme, name it. This theme, `~/.config/sq/themes/personal.yml`, builds on `nord`:

```yaml
# $schema: https://sq.io/jsonschema/latest/theme.schema.json
description: Bold underlined headers, italic nulls.
extends: nord

dark:
  styles:
    header: { fg: "#ebcb8b", attrs: [bold, underline] }
    "null": { attrs: [italic] }
    json.punc.colon: { fg: "#bf616a" }
```

```shell
$ sq config theme show personal
Theme:        personal
Description:  Bold underlined headers, italic nulls.
Source:       /home/alice/.config/sq/themes/personal.yml
Extends:      nord → default
Dark/light:   dark mode only
Colors:       set by the theme, the same in any terminal
Terminal:     dark mode (the theme has one mode only), truecolor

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

The first line in the example tells the YAML language server where to find the schema.
The theme browser adds it when you create `personal.yml`. Add it yourself to existing
themes to get completions and diagnostics. The URL follows the latest release.
The short `# $schema:` comment requires YAML language server 1.22.0 or later.
Existing `# yaml-language-server: $schema=` comments still work.

For offline editing, run `sq jsonschema theme -M > theme.schema.json` in the configuration
directory, one level above `themes/`. Use this first line in your theme to select the local copy.

```yaml
# $schema: ../theme.schema.json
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

## Element reference

`sq config theme show -v` lists every element key, with the style a theme gives it and where that
style comes from.

### Base elements

The base elements apply to all output:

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

In `sq help` and `--help` output, `header` styles section headings and `name` styles command
and flag names. `muted` styles example comments, shell prompts and flag value placeholders
such as `FILE`. In the full reference, `hint` styles flag defaults. The default value itself has
the color of its type (`string`, `number`, `bool` or `duration`) and the attributes of `hint`.

### Data kinds

Each [data kind](https://sq.io/docs/detect#kinds) can be styled separately, as a variant of a base
element:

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
strings in JSON output, and `table.header` styles headers in text output. The scopes are the output
formats `table`, `csv`, `json`, `yaml` and `xml`, and the code scopes `syntax`, `sql`, `slq` and
`mermaid`. `sql`, `slq` and `mermaid` fall back to `syntax`.

Code has its own elements: `syntax.keyword`, `syntax.comment` and `syntax.type`. Code otherwise
uses the base elements, so a theme that sets `string` also styles string literals in SQL. Set
`syntax.string` to style them differently.

The punctuation variants are `punc.quote`, `punc.brace`, `punc.bracket`, `punc.paren`,
`punc.colon`, `punc.comma`, `punc.semicolon`, `punc.dot` and `punc.operator`. The other
scope-specific elements are `yaml.anchor`, `yaml.alias`, `xml.attr` and `xml.punc.declaration`.

### Diff, progress and stack traces

These element groups style [`sq diff`](https://sq.io/docs/diff) output, progress bars, and stack
traces in verbose errors:

- `diff.command`, `diff.header`, `diff.hunk`, `diff.hunk-comment`, `diff.insertion`,
  `diff.deletion`, `diff.context`
- `progress.bar`, `progress.percent`, `progress.size`, `progress.memory`, `progress.message`,
  `progress.timer`, `progress.waiting`, `progress.warning`, `progress.error`
- `stack.frame`, `stack.error`, `stack.error-type`

They don't pick up base elements: setting `header` doesn't change diff headers.

### Fallbacks

Some elements fall back to another element when a theme doesn't style them. The fallback keeps the
scope: `json.label` falls back to `json.muted`.

| Element                                                | Falls back to |
| ------------------------------------------------------ | ------------- |
| `label`, `hint`, `comment`, `anchor`, `alias`          | `muted`       |
| `enabled`                                              | `success`     |
| `disabled`                                             | `warning`     |
| `attr`                                                 | `key`         |
| `type`                                                 | `keyword`     |
| `diff.context`, `stack.frame`                          | `muted`       |
| `progress.size`, `progress.memory`, `progress.message` | `muted`       |
| `diff.insertion`                                       | `success`     |
| `diff.deletion`, `progress.error`                      | `error`       |
| `progress.warning`                                     | `warning`     |

## How a style is resolved

For an element key, `sq` looks through the theme, then each theme it extends, ending with the
built-in `default`. Within one theme:

1. The most specific matching key wins, and the scope counts for more than the variant: for a
   colon in JSON, `json.punc.colon` beats `json.punc`, which beats `punc.colon`, which beats
   `punc`.
2. A key in the `dark` or `light` section, for the background in use, beats the same key in
   `styles`.
3. If nothing matches, the element's [fallback](#fallbacks), if any, is looked up the same way in
   the same theme.

A theme's own keys always beat those of the theme it extends, including the parent's more specific
keys: if a theme sets `string`, the parent's `json.string` doesn't apply.

A theme whose file, and the files of the themes it extends (other than `default`), have only
a `dark` section or only a `light` section, and no `styles`, always uses that background. A
theme that needs more colors than the terminal has (hex colors on a 16-color terminal) falls back
to `default`.

## Dark and light mode, and color depth

`sq` picks dark or light mode from the terminal's background color, which it asks the terminal for
(an OSC 11 query) when its output is a terminal. If the terminal doesn't answer, `sq` uses the
`COLORFGBG` envar if it's set, and otherwise uses dark mode. `sq` doesn't ask when its output isn't
a terminal, such as when it's piped. The [`theme.mode`](https://sq.io/docs/config#thememode) option
skips the query.
JSON Schema output and `sq help --json` never ask: see [JSON Schemas](./JSONSCHEMA.md).

If the terminal is slow to answer, `sq` waits up to one second and then prints:

```text
sq: terminal background detection timed out after 1s
```

`sq` works out the terminal's color depth from the `COLORTERM` and `TERM` envars (and on Windows,
from the console). On a 256-color terminal, hex colors are converted to the nearest of the 256
colors. On a 16-color terminal, a theme that uses hex colors falls back to `default`. The check is
per mode: a theme with named colors for dark mode and hex colors for light mode still works in dark
mode on a 16-color terminal. `sq config theme show` and the theme browser describe the colors for
the mode they show.

`sq config theme ls -v` shows the mode and color depth `sq` picked, and how.

## Trying a theme

- `sq config theme show <name>` lists the main elements' styles and where they come from, and prints
  sample output. Add `-v` to list every element. Add `--mode light` or `--mode dark` to see the
  other mode.
- `sq config theme browse` previews every theme, and updates the preview when a theme file changes.
  Press `m` to switch the previews between dark and light mode, or add `--mode light` or
  `--mode dark` to choose the mode it starts in.
- `sq --theme <name> …` uses a theme for one command.
- `sq config theme ls -v` shows the background and color depth `sq` detected.

## Contributing

### How themes fit together

- [`themes/`](../themes): the built-in themes, one YAML file each, embedded in the binary by
  `themes.go`.
- [`jsonschema/theme.schema.json`](../jsonschema/theme.schema.json): the JSON Schema for theme files,
  generated from the element registry.
- [`cli/output/theme/`](../cli/output/theme): the registry of elements and scopes, parsing and
  checking theme files, resolving styles, and fitting colors to the terminal's color depth.
- [`cli/output/printing.go`](../cli/output/printing.go): `Printing`'s style fields, which
  `SetTheme` sets from a resolved theme. Each writer calls `Scoped` with its output's scope.
- [`cli/theme.go`](../cli/theme.go): choosing the theme and the background at startup.
- [`libsq/core/termz/`](../libsq/core/termz): detecting the terminal's color depth and background.
- `cli/cmd_config_theme*.go`: `sq config theme ls`, `set`, `show` and `browse`.
- [`cli/themebrowse/`](../cli/themebrowse): the interactive theme browser.

### Adding a built-in theme

1. Add `themes/<name>.yml`. Theme names use lowercase letters, digits and hyphens. Start the file
   with the schema line, then a comment naming where the palette comes from and its license:

   ```yaml
   # $schema: ../jsonschema/theme.schema.json
   # Nord colors, from nordtheme/nord. Apache License 2.0.
   title: Nord
   description: "Cool, muted arctic blues. By Arctic Ice Studio."
   url: https://www.nordtheme.com
   ```

2. Write the `description` as what the theme looks like, then the variants by name, then the
   author, if there is one. Keep it to at most 100 characters, which is two lines in the theme
   browser at 80 columns with the built-in themes (a user theme with a long name narrows it);
   `TestBuiltins_descriptionLength` checks it.

3. Give it `dark` and `light` sections where the palette has both, in hex colors. A palette with
   one variant gets one section, which pins the theme to that background.

4. Keep the palette's own colors, even where a color is below the usual contrast guidelines: a
   named theme is chosen for how it looks, and `contrast` exists for readability. Replace only a
   color that's close to unreadable on its own background, and say why in a comment.

5. Update:
   - the coverage table in `TestBuiltins_list` (`cli/output/theme/theme_test.go`);
   - the theme table on
     [`/docs/config/themes`](../site/content/en/docs/config/themes/index.md);
   - the command help pages: run `bun run gen:cmd-help` in `site/` with the branch build first on
     `PATH`.

The built-in themes use only the elements that make them look like their palette; everything else
comes from `default`, through `extends`.

### Adding an element

1. Register it in [`cli/output/theme/registry.go`](../cli/output/theme/registry.go): a base
   element, a scope-only element, a variant or a group element, and a fallback if a sensible one
   exists.
2. Add a style field for it to `Printing` in [`cli/output/printing.go`](../cli/output/printing.go)
   and to `styleFields`, so that `SetTheme` sets it.
3. Give it a value in [`themes/default.yml`](../themes/default.yml), unless the fallback is right.
   For a base element, check `contrast` too: it must not resolve to faint text, which
   `TestHighContrast_noFaint` checks.
4. Use the field in the writers that print the element.
5. Regenerate the JSON Schema:

   ```shell
   make jsonschema
   make jsonschema-test
   ```

6. Document it in the [element reference](#element-reference) above, and on
   [`/docs/config/themes`](../site/content/en/docs/config/themes/index.md) if it's a good
   element to start with.
