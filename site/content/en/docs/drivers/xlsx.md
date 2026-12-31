---
title: "XLSX (Excel)"
description: "XLSX (Excel)"
draft: false
images: []
weight: 4060
toc: true
url: /docs/drivers/xlsx
---

The `sq` Excel driver implements connectivity
for Microsoft [XLSX](https://www.microsoft.com/en-us/microsoft-365/excel)
files and [variants](#supported-file-formats).

{{< alert icon="👉" >}}
Excel is a [document source](/docs/source#document-source) and thus its data
is [ingested](/docs/source#ingest) and [cached](/docs/source#cache).

Note also that an Excel source is read-only; you can't [insert](/docs/output#insert)
values into the source.
{{< /alert >}}

## Supported file formats

The driver supports `.xlsx`, `.xlam`, `.xlsm`, `.xltm` and `.xltx`. Note that even
if the file format is, say, `.xlam`, the driver type is still `xlsx`. The driver
does not support the older `.xls` and `.xlsb` formats.

## Add source

When adding an XLSX source via [`sq add`](/docs/cmd/add), the location string is simply the filepath.
For example:

```shell
$ sq add ./sakila.xlsx --handle @sakila/xlsx
@sakila/xlsx  xlsx  sakila.xlsx
```

You can also pass an absolute filepath (and, in fact, any relative path is expanded to
an absolute path when saved to `sq`'s config).

{{< alert icon="👉" >}}
The `sq add` command accepts a `--driver=TYPE` flag, e.g. `--driver=xlsx`. However,
in practice this flag can be omitted, because sq can [detect](/docs/source/detect/#driver-type)
the driver type. {{< /alert >}}

## Worksheets

When an XLSX source is added, `sq` treats each sheet as a separate database table.
Thus a sheet named `actor` can be queried as `@sakila/xlsx.actor`.

Empty sheets are ignored, and can't be queried.

## Header row

Excel sheets will often have a header row containing column names. If the sheet
doesn't have a header row, by default `sq` will name the columns `A`, `B`, `C`, etc.
(Note that the column naming behavior is [configurable](/docs/config/#ingestcolumnrename).)

Generally, `sq` will automatically [detect](/docs/source/detect), for each sheet,
whether or not the first row is a header row. If the header row detection
is having difficulty with your workbook, you can explicitly specify that a
header row is present (or not) via [`--ingest.header`](/docs/config/#ingestheader).

```shell
# Explicitly specify that a header row exists (in each sheet)
$ sq add --ingest.header ./sakila.xlsx

# Explicitly specify no header row
$ sq add --ingest.header=false ./sakila-no-header.xlsx
```

{{< alert icon="👉" >}}
A downside to `--ingest.header` is that the option applies on a per-source basis, not per-sheet.
That is to say: when using `--ingest.header`, every sheet in the workbook
should have a header, or none of the sheets should have a header.
{{< /alert >}}

### Duplicate columns

If the header row has duplicate column names, the later columns are renamed.
For example, these columns:

```text
actor_id, first_name, actor_id
```

become:

```text
actor_id, first_name, actor_id_1
```

The renaming behavior is configurable via [`ingest.column.rename`](/docs/config#ingestcolumnrename).

## Column kind

`sq` detects the [kind](/docs/source/detect/#column-kind) of data in each column of an Excel workbook, such
as `int`, `float` or `text`. For example, an Excel date becomes a date in the backing DB, and an
Excel number becomes an int or a float.

`sq` reads the value of a number or date cell, regardless of how Excel displays it. For
example, if a cell holds `0.125` and its number format is a percentage, Excel displays `13%`,
but `sq` reads `0.125`. Likewise, if Excel displays only the month and year of a date, `sq` reads
the day too. However, if the cell's number format shows only a date, `sq` doesn't read the time, and
if it shows only a time, `sq` doesn't read the date. If a header cell is a number or date, the
column name is the text that Excel displays.
