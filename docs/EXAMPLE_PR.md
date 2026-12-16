> [!NOTE]
> **About this example**
>
> The example PR below is based on a real bug fix in `sq`. It shows how to describe a change,
> demonstrate its effect with before-and-after output, report test results and suggest
> a CHANGELOG entry.
>
> Use it as a guide when preparing your own PR. Adapt the level of detail to the change
> you're making.
>
> See also the [PR guidelines](../CONTRIBUTING.md#submitting-a-pr),
> [PR template](../.github/pull_request_template.md) and
> [contributor documentation](./README.md).

# Use 1-based column positions for SQLite and rqlite

## What changes and why?

Fixes [#1570](https://github.com/neilotoole/sq/issues/1570).

**Related work**

- [#1526](https://github.com/neilotoole/sq/pull/1526) documented the old numbering
  in `Column.Position`. This PR updates that description.
- [#1575](https://github.com/neilotoole/sq/issues/1575) tracks the `sq inspect` field
  reference, which needs to describe the new numbering.

`sq inspect` numbers columns from 0 on SQLite, rqlite and document sources such as CSV.
Other drivers start at 1, so `sq diff --schema` can report a position change for every
column even when two tables have the same schema.
This PR makes all drivers start at 1.

To reproduce from the repository root, run
`sq add drivers/sqlite3/testdata/sakila.db --handle @sakila`.
The excerpts show only the column names and positions.

### Before (`sq` v0.56.1)

```shell
$ sq inspect @sakila.actor -y
```

```yaml
columns:
  - name: actor_id
    position: 0
  - name: first_name
    position: 1
  - name: last_name
    position: 2
  - name: last_update
    position: 3
```

### After (this PR)

```shell
$ sq inspect @sakila.actor -y
```

```yaml
columns:
  - name: actor_id
    position: 1
  - name: first_name
    position: 2
  - name: last_name
    position: 3
  - name: last_update
    position: 4
```

## How did you check it?

I compared the full YAML for both builds. Only the four positions changed.
`TestRecordMetadata`, `TestGrip_TableMetadata` and `TestGrip_SourceMetadata` passed
with `go test -short`. I didn't run the live rqlite tests.

## Suggested CHANGELOG entry

**Breaking change.** `sq inspect` now counts column positions from 1 instead of 0
on SQLite, rqlite and document sources.

## Checklist

- [x] I read the [PR guidelines] in `CONTRIBUTING.md`.
- [x] I checked open and recently merged PRs for similar work and explained any overlap above.
- [x] I reviewed the whole diff and can explain the change and respond to feedback.

[PR guidelines]: https://github.com/neilotoole/sq/blob/master/CONTRIBUTING.md#submitting-a-pr
