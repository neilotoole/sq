# JSON Array (`jsona` driver)

Newline-delimited lines where each line is a **JSON array** (JSON Array / `jsona`).

**Canonical docs:** [JSON Array](https://sq.io/docs/drivers/json/#json-array)

## Add a source

```shell
sq add --driver=jsona ./data.jsona
```

`sq` can often infer `json` vs `jsona` vs `jsonl` from the file; set **`--driver=jsona`** when you need to force this variant.

## Monotable

Use **`@handle.data`**. Columns are named `a`, `b`, `c` and so on. Each line must hold scalar
values only: unlike the `json` and `jsonl` drivers, `jsona` doesn't flatten nested objects, and a
query against a file containing one fails.

## Also see

- [JSON drivers](https://sq.io/docs/drivers/json/): full variant comparison
- JSON object files (`json`) and JSON Lines (`jsonl`) on the same documentation page
