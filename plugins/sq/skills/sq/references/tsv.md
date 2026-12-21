# TSV (`tsv` driver)

[Tab-separated values](https://en.wikipedia.org/wiki/Tab-separated_values). Implemented as a **CSV family** driver with tab delimiter. **Read-only** document source.

**Canonical docs:** [CSV & friends](https://sq.io/docs/drivers/csv/) (TSV is covered there alongside CSV)

## Add a source

```shell
sq add ./data.tsv
sq add --driver=tsv ./data.tsv
```

`sq` can usually [detect](https://sq.io/docs/detect/#driver-type) TSV; explicit `--driver=tsv` is equivalent to CSV with tab delimiter (see [sq.io](https://sq.io/docs/drivers/csv/)).

## Monotable

Use **`@handle.data`** like CSV.

## Delimiters

For a file with a delimiter other than tab, use the `csv` driver with **`--driver.csv.delim`**,
e.g. `sq add --driver=csv --driver.csv.delim=pipe ./data.txt`. See the
[CSV driver page](https://sq.io/docs/drivers/csv/).

The `tsv` driver honors the CSV options **`--driver.csv.delim`** and
**`--driver.csv.empty-as-null`**, and `sq add --driver=tsv` saves them with the source. A TSV
source's delimiter defaults to `tab`.
