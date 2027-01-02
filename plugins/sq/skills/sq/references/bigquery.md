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

  With `0`, `sq` sends no limit, but the project's own default limit still applies, if it has one.
- `sq add`, `sq ping`, `sq inspect` and shell completion are free. So is `--insert`, apart from the
  query that it gets its rows from, and so is `sq tbl copy` of a regular table. Copying a view, an
  external table or a snapshot runs a query.
- A canceled query can still be billed.

## Add a source

Log in with `gcloud auth application-default login`, then use [`sq add`](https://sq.io/docs/cmd/add)
with a project and a dataset. If the envar `GOOGLE_APPLICATION_CREDENTIALS` names a credentials
file, `sq` uses that file instead of this login.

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
  dataset of the source's project, use `--src.schema samples`. For one in another project, name
  both, quoting a project that has a hyphen:
  `sq --src.schema '"bigquery-public-data".samples' '.shakespeare | count'`.
- **Datasets in `sq sql`:** for reads and writes alike, a dataset without a project is in the
  source's project, not in the billing project. If the two differ, the query of a `CREATE VIEW` must
  name the project of each table.
- **Wildcard tables:** `sq '@bq."events_*" | where(._TABLE_SUFFIX == "20260102")'`.
- **Generated SQL:** table aliases start with `sq_tbl_`. A result column whose name BigQuery doesn't
  allow, such as `sum(.x)`, is encoded with `ǃ` in the SQL, but not in the results.
- **`sum`** returns a decimal. `_sum` is BigQuery's own function, which returns an `int` for
  `INT64`.
- **Types:** `ARRAY`, `STRUCT` and `JSON` read as JSON text; `INTERVAL`, `GEOGRAPHY` and `RANGE` as
  BigQuery's text; `NUMERIC` and `BIGNUMERIC` as `decimal`; `DATETIME` and `TIMESTAMP` as
  `datetime`, in UTC.
- **`sq inspect`:** `db_version` is empty, as BigQuery has no version. A view's row count is empty
  (`null` in JSON and YAML). Single-table inspect leaves out the foreign keys that refer to the table;
  inspect the source for those.
- **Shell completion** needs `sq config set shell-completion.timeout 2s`: by default, it gives up
  before BigQuery answers.

## Writes

- **`--insert`** is one load job, so BigQuery writes all of the rows or none. If the error says
  `0 rows written` and doesn't mention an unconfirmed batch, nothing was written, and the command can
  be run again. If it mentions an unconfirmed batch, check the table first, or the rows could be
  inserted twice. If the command created the table, the table stays.
- **Tables that `--insert` creates** are typed by kind: `text`, `uuid`, `null` and `unknown` as
  `STRING`; `int` `INT64`; `float` `FLOAT64`; `decimal` `BIGNUMERIC`; `bool` `BOOL`; `datetime`
  `DATETIME`; `date` `DATE`; `time` `TIME`; `bytes` `BYTES`.
- **Column names:** in a table that it creates, `sq` replaces a character that BigQuery doesn't
  allow, such as `$` or `(`, with `_`. The column's description keeps the original name.
- **Date-times:** a `DATETIME`, which `sq` creates for a `datetime` column, gets the time in UTC,
  because it has no time zone of its own. Digits finer than a microsecond are dropped.
- **Numbers** that an `INT64`, `NUMERIC` or `BIGNUMERIC` column can't hold exactly are refused, not
  rounded. A `FLOAT64` column gets the nearest value.
- **`RANGE`:** `sq` can't insert into a table that has a `RANGE` column.
- BigQuery limits how often one table can change within a few seconds, and doesn't enforce keys.

## SQL scripts

Run a script with `sq sql --src @bq --script schema.sql`. It runs in one session, so variables and
temporary tables apply to later statements. A `BEGIN ... END` block, or an `IF` or `LOOP` and the
like, is one statement. It returns only the result of its last statement, so end it with the query.
If it fails, its earlier changes stay.
`RETURN` outside a procedure is an error. For a transaction, use `BEGIN TRANSACTION;` and
`COMMIT TRANSACTION;`. It can't have DDL, except for temporary tables and functions. One left open
is an error, and its changes are undone. The bytes-billed limit applies to each statement. Each
write takes a second or two, so put many rows in each `INSERT`, and several changes in each
`ALTER TABLE`: BigQuery allows about five alterations of a table in ten seconds. `sq` waits and
tries again for up to 30 seconds, but can't do that for a block.
