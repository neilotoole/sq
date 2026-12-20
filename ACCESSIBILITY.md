# Accessibility

`sq` is a command-line data wrangling tool. The `sq` team aims to make common tasks usable
with a keyboard and without relying on color. This page covers the CLI and the
[sq.io documentation](https://sq.io/docs/).

## Make terminal output easier to read

- **Turn off color.** Use `--monochrome` (`-M`) or set the `NO_COLOR` envar to a
  non-empty value. See the [color options](https://sq.io/docs/output/#monochrome).
- **Use the high-contrast theme.** Run `sq config theme set contrast`, or pass
  `--theme contrast` for one command. It uses no faint text, bright colors on dark
  backgrounds, and on light backgrounds only colors that read well on white. If `sq`
  picks the wrong background, set the `theme.background` option to `dark` or `light`.
  See [Themes](https://sq.io/docs/config/themes).
- **Change specific colors.** A theme file in your config directory can override any
  element, for example the red and green of diff lines. See
  [Customizing a theme](https://sq.io/docs/config/themes/#customizing-a-theme).
- **Turn off animated progress.** Pass `--no-progress` to suppress progress bars.
  See the [progress setting](https://sq.io/docs/config/#progress).
- **Choose another output format.** Try `--csv`, `--tsv`, or `--json` if terminal
  tables are hard to navigate. These formats let you read or process the results
  with tools you already use. See the [output formats](https://sq.io/docs/output/#formats).

How the CLI output is read depends on the terminal and assistive technology in use.
If a workaround helps with one command and fails with another, that is useful to know.

## Report an accessibility barrier

[Open a GitHub issue](https://github.com/neilotoole/sq/issues/new) for a barrier in the
CLI or on sq.io. Include whatever helps the `sq` team reproduce it.

- The task you were trying to complete and where you got stuck.
- For the CLI, the output of `sq version`, your OS and terminal, and a minimal
  command that reproduces the problem. Use sample data and omit credentials or
  sensitive data.
- For sq.io, the page URL and your browser. Include any relevant settings, such
  as zoom or high contrast.
- If relevant and you are comfortable sharing it, the assistive technology or
  input method you used.

A short description is enough to start. If the GitHub issue form is itself a
barrier, [start a GitHub Discussion](https://github.com/neilotoole/sq/discussions)
if that works better for you.

## Contribute

When changing CLI output, check that important information remains clear with
color and progress bars disabled, and with the `contrast` theme. For documentation changes, use descriptive
link text and meaningful alternative text for images. When a screenshot shows
a command or its output, include the important information as selectable text.
See the [contributing guide](https://github.com/neilotoole/sq/blob/master/CONTRIBUTING.md).
