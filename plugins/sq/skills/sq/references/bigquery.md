# BigQuery (`bigquery` driver)

Queries, inspects and writes to [Google BigQuery](https://cloud.google.com/bigquery). Driver type in
`sq driver ls`: **`bigquery`**.

**Canonical docs:** [BigQuery driver](https://sq.io/docs/drivers/bigquery/)

## Beta

The BigQuery driver is **beta**. Queries, joins, `sq inspect`, `sq diff`, every output format,
`--insert` into a BigQuery table, and `sq tbl copy`, `truncate` and `drop` all work. `sq sql` sends
its text to BigQuery as is, DDL and DML included.

## Cost

- BigQuery bills for all the data in the columns that a query reads, and at least 10 MiB per table.
  A `where` or a row range usually doesn't make a query cheaper. Selecting fewer columns does. A
  cross-source join reads the whole BigQuery table.
- By default, BigQuery refuses a query from `sq` that would bill more than 10 GiB, before running
  it. The error names the bytes needed. **Ask the user before you raise the limit:**

  ```shell
  sq '@bq.events | .user_id' --driver.bigquery.max-bytes-billed 107374182400
  sq config set --src @bq driver.bigquery.max-bytes-billed 107374182400
  ```

  `0` sends no limit.
- `sq add`, `sq ping`, `sq inspect` and shell completion are free. So are `--insert` (apart from the
  query that it gets its rows from) and `sq tbl copy` of a table, but not of a view.

## Add a source

Log in with `gcloud auth application-default login`, then use [`sq add`](https://sq.io/docs/cmd/add)
with a project and a dataset:

```shell
sq add 'bigquery://my-project/sakila' --handle @bq
```

- **`billing_project`:** the project that runs and pays for queries, by default the location's own.
  Needed for a dataset in someone else's project:
  `bigquery://bigquery-public-data/usa_names?billing_project=my-project`.
- **`credentials_file`:** the path of a Google credentials file to use instead of the default login.
  There's no fallback if it's missing or its login fails. Write a `+` in the path as `%2B`. `sq add`
  expands a `~` at the start.

Any other parameter is an error. The location has no region.

## Notes

- **Projects and datasets:** the catalog is a project, and the schema is a dataset. For another
  dataset, use `--src.schema` with both, quoting a project that has a hyphen:
  `sq --src.schema '"bigquery-public-data".samples' '.shakespeare | count'`.
- **Wildcard tables:** `sq '@bq."events_*" | where(._TABLE_SUFFIX == "20260102")'`.
- **Generated SQL:** table aliases start with `sq_tbl_`. A result column whose name BigQuery doesn't
  allow, such as `sum(.x)`, is encoded with `ǃ` in the SQL, but not in the results.
- **`sum`** returns a decimal. `_sum` is BigQuery's own function, which returns an `int` for
  `INT64`.
- **Types:** `ARRAY`, `STRUCT` and `JSON` read as JSON text; `INTERVAL`, `GEOGRAPHY` and `RANGE` as
  BigQuery's text; `NUMERIC` and `BIGNUMERIC` as `decimal`; `DATETIME` and `TIMESTAMP` as
  `datetime`, in UTC.
- **`sq inspect`:** `db_version` is empty, as BigQuery has no version. A view's row count is empty
  (`-1` in JSON and YAML). Single-table inspect leaves out the foreign keys that refer to the table;
  inspect the source for those.
- **Shell completion** needs `sq config set shell-completion.timeout 2s`: by default, it gives up
  before BigQuery answers.

## Writes

- **`--insert`** is one load job, so BigQuery writes all of the rows or none. If the error says that
  rows are unconfirmed, check the table before trying again. If the command created the table, the
  table stays.
- **Tables that `--insert` creates** are typed by kind: `text`, `uuid`, `null` and `unknown` as
  `STRING`; `int` `INT64`; `float` `FLOAT64`; `decimal` `BIGNUMERIC`; `bool` `BOOL`; `datetime`
  `DATETIME`; `date` `DATE`; `time` `TIME`; `bytes` `BYTES`.
- **Column names:** in a table that it creates, `sq` replaces a character that BigQuery doesn't
  allow, such as `$` or `(`, with `_`. The column's description keeps the original name.
- **Numbers** that a column can't hold exactly are refused, not rounded.
- **`RANGE`:** `sq` can't insert into a table that has a `RANGE` column.
- BigQuery limits how often one table can change within a few seconds, can't rename a table that has
  a primary key, and doesn't enforce keys.
