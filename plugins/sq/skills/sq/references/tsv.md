# TSV (`tsv` driver)

[Tab-separated values](https://en.wikipedia.org/wiki/Tab-separated_values). Implemented as a **CSV family** driver with tab delimiter. **Read-only** document source.

**Canonical docs:** [CSV & friends](https://sq.io/docs/drivers/csv/) (TSV is covered there alongside CSV)

## Add a source

```shell
sq add ./data.tsv
sq add --driver=tsv ./data.tsv
```

`sq` can usually [detect](https://sq.io/docs/detect/#driver-type) TSV; explicit `--driver=tsv` is equivalent to CSV with tab delimiter, unless `driver.csv.delim` is set in the base config (see [sq.io](https://sq.io/docs/drivers/csv/)).

## Monotable

Use **`@handle.data`** like CSV.

## Delimiters

The `tsv` driver honors the CSV options **`--driver.csv.delim`**,
**`--driver.csv.empty-as-null`** and **`--driver.csv.text-columns`**, and `sq add --driver=tsv`
saves them with the source. A TSV
source's delimiter defaults to `tab`.

For a file with a delimiter other than tab, the usual choice is the `csv` driver, e.g.
`sq add --driver=csv --driver.csv.delim=pipe ./data.txt`, but
`sq add --driver=tsv --driver.csv.delim=pipe ./data.txt` works too. The option takes an alias
(`comma`, `tab`, `pipe`, etc.) or a single ASCII character other than a double quote, CR or
LF. See the [CSV driver page](https://sq.io/docs/drivers/csv/).

A `driver.csv.delim` set in the base config (`sq config set driver.csv.delim ...`) applies to
TSV sources too, not only CSV. Set it per source with `sq config set --src @handle` instead.
