# CSV driver

This driver ingests CSV and TSV files. For how to use it, see the
[CSV docs](https://sq.io/docs/drivers/csv). These notes are for contributors.

## Header row detection

A CSV file doesn't say whether its first row is a header. `driver.DetectHeaderRow` in
[`libsq/driver/ingest.go`](../../libsq/driver/ingest.go) decides, for this driver and the
[XLSX driver](../xlsx). [`ingest.header`](https://sq.io/docs/config/#ingestheader) overrides it. The
user docs are at [Header row](https://sq.io/docs/detect#header-row).

1. **Rules** settle what's clear. It's a header if only the first name is blank, over a column that
   counts up by one, as pandas and R write row numbers, or if the names have consecutive years. It's
   data if every column is text and the first row has a date, email address, URL, null marker or
   number with an exponent.
2. **A model** decides the rest: 100 small decision trees in
   [`libsq/driver/internal/headermodel`](../../libsq/driver/internal/headermodel). It looks at how the
   first row differs from the rows below it. The strongest sign is a value that doesn't fit its column,
   such as `actor_id` above numbers. Others are the length of the values, their share of digits and
   capitals, whether they appear again below, and whether they have words that column names often have.

The hard case is a file where every column is text, as then every value fits its column. See
[#2458](https://github.com/neilotoole/sq/issues/2458) for the background.

### The model

- The model is in `model.json`, which is 52 KB and part of the `sq` binary. It runs in plain Go, and
  takes about half a millisecond per file.
- It was trained on 8,500 CSV files from [Data.gov][datagov], each with its header and without its
  first three rows. It never sees how many rows there are, as that would give the answer away.
- Its 1,000 column name words are English. So that it doesn't need them, it was also trained on copies
  of the files with every word replaced by a made-up one, in Latin, Arabic and Chinese characters.
- [sq-model.md][sq-model] says how to train and test it. If you change `features.go` or `headerEvidence`,
  the model has to be trained again.

### How well it works

[sq-bench][sq-bench] compared it with the rule that `sq` used up to v0.61.0, on 2,471 CSV files from
GitHub that nothing had been trained or tuned on. Each was tested as it is and without its first three
rows.

| Files cut to | Errors, v0.61.0 | Errors, model |
| ------------ | --------------- | ------------- |
| 2 rows       | 418             | 167           |
| 3 rows       | 377             | 118           |
| 6 rows       | 347             | 99            |
| Whole        | 337             | 75            |

- An AI read the 389 files that decide this. Those where both agree weren't read, so mistakes that they
  share are missing from the table. With an estimate for those, the model makes about 60% fewer errors.
- On whole files, the missed headers went from 147 to 38, and data read as a header from 190 to 37.
- With every word replaced by a made-up one, the errors on whole files went from 339 to 83 in Latin
  letters, from 342 to 101 in Arabic letters, and from 375 to 127 in Chinese characters.

We also ran both on the CSV files in [fivethirtyeight/data][fte] and [Rdatasets][rdatasets], on up to
256 rows of each file, with its header and then without it. Few public files are all text, so the last
row of this table drops the typed columns of the others to get a larger sample.

| Files                              | Count | Header missed: v0.61.0, model | Data read as a header: v0.61.0, model |
| ---------------------------------- | ----- | ----------------------------- | ------------------------------------- |
| All                                | 4,170 | 20, 5                         | 22, 11                                |
| Every column is text               | 38    | 11, 2                         | 14, 6                                 |
| All files, using only text columns | 2,873 | 51, 43                        | 361, 57                               |

It's most often wrong if every column is text and there are only a few rows. For example, it takes
`fruit` above `apple` for data, and so it does with many tables of two or three rows in Chinese or
Japanese. XLSX files use the same code, but they haven't been measured.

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
[sq-bench]: https://github.com/drluckyspin/sq-bench
[sq-model]: https://github.com/drluckyspin/sq-bench/blob/4c8465c37e4ca5bf1209137a68d3d215d09dfd53/experiments/sq-model.md
[fte]: https://github.com/fivethirtyeight/data
[rdatasets]: https://github.com/vincentarelbundock/Rdatasets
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
