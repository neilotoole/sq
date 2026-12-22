# JSON Array (`jsona` driver)

Newline-delimited lines where each line is a **JSON array** (JSON Array / `jsona`).

**Canonical docs:** [JSON Array](https://sq.io/docs/drivers/json/#json-array)

## Add a source

```shell
sq add --driver=jsona ./data.jsona
```

`sq` usually detects the JSON variant. For a single line like `[{"a":1},{"a":2}]`, `sq` selects
`json` and returns two rows. Set **`--driver=jsona`** to read it as one row with two columns.

## Monotable

Use **`@handle.data`**. Each row must have the same number of elements. Columns are named
`a`, `b`, `c` and so on. The `jsona` driver stores each nested array or object as compact JSON
text in one column. For example, `[1, [10, 20], {"city": "Galway"}]` gives `1` in `a`, `[10,20]`
in `b` and `{"city":"Galway"}` in `c`.

## Also see

- [JSON drivers](https://sq.io/docs/drivers/json/): full variant comparison
- JSON object files (`json`) and JSON Lines (`jsonl`) on the same documentation page
