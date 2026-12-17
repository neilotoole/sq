# Terminal screenshots and recordings

This guide is for maintainers creating terminal screenshots and recordings for
[sq.io](https://sq.io), repository READMEs, and other project documentation.

Use [Ghostty](https://ghostty.org/) on macOS so examples look consistent across the project. The
[launcher](./screencap-terminal.sh) sets up the font, colors, prompt,
and window size. You choose the `sq` build and data sources, run the example, and
capture the result.

## Prerequisites

- macOS with Zsh at `/bin/zsh`.
- Ghostty in `/Applications` or `~/Applications`. To install it with
  [Homebrew](https://formulae.brew.sh/cask/ghostty), run `brew install --cask ghostty`.
- JetBrains Mono NL Regular (the version without ligatures).
- `sq` on your `PATH`. For a [local build](../../../docs/DEVELOPER.md#local-development),
  run `make build` from the repository root and use the `PATH` example below.
- For recordings only, asciinema 3.

## Launch the capture terminal

From the repository root, open an 80-column, 8-row window.

```sh
make -C site screencap-terminal
```

The capture shell inherits your `PATH` and, if set, `SQ_CONFIG`. To use the local build
with your usual sources, run

```sh
PATH="$PWD/dist:$PATH" make -C site screencap-terminal
```

To use a separate configuration directory, set `SQ_CONFIG` too. Use an absolute path
because the shell starts in your home directory.

```sh
PATH="$PWD/dist:$PATH" SQ_CONFIG="$HOME/sq-demo" make -C site screencap-terminal
```

In the new window, check the build and sources. When setting up a new Mac or updating
Ghostty or the font, [check Unicode alignment](#check-unicode-alignment) too.

```sh
command -v sq
sq version
sq ls /
```

Finish any running commands or recordings before closing the capture window. Ghostty
closes it without asking for confirmation and quits the dedicated instance when you
close its last window.

## Choose the window size

Start at **80 columns** so the text stays legible on small screens. Use **112 columns**
when the example needs more room. Set `COLS` and `ROWS` when you launch Ghostty.

```sh
make -C site screencap-terminal COLS=112 ROWS=10
```

Count one row for each line of the command and its output, including column headings.
Between commands, press Return once at the empty prompt and count that `$` as a row.
Leave the final prompt out of the frame. See the
[README screenshot dimensions](#readme-screenshot-dimensions) for examples.

**Leave line wrapping enabled.** If the output wraps, widen the terminal or choose a
narrower example. With wrapping disabled, text can overwrite the last column. For
example, at 80 columns in Ghostty, the final `E` in `UNIQUE` can overwrite the `K` in `FK`.

If the shell reports a different size, resize the window and run `stty size`.
It prints rows first, so a 112-column, 10-row window reports `10 112`.

## Prepare the example

- Use public sample data such as [Sakila](../../../docs/SAKILA.md). Group related sources under handles
  such as `@sakila/pg` and `@sakila/excel`. Use a standalone handle such as `@film_csv` for
  an independent file.
- Run the example first. Check the commands and output against the surrounding text.
  Update any scripts that generate the example in the same PR.
- Break long SLQ queries at pipes. Give each join its own line. Short stages such as
  `order_by(.title, .last_name) | .[9:15]` can share a line.

> [!NOTE]
> A code block's Copy button can include a trailing newline. If the cursor lands on a
> blank line after you paste the command, press Backspace once before pressing Return.
> Otherwise, a blank line appears between the command and its output.

## Take a screenshot

1. Clear the terminal and scrollback (Command-K).
2. Run the example and scroll back one row to hide the final prompt and cursor.
   Check that the first command and the last line of output are both visible.
3. Capture the focused window as a high-resolution PNG. Press Shift-Command-4,
   then Space, then click the window. Keep the title bar, rounded corners, and shadow.
   Preserve transparency so the screenshot works on light and dark backgrounds.
4. Save screenshots for the [`sq` README](../../../README.md) in
   [`site/static/images/repo/`](../../static/images/repo/).
   Write alt text that explains what the example shows.

## Record an asciinema demo

Use the same width, prompt, colors, and sample data. Allow enough rows for the longest
step. The embedded player draws the terminal, so the window frame appears only in stills.

Start the recorder inside the capture window. Its new shell inherits `ZDOTDIR` and
loads the same prompt and syntax highlighting.

With asciinema 3, this command fixes the width at 80 columns, uses the terminal's
current height, and saves a local file in the same format as the existing
[recordings](../../static/casts/).

```sh
asciinema rec --window-size 80x --output-format asciicast-v2 demo.cast
```

Press Ctrl-D to finish, then run `asciinema play demo.cast` to review it.

After reviewing the file, give it a descriptive name and put it in `site/static/casts/`.
Follow the [embedding instructions](../../README.md#asciinema). Check every page that
uses the recording. Adjust the poster frame, visible rows, speed, and idle time limit so
readers can see the command and read the result before the next step.

## Before publishing

- Check the title, prompt, commands, and output for usernames, hostnames, private paths,
  credentials, and other sensitive data. For recordings, inspect the entire `.cast` file,
  including metadata and terminal escape sequences. Clearing the screen leaves earlier
  output in the recording.
- Preview the screenshot at its rendered size on GitHub or in the
  [local site](../../README.md#3-make-changes-and-test-locally). Check both light and
  dark themes. For recordings, check colors, font spacing, and Unicode alignment again
  in the embedded player.

## Reference

### Terminal settings

The [Ghostty configuration](./config.ghostty) uses the Nord theme,
JetBrains Mono NL Regular at 18 pt, 9% extra cell height, and 6 pt of horizontal padding.
Window restoration is disabled so each window opens at the requested size.

With this padding on a 2× Retina display, Ghostty 1.4.0 opens one column wider than
requested. The launcher accounts for this on the main display. Specify the actual
number of columns you want.

The [Zsh startup file](./zsh/.zshrc) sets a cyan `$` prompt and loads
the bundled copy of
[`zsh-syntax-highlighting`](./third_party/zsh-syntax-highlighting/README.vendor.md).
The launcher leaves your Ghostty config file, shell startup files, and command history alone.

The capture shell uses a UTF-8 locale and the usual home directory, user, temporary
directory, and terminal settings. Other envars such as `SQ_LOG` and `NO_COLOR` stay out
of the capture shell. If a source depends on additional envars, set them in the new
window before recording.

### Check Unicode alignment

`sq` uses `go-runewidth` to align table columns and position error carets. Ghostty needs
up-to-date Unicode support to display those columns correctly. A plain heart (`❤`)
occupies one column. Adding the emoji variation selector U+FE0F makes it `❤️`, which
occupies two.

Run this check in the capture window. The Unicode escapes let `printf` produce the
emoji without triggering a
[Zsh redraw bug](https://www.zsh.org/mla/workers/2024/msg00481.html) when you paste the command.

```zsh
printf '%b\n' '|abcd|' '|\u65e5\u672c|' '|\u2764abc|' \
  '|\u2764\uFE0Fab|' '|\u263A\uFE0Fab|' '|1\uFE0F\u20E3ab|'
```

**All six right-hand bars must line up.** If they don't, check the font and update
Ghostty before capturing. See [PR #1974](https://github.com/neilotoole/sq/pull/1974)
for the emoji width tests.

### README screenshot dimensions

| README example                                                          | Columns | Rows |
| ----------------------------------------------------------------------- | ------: | ---: |
| [Text and JSON Lines](../../static/images/repo/splash.png)              |      80 |    8 |
| [Inspect a table](../../static/images/repo/sq_inspect_actor.png)        |     112 |   10 |
| [Join three sources](../../static/images/repo/sq_join_multi_source.png) |      80 |   12 |
| [Compare tables](../../static/images/repo/sq_diff_table_data.png)       |      80 |   10 |

In the example below, the first command and its output take three rows, the empty
prompt takes one, and the verbose command and its output take six. At 112 columns,
the index name and the `UNIQUE` heading both fit.

![Two sq inspect commands show the actor table summary and verbose column details, separated by an empty prompt.](../../static/images/repo/sq_inspect_actor.png)
