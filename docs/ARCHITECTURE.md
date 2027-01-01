# Architecture

How `sq` is put together, with particular attention to SQL dialects and the type system, the
primary extension points for adding database support. How to write a driver is in
[DRIVERS.md](./DRIVERS.md); how SLQ is parsed is in [GRAMMAR.md](./GRAMMAR.md).

`sq` supports eleven SQL drivers (`sqlite3`, `rqlite`, `duckdb`, `postgres`, `sqlserver`, `mysql`,
`clickhouse`, `oracle`, `databricks`, `cassandra`, `bigquery`) and seven document types (`csv`,
`tsv`, `json`, `jsona`, `jsonl`, `xlsx`, `parquet`). The full set is enumerated in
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
            +Loc Location
            +string Catalog
            +string Schema
            +options.Options Options
            +Type() Type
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
            -map~gripCacheKey,Grip~ grips
            +Open(ctx, *Source, AccessMode) Grip
            +OpenIngest(ctx, *Source, ...) Grip
            +NewScratch(ctx, ScratchRole) *Scratch
            +Close() error
        }

        class `driver.Grip` {
            <<interface>>
            +DB(ctx) *sql.DB
            +Source() *Source
            +SQLDriver() SQLDriver
            +BackingSource() *Source, bool
            +QualifyTable(tblName) tablefq.T
            +SourceMetadata(ctx, noSchema, counts) *metadata.Source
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
    note for `postgres.driveri` "One of eleven SQL drivers.
     Document drivers (csv, json, xlsx, parquet)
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
rqlite executes SQLite SQL but is a network service, so it is a client/server driver. Databricks and
BigQuery are hosted: there is no container to test them against, and `sq` has no transactions on
them. Cassandra's query language, CQL, isn't SQL: see
[Engines that can't execute SQL](#engines-that-cant-execute-sql). For more, see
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
| Cassandra  | `drivers/cassandra/`  | `drivertype.Cassandra`  | `?`           | `"`     | 1         | No      | No      | Yes             | `TxNone`  |
| BigQuery   | `drivers/bigquery/`   | `drivertype.BigQuery`   | `?`           | `` ` `` | 10000     | No      | Yes     | Yes             | `TxNone`  |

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

ClickHouse parses the native type and uses `clickHouseType.kind` for inspect and query results.
SQLite and rqlite export `DBTypeForKind` (the sqlite3 one is called by other packages), and
Databricks uses `dbTypeForKind`. BigQuery uses `kindFromTypeName` and `typeForKind`. The
[file reference](#file-reference) says where each lives. Alongside the reverse mapping, most drivers
keep a `createTblKindDefaults` map supplying the `DEFAULT` clause per `Kind`, because the sensible
default is dialect-specific (Postgres uses `DEFAULT 'epoch'::date` for `kind.Date`; Oracle cannot
use `EMPTY_BLOB()` as a default at all). ClickHouse, Databricks and BigQuery have no such map.
Cassandra doesn't map a kind to a type, since its driver doesn't create tables.

#### Kind → native type, all drivers

| Kind       | SQLite          | rqlite          | DuckDB          | PostgreSQL         | SQL Server         | MySQL        | ClickHouse      | Oracle           | Databricks      | BigQuery     |
| ---------- | --------------- | --------------- | --------------- | ------------------ | ------------------ | ------------ | --------------- | ---------------- | --------------- | ------------ |
| `Text`     | `TEXT`          | `TEXT`          | `VARCHAR`       | `TEXT`             | `NVARCHAR(MAX)`    | `TEXT`       | `String`        | `VARCHAR2(4000)` | `STRING`        | `STRING`     |
| `Int`      | `INTEGER`       | `INTEGER`       | `BIGINT`        | `BIGINT`           | `BIGINT`           | `INT`        | `Int64`         | `NUMBER(19,0)`   | `BIGINT`        | `INT64`      |
| `Float`    | `REAL`          | `REAL`          | `DOUBLE`        | `DOUBLE PRECISION` | `FLOAT`            | `DOUBLE`     | `Float64`       | `BINARY_DOUBLE`  | `DOUBLE`        | `FLOAT64`    |
| `Decimal`  | `NUMERIC`       | `NUMERIC`       | `DECIMAL(38,9)` | `DECIMAL`          | `DECIMAL`          | `DECIMAL`    | `Decimal(18,4)` | `NUMBER`         | `DECIMAL(38,9)` | `BIGNUMERIC` |
| `Bool`     | `BOOLEAN`       | `BOOLEAN`       | `BOOLEAN`       | `BOOLEAN`          | `BIT`              | `TINYINT(1)` | `Bool`          | `NUMBER(1,0)`    | `BOOLEAN`       | `BOOL`       |
| `Bytes`    | `BLOB`          | `BLOB`          | `BLOB`          | `BYTEA`            | `VARBINARY(MAX)`   | `BLOB`       | `String`        | `BLOB`           | `BINARY`        | `BYTES`      |
| `Datetime` | `DATETIME`      | `DATETIME`      | `TIMESTAMP`     | `TIMESTAMP`        | `DATETIME`         | `DATETIME`   | `DateTime`      | `TIMESTAMP`      | `TIMESTAMP_NTZ` | `DATETIME`   |
| `Date`     | `DATE`          | `DATE`          | `DATE`          | `DATE`             | `DATE`             | `DATE`       | `Date`          | `DATE`           | `DATE`          | `DATE`       |
| `Time`     | `TIME`          | `TIME`          | `TIME`          | `TIME`             | `TIME`             | `TIME`       | `DateTime`      | `TIMESTAMP`      | `TIME`          | `TIME`       |
| `UUID`     | `UUID TEXT`[^1] | `UUID TEXT`[^1] | `UUID`          | `UUID`             | `UNIQUEIDENTIFIER` | `CHAR(36)`   | `UUID`          | `VARCHAR2(36)`   | `STRING`        | `STRING`     |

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
  `VARCHAR2(36)`, Databricks and BigQuery `STRING`. MariaDB has a native `UUID`, but sq creates
  `CHAR(36)`, as for MySQL.
- **`Unknown` and `Null`** are handled inconsistently by design. SQLite, rqlite, DuckDB, ClickHouse,
  Oracle, Databricks and BigQuery fall back to their text type; PostgreSQL and SQL Server map
  `Unknown` to text but panic on `Null`; MySQL panics on both. A driver only meets either here if an
  earlier stage failed to resolve a column's kind, so the panic is a deliberate assertion.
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
   `postgres`, `sqlserver`, `mysql`, `clickhouse`, `oracle`, `databricks` and `bigquery`. For
   `cassandra`, that's `kindFromType` and `scanType` in `decode.go`, and `convertValue` in
   `encode.go`. A new `Kind` is only as good as its least-complete driver, so an engine with no
   native equivalent still needs a deliberate substitution rather than being skipped.
3. **Value scanning**, if the type needs a special scan destination: the driver's `RecordMeta`.
4. **Ingest detection and widening** use `kind.Detector` in `libsq/core/kind/detect.go`
   and `kind.Widener` in `libsq/core/kind/widen.go`. If ingested values need normalization,
   check the detector's munge func, `prepareIngest` in `libsq/ingest.go` and `mungeColVal`
   in `drivers/json/ingest.go`.
5. **Header row detection**: CSV, TSV and XLSX all use `driver.DetectHeaderRow` in
   `libsq/driver/ingest.go`. The first row is a header if, in some column, its value is a different
   kind from the values below it and doesn't fit them. If every column with values below the first
   row is text, the first row is a header unless it looks like data (`isTextHeader`).
   `DetectHeaderRow` builds on `driver.DetectHeaderKinds`, which uses `driver.HeaderDetectKind` to
   count UUIDs as text and compare numeric kinds alike, even when a column needs text storage to
   preserve integer precision.
6. **Output writers**: the record writers under `cli/output/` that switch on kind, such as
   `tablew`, `xlsxw`, `xmlw` and `yamlw`.
7. **Insert munging**: `DefaultInsertMungeFunc` and `mungeSetZeroValue` in
   `libsq/driver/record.go`, and the MySQL driver's own copies, `newInsertMungeFunc` and
   `mungeSetZeroValue` in `drivers/mysql/metadata.go`. The Databricks driver's `mungeFunc` never
   substitutes zero values, and its bind plan (`bindFor`, in `drivers/databricks/write.go`) keys
   on the destination column's native type, not its kind. The same is true of the BigQuery
   driver's `mungeFunc` (`load.go`) and `rowEncoder` (`encode.go`).
8. **Column defaults**: the `createTblKindDefaults` map of each driver that has one.
9. **SQLite and rqlite table rebuild**: `AlterTableColumnKinds` in `drivers/sqlite3/alter.go` and
   `drivers/rqlite/rqlite.go`, if the kind's column declaration carries more than a type name.
10. **Ingest cache version**: if ingest output changes, bump `cacheDBName` in
    `libsq/files/cache.go`, so that sources ingested by an older version are ingested again.

## Driver Framework

The interfaces are in [`libsq/driver/driver.go`](../libsq/driver/driver.go),
[`grip.go`](../libsq/driver/grip.go) and [`scratch.go`](../libsq/driver/scratch.go):

- **`Provider`** is a factory: `DriverFor(drivertype.Type)` returns a `Driver`. One provider can
  serve several types (the CSV provider serves `csv` and `tsv`).
- **`Driver`** is what every driver implements: `Open`, `Ping`, `DriverMetadata` and
  `ValidateSource`. `Open` takes a `driver.AccessMode`, which embedded file-based drivers such as
  DuckDB use to open read-only versus read-write.
- **`SQLDriver`** extends `Driver` with about thirty methods: the `Dialect` and `Renderer`, schema
  and catalog listing, `RecordMeta`, DDL (`CreateTable`, `AlterTableAddColumn`, `DropTable`, ...)
  and insert and update statements. Document drivers don't implement it.
- **`Grip`** is an open source: its `*sql.DB`, its `SQLDriver` and its metadata. Its `QualifyTable`
  decides the name that a query uses for one of the source's tables. Its `BackingSource` says which
  database holds the data, and whether that's open read-only. For a document source, that's the
  database that the document was ingested into, or the in-memory DuckDB that reads a Parquet file.
  `driver.Grips` caches connections by source handle,
  catalog and schema overrides, and access mode. It also manages the scratch databases that document
  drivers ingest into (`OpenIngest`), and those that execute queries, such as cross-source joins
  (`NewScratch`).
- **`ScratchEngine`** is a type of database that `sq` can use for its scratch databases. It
  supplies the database's source and driver, creates the tables that rows are copied to, writes a
  value as SQL, and says whether a column can hold a value exactly. SQLite and DuckDB have one each,
  `sqlite3.ScratchEngine` and `duckdb.ScratchEngine`. `driver.ScratchEngines` says which one is used
  for ingesting documents, and which one for executing queries. Both are SQLite's by default. The
  [`join.engine`](#the-joinengine-option) option changes the second.

Every driver `sq` ships is registered with the `driver.Registry` in `FinishRunInit`, in
[`cli/run.go`](../cli/run.go), which is the definitive list. SQL drivers' providers take only a
logger. Document drivers' providers also take an `Ingester` and `Files`, because they ingest into
a scratch database rather than querying in place, and each registers a type detector so that
`sq add` can infer the type from the file. Parquet is the exception: it isn't ingested, so its provider
takes the registry instead of an `Ingester`, to get the DuckDB driver. User-defined drivers from config are registered there
too. The test harness registers the same providers in [`testh/testh.go`](../testh/testh.go).

## Query Building & Rendering

A query is planned before it's executed. [`pipeline`](../libsq/pipeline.go) opens the sources,
renders the SQL and returns a [`queryPlan`](../libsq/exec_plan.go), which has three parts:

- **The target:** the database that the final query executes on. It's either a source or a new
  scratch database: the join DB, or an ephemeral DB for a query that has no table.
- **The reads:** how to read each table that the final query needs in the scratch database
  (`driver.PlanTableRead`). There are none if the target is a source.
- **The final query.**

Planning creates no scratch database and doesn't read the rows of the query's tables. It can query a
source for metadata, such as the names of a table's columns, and opening a document source can
ingest it. `SLQ2SQL`, which is behind `--render-sql`, returns the SQL from the plan.

`ExecSLQ` executes the plan:

1. If the target is a scratch database, a [`joinEngine`](../libsq/join_engine.go) creates it, with
   each read available as a table. There are two: `copyEngine`, for SQLite, copies the rows of every
   read. `attachEngine`, for DuckDB, attaches what it can, and copies the rest: see
   [below](#the-joinengine-option).
2. It executes the statements that have to come before the query on the same connection, if any. Some
   are the caller's, such as those that start a transaction for `sq diff`. Others are from rendering
   the query, such as MySQL's that set a variable. If planning needed that connection to check a
   column, it has already executed the caller's.
3. It executes the final query, and then any statements that clean up after it.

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
  concept, so both render `schema()` as a SQL fragment: SQLite as
  `(SELECT name FROM pragma_database_list ORDER BY seq limit 1)`, and rqlite, whose only schema
  is `main`, as `(SELECT 'main')`. Overrides also harmonize results across engines:
  `avg()` is cast to a float and `sum()` to a decimal where the native return type would differ ([#594](https://github.com/neilotoole/sq/issues/594),
  [#839](https://github.com/neilotoole/sq/issues/839)).
- `FunctionResultKinds` and `QuoteString`: see
  [DRIVERS.md](./DRIVERS.md#optional-hooks).

### The `join.engine` option

`driver.OptJoinEngine` is the engine of the join DB and the ephemeral DB: `sqlite` (the default) or
`duckdb`. Documents are still ingested into SQLite with either.

DuckDB is there to be compared with SQLite, and isn't ready for users, so the option is hidden. It
has the tag `options.TagHidden`: `sq config set` and `sq config get` accept it, as does the
`--join.engine` flag of `sq` and `sq slq`, but `sq config ls`, `sq config edit` and shell completion show it
only if it's set. Help and the published schemas never do, so an editor that checks `sq.yml` against its
schema marks the option as an error. `sq` still accepts it.

A `ScratchEngine` that also implements `driver.TableAttacher` can read a table where it is, instead
of copying it. DuckDB's does so for the tables of a DuckDB source: it attaches the source's file
read-only, and creates a view with the name that the query has for the table. It copies these:

- A table in a file that's open for writing, such as that of the `--insert` destination. DuckDB
  doesn't attach a file that the same process has open for writing.
- A view, or a table with a generated column, because its values can depend on the connection.
- A table with a column that `viewColumn` can't convert to the type that a copy has. That's so for a
  list, array, struct, map, union, JSON, `INTERVAL`, `BIT`, `BIGNUM`, `TIMETZ` or `TIMESTAMP_NS` column,
  a `DECIMAL` that doesn't fit in `DECIMAL(38,9)`, and any type that `sq` doesn't know.
- A table of a source whose location has params other than `access_mode`.
- A table that DuckDB returns an error for. `sq` logs a warning.

A query has the same result with an attached table as with a copy of it. So the view converts each
column to the type that the column has in a copy: an integer to `BIGINT`, an enum to `VARCHAR`, and a
`TIMESTAMP WITH TIME ZONE` to a `TIMESTAMP` in UTC. If a column kept its type, DuckDB would convert the
other side of a comparison to that type. For example, the text `1.501` would match a `DECIMAL(5,2)` of
`1.50`. The differences are in values that a copy can't hold, and that fail the query if the table is copied:

- A `HUGEINT` with more than 29 digits is an error only if the query uses its column.
- The date or timestamp `infinity`, a timestamp after the year 294246, and the `TIME` value `24:00:00`
  aren't errors. `sq` shows and inserts them as it does for a query on the source, except that the
  `infinity` of a `TIMESTAMP_S` or `TIMESTAMP_MS` is that of a `TIMESTAMP`.

DuckDB's `rowid` also isn't available for an attached table.

`sq` attaches what's at the file's path when the join starts. If another process replaces the file
after `sq` opens the source, an attached table is from the new file, and a copied one is from the old.

DuckDB's columns have strict types, and SQLite's don't. This is what each does with a copied value
that doesn't fit:

| Value                                                                 | SQLite                  | DuckDB         |
| --------------------------------------------------------------------- | ----------------------- | -------------- |
| Number or boolean in a column of unknown or mixed type                | Kept as it is           | Stored as text |
| Binary data in a column of any other type, or of unknown type         | Kept as it is           | Error          |
| Time with nanoseconds, with a UTC offset (time of day), or `24:00:00` | Copied without checking | Error          |
| Text that isn't a date or a time in a column of that type             | Copied without checking | Error          |
| Decimal with more digits than the column has                          | Copied without checking | Error          |

The errors come from `ScratchEngine.Holds`, which is checked for each value that's copied if the
engine's `ChecksCopies` is true. DuckDB's returns false for any value that it doesn't know the
column to hold. For SQLite, `ChecksCopies` is false, and only the rows that a
`driver.TableReadPlanner` reads are checked.

DuckDB's defaults for a query also differ from SQLite's. `ScratchEngine.QueryDriver` returns the driver
for a database that executes a query, and DuckDB's changes two of them:

- **Nulls:** a null sorts first in ascending order, and last in descending order, as on SQLite.
  DuckDB's own default is always last.
- **Text functions:** `contains`, `startswith`, `endswith`, `like` and their case-insensitive forms
  take a column of any type, and use its text. For a decimal, that's without the zeros at the end.

These apply only to the join DB and the ephemeral DB, and not to a DuckDB source. Other differences
remain. For example, `7 / 2` is `3` on SQLite and `3.5` on DuckDB. [#2353](https://github.com/neilotoole/sq/issues/2353)
lists them. The shared query tests in `libsq/query_test.go` run each query that executes on a join DB
on both engines, and fail if the rows differ and the test case doesn't say why (`joinEngineDiff`).

### Pipeline planning and name resolution

SLQ applies segments in pipeline order. `planQuery` splits the pipeline into nested `SELECT`s
when SQL clause order would run a segment too early. Here the outer query counts the rows
produced by `unique`. The query model links the two selects through `queryModel.Inner`.
[Planner](../libsq/query_plan.go) · [Query model](../libsq/query_model.go)

```sql
-- .actor | .first_name | unique | count
SELECT count(*) AS "count"
FROM (SELECT DISTINCT "first_name" FROM "actor") "actor"
```

- **Function classes.** Before planning, sq classifies each function as scalar, aggregate or
  window. The [target dialect](./DRIVERS.md#dialect-configuration) supplies the rules for
  proprietary calls. For example, SQLite's `_group_concat(.first_name)` after a range needs an
  outer query so it aggregates only the selected rows. A scalar such as `_lower(.first_name)`
  can stay in the same query as the range. The planner checks nested calls too.
- **Column scope.** Each outer query reads the columns its subquery exposes.
  `render.SubqueryCols` tracks qualified selectors through aliases. In a join after a
  subquery, qualify columns from the joined table. [Subquery column mapping](../libsq/ast/render/render.go)
- **Aliases and grouping.** The resolver uses the clause and its position in the pipeline to choose
  between input columns and result aliases. The planner pairs `group_by` and `having` with their
  aggregate projection. On MySQL and MariaDB, a group key can name either an input column or a
  `rownum()` alias. If a sort needs that key and the input columns are unknown, the driver prepares
  a `SELECT` without executing it to check whether the input has that column. If the caller supplies
  session or transaction setup statements, `ExecSLQ` checks the column after setup on the query's
  connection, so it sees temporary tables. `SLQ2SQL` skips setup and checks the current schema. If
  the table doesn't exist yet, it keeps the input binding. BigQuery does the same check, with a
  query that returns no rows, for any name in a `GROUP BY` or `HAVING` that could be either.
  [Name resolver](../libsq/query_resolve.go)
- **Ordering.** An outer query can reuse a subquery's sort keys. Plain projections can carry
  them as hidden columns. If a required sort key is lost, a later row range or `rownum()`
  reports an error. On Databricks, `SELECT DISTINCT` sorts a renamed key by its position in
  the select list. [SQL rendering](../libsq/prepare.go)

For examples, see the [Query Guide](https://sq.io/docs/query/#segment-order). The
[reference SQL tests](../libsq/query_pipeline_order_test.go) and
[grouped join tests](../libsq/query_group_join_test.go) check the resulting rows and errors.

### Engines that can't execute SQL

A driver whose engine can't execute the SQL that sq renders implements
[`driver.TableReadPlanner`](../libsq/driver/tableread.go), as Cassandra's does. The pipeline then
asks the driver how to read each table. [Planning](../libsq/tableread.go) ·
[Column names](../libsq/tableread_resolve.go)

- **Direct.** If the query reads one table, and a `driver.TableRead` can describe all of it, the
  driver plans all of it: the columns, filters, order, row range, `unique` or `count`. If that plan
  is complete, the source executes it.
- **Staged.** Otherwise, the driver plans a read of each table, with the columns and filters that
  the query needs. The rows are copied to the scratch database, which executes the SQL, as for a
  cross-source join.

A term of the `where` is a filter only if every row of the result has to meet it. So it's a term of
the top-level `&&`, and its table isn't one that an outer join pads with `NULL`s. The scratch
database evaluates the filters that a plan doesn't apply. A driver can refuse a read that costs too
much, by returning an error.

The pipeline also checks each column name against the tables' columns, because SQLite reads a
double-quoted name that it doesn't know as a string.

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

| Driver     | Dialect                            | DBType→Kind                            | Kind→DBType                       |
| ---------- | ---------------------------------- | -------------------------------------- | --------------------------------- |
| SQLite     | `drivers/sqlite3/sqlite3.go`       | `metadata.go`, `kindFromDBTypeName`    | `metadata.go`, `DBTypeForKind`    |
| rqlite     | `drivers/rqlite/rqlite.go`         | `metadata.go`, `kindFromDBTypeName`    | `metadata.go`, `DBTypeForKind`    |
| DuckDB     | `drivers/duckdb/render.go`         | `metadata.go`, `kindFromDBTypeName`    | `alter.go`, `dbTypeNameFromKind`  |
| PostgreSQL | `drivers/postgres/postgres.go`     | `metadata.go`, `kindFromDBTypeName`    | `render.go`, `dbTypeNameFromKind` |
| SQL Server | `drivers/sqlserver/sqlserver.go`   | `metadata.go`, `kindFromDBTypeName`    | `render.go`, `dbTypeNameFromKind` |
| MySQL      | `drivers/mysql/mysql.go`           | `metadata.go`, `kindFromDBTypeName`    | `render.go`, `dbTypeNameFromKind` |
| ClickHouse | `drivers/clickhouse/clickhouse.go` | `typefields.go`, `clickHouseType.kind` | `render.go`, `dbTypeNameFromKind` |
| Oracle     | `drivers/oracle/oracle.go`         | `render.go`, `kindFromDBTypeName`      | `render.go`, `dbTypeNameFromKind` |
| Databricks | `drivers/databricks/databricks.go` | `metadata.go`, `kindFromDBTypeName`    | `ddl.go`, `dbTypeForKind`         |
| Cassandra  | `drivers/cassandra/cassandra.go`   | `decode.go`, `kindFromType`            | None                              |
| BigQuery   | `drivers/bigquery/bigquery.go`     | `values.go`, `kindFromTypeName`        | `ddl.go`, `typeForKind`           |
