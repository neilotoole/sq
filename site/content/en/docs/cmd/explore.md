---
title: "sq explore"
description: "Browse sources, tables and rows in the terminal (early beta)"
group: query
draft: false
images: []
menu:
  docs:
    parent: "cmd"
toc: true
url: /docs/cmd/explore
---

{{< alert icon="🐥" >}}
`sq explore` is in **early beta**. Expect bugs and incomplete features. Keyboard shortcuts,
flags and behavior may change between releases.
[Report a bug](https://github.com/neilotoole/sq/issues/new/choose) or
[share feedback](https://github.com/neilotoole/sq/discussions).
{{< /alert >}}

`sq explore` lets you browse the metadata from [`sq inspect`](/docs/cmd/inspect) in your terminal.
Move the cursor to see details on the right. The `*` marks the active source. Browsing leaves that
setting unchanged.

```shell
$ sq explore
$ sq explore @sakila
$ sq explore @sakila.actor
```

The first command starts on the active source. The second opens the tables and views in
`@sakila`. The third starts on `actor`. Use `.actor` for the active source's table.
For a name containing spaces or dots, quote the table name and pass the whole address as one
shell argument, as in `sq explore '@sales."order details"'`.

## Browse a table

With `actor` selected, the right pane shows its columns, indexes and foreign keys. Press
`enter` to expand the table, move down to `columns` and press `enter` again. Move to a column
to see its type, default value and other details.

Press `r` to query the selected table. The preview uses the same [theme](/docs/config/themes)
as other `sq` output and fetches up to 100 rows by default. Use `--preview-rows` to change
the limit. Press `esc` to return to the table list.

If the data changes while you browse, press `R` to reload the source. For a local file such
as a CSV, this picks up changes to both columns and rows. Press `r` to preview the updated rows.

## Keys

The bottom line shows the keys for the current selection. Press `?` for help.

| Key                         | Action                                                                |
| --------------------------- | --------------------------------------------------------------------- |
| `↓` / `↑` or `j` / `k`      | Move down or up                                                       |
| `g` / `G` or `home` / `end` | Go to the first or last item                                          |
| `→` / `←` or `l` / `h`      | Move between sources, tables and details, or pan across wide output   |
| `tab` / `shift+tab`         | Cycle forward or backward                                             |
| `enter` or `space`          | Open a source or expand or collapse a table or group                  |
| `/`                         | Filter the list as you type. Press `enter` to keep the filter         |
| `esc`                       | Clear a filter or go back. At the source list, quit without selecting |
| `r`                         | Fetch a row preview                                                   |
| `pgup` / `pgdown`           | Scroll details or preview rows by a page                              |
| `R`                         | Reload metadata                                                       |
| `y`                         | Copy the source or table address                                      |
| `q`                         | Quit and print the selection if `-q` was given                        |
| `ctrl+c`                    | Quit without printing a selection                                     |

## Use the selection in a shell command

With `--emit-handle` (`-q`), the browser can use the terminal on stderr and leave stdout for
the selected address. For example, choose a table, then export it to CSV.

```bash
table=$(sq explore -q @sakila) && [ -n "$table" ] && sq "$table" --csv > rows.csv
```

## Without a terminal

`sq explore --no-tui` prints the source overview, like `sq inspect --overview`. This also
happens when stdin or stdout isn't a terminal. With `-q`, the browser can still open if
stdin and stderr are terminals. If the browser doesn't open, `-q` prints only the initial
address.

## Reference

{{< readfile file="explore.help.txt" code="true" lang="text" >}}
