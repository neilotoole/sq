# Terminal screenshots and recordings

This guide is for maintainers creating terminal screenshots and recordings for
[sq.io](https://sq.io), repository READMEs, and other project documentation.

The [launcher](./screencap-terminal.sh) opens [Ghostty](https://ghostty.org/) on macOS
with the project's font, colors, prompt, and window size.

## Quick start

**Prefer Standard (80 columns) for screenshots and recordings.** At the same display width,
text in a Wide screenshot appears about 25% smaller, making it harder to read on a phone.
[Compare the two widths](#why-we-prefer-80-columns).

From the repository root, open a **Standard window (80×8)**. For first-time setup,
see [Prerequisites](#prerequisites).

```sh
make -C site screencap-terminal
```

Use **Wide (112 columns)** only when essential output won't fit at 80 columns.
For example, `sq inspect -v` needs a 112×10 window for the actor table.

```sh
make -C site screencap-terminal COLS=WIDE ROWS=10
```

[Adjust `ROWS`](#choose-the-window-size) to fit the example. Both widths default to 8 rows.

> [!IMPORTANT]
> **Rerun the Make target for each capture window.** Only the first window uses the
> capture shell. Command-N, Command-T, and splits can open your usual shell with the
> same colors but a different prompt, `sq` build, or set of sources.

In Ghostty, press Command-K to clear the terminal.

- For a [screenshot](#take-a-screenshot), run the example and scroll back one row to hide
  the final prompt. Press Shift-Command-4, then Space, and click the window.
- For a [recording](#record-an-asciinema-demo), start asciinema before running the example.

## Prerequisites

- macOS with Zsh at `/bin/zsh`.
- Ghostty in `/Applications` or `~/Applications`. To install it with
  [Homebrew](https://formulae.brew.sh/cask/ghostty), run `brew install --cask ghostty`.
- JetBrains Mono NL Regular (the version without ligatures). Download the
  [JetBrains Mono ZIP][jetbrains-mono] and install `fonts/ttf/JetBrainsMonoNL-Regular.ttf`.
- `sq` on your `PATH`. For a [local build](../../../docs/DEVELOPER.md#local-development),
  run `make build` from the repository root and [set `PATH`](#launch-the-capture-terminal).
- For recordings only, [asciinema 3](https://github.com/asciinema/asciinema/releases/latest).
  Install it with `brew install asciinema`.

[jetbrains-mono]: https://github.com/JetBrains/JetBrainsMono/releases/download/v2.304/JetBrainsMono-2.304.zip

## Launch the capture terminal

The capture shell inherits `PATH` and `SQ_CONFIG`. To use the local build with your
usual sources, run this from the repository root.

```sh
PATH="$PWD/dist:$PATH" make -C site screencap-terminal
```

For a separate set of sources, set `SQ_CONFIG` to an absolute path. The shell starts
in your home directory.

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

Finish any commands or recordings before closing the window. Ghostty closes it
without asking for confirmation.

## Choose the window size

If a command is too long, break it across lines and increase `ROWS`. If the output wraps,
try showing fewer columns or choosing a shorter example. Switch to `WIDE` only if you
still need the extra space. Keep line wrapping enabled so text can't overwrite the last column.

`COLS` accepts `STD` or `WIDE` (case-insensitive), or a number such as `96`.
The minimum is 10 columns and 4 rows. Ghostty 1.4.0 needs 11 columns on a 2× Retina
main display with this profile.

For the [three-source join](../../static/images/repo/sq_join_multi_source.png),
keep the standard width and set `ROWS=12`.

```sh
make -C site screencap-terminal COLS=STD ROWS=12
```

For screenshots, count each line of the command and its output, including headings.
Between commands, press Return once and count the empty `$` prompt as one row.
Exclude the final prompt. See the
[README screenshot dimensions](#readme-screenshot-dimensions) for examples.

If the shell reports a different size, resize the window and run `stty size`.
It prints rows first, so a 112-column, 10-row window reports `10 112`.

## Prepare the example

- Use public sample data such as [Sakila](../../../docs/SAKILA.md). Group related sources
  under handles like `@sakila/pg` and `@sakila/excel`. Use a standalone handle like
  `@film_csv` for an independent file.
- Run the example first. Check the commands and output against the surrounding text.
  Update any scripts that generate the example in the same PR.
- Break long SLQ queries at pipes. Give each join its own line. Short stages such as
  `order_by(.title, .last_name) | .[9:15]` can share a line.

> [!NOTE]
> A code block's Copy button can include a trailing newline. If you paste a command and
> the cursor lands on a blank line, press Backspace once before pressing Return.

## Take a screenshot

1. Clear the terminal and scrollback (Command-K).
2. Run the example and scroll back one row to hide the final prompt and cursor.
   Check that the first command and the last line of output are both visible.
3. Press Shift-Command-4, then Space, then click the focused Ghostty window.
   Use the resulting PNG as-is, without cropping or resizing.
4. Save screenshots for the [`sq` README](../../../README.md) in
   [`site/static/images/repo/`](../../static/images/repo/).
   Write alt text that explains what the example shows.

## Record an asciinema demo

Allow enough rows for the longest step. Run this in Ghostty to record at the current
window size in the same format as the [existing recordings](../../static/casts/).

```sh
asciinema rec --output-format asciicast-v2 demo.cast
```

Run the example, press Ctrl-D to finish, then review it with `asciinema play demo.cast`.

Give the file a descriptive name and put it in `site/static/casts/`.
[Embed the recording](../../README.md#asciinema) and check each page that uses it.
Adjust the poster frame, visible rows, and playback speed so readers have time to
read each result.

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

On a 2× Retina main display, the launcher compensates for an extra column in Ghostty 1.4.0.

The [Zsh startup file](./zsh/.zshrc) sets a cyan `$` prompt and loads
the bundled copy of
[`zsh-syntax-highlighting`](./third_party/zsh-syntax-highlighting/README.vendor.md).
The capture shell skips your personal startup files and saves no command history.

The capture shell uses UTF-8 and omits envars such as `SQ_LOG` and `NO_COLOR`.
If a source needs additional envars, set them in the capture window before recording.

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

### Why we prefer 80 columns

Compare `@sakila/pg.actor` on the first line of each screenshot. Both use an 18 pt font
in Ghostty. The page scales the 112-column image down further to fit the same width.
Select either screenshot to see it at full size.

<table>
  <tr>
    <th width="50%">Standard (80 columns)</th>
    <th width="50%">Wide (112 columns)</th>
  </tr>
  <tr>
    <td valign="top">
      <a href="../../static/images/repo/splash.png">
        <img width="420" src="../../static/images/repo/splash.png"
          alt="Standard. The actor query and its text and JSON Lines output fit in 80 columns.">
      </a>
    </td>
    <td valign="top">
      <a href="../../static/images/repo/sq_inspect_actor.png">
        <img width="420" src="../../static/images/repo/sq_inspect_actor.png"
          alt="Wide. The actor table details fit in 112 columns, but the text appears smaller.">
      </a>
    </td>
  </tr>
</table>

The `sq inspect -v` example needs Wide to keep `idx_actor_last_name` under `INDEXES`
and the `UNIQUE` heading on the same line as the other headings.

### README screenshot dimensions

| README example                                                          | Columns | Rows |
| ----------------------------------------------------------------------- | ------: | ---: |
| [Text and JSON Lines](../../static/images/repo/splash.png)              |      80 |    8 |
| [Inspect a table](../../static/images/repo/sq_inspect_actor.png)        |     112 |   10 |
| [Join three sources](../../static/images/repo/sq_join_multi_source.png) |      80 |   12 |
| [Compare tables](../../static/images/repo/sq_diff_table_data.png)       |      80 |   10 |

In the Wide screenshot above, the first command and its output take three rows,
the empty prompt takes one, and the verbose command and its output take six.
