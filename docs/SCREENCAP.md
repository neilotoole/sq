# Terminal screenshots and recordings

Start at **80 columns** so the text stays legible on small screens. Use **112 columns**
when the example needs more room, as in the [README](../README.md) screenshot of
`sq inspect -v`. Adjust the height to fit the command and its output.

**Leave line wrapping enabled.** If the output wraps, widen the terminal or choose a
narrower example. With wrapping disabled, text can overwrite the last column. For
example, at 80 columns in Ghostty, the final `E` in `UNIQUE` can overwrite the `K` in `FK`.

## Choose the window size

Count one row for each line of the command and its output, including column headings.
Between commands, press Enter once at the empty prompt and count that `$` as a row.
Leave the final prompt out of the frame.

| README example                                                            | Columns | Rows |
| ------------------------------------------------------------------------- | ------: | ---: |
| [Text and JSON Lines](../site/static/images/repo/splash.png)              |      80 |    8 |
| [Inspect a table](../site/static/images/repo/sq_inspect_actor.png)        |     112 |   10 |
| [Join three sources](../site/static/images/repo/sq_join_multi_source.png) |      80 |   12 |
| [Compare tables](../site/static/images/repo/sq_diff_table_data.png)       |      80 |   10 |

In the example below, the first command and its output take three rows, the empty
prompt takes one, and the verbose command and its output take six. At 112 columns,
the index name and the `UNIQUE` heading both fit.

![Two sq inspect commands show the actor table summary and verbose column details, separated by an empty prompt.](../site/static/images/repo/sq_inspect_actor.png)

## Set up the terminal

The README screenshots use [Ghostty](https://ghostty.org/) on macOS with the Nord theme
and JetBrains Mono NL Regular at 18 pt. If you use another terminal, match these settings.
Whichever terminal you use, [check Unicode alignment](#check-unicode-alignment) before
you capture anything.

### Launch Ghostty on macOS

Install Ghostty in `/Applications` or `~/Applications` and install JetBrains Mono NL
(the version without ligatures). From the repo root, choose the command for your example.

```sh
make -C site screencap-terminal                   # Text and JSON Lines, 80 × 8
make -C site screencap-terminal COLS=112 ROWS=10  # Inspect a table
make -C site screencap-terminal ROWS=12           # Join three sources
make -C site screencap-terminal ROWS=10           # Compare tables
```

The [launcher](../site/scripts/screencap/screencap-terminal.sh) opens a new Ghostty window.
The [capture settings](../site/scripts/screencap/config.ghostty) disable window restoration
so a previous window's size won't override the size you request. The launcher starts Zsh
with a [dedicated startup file](../site/scripts/screencap/zsh/.zshrc), a cyan `$` prompt,
and a bundled copy of
[`zsh-syntax-highlighting`](../site/scripts/screencap/third_party/zsh-syntax-highlighting/README.vendor.md).
It leaves your Ghostty config file, shell startup files, and command history alone.
You run the commands and [take the screenshot](#take-a-screenshot) yourself.

Finish any running commands or recordings before closing the capture window. Ghostty
closes it without asking for confirmation and quits the dedicated instance when you
close its last window.

Specify the actual number of columns you want. With 6 pt of horizontal padding on a 2×
Retina display, Ghostty 1.4.0 opens one column wider than requested. The launcher accounts
for this on the main display. If the shell reports a different size, resize the window
and check it with `tput cols` and `tput lines`.

### Choose the build and sources

The capture shell inherits your `PATH` and, if set, `SQ_CONFIG`. Use an absolute path for
`SQ_CONFIG` because the shell starts in your home directory. The launcher assumes you
already have the binary and sample sources you want to use.

To capture a [local build](./DEVELOPER.md#local-development), run these commands
from the repo root. The change to `PATH` applies only to this invocation.

```sh
make build
PATH="$PWD/dist:$PATH" make -C site screencap-terminal
```

To use a separate configuration directory, pass it when launching the window.
For example, if you keep the Sakila sources in `~/sq-demo`, run

```sh
SQ_CONFIG="$HOME/sq-demo" make -C site screencap-terminal ROWS=12
```

The launcher starts a clean shell with a UTF-8 locale and the usual home directory,
user, temporary directory, and terminal settings. Other envars such as `SQ_LOG` and
`NO_COLOR` stay out of the capture shell. If a source depends on additional envars,
set them in the new window before recording.

In the new window, verify the binary and source handles before clearing the screen.

```sh
command -v sq
sq version
sq ls /
```

### Check Unicode alignment

Use a terminal with up-to-date Unicode support. `sq` uses `go-runewidth` to align table
columns and position error carets. A plain heart (`❤`) occupies one column.
Adding the emoji variation selector U+FE0F makes it `❤️`, which
occupies two. Some terminals draw both in one column, shifting everything that follows.

Run this check in Zsh with the terminal and font you plan to use. The Unicode escapes
let `printf` produce the emoji without triggering a
[Zsh redraw bug](https://www.zsh.org/mla/workers/2024/msg00481.html) when you paste the command.

```zsh
printf '%b\n' '|abcd|' '|\u65e5\u672c|' '|\u2764abc|' \
  '|\u2764\uFE0Fab|' '|\u263A\uFE0Fab|' '|1\uFE0F\u20E3ab|'
```

**All six right-hand bars must line up.** If they don't, update the terminal or switch to
one that passes before you capture anything. iTerm2 and Ghostty passed these emoji width
checks in [PR #1974](https://github.com/neilotoole/sq/pull/1974).

## Prepare the example

- Use public sample data such as [Sakila](./SAKILA.md). Group related sources under handles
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

1. Clear the terminal and scrollback (Command-K in Ghostty on macOS).
2. Run the example and scroll back one row to hide the final prompt and cursor.
   Check that the first command and the last line of output are both visible.
3. Capture the focused window as a high-resolution PNG. On macOS, press Shift-Command-4,
   then Space, then click the window. Keep the title bar, rounded corners, and shadow.
   Preserve transparency so the screenshot works on light and dark backgrounds.
4. Save README screenshots in [`site/static/images/repo/`](../site/static/images/repo/).
   Write alt text that explains what the example shows.

## Record an asciinema demo

Use the same width, prompt, colors, and sample data. Allow enough rows for the longest
step. The embedded player draws the terminal, so the window frame appears only in stills.

Start the recorder inside the capture window. Its new shell inherits `ZDOTDIR` and
loads the same prompt and syntax highlighting.

With asciinema 3, this command fixes the width at 80 columns, uses the terminal's
current height, and saves a local file in the same format as the existing
[recordings](../site/static/casts/).

```sh
asciinema rec --window-size 80x --output-format asciicast-v2 demo.cast
```

Press Ctrl-D to finish, then run `asciinema play demo.cast` to review it.

After reviewing the file, give it a descriptive name and put it in `site/static/casts/`.
Follow the [embedding instructions](../site/README.md#asciinema). Check every page that
uses the recording. Adjust the poster frame, visible rows, speed, and idle time limit so
readers can see the command and read the result before the next step.

## Before submitting

- Check the title, prompt, commands, and output for usernames, hostnames, private paths,
  credentials, and other sensitive data. For recordings, inspect the entire `.cast` file,
  including metadata and terminal escape sequences. Clearing the screen leaves earlier
  output in the recording.
- Preview the screenshot at its rendered size on GitHub or in the
  [local site](../site/README.md#3-make-changes-and-test-locally). Check both light and
  dark themes. For recordings, check colors, font spacing, and Unicode alignment again
  in the embedded player.
