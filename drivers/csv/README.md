# CSV driver

This driver ingests CSV and TSV files. For how to use it, see the
[CSV docs](https://sq.io/docs/drivers/csv). These notes are for contributors.

## Header row detection

A CSV file doesn't say whether its first row is a header. The rule `sq` uses is
`driver.DetectHeaderRow` in [`libsq/driver/ingest.go`](../../libsq/driver/ingest.go), which the
[XLSX driver](../xlsx) shares. It compares the first row with the rows below it: a value that
doesn't fit its column, such as `actor_id` above numbers, marks a header.
[`ingest.header`](https://sq.io/docs/config/#ingestheader) overrides it. The user docs are at
[Header row](https://sq.io/docs/detect#header-row).

The hard case is a file where every column is text. Any value fits a text column, so comparing types
tells you nothing. `sq` then assumes a header, unless a value in the first row looks like data: it's
blank, a null marker, longer than 100 characters, repeated in its column, or a number, date, email
address, URL or similar. See `isTextHeader`, and
[#2458](https://github.com/neilotoole/sq/issues/2458) for the background.

### How well it works

We ran the rule on the CSV files in [fivethirtyeight/data][fte] and [Rdatasets][rdatasets] in December
2026, on up to 256 rows of each file, with its header and then without it.

| Files                              | Count | Header missed | Data read as a header |
| ---------------------------------- | ----- | ------------- | --------------------- |
| Every column is text               | 34    | 11            | 12                    |
| All files, using only text columns | 2,534 | 50 (2%)       | 349 (14%)             |

- Before this rule, `sq` missed the header of every all-text file, and never read data as a header.
- Few public files are all text, so the second row drops the typed columns of the others to get a
  larger sample. `sq` detects the headers of most of those files by type.
- Most of the 11 missed headers have blank cells, as in survey exports with a two-row header. The
  others have a year as a column name.
- Requiring repeated values in two columns, not one, found 22 more headers but hid a row in 265 more
  headerless files. That was measured on an earlier version of the rule.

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
