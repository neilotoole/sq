# Architecture

How `sq` is put together, with particular attention to SQL dialects and the type system, the
primary extension points for adding database support. How to write a driver is in
[DRIVERS.md](./DRIVERS.md); how SLQ is parsed is in [GRAMMAR.md](./GRAMMAR.md).

`sq` supports nine SQL drivers (`sqlite3`, `rqlite`, `duckdb`, `postgres`, `sqlserver`, `mysql`,
`clickhouse`, `oracle`, `databricks`) and six document types (`csv`, `tsv`, `json`, `jsona`,
`jsonl`, `xlsx`). The full set is enumerated in
[`libsq/source/drivertype`](../libsq/source/drivertype/drivertype.go).

Code is referenced by file and symbol rather than copied here, so read the source for signatures.

## Object Model

The key `sq` types and how they relate. Each class shows a selection of its members, not all of
them.

```mermaid
classDiagram
    namespace cli {
        class `config.Config` {
            +string Version
            +options.Options Options
            +*source.Collection Collection
        }

        class `run.Run` {
            +*config.Config Config
            +*driver.Registry DriverRegistry
            +*driver.Grips Grips
            +*files.Files Files
            +*output.Writers Writers
        }

        class `output.Writers` {
            +RecordWriter Record
            +MetadataWriter Metadata
            +ErrorWriter Error
        }

        class `output.RecordWriter` {
            <<interface>>
            +Open(ctx, Meta) error
            +WriteRecords(ctx, []Record) error
            +Flush(ctx) error
            +Close(ctx) error
        }
    }

    namespace source {
        class `source.Collection` {
            +Sources() []*Source
            +Add(*Source) error
            +Get(handle) *Source
            +Active() *Source
        }

        class `source.Source` {
            +string Handle
            +drivertype.Type Type
            +string Location
            +string Catalog
            +string Schema
            +options.Options Options
        }

        class `drivertype.Type` {
            <<enum>>
            string
        }
    }

    namespace driver {
        class `driver.Registry` {
            -map~Type,Provider~ providers
            +AddProvider(Type, Provider)
            +DriverFor(Type) Driver
            +SQLDriverFor(Type) SQLDriver
        }

        class `driver.Provider` {
            <<interface>>
            +DriverFor(Type) Driver
        }

        class `driver.Driver` {
            <<interface>>
            +Open(ctx, *Source, AccessMode) Grip
            +Ping(ctx, *Source, AccessMode) error
            +DriverMetadata() Metadata
            +ValidateSource(*Source) *Source
        }

        class `driver.SQLDriver` {
            <<interface>>
            +Dialect() Dialect
            +Renderer() *Renderer
            +RecordMeta(ctx, colTypes, hints) Meta
            +CurrentSchema(ctx, db) string
        }

        class `driver.Grips` {
            -map~string,Grip~ grips
            +Open(ctx, *Source, AccessMode) Grip
            +OpenIngest(ctx, *Source, ...) Grip
            +OpenJoin(ctx, ...*Source) Grip
            +Close() error
        }

        class `driver.Grip` {
            <<interface>>
            +DB(ctx) *sql.DB
            +Source() *Source
            +SQLDriver() SQLDriver
            +SourceMetadata(ctx, noSchema) *metadata.Source
            +Close() error
        }

        class `dialect.Dialect` {
            +drivertype.Type Type
            +Placeholders func
            +Enquote func
            +int MaxBatchValues
            +TxSupport TxSupport
        }
    }

    namespace drivers {
        class `postgres.driveri` {
            <<SQLDriver>>
        }
        class `csv.driveri` {
            <<Driver>>
        }
    }

    namespace output {
        class `tablew.recordWriter` {
            <<RecordWriter>>
        }
    }

    namespace libsq {
        class `options.Options` {
            <<typedef>>
            map~string,any~
        }

        class `files.Files` {
            +NewReader(ctx, src, ingesting) io.ReadCloser
            +DetectType(ctx, handle, loc) Type
            +Close() error
        }

        class `libsq.QueryContext` {
            +*source.Collection Collection
            +*driver.Grips Grips
            +map~string,string~ Args
        }

        class `ast.AST` {
            +Segments() []*SegmentNode
            +Text() string
        }

        class `render.Renderer` {
            +FromTable func
            +SelectCols func
            +Where func
            +FunctionOverrides map
            +Render func
        }

        class `libsq.RecordWriter` {
            <<interface>>
            +Open(ctx, cancelFn, Meta) chan Record
            +Wait() written, error
        }
    }

    namespace metadata {
        class `metadata.Source` {
            +string Handle
            +drivertype.Type Driver
            +string DBVersion
            +[]*Table Tables
        }

        class `metadata.Table` {
            +string Name
            +string TableType
            +int64 RowCount
            +[]*Column Columns
        }

        class `metadata.Column` {
            +string Name
            +string BaseType
            +string ColumnType
            +kind.Kind Kind
            +bool Nullable
        }
    }

    namespace record {
        class `record.Record` {
            <<typedef>>
            []any
        }

        class `record.Meta` {
            <<typedef>>
            []*FieldMeta
            +Names() []string
            +Kinds() []kind.Kind
        }

        class `record.FieldMeta` {
            +Name() string
            +Kind() kind.Kind
            +Nullable() bool, bool
        }

        class `kind.Kind` {
            <<enum>>
            Unknown
            Null
            Text
            Int
            Float
            Decimal
            Bool
            Bytes
            Datetime
            Date
            Time
            UUID
        }
    }

    %% Notes (must be outside namespace blocks)
    note for `run.Run` "CLI execution context with
     all injectable resources"
    note for `postgres.driveri` "One of nine SQL drivers.
     Document drivers (csv, json, xlsx)
     implement Driver only"
    note for `tablew.recordWriter` "One of the output formats:
     text, json, jsona, jsonl, csv, tsv,
     yaml, html, xml, xlsx, markdown, raw"
    note for `libsq.RecordWriter` "Async record output via channels;
     output.RecordWriterAdapter wraps an
     output.RecordWriter to implement it"
    note for `render.Renderer` "Per-fragment render funcs;
     a driver swaps any of them"
    note for `files.Files` "File access: local, stdin,
     remote HTTP; the ingest cache"

    %% Configuration
    `config.Config` *-- `source.Collection` : contains
    `config.Config` *-- `options.Options` : contains

    %% CLI
    `run.Run` *-- `config.Config` : contains
    `run.Run` *-- `driver.Grips` : contains
    `run.Run` *-- `driver.Registry` : contains
    `run.Run` *-- `output.Writers` : contains
    `run.Run` *-- `files.Files` : contains

    %% Sources
    `source.Collection` "1" *-- "*" `source.Source` : contains
    `source.Source` --> "1" `drivertype.Type` : has

    %% Drivers
    `driver.Registry` --> `drivertype.Type` : indexes by
    `driver.Registry` ..|> `driver.Provider` : implements
    `driver.Registry` --> `driver.Driver` : creates
    `driver.SQLDriver` --|> `driver.Driver` : extends
    `driver.SQLDriver` ..> `record.Meta` : returns via RecordMeta()
    `driver.SQLDriver` --> `render.Renderer` : uses
    `driver.SQLDriver` --> `dialect.Dialect` : has
    `driver.Driver` ..> `source.Source` : receives
    `driver.Driver` ..> `driver.Grip` : returns
    `driver.Grips` --> `driver.Provider` : uses
    `driver.Grips` --o `driver.Grip` : caches
    `driver.Grip` ..> `source.Source` : references
    `driver.Grip` ..> `driver.SQLDriver` : references
    `driver.Grip` ..> `metadata.Source` : returns
    `postgres.driveri` ..|> `driver.SQLDriver` : implements
    `csv.driveri` ..|> `driver.Driver` : implements

    %% Query execution
    `libsq.QueryContext` *-- `source.Collection` : contains
    `libsq.QueryContext` *-- `driver.Grips` : contains
    `ast.AST` <.. `render.Renderer` : rendered by
    `render.Renderer` ..> `dialect.Dialect` : reads via render.Context

    %% Metadata
    `metadata.Source` "1" *-- "*" `metadata.Table` : contains
    `metadata.Table` "1" *-- "*" `metadata.Column` : contains
    `metadata.Column` --> `kind.Kind` : has

    %% Records and output
    `record.Meta` "1" *-- "*" `record.FieldMeta` : contains
    `record.Meta` ..> `record.Record` : describes columns of
    `record.FieldMeta` --> `kind.Kind` : has
    `libsq.RecordWriter` ..> `record.Record` : receives
    `libsq.RecordWriter` ..> `record.Meta` : uses
    `output.Writers` --> `output.RecordWriter` : contains
    `output.RecordWriter` ..> `libsq.RecordWriter` : adapted to
    `tablew.recordWriter` ..|> `output.RecordWriter` : implements
```

## Project Structure

```text
sq/
├── cli/                  # Commands (cmd_*.go), bootstrap and driver registration (run.go)
│   ├── config/           # Config file and options
│   └── output/           # Output format writers (tablew, jsonw, csvw, ...)
├── libsq/                # Core library
│   ├── ast/              # SLQ parser and AST (see GRAMMAR.md)
│   │   └── render/       # AST to SQL rendering
│   ├── driver/           # Driver interfaces, registry, Grips, batch insert
│   │   └── dialect/      # Dialect struct
│   ├── core/kind/        # The Kind type abstraction
│   ├── files/            # File access, type detection, ingest cache
│   └── source/           # Source, Collection, locations, metadata, driver types
├── drivers/              # One package per driver (see File Reference below)
│   └── userdriver/       # User-defined (XML) drivers
└── testh/                # Test harness and Sakila handles (see SAKILA.md)
```

SQLite and DuckDB are the two embedded SQL drivers: they read a local file and need no server.
rqlite executes SQLite SQL but is a network service, so it is a client/server driver. Databricks
is hosted: there is no container to test it against, and it has no transactions. See
[DRIVERS.md](./DRIVERS.md).

## SQL Dialects

Each SQL driver returns a [`dialect.Dialect`](../libsq/driver/dialect/dialect.go) from its
`Dialect()` method. It holds the values and funcs that vary by database: placeholder style,
identifier quoting, supported joins, batch size, transaction support, and so on. The renderer and
the write path read it; the AST never does. What each field means, and which drivers deviate
from the common value, is in [DRIVERS.md](./DRIVERS.md#dialect-configuration).

### Dialect Comparison Table

| Driver     | Package               | Type Const              | Placeholders  | Enquote | Max Batch | IntBool | Catalog | Full Outer Join | TxSupport |
| ---------- | --------------------- | ----------------------- | ------------- | ------- | --------- | ------- | ------- | --------------- | --------- |
| SQLite     | `drivers/sqlite3/`    | `drivertype.SQLite`     | `?`           | `"`     | 500       | No      | No      | Yes             | `TxFull`  |
| rqlite     | `drivers/rqlite/`     | `drivertype.Rqlite`     | `?`           | `"`     | 500       | No      | No      | Yes             | `TxNoOp`  |
| DuckDB     | `drivers/duckdb/`     | `drivertype.DuckDB`     | `$1, $2...`   | `"`     | 1000      | No      | Yes     | Yes             | `TxFull`  |
| PostgreSQL | `drivers/postgres/`   | `drivertype.Pg`         | `$1, $2...`   | `"`     | 1000      | No      | Yes     | Yes             | `TxFull`  |
| SQL Server | `drivers/sqlserver/`  | `drivertype.MSSQL`      | `@p1, @p2...` | `"`     | 1000      | No      | Yes     | Yes             | `TxFull`  |
| MySQL      | `drivers/mysql/`      | `drivertype.MySQL`      | `?`           | `` ` `` | 250       | Yes     | No      | No              | `TxFull`  |
| ClickHouse | `drivers/clickhouse/` | `drivertype.ClickHouse` | `?`           | `` ` `` | 10000     | No      | No      | Yes             | `TxNoOp`  |
| Oracle     | `drivers/oracle/`     | `drivertype.Oracle`     | `:1, :2...`   | `"`     | 1000      | Yes     | No      | Yes             | `TxFull`  |
| Databricks | `drivers/databricks/` | `drivertype.Databricks` | `?`           | `` ` `` | 10000     | No      | Yes     | Yes             | `TxNone`  |

## Data Type System

### Kind

[`kind.Kind`](../libsq/core/kind/kind.go) is the type system every driver maps to and from:
`Unknown`, `Null`, `Text`, `Int`, `Float`, `Decimal`, `Bool`, `Bytes`, `Datetime`, `Date`, `Time`
and `UUID` (whose canonical text is lowercase 8-4-4-4-12 hex).

### Type mapping

Each SQL driver maps types in both directions:

1. **DB type → Kind**, during schema inspection and result scanning, typically
   `kindFromDBTypeName`.
2. **Kind → DB type**, when creating a table, typically `dbTypeNameFromKind`. This direction
   covers every resolvable `Kind`: an engine with no native equivalent gets a deliberate
   substitute. `Unknown` and `Null` are the exceptions, covered in the gaps below.

ClickHouse uses `kindFromClickHouseType`, SQLite and rqlite export `DBTypeForKind` (the sqlite3
one is called by other packages), and Databricks uses `dbTypeForKind`. The
[file reference](#file-reference) says where each lives. Alongside the reverse mapping, most
drivers keep a `createTblKindDefaults` map supplying the `DEFAULT` clause per `Kind`, because the
sensible default is dialect-specific (Postgres uses `DEFAULT 'epoch'::date` for `kind.Date`;
Oracle cannot use `EMPTY_BLOB()` as a default at all). ClickHouse and Databricks have no such
map.

#### Kind → native type, all drivers

| Kind       | SQLite          | rqlite          | DuckDB          | PostgreSQL         | SQL Server         | MySQL        | ClickHouse      | Oracle           | Databricks      |
| ---------- | --------------- | --------------- | --------------- | ------------------ | ------------------ | ------------ | --------------- | ---------------- | --------------- |
| `Text`     | `TEXT`          | `TEXT`          | `VARCHAR`       | `TEXT`             | `NVARCHAR(MAX)`    | `TEXT`       | `String`        | `VARCHAR2(4000)` | `STRING`        |
| `Int`      | `INTEGER`       | `INTEGER`       | `BIGINT`        | `BIGINT`           | `BIGINT`           | `INT`        | `Int64`         | `NUMBER(19,0)`   | `BIGINT`        |
| `Float`    | `REAL`          | `REAL`          | `DOUBLE`        | `DOUBLE PRECISION` | `FLOAT`            | `DOUBLE`     | `Float64`       | `BINARY_DOUBLE`  | `DOUBLE`        |
| `Decimal`  | `NUMERIC`       | `NUMERIC`       | `DECIMAL(38,9)` | `DECIMAL`          | `DECIMAL`          | `DECIMAL`    | `Decimal(18,4)` | `NUMBER`         | `DECIMAL(38,9)` |
| `Bool`     | `BOOLEAN`       | `BOOLEAN`       | `BOOLEAN`       | `BOOLEAN`          | `BIT`              | `TINYINT(1)` | `Bool`          | `NUMBER(1,0)`    | `BOOLEAN`       |
| `Bytes`    | `BLOB`          | `BLOB`          | `BLOB`          | `BYTEA`            | `VARBINARY(MAX)`   | `BLOB`       | `String`        | `BLOB`           | `BINARY`        |
| `Datetime` | `DATETIME`      | `DATETIME`      | `TIMESTAMP`     | `TIMESTAMP`        | `DATETIME`         | `DATETIME`   | `DateTime`      | `TIMESTAMP`      | `TIMESTAMP_NTZ` |
| `Date`     | `DATE`          | `DATE`          | `DATE`          | `DATE`             | `DATE`             | `DATE`       | `Date`          | `DATE`           | `DATE`          |
| `Time`     | `TIME`          | `TIME`          | `TIME`          | `TIME`             | `TIME`             | `TIME`       | `DateTime`      | `TIMESTAMP`      | `TIME`          |
| `UUID`     | `UUID TEXT`[^1] | `UUID TEXT`[^1] | `UUID`          | `UUID`             | `UNIQUEIDENTIFIER` | `CHAR(36)`   | `UUID`          | `VARCHAR2(36)`   | `STRING`        |

[^1]: The CREATE TABLE builders, `AlterTableAddColumn` and the `AlterTableColumnKinds` rebuild
    of SQLite and rqlite append `COLLATE NOCASE`, so the column is declared
    `UUID TEXT COLLATE NOCASE`. The declared type contains `TEXT`, so the column has TEXT
    affinity, and SQLite stores a non-UUID value such as `00123` unchanged. When the rebuild
    changes a UUID column to another kind, it removes the `COLLATE NOCASE`, so the column is
    declared as `CREATE TABLE` would declare that kind.

The gaps that table papers over:

- **No native `Time`.** ClickHouse and Oracle widen `kind.Time` to a datetime, so round-tripping
  a time-only value through either is lossy.
- **No native `Bool`.** SQL Server uses `BIT`, MySQL `TINYINT(1)`, Oracle `NUMBER(1,0)`. MySQL
  and Oracle set `IntBool` in their dialect to record this. No production code reads the flag;
  the test fixtures use it to choose column names (`fixt.ColNamePerKind`).
- **No native `Bytes`.** ClickHouse stores binary data as `String`.
- **No native `UUID`.** SQLite and rqlite declare `UUID TEXT`, MySQL `CHAR(36)`, Oracle
  `VARCHAR2(36)`, Databricks `STRING`. MariaDB has a native `UUID`, but sq creates `CHAR(36)`,
  as for MySQL.
- **`Unknown` and `Null`** are handled inconsistently by design. SQLite, rqlite, DuckDB,
  ClickHouse, Oracle and Databricks fall back to their text type; PostgreSQL and SQL Server map
  `Unknown` to text but panic on `Null`; MySQL panics on both. A driver only meets either here
  if an earlier stage failed to resolve a column's kind, so the panic is a deliberate assertion.
- **Oracle `NUMBER`** is ambiguous on the wire: a computed `NUMBER` carries no precision or
  scale, so `kindFromDBTypeName` cannot tell an integer from a fractional value and returns
  `kind.Decimal`. See `refineBareNumberKind` in `drivers/oracle/render.go` and
  [#844](https://github.com/neilotoole/sq/issues/844).

### Adding a new Kind

`UUID` (kind 11) is the most recent example; every item below was needed for it.

1. **The enum**: add the constant to [`kind.go`](../libsq/core/kind/kind.go), with its cases in
   the `MarshalText` and `parse` switches (`String` and `UnmarshalText` delegate to them).
2. **Every SQL driver's type mapping**, in both directions (see the
   [file reference](#per-driver-dialect-and-type-mapping)): `sqlite3`, `rqlite`, `duckdb`,
   `postgres`, `sqlserver`, `mysql`, `clickhouse`, `oracle` and `databricks`. A new `Kind` is
   only as good as its least-complete driver, so an engine with no native equivalent still needs
   a deliberate substitution rather than being skipped.
3. **Value scanning**, if the type needs a special scan destination: the driver's `RecordMeta`.
4. **Ingest detection and widening**: `kind.Detector` in `libsq/core/kind/detect.go`, and its
   munge func, if ingested values need to be normalized; `kind.Widener` in
   `libsq/core/kind/widen.go`; and the ingest munging of document drivers, such as
   `configureEmptyKeepMunge` in `drivers/csv/ingest.go` and `mungeColVal` in
   `drivers/json/ingest.go`.
5. **Header row detection**: CSV and XLSX compare the kinds of the first row with those of the
   rest (`calcKindHash` in `drivers/csv/detect_header.go`, `uuidAsText` in
   `drivers/xlsx/detect.go`). A kind that free text can't be mistaken for may need to count as
   `Text` there.
6. **Output writers**: the record writers under `cli/output/` that switch on kind, such as
   `tablew`, `xlsxw`, `xmlw` and `yamlw`.
7. **Insert munging**: `DefaultInsertMungeFunc` and `mungeSetZeroValue` in
   `libsq/driver/record.go`, and the MySQL driver's own copies, `newInsertMungeFunc` and
   `mungeSetZeroValue` in `drivers/mysql/metadata.go`. The Databricks driver's `mungeFunc` never
   substitutes zero values, and its bind plan (`bindFor`, in `drivers/databricks/write.go`) keys
   on the destination column's native type, not its kind.
8. **Column defaults**: the `createTblKindDefaults` map of each driver that has one.
9. **SQLite and rqlite table rebuild**: `AlterTableColumnKinds` in `drivers/sqlite3/alter.go` and
   `drivers/rqlite/rqlite.go`, if the kind's column declaration carries more than a type name.
10. **Ingest cache version**: if ingest output changes, bump `cacheDBName` in
    `libsq/files/cache.go`, so that sources ingested by an older version are ingested again.

## Driver Framework

The interfaces are in [`libsq/driver/driver.go`](../libsq/driver/driver.go) and
[`grip.go`](../libsq/driver/grip.go):

- **`Provider`** is a factory: `DriverFor(drivertype.Type)` returns a `Driver`. One provider can
  serve several types (the CSV provider serves `csv` and `tsv`).
- **`Driver`** is what every driver implements: `Open`, `Ping`, `DriverMetadata` and
  `ValidateSource`. `Open` takes a `driver.AccessMode`, which embedded file-based drivers such as
  DuckDB use to open read-only versus read-write.
- **`SQLDriver`** extends `Driver` with about thirty methods: the `Dialect` and `Renderer`, schema
  and catalog listing, `RecordMeta`, DDL (`CreateTable`, `AlterTableAddColumn`, `DropTable`, ...)
  and insert and update statements. Document drivers don't implement it.
- **`Grip`** is an open source: its `*sql.DB`, its `SQLDriver` and its metadata. `driver.Grips`
  opens and caches them, including the scratch databases that document drivers ingest into
  (`OpenIngest`) and the join database for cross-source queries (`OpenJoin`).

Every driver `sq` ships is registered with the `driver.Registry` in `FinishRunInit`, in
[`cli/run.go`](../cli/run.go), which is the definitive list. SQL drivers' providers take only a
logger. Document drivers' providers also take an `Ingester` and `Files`, because they ingest into
a scratch database rather than querying in place, and each registers a type detector so that
`sq add` can infer the type from the file. User-defined drivers from config are registered there
too. The test harness registers the same providers in [`testh/testh.go`](../testh/testh.go).

## Query Building & Rendering

[GRAMMAR.md](./GRAMMAR.md#how-slq-becomes-sql) covers the path from SLQ text to a typed
[`ast.AST`](../libsq/ast/ast.go): a list of segments, each holding nodes such as
`TblSelectorNode`, `ColSelectorNode`, `FuncNode`, `WhereNode`, `JoinNode`, `GroupByNode`,
`OrderByNode` and `RowRangeNode`.

[`render.Renderer`](../libsq/ast/render/render.go) turns the AST into SQL. It is a struct of
funcs, one per fragment (`FromTable`, `SelectCols`, `Where`, `Join`, `GroupBy`, `Having`,
`OrderBy`, `Range`, `Distinct`, ...), plus `Render`, which assembles the fragments.
`NewDefaultRenderer` fills them in, and a driver's `Renderer()` method replaces whichever it
needs. The dialect reaches the funcs through `render.Context`. Beyond whole funcs, a driver can
set:

- `FunctionNames`, to rename an SLQ function: Postgres maps `schema()` to `current_schema` and
  `catalog()` to `current_database`; MySQL maps `schema()` to `DATABASE`.
- `FunctionOverrides`, to render a function itself. SQLite and rqlite have no real schema
  concept, so both render `schema()` as a SQL fragment,
  `(SELECT name FROM pragma_database_list ORDER BY seq limit 1)`. Overrides also harmonize
  results across engines: `avg()` is cast to a float and `sum()` to a decimal where the native
  return type would differ ([#594](https://github.com/neilotoole/sq/issues/594),
  [#839](https://github.com/neilotoole/sq/issues/839)).
- `FunctionResultKinds` and `QuoteString`: see
  [DRIVERS.md](./DRIVERS.md#optional-hooks).

### Pipeline planning and name resolution

A query usually renders as a single `SELECT`. SQL evaluates a `SELECT`'s clauses in a fixed order
(FROM and JOIN, WHERE, GROUP BY, HAVING, the projection, DISTINCT, ORDER BY, LIMIT), whereas SLQ
applies its segments in pipeline order. For `unique` and row ranges, the difference changes
results, so `planQuery` ([`libsq/query_plan.go`](../libsq/query_plan.go)) starts a new chunk
when a segment after them must apply after them, but SQL would apply it before them: an aggregate
or `where` after a row range, for example. Each chunk renders as a `SELECT` that reads from the
previous chunk as a subquery (`queryModel.Inner`), which is aliased with the name of the query's
table:

```sql
-- .actor | .first_name | unique | count
SELECT count(*) AS "count" FROM (SELECT DISTINCT "first_name" FROM "actor") "actor"
```

`render.SubqueryCols` maps the outer query's selectors to the subquery's columns. A selector that
names its table, such as `.actor.first_name`, is the table's column, whatever the subqueries name
it: it's traced through each subquery whose columns are known, to the column that holds it and
then to the column of the next subquery that selects that one (`SubqueryCols.Inner`). After a
subquery that joins tables, that's a column that its projection selected with that table: a column
that it selected without one could be any table's. When the subquery selects every column of a
join, a qualifier may name the left table only, and the renderer checks that the left table has
the column. A column that a subquery drops isn't selected, which is an error. An
`ORDER BY` moves out of a subquery to the outer query if the subquery selects its sort keys under
any name. Between plain SELECTs with known output columns, the planner can carry an omitted sort
key as a hidden SQL column. These keys are unavailable to SLQ selectors and excluded from the
result. An outer `SELECT DISTINCT` or aggregate still needs visible sort columns, or may group by
them. The moved `ORDER BY` sorts on the subquery's columns by name, and so does `rownum()`.
Databricks uses the select list position for a renamed sort key in `SELECT DISTINCT`. The
window of `rownum()` sorts on visible keys even in an outer query that can't, such as a
`SELECT DISTINCT` that doesn't select them
(`queryModel.rowNumCols`): it numbers the subquery's rows in their order.
`group_by` and `having` group an aggregate projection: the previous one if it aggregates, else
the next one, so `.customer_id, count | group_by(.customer_id)` stays a single `SELECT`. A
`group_by` that groups the projection after it is planned as if it were written directly before
that projection (`alignGroupBy`): of the segments between the two, a `where` or a join applies to
the rows before they're grouped, and a `unique`, an `order_by` or a row range applies to the
groups, as in a single `SELECT`. Without an aggregate projection, `group_by` applies at its
position. A `where` or an `order_by` after `unique` joins the `unique`'s `SELECT` only if it reads
columns that the `unique` kept (`planChunk.keeps`). When an `order_by` after a bare `unique` names
an aggregate's alias in the next projection, it sorts that projection's results. It also sorts
the aggregate's results after a plain projection whose output doesn't include the alias.
Otherwise, a reference to a dropped column is an error. In a `SELECT` that itself reads from a subquery, a
column is kept only by a selector that's written the same way, with or without its table and in
the same case, since `.amount` and `.payment.amount` can be two columns of the subquery, and so
can `.x` and `.X`. Likewise, a projection such as `.payment.amount` there can select another
column than the subquery's `amount` (`planChunk.renames`): a `where` after it that names `.amount`
reads the projection as a subquery. A query without `unique` or a row range isn't planned at all:
it renders as a single `SELECT`. See `pipeline.renderModel`
([`libsq/prepare.go`](../libsq/prepare.go)).

The planner doesn't look up a joined table's columns, so a chunk that joins a table to its subquery
can't tell which of the two has a column that's written without its table. There, a selector without
a table is a column of the subquery, by its exact name, and it's an error if the subquery isn't
known to select it. A column of the joined table names its table (`planChunk.checkJoin`). The one
column of a join such as `join(.film_actor, .actor_id)` is the exception: it's a column of both. In
an `order_by`, a `group_by` or a `having`, the name can also be an alias of the chunk's projection,
and it's an error if it could be more than one of a column of the subquery, an alias, and a column
that a selector names with its table (`planChunk.joinNames`), though a `group_by` name is never
the alias of an aggregate or of `rownum()`, which a query can't group by. So is an `order_by` name
that the projection after it gives to another column (`planChunk.shadowedOrderSel`), and a name in
a `where` that reads the chunk's projection as a subquery, if it's a column of the subquery that
the chunk reads, and the projection gives that name to another column
(`planChunk.checkJoinReader`). A column that the projection selects with the subquery's table is
the same column, where the subquery reads one table and kept the table's column under that name
(`planChunk.selectsOwn`). A selector that's a column of the subquery renders with
the subquery's alias, so that the database doesn't find the name in the joined table too. Such a
chunk also needs a projection if a later chunk reads it: a subquery that selects every column of a
join can hold two columns of one name.

SLQ applies its segments in pipeline order, so a name in an `order_by`, `group_by` or `having`
that precedes the projection is a column that the projection reads, and a name in one that follows
it is a result column, in a single `SELECT` too. SQL binds those names by rules of its own, which
differ by clause and by database: `ORDER BY` binds a name to a result column before an input
column, `GROUP BY` and `HAVING` mostly the other way around, and a window doesn't see result
columns at all. So a `resolver` ([`libsq/query_resolve.go`](../libsq/query_resolve.go)) decides,
once for all four clauses, whether each unqualified name is a column that the query reads or one
of its result columns, and `pipeline.clauseRefs` renders a reference that SQL can only bind that
way (`render.Context.ColRefs`). A column that the query reads is named in full, with its table or
the subquery's alias, where a result column's name would shadow it, and in a join, where another
table could have a column of that name. A result column is named by its alias in `ORDER BY`, and
by its expression elsewhere. MySQL and MariaDB are the exception for `HAVING`, which there reads
only result columns, aggregate functions and the columns that the `GROUP BY` names: it names the
alias of an expression that isn't an aggregate (`render.Renderer.HavingAlias`), unless the
`GROUP BY` names a column of that name, which those databases bind the name to first. An
`ORDER BY`, and the window of `rownum()`, leave out a term that sorts on a column that an earlier
term sorts on (`pipeline.skipRepeatedOrderTerms`): it can't change the order of the rows, and SQL
Server rejects a repeated column.
`.actor | order_by(.actor_id) | 1000-.actor_id:actor_id` renders `ORDER BY "actor"."actor_id"`,
and `.actor | 1000-.actor_id:k, rownum() | order_by(.k)` numbers its rows over
`ORDER BY (1000-"actor_id")`. If two result columns' names differ only in case, a clause that
names one of them renders its expression: SQLite, for one, would match either name. An `ORDER BY`
also names the table of a joined table's column that the projection selects without an alias, as
in `.payment.customer_id`: SQLite takes the name alone to be ambiguous. For a subquery's column
that a join to the subquery selects without its table, the `ORDER BY` names the subquery, in an
inner `SELECT` too. A result
column that's a constant, such as `1:g`, is the exception: an integer in `ORDER BY` or `GROUP BY`
is a result column's position. Sorting on a constant doesn't order the rows, so an `ORDER BY` or a
window leaves that term out. Grouping by a constant adds no partitions, so an aggregate omits
that key from `GROUP BY`. If every key is omitted, a `HAVING` condition suppresses the empty
group. A projection without an aggregate keeps its `GROUP BY` and names the constant's alias.

A query can't group by an aggregate, or by `rownum()`, which numbers the groups. So a `group_by`
name that's the alias of one, as in `count:customer_id | group_by(.customer_id)`, is a column that
the query reads (`resolver.groupRef`). An `order_by` that precedes that projection then sorts on
the key, not on the count. So is a name that no result column has as it's written, and that only
such columns have in another case, as in `group_by(.customer_id) | count:CUSTOMER_ID`: an
`order_by(.customer_id)`
sorts on the key wherever it's written (`resolver.orderRef`), though databases that match names
case-insensitively would sort on the count. And in a query that reads from tables, a `group_by` that precedes the projection leaves
its name to the database, which binds it to a table's column first, though a result column takes
that name.

MySQL can bind a column that a clause names in full, such as `` `actor`.`actor_id` ``, to a result
column of that name, once it has merged the subquery that the query reads from. Where a result
column's name shadows such a column, the MySQL renderer adds a `NO_MERGE` optimizer hint
(`pipeline.noMergeHint`, `render.Renderer.NoMergeHint`).

The resolver can identify some column names without looking up a table's columns
(`resolver.inputColOf`). It is known if a subquery whose columns are known selects it; if, in a
join, the projection or the `group_by` names its table, and no other; or if, reading one table,
the projection reads a column of that name, or no result column has the name. A name that isn't
known to be a column is a result column's, if one has that name, so
`order_by(.n) | .customer_id, count:n` sorts on the count. Any other name is left for the database
to bind. A query that groups its rows can only sort on its group keys, so there an `order_by` name
is the group key of that name, whatever the key's table (`resolver.groupKeyNamed`). Likewise, a
`having` filters the groups: a name in it that the `group_by` also names renders as the `GROUP BY`
renders it, so that the two can't bind to different things, and any other name that isn't a
result column's is the group key of that name (`resolver.havingKeyRef`). The planner
applies the same knowledge (`planChunk.shadowsOrderKey`): in a `SELECT` that reads from a subquery
whose columns are known, a name that isn't one of them, by its exact case, is a result column's,
and the projection joins the `order_by`'s `SELECT`. So does a projection that names a join's sort
column with its table. A projection whose alias would shadow any other sort column reads the
`order_by`'s `SELECT` as a subquery instead, unless the `order_by` also sorts on an alias that
only that projection defines, as in `order_by(.x, .z) | .x:x, .y:z`: the two then share a
`SELECT`, whose `ORDER BY` names the subquery's column in full. In a join, a name that the
`order_by` doesn't qualify is the column of the table that the projection qualifies it with. So a
projection after a row range that would qualify it otherwise, and replace the projection that the
`order_by` sorted, reads the range's `SELECT` as a subquery (`planChunk.rebindsOrderKey`).
A projection that can't share a row range's `SELECT` replaces the projections that stand between
it and the range, as columns that directly follow other columns always have, and is then planned
as it is without them (`planChunk.replacedBy`, `planChunk.dropProjectionsAfterRange`). One that
aggregates, numbers the rows, or refers to an alias that the projection before it gives reads that
projection's rows instead. A later projection replaces the two only if it refers to none of the
aliases that the first of them gives (`planChunk.replacesAll`). In a `SELECT` that joins, the name
of a column that a projection selects with its table, as in `.c.first_name`, counts as its alias
if the next projection reads no column that it doesn't select: a `.first_name` after it reads its
rows, and so the customer's column, whichever columns of that name the range's rows have. The
rows of a join's projection hold a table's column only where the projection named the table, so a
projection that names a column with its table, after one that selected the column without a table,
replaces that one too (`planChunk.holdsTableCols`). A
`SELECT` that has no `unique` or row range of its own renders only its last projection, as a query
with no subquery does, so `.[2:5] | count | count` counts the range's rows once.
Likewise, an `order_by` that follows a projection can sort on a name that only that projection
gives its meaning (`planChunk.projBinds`): an alias, or a column that the projection selects with
its table, where the subquery could hold another column under that name. A later projection can't
replace that one, so it reads the `order_by`'s `SELECT` as a subquery.

An `order_by` that the plan moves after an aggregate projection, because it's written between that
projection and its `group_by`, is still one that precedes the projection (`queryModel.orderMoved`).
If a `unique` or a row range between the `group_by` and its projection puts that `order_by` in a
later `SELECT` than the projection, it sorts on the result column that selects the key
(`queryModel.resolveMovedOrder`), and it's an error if the projection doesn't select the key.

The resolver's decision also tells an outer query which result column holds a subquery's ordering
(`queryModel.orderResultCols`). An outer query that groups its rows keeps that ordering if it
groups by the ordering's columns (`queryModel.keepsOrderOn`). The subquery has those columns, even
where sq doesn't know its other columns, so a group key of that name that precedes the projection
is that column, unless it's known to be another, such as a joined table's
(`resolver.groupsBySubqueryCol`). An ordering whose columns a later `SELECT` doesn't select can't
reach a row range or a `rownum()` after it: that's an error, since either would otherwise take the
rows in another order. That includes an ordering that a row range has already taken rows in: a
subquery renders its `ORDER BY` for its own row range only. Before moving or dropping an
`ORDER BY`, the planner checks table qualifiers against the original scope and validates column
names where the subquery's columns are known (`queryModel.checkOrderNames`).

`TestQuery_pipelineOrder`
([`libsq/query_pipeline_order_test.go`](../libsq/query_pipeline_order_test.go)) checks the
planner against reference SQL that applies each segment in pipeline order, for generated
pipelines that hold `unique` or a row range, or an `order_by` before a projection that swaps two
columns' names, or that defines an alias that the `order_by` sorts on. Where a segment reads
sorted rows as a subquery and the sort column can't be carried forward, it compares the results as
a multiset and expects the error from a row range that follows. `TestQuery_groupedJoinNames`
([`libsq/query_group_join_test.go`](../libsq/query_group_join_test.go)) does the same for the
names of a `group_by`, a `having` and an `order_by` in a query that groups the rows of a join
whose tables share a column name.

## File Reference

### Core framework

| Component           | File                                                                                | Symbol                |
| ------------------- | ----------------------------------------------------------------------------------- | --------------------- |
| Dialect struct      | [`libsq/driver/dialect/dialect.go`](../libsq/driver/dialect/dialect.go)             | `Dialect`             |
| Kind enum           | [`libsq/core/kind/kind.go`](../libsq/core/kind/kind.go)                             | `Kind`                |
| Driver interfaces   | [`libsq/driver/driver.go`](../libsq/driver/driver.go)                               | `Driver`, `SQLDriver` |
| Driver registry     | [`libsq/driver/registry.go`](../libsq/driver/registry.go)                           | `Registry`            |
| Driver types enum   | [`libsq/source/drivertype/drivertype.go`](../libsq/source/drivertype/drivertype.go) | `Type`                |
| Driver registration | [`cli/run.go`](../cli/run.go)                                                       | `FinishRunInit`       |
| Renderer struct     | [`libsq/ast/render/render.go`](../libsq/ast/render/render.go)                       | `Renderer`            |
| AST definitions     | [`libsq/ast/ast.go`](../libsq/ast/ast.go)                                           | `AST`                 |
| Query parser        | [`libsq/ast/parser.go`](../libsq/ast/parser.go)                                     | `parseSLQ`            |

### Per-driver: dialect and type mapping

`Dialect` is always the `driveri.Dialect` method in the listed file. Paths in the last two columns
are relative to the driver's package directory.

| Driver     | Dialect                            | DBType→Kind                             | Kind→DBType                       |
| ---------- | ---------------------------------- | --------------------------------------- | --------------------------------- |
| SQLite     | `drivers/sqlite3/sqlite3.go`       | `metadata.go`, `kindFromDBTypeName`     | `metadata.go`, `DBTypeForKind`    |
| rqlite     | `drivers/rqlite/rqlite.go`         | `metadata.go`, `kindFromDBTypeName`     | `metadata.go`, `DBTypeForKind`    |
| DuckDB     | `drivers/duckdb/render.go`         | `metadata.go`, `kindFromDBTypeName`     | `alter.go`, `dbTypeNameFromKind`  |
| PostgreSQL | `drivers/postgres/postgres.go`     | `metadata.go`, `kindFromDBTypeName`     | `render.go`, `dbTypeNameFromKind` |
| SQL Server | `drivers/sqlserver/sqlserver.go`   | `metadata.go`, `kindFromDBTypeName`     | `render.go`, `dbTypeNameFromKind` |
| MySQL      | `drivers/mysql/mysql.go`           | `metadata.go`, `kindFromDBTypeName`     | `render.go`, `dbTypeNameFromKind` |
| ClickHouse | `drivers/clickhouse/clickhouse.go` | `metadata.go`, `kindFromClickHouseType` | `render.go`, `dbTypeNameFromKind` |
| Oracle     | `drivers/oracle/oracle.go`         | `render.go`, `kindFromDBTypeName`       | `render.go`, `dbTypeNameFromKind` |
| Databricks | `drivers/databricks/databricks.go` | `metadata.go`, `kindFromDBTypeName`     | `ddl.go`, `dbTypeForKind`         |
