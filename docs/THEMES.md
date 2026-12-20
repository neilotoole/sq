# Themes

This guide is for theme authors who want the full element reference, and for contributors adding a
built-in theme or a new themeable element. For choosing and writing themes, start with
[Themes](https://sq.io/docs/config/themes) on sq.io.

- [How themes fit together](#how-themes-fit-together)
- [Element reference](#element-reference)
- [How a style is resolved](#how-a-style-is-resolved)
- [Adding a built-in theme](#adding-a-built-in-theme)
- [Adding an element](#adding-an-element)
- [Trying a theme](#trying-a-theme)

## How themes fit together

- [`themes/`](../themes): the built-in themes, one YAML file each, embedded in the binary by
  `themes.go`.
- [`themes/theme.schema.json`](../themes/theme.schema.json): the JSON Schema for theme files,
  generated from the element registry.
- [`cli/output/theme/`](../cli/output/theme): the registry of elements and scopes, parsing and
  checking theme files, resolving styles, and fitting colors to the terminal's color depth.
- [`cli/output/printing.go`](../cli/output/printing.go): `Printing`'s style fields, which
  `SetTheme` sets from a resolved theme. Each writer calls `Scoped` with its output's scope.
- [`cli/theme.go`](../cli/theme.go): choosing the theme and the background at startup.
- [`libsq/core/termz/`](../libsq/core/termz): detecting the terminal's color depth and background.
- `cli/cmd_config_theme*.go`: `sq config theme ls`, `set`, `show` and `browse`.
- [`cli/themebrowse/`](../cli/themebrowse): the interactive theme browser.

User themes live in the `themes` directory of the config dir, as `<name>.yml`. A user theme with
the name of a built-in theme replaces it; `default` can't be replaced.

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

## Adding a built-in theme

1. Add `themes/<name>.yml`. Theme names use lowercase letters, digits and hyphens. Start the file
   with the schema line, then a comment naming where the palette comes from and its license:

   ```yaml
   # yaml-language-server: $schema=./theme.schema.json
   # Nord colors, from nordtheme/nord. Apache License 2.0.
   title: Nord
   description: "Cool, muted arctic blues. By Arctic Ice Studio."
   url: https://www.nordtheme.com
   ```

2. Write the `description` as what the theme looks like, then the variants by name, then the
   author, if there is one. Keep it to a sentence or two; the browser wraps it.

3. Give it `dark` and `light` sections where the palette has both, in hex colors. A palette with
   one variant gets one section, which pins the theme to that background.

4. Keep the palette's own colors, even where a color is below the usual contrast guidelines: a
   named theme is chosen for how it looks, and `contrast` exists for readability. Replace only a
   color that's close to unreadable on its own background, and say why in a comment.

5. Update:
   - the coverage table in `TestBuiltins_list` (`cli/output/theme/theme_test.go`);
   - the theme table and the `sq config theme ls` example on
     [`/docs/config/themes`](../site/content/en/docs/config/themes/index.md), pasted from a real
     run;
   - the command help pages: run `bun run gen:cmd-help` in `site/` with the branch build first on
     `PATH`.

The built-in themes use only the elements that make them look like their palette; everything else
comes from `default`, through `extends`.

## Adding an element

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
   go test ./cli/output/theme/ -run TestSchema -update
   ```

6. Document it in the [element reference](#element-reference) above, and on
   [`/docs/config/themes`](../site/content/en/docs/config/themes/index.md) if it's one of the
   elements most themes set.

## Trying a theme

- `sq config theme show <name>` lists every element's style and where it comes from, and prints
  sample output. Add `--background light` or `--background dark` to see the other variant.
- `sq config theme browse` previews every theme. Press `r` to read the theme files again after an
  edit.
- `sq --theme <name> …` uses a theme for one command.
- `sq config theme ls -v` shows the background and color depth `sq` detected.
