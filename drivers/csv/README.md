# CSV driver

This driver ingests CSV and TSV files. For how to use it, see the
[CSV docs](https://sq.io/docs/drivers/csv). These notes are for contributors.

## Header row detection

A CSV file doesn't say whether its first row is a header. `driver.DetectHeaderRow` in
[`libsq/driver/ingest.go`](../../libsq/driver/ingest.go) decides, for this driver and the
[XLSX driver](../xlsx). [`ingest.header`](https://sq.io/docs/config/#ingestheader) overrides it. The
user docs are at [Header row](https://sq.io/docs/detect#header-row).

1. **Rules** settle what's clear. It's a header if only the first name is blank, over a column that
   counts up by one from 0 or 1 in at least two rows, as pandas and R write row numbers, if the
   names have three or more consecutive years, or if two or more of them end in `%`, over numbers
   that don't, or are dates, times or months over numbers. It's also a header if its only numbers
   are three or more that go up by the same step, such as 1, 2, 3, and another name is over a column
   of a different kind. It's data if every column is text and the first row has a date, email
   address, URL, null marker or number with an exponent, even if it also has consecutive years. It's
   also data if it has a null marker and no other value in it is of a different kind from those
   below it. The null markers are `NULL`, `null`, `N/A`, `n/a` and `\N`. `Null` isn't one, as
   `DESCRIBE` in MySQL has a column with that name.
2. **A model** decides the rest: 400 small decision trees in
   [`internal/headerdetect`](../../internal/headerdetect). It looks at how the
   first row differs from the rows below it. The strongest sign is a value that doesn't fit its column,
   such as `actor_id` above numbers. Others are the length of the values, their share of digits and
   capitals, whether they appear again below, and whether they have words that column names often have.

The hard case is a file where every column is text, as then every value fits its column. See
[#2458](https://github.com/neilotoole/sq/issues/2458) for the background.

### The model

- The model is in `model.json`, which is 184 KB and part of the `sq` binary. It runs in plain Go.
  Loading it takes about 1 ms, and a sample of 256 rows by 12 columns then takes about a third of a
  millisecond.
- It was trained on 7,514 CSV files from [Data.gov][datagov], each with its header and without its
  first three rows. It never sees how many rows there are, as that would give the answer away.
- Its 1,000 column name words are English. So that it doesn't need them, it was also trained on copies
  of the files with every word replaced by a made-up one, in Latin, Arabic and Chinese characters.
- It looks at no more than 40 columns. In a wider table, it picks those where a name is above a
  number first, and then those that aren't blank.
- [How the header model works](../../tools/ml/ARCHITECTURE.md) explains it step by step, without
  assuming that you know machine learning.
- [`tools/ml`](../../tools/ml/README.md) trains and tests it. If you change `features.go` or
  `headerEvidence`, the model has to be trained again.

### How well it works

These are errors on 2,500 CSV files from GitHub ([GitTables][gittables]) that the model wasn't
trained on, against the rule that `sq` used up to v0.61.0. Each file was tested as it is and without
its first three rows, where it has enough rows.

| Files cut to | Errors, v0.61.0 | Errors, model |
| ------------ | --------------- | ------------- |
| 2 rows       | 418             | 104           |
| 3 rows       | 377             | 104           |
| 6 rows       | 347             | 77            |
| Whole        | 337             | 70            |

- An AI labeled which of these files have a header. It didn't read those where the rule and the
  first version of the model agreed, so mistakes that they share are missing from the table, and the
  real difference is smaller.
- With every word replaced by a made-up one, the errors on whole files went from 339 to 75 in Latin
  letters, from 342 to 101 in Arabic letters, and from 375 to 120 in Chinese characters.
- The [CSV files of WikiDBs-10k](https://zenodo.org/records/8227452), 42,472 of them, have 27 errors
  on whole files, where the rule had 1,097.

#### Files where every column is text

These are the hard case. Keeping only the text columns of the same GitTables files, on up to 256
rows:

| Errors, by rows of data | Headers missed: v0.61.0, model | Data read as a header: v0.61.0, model |
| ----------------------- | ------------------------------ | ------------------------------------- |
| 1                       | 167, 126 of 1,945              | 838, 208 of 2,859                     |
| 10                      | 163, 111 of 1,595              | 647, 136 of 2,467                     |
| Up to 255               | 227, 154 of 1,967              | 576, 109 of 2,895                     |

The model knows English words, so the mix changes for other words. With every word replaced by a
made-up one, on only the text columns of the Wiki files:

| Errors, by rows of data | Headers missed: v0.61.0, model | Data read as a header: v0.61.0, model |
| ----------------------- | ------------------------------ | ------------------------------------- |
| 1                       | 33, 408 of 42,472              | 2,925, 278 of 42,472                  |
| 10                      | 169, 26 of 34,690              | 776, 61 of 34,690                     |
| Up to 255               | 826, 56 of 42,472              | 705, 25 of 42,472                     |

So with a single row of data, if the names aren't English words, the model misses more headers than
the rule did, and takes far less data for a header. A missed header keeps every row, and the opposite
mistake loses one.

A header can be missed even in a long file, if its names look like any other value to the model, such
as `Vorname,Stadt,Beruf` or `fruit,hue`.

#### The threshold

The model gives a score, and a score of 0.5 or more means a header. On the GitTables files, 0.35
misses fewer headers, but takes more data for a header than it saves headers: on whole files it
finds 5 more headers and costs 8 more files their first row, and on only their text columns it finds
9 and costs 34. 0.65 makes about as many errors on whole files, but misses more headers: 8 more on
whole files, and 58 instead of 3 on the Wiki files with made-up Chinese words. The threshold wasn't
tuned on any of these files.

### Research

[Improving Data Preparation for CSV Files with LLMs][paper] (van Renen, Rengert, Edmondson and Kipf,
QDB workshop at VLDB 2026) measures this problem. Section 2 covers header detection. The authors took
7,943 CSV files from Data.gov and 42,472 from Wiki data, and ran each detector on every file with its
header and again with its first three rows removed.

| Dataset  | Detector           | Data read as a header | Header missed |
| -------- | ------------------ | --------------------- | ------------- |
| Data.gov | DuckDB             | 9.34%                 | 0.31%         |
| Data.gov | Python csv.Sniffer | 5.28%                 | 5.40%         |
| Data.gov | The authors'       | 0.45%                 | 0.50%         |
| Wiki     | DuckDB             | 40.50%                | 0.00%         |
| Wiki     | Python csv.Sniffer | 2.21%                 | 9.95%         |
| Wiki     | The authors'       | 0.25%                 | 0.02%         |

- DuckDB assumes a header if every column is text. The authors give that as the cause of its high
  rate of data read as a header.
- Their detector tries simple checks first. If only some first-row values are blank, or a value is
  very long (they suggest 100 characters), or the row largely overlaps the rows below, it's data.
  Together with a type check, these settle many files. The blank, length and overlap checks didn't
  reject a single real header.
- For the text-only files that remain, they compare text embeddings and then ask an LLM. They
  conclude that checks on syntax alone aren't enough for those files.
- Half of the test files had no header, by design. That isn't the mix found in practice, so the rates
  don't say how often a detector is wrong on real files.

### What other tools do

This is how each tool treats a file where every column is text, as of December 2026. For ClickHouse,
that's when it infers the schema: given column names, it looks for them in the first row.

| Tool                  | First row is                      | Reference                                       |
| --------------------- | --------------------------------- | ----------------------------------------------- |
| DuckDB                | A header                          | [docs][duckdb-docs], [source][duckdb-src]       |
| R `data.table::fread` | A header                          | [docs][fread-docs], [source][fread-src]         |
| pandas                | A header (it doesn't detect)      | [docs][pandas]                                  |
| BigQuery              | Data                              | [docs][bigquery]                                |
| AWS Glue              | Data                              | [docs][glue]                                    |
| ClickHouse            | Data                              | [source][clickhouse]                            |
| Python `csv.Sniffer`  | A guess, from the values' lengths | [docs][sniffer-docs], [source][sniffer-src]     |
| CleverCSV             | As `csv.Sniffer`                  | [docs][clevercsv-docs], [source][clevercsv-src] |

[datagov]: https://data.gov
[gittables]: https://gittables.github.io
[paper]: https://www.vldb.org/2026/Workshops/VLDB-Workshops-2026/QDB/QDB26_5.pdf
[duckdb-docs]: https://duckdb.org/docs/2.0/data/csv/auto_detection.html
[duckdb-src]: https://github.com/duckdb/duckdb/blob/main/src/execution/operator/csv_scanner/sniffer/header_detection.cpp
[fread-docs]: https://search.r-project.org/CRAN/refmans/data.table/html/fread.html
[fread-src]: https://github.com/Rdatatable/data.table/blob/master/src/fread.c
[pandas]: https://pandas.pydata.org/docs/reference/api/pandas.read_csv.html
[bigquery]: https://cloud.google.com/bigquery/docs/schema-detect
[glue]: https://docs.aws.amazon.com/glue/latest/dg/add-classifier.html
[clickhouse]: https://github.com/ClickHouse/ClickHouse/blob/master/src/Processors/Formats/RowInputFormatWithNamesAndTypes.cpp
[sniffer-docs]: https://docs.python.org/3/library/csv.html#csv.Sniffer
[sniffer-src]: https://github.com/python/cpython/blob/main/Lib/csv.py
[clevercsv-docs]: https://clevercsv.readthedocs.io/
[clevercsv-src]: https://github.com/alan-turing-institute/CleverCSV/blob/master/clevercsv/detect.py
