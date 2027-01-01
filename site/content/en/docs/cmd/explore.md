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

![sq explore with the actor table selected and expanded: the list of tables on the left, and on the right its type, row count, columns, index and foreign key](/images/sq_explore.png)

```shell
# Start on the active source
$ sq explore

# Open the tables and views in @sakila
$ sq explore @sakila

# Start on the actor table
$ sq explore @sakila.actor
```

For a table in the active source, you can leave off the handle, as in `.actor`. If a name contains
spaces or dots, double-quote the table name and put single quotes around the whole argument, as in
`sq explore '@sales."order details"'`.

`sq explore` needs an interactive terminal. In scripts, use [`sq inspect`](/docs/cmd/inspect)
instead.

## Browse a table

With `actor` selected, the right pane shows its columns, indexes and foreign keys. Press
`enter` to expand the table, move down to `columns` and press `enter` again. Move to a column
to see its type, default value and other details.

If the database reports no type for a column, the list shows the kind `sq` inferred, such as
`int (inferred)`, when available. Select a view to see its SQL definition below the columns
if the database provides it. Press `→` to focus the details pane and scroll with `↑` and `↓`.

## Find a table

Press `/` in the table list and type part of a name. The list narrows as you type. Press `enter`
to keep the filter while you browse, or `esc` to clear it. The same works in the list of sources.

## Preview rows

Press `r` to query the selected table. The preview uses the same [theme](/docs/config/themes)
as other `sq` output and fetches up to 100 rows by default. Use `--preview-rows` to change
the limit. If the preview reaches that limit, there may be more rows in the table.

You can freeze columns so that they stay visible while you scroll. For example, to keep the film ID
and title visible:

1. Open `sq explore @sakila.film` and press `r`.
2. Press `2` to freeze the first two columns.
3. Use `←` and `→` to pan one column at a time.

![sq explore previewing the film table with two columns frozen: film_id and title stay in place to the left of a vertical line, with rental_rate scrolled into view on the right](/images/sq_explore_preview.png)

Press `0` to unfreeze the columns, or `esc` to return to the table list. The line below the rows
shows the visible row range, the range of scrolling columns and how many columns are frozen.

The preview always leaves room for at least one scrolling column. If you narrow the terminal,
it may shorten long values or temporarily freeze fewer columns.

To read a full value, move the cursor to its cell and press `enter`. Use the arrow keys or `pgup`
and `pgdown` to scroll. Press `enter` again to return to the cell.

Press `t` to cycle through compact type hints (`#` for integers, `s` for text), plain names and no
hints.

If the data changes while you browse, press `R` to reload the source. For a local file such
as a CSV, this picks up changes to both columns and rows. Press `r` to preview the updated rows.

### Find and sort

Search and sorting apply only to the fetched rows. Neither runs another query.

Press `/` and type or paste part of a value. You can start while rows are still loading. The search
ignores case, and checks both the displayed text and the full value, including text beyond the
preview's edge.

- Press `enter` to keep the search, then `n` or `N` to visit the next or previous match.
- Press `esc` to clear the search.

Once the preview finishes loading, move to a column and press `a` to sort in ascending
order or `d` for descending order. Press `u` to restore the original row order.

### Copy data

Press `c`, then choose `v` for the selected value, `r` for its row or `c` for the column.
Press `c` for CSV or `t` for TSV. For a single value you can also press `enter` to copy
plain text. Press `esc` to cancel.

For example, `c` `r` `t` copies the row as TSV. You can copy a cell or row as soon as it
appears. To copy a column, wait for the preview to finish loading, then choose CSV or TSV.
The column includes all fetched rows in the current sort order.

The clipboard gets full values, without headers:

- In CSV and TSV, a null is `NULL`, an empty string is `""` and the text `NULL` is `"NULL"`.
- Binary values are in base64.
- A timestamp whose UTC offset includes seconds is in UTC, to preserve the exact instant. The
  inspector shows it in UTC too.

## Follow foreign keys

Press `f` to open the selected table's foreign keys. If the selected column references
another table, the cursor starts on that key. If the table filter hides the key, press
`esc` to clear the filter and try `f` again.

Move with `↑` and `↓` to see which columns each key connects. An outgoing key (`↗`)
points to a table this one references. An incoming key (`↙`) leads to a table that
references this one.

Press `enter` to jump to the related column. For a composite key or when the driver doesn't
identify a single column, the browser selects the table. You can follow keys within the
current schema, including links to tables in collapsed groups.

For example, open `sq explore @sakila.address`, press `f`, select `↗ city` and press `enter`
to visit `city.city_id`. From there, press `f` and follow `↗ country`. Press `b` once to
return to the key on `city` and again to return to the key on `address`. Each jump saves
your selection, filter, expanded groups and scroll position. Changing sources or reloading
metadata with `R` clears this history.

## Browse table groups

When 10 or more tables or views share a prefix followed by a number or date, `sq explore`
groups them in the table list. The prefix must contain at least one letter and end in `_` or
`-`. For example, `inventory_00000` through `inventory_02399` appear as `inventory_* (2,400)`.
Monthly tables such as `events_2025_1` and `events_2025_12` can share a group, as can daily
tables such as `sales_20250101`. Names such as `2025_01` stay separate.

![sq explore with a group of 2,400 inventory tables selected: the group takes one line in the table list, and its size and the first and last table names are on the right](/images/sq_explore_groups.png)

Select a group to see its size and the first and last names. Press `enter` or `space` to expand or
collapse it. From any member in the list, press `esc` to collapse the group and return to its
heading. Select a table to see its details or preview its rows. If the selected group disappears
when you refresh with `R`, use `↑` or `↓` to select a table.

Press `/` to search individual tables, including those in collapsed groups. Matches appear
in the original order from the source. Press `esc` to clear the filter and show the selected
table in its group. You can also go straight to a table with `sq explore @demo.inventory_02385`,
which opens its group automatically.

## Terminal size and slow sources

The browser needs at least **60 columns and 12 rows**. We recommend 80 columns or more so you
can see more of each row. If the terminal gets too small, resize it to resume browsing with
your selection, filters and row preview intact. You can still press `q` to quit.

If a request takes more than two seconds, a spinner above the keys shows what's loading and
how long you've been waiting. You can keep browsing while metadata loads. Press `esc` to leave
a row preview and cancel its query, or `ctrl+c` to quit.

Use [`progress.delay`](/docs/config/#progressdelay) to change the delay or `--no-progress` to
hide the spinner.

## Keys

The bottom line shows the keys for the current selection. Press `?` for help. At the source
list, press `esc` with no filter to quit.

| Key                             | Action                                                                |
| ------------------------------- | --------------------------------------------------------------------- |
| `↓` / `↑` or `j` / `k`          | Move down or up                                                       |
| `g` / `G` or `home` / `end`     | Go to the first or last item                                          |
| `→` / `←` or `l` / `h`          | Move between sources, tables and details, or pan across wide output   |
| `tab` / `shift+tab`             | Cycle forward or backward                                             |
| `enter` or `space`              | Open a source or expand or collapse a table or group                  |
| `f`                             | Show the selected table's foreign keys                                |
| `enter` on a foreign key        | Follow the key to the related column or table                         |
| `b`                             | Return to the previous foreign key                                    |
| `/`                             | Filter the list as you type. Press `enter` to keep the filter         |
| `esc`                           | Clear a filter, collapse a group or go back. At the source list, quit |
| `r`                             | Fetch a row preview                                                   |
| `1` to `9`, `0`                 | Freeze the first N preview columns, or unfreeze them with `0`         |
| `enter` or `space` in a preview | Inspect the selected cell or return to the rows                       |
| `t`                             | Cycle through column type hints                                       |
| `/` in a preview, `n` / `N`     | Find a value, then move to the next or previous match                 |
| `a` / `d`, `u`                  | Sort preview rows ascending or descending, or restore fetch order     |
| `c`                             | Copy a cell, row or column                                            |
| `pgup` / `pgdown`               | Scroll details or preview rows by a page                              |
| `R`                             | Reload metadata                                                       |
| `q`                             | Quit                                                                  |
| `ctrl+c`                        | Quit, even while typing a filter or search                            |

## Reference

{{< readfile file="explore.help.txt" code="true" lang="text" >}}
