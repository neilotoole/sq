# Architecture

This document describes how `sq` is put together, with particular attention to SQL dialects and
the type system, which are the primary extension points for adding new database support.

`sq` supports nine SQL drivers (`sqlite3`, `rqlite`, `duckdb`, `postgres`, `sqlserver`, `mysql`,
`clickhouse`, `oracle`, `databricks`) and six document types (`csv`, `tsv`, `json`, `jsona`,
`jsonl`, `xlsx`).
The full set is enumerated in
[`libsq/source/drivertype`](../libsq/source/drivertype/drivertype.go).

## Table of Contents

1. [Object Model](#object-model)
2. [Project Structure](#project-structure)
3. [SQL Dialects](#sql-dialects)
4. [Data Type System](#data-type-system)
5. [Driver Framework](#driver-framework)
6. [Query Building & Rendering](#query-building--rendering)
7. [Extension Guide](#extension-guide)
8. [Key Design Patterns](#key-design-patterns)
9. [File Reference](#file-reference)

---

## Object Model

The diagram below is effectively an ERD (Entity Relationship Diagram) of the key `sq` types and
how they relate.

```mermaid
classDiagram
    namespace cli {
        class `config.Config` {
            +string Version
            +source.Collection Collection
            +options.Options Options
        }

        class `options.Options` {
            <<typedef>>
            map~string,any~
        }

        class `run.Run` {
            +config.Config Config
            +driver.Grips Grips
            +driver.Registry Registry
            +output.Writers Writers
            +source.Collection Collection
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

        class `files.Files` {
            -map streams
            -map downloaders
            +NewReader(ctx, src) io.ReadCloser
            +Size(src) int64
            +Close() error
        }
    }

    namespace source {
        class `source.Collection` {
            -[]*Source sources
            -string ActiveSrc
            -string ActiveGroup
            +Sources() []*Source
            +Add(*Source)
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
            +Open(ctx, *Source) Grip
            +Ping(ctx, *Source) error
            +DriverMetadata() Metadata
            +ValidateSource(*Source) *Source
        }

        class `driver.SQLDriver` {
            <<interface>>
            +Dialect() Dialect
            +Renderer() *Renderer
            +CurrentSchema(ctx, db) string
            +ListSchemas(ctx, db) []string
        }

        class `driver.Grips` {
            -map~string,Grip~ grips
            -Provider drvrs
            +Open(ctx, *Source) Grip
            +Close() error
        }

        class `driver.Grip` {
            <<interface>>
            +DB(ctx) *sql.DB
            +Source() *Source
            +SQLDriver() SQLDriver
            +Close() error
        }

        class `dialect.Dialect` {
            +drivertype.Type Type
            +Placeholders func
            +Enquote func
            +int MaxBatchValues
            +bool SingleWriter
            +bool IntBool
            +bool Catalog
            +StableRead StableRead
            +bool IsRowsAffectedUnsupported
            +TxSupport TxSupport
        }
    }

    namespace drivers {
        class `sqlite3.driveri` {
            <<SQLDriver>>
        }
        class `rqlite.driveri` {
            <<SQLDriver>>
        }
        class `duckdb.driveri` {
            <<SQLDriver>>
        }
        class `postgres.driveri` {
            <<SQLDriver>>
        }
        class `sqlserver.driveri` {
            <<SQLDriver>>
        }
        class `mysql.driveri` {
            <<SQLDriver>>
        }
        class `clickhouse.driveri` {
            <<SQLDriver>>
        }
        class `oracle.driveri` {
            <<SQLDriver>>
        }
        class `databricks.driveri` {
            <<SQLDriver>>
        }
        class `csv.driveri` {
            <<Driver>>
        }
        class `json.driveri` {
            <<Driver>>
        }
        class `xlsx.Driver` {
            <<Driver>>
        }
    }

    namespace output {
        class `jsonw.stdWriter` {
            <<RecordWriter>>
        }
        class `jsonw.lineRecordWriter` {
            <<RecordWriter>>
        }
        class `csvw.RecordWriter` {
            <<RecordWriter>>
        }
        class `tablew.recordWriter` {
            <<RecordWriter>>
        }
        class `yamlw.recordWriter` {
            <<RecordWriter>>
        }
        class `htmlw.recordWriter` {
            <<RecordWriter>>
        }
        class `xmlw.recordWriter` {
            <<RecordWriter>>
        }
        class `xlsxw.recordWriter` {
            <<RecordWriter>>
        }
        class `markdownw.RecordWriter` {
            <<RecordWriter>>
        }
        class `raww.recordWriter` {
            <<RecordWriter>>
        }
    }

    namespace libsq {
        class `libsq.QueryContext` {
            +source.Collection Collection
            +driver.Grips Grips
            +*ast.AST AST
        }

        class `ast.AST` {
            +*ast.Segment Root
            +Segments() []*Segment
            +Tables() []*TblSelector
        }

        class `render.Renderer` {
            +Render(ctx, *AST) string
            +dialect Dialect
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
            +[]*Table Tables
            +string DBVersion
        }

        class `metadata.Table` {
            +string Name
            +string TableType
            +[]*Column Columns
            +int64 RowCount
        }

        class `metadata.Column` {
            +string Name
            +string BaseType
            +string ColumnType
            +*sqlz.TypeParams TypeParams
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
            -ColumnTypeData data
            -string mungedName
            +Name() string
            +Kind() kind.Kind
            +Nullable() bool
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
        }
    }

    %% Notes (must be outside namespace blocks)
    note for `config.Config` "Core app config containing
     version, options, source collection"
    note for `options.Options` "Key-value pairs for
     CLI and driver settings"
    note for `run.Run` "CLI execution context with
     all injectable resources"
    note for `output.Writers` "Container for format-specific
     output writers (json, table, csv, etc.)"
    note for `drivertype.Type` "Driver type enum,
     e.g. postgres, mysql, sqlite3,
     sqlserver, csv, xlsx, json"
    note for `libsq.QueryContext` "Encapsulates context for
     SLQ query execution"
    note for `ast.AST` "Root of parsed SLQ
     query syntax tree"
    note for `render.Renderer` "Renders AST to SQL,
     customizable per dialect"
    note for `libsq.RecordWriter` "Interface for async record
     output via channels"
    note for `metadata.Source` "Database-level metadata
     (name, driver, tables)"
    note for `metadata.Table` "Table metadata
     (name, columns, row count)"
    note for `metadata.Column` "Column metadata
     (name, type, type parameters, nullable)"
    note for `record.Record` "A Record represents a row
     of data from a query result"
    note for `record.Meta` "Meta holds column metadata
     for the columns of a Record"
    note for `record.FieldMeta` "FieldMeta provides metadata
     about a result column"
    note for `postgres.driveri` "SQL drivers implement SQLDriver;
     document drivers implement Driver only"
    note for `output.RecordWriter` "Synchronous interface for
     record output to various formats"
    note for `jsonw.stdWriter` "Output writers implement
     output.RecordWriter for various formats"
    note for `kind.Kind` "Unified data type abstraction
     across all database implementations"
    note for `dialect.Dialect` "SQL dialect-specific values
     and functions for rendering"
    note for `files.Files` "Centralized API for file access:
     local, stdin, and remote HTTP"

    %% ===== RELATIONSHIPS =====
    %% Configuration relationships
    `config.Config` *-- `source.Collection` : contains
    `config.Config` *-- `options.Options` : contains

    %% CLI relationships
    `run.Run` *-- `config.Config` : contains
    `run.Run` *-- `driver.Grips` : contains
    `run.Run` *-- `driver.Registry` : contains
    `run.Run` *-- `output.Writers` : contains

    %% Source relationships
    `source.Collection` "1" *-- "*" `source.Source` : contains
    `source.Source` --> "1" `drivertype.Type` : has

    %% Driver relationships
    `driver.Registry` --> `drivertype.Type` : indexes by
    `driver.Registry` ..|> `driver.Provider` : implements
    `driver.Registry` --> `driver.Driver` : creates
    `driver.SQLDriver` --|> `driver.Driver` : extends
    `driver.SQLDriver` ..> `record.Meta` : returns via RecordMeta()
    `driver.SQLDriver` --> `render.Renderer` : uses
    `driver.Driver` ..> `source.Source` : receives
    `driver.Driver` ..> `driver.Grip` : returns
    `driver.Grips` --> `driver.Provider` : uses
    `driver.Grips` --o `driver.Grip` : caches
    `driver.Grip` ..> `source.Source` : references
    `driver.Grip` ..> `driver.SQLDriver` : references
    `driver.Grip` ..> `metadata.Source` : returns

    %% Driver implementation relationships
    `sqlite3.driveri` ..|> `driver.SQLDriver` : implements
    `rqlite.driveri` ..|> `driver.SQLDriver` : implements
    `duckdb.driveri` ..|> `driver.SQLDriver` : implements
    `postgres.driveri` ..|> `driver.SQLDriver` : implements
    `sqlserver.driveri` ..|> `driver.SQLDriver` : implements
    `mysql.driveri` ..|> `driver.SQLDriver` : implements
    `clickhouse.driveri` ..|> `driver.SQLDriver` : implements
    `oracle.driveri` ..|> `driver.SQLDriver` : implements
    `databricks.driveri` ..|> `driver.SQLDriver` : implements
    `csv.driveri` ..|> `driver.Driver` : implements
    `json.driveri` ..|> `driver.Driver` : implements
    `xlsx.Driver` ..|> `driver.Driver` : implements

    %% Output RecordWriter implementation relationships
    `jsonw.stdWriter` ..|> `output.RecordWriter` : implements
    `jsonw.lineRecordWriter` ..|> `output.RecordWriter` : implements
    `csvw.RecordWriter` ..|> `output.RecordWriter` : implements
    `tablew.recordWriter` ..|> `output.RecordWriter` : implements
    `yamlw.recordWriter` ..|> `output.RecordWriter` : implements
    `htmlw.recordWriter` ..|> `output.RecordWriter` : implements
    `xmlw.recordWriter` ..|> `output.RecordWriter` : implements
    `xlsxw.recordWriter` ..|> `output.RecordWriter` : implements
    `markdownw.RecordWriter` ..|> `output.RecordWriter` : implements
    `raww.recordWriter` ..|> `output.RecordWriter` : implements

    %% Query execution relationships
    `libsq.QueryContext` *-- `source.Collection` : contains
    `libsq.QueryContext` *-- `driver.Grips` : contains
    `libsq.QueryContext` --> `ast.AST` : uses
    `ast.AST` <.. `render.Renderer` : rendered by

    %% Metadata relationships
    `metadata.Source` "1" *-- "*" `metadata.Table` : contains
    `metadata.Table` "1" *-- "*" `metadata.Column` : contains

    %% Record relationships
    `record.Meta` "1" *-- "*" `record.FieldMeta` : contains
    `record.Meta` ..> `record.Record` : describes columns of

    %% Output relationships
    `libsq.RecordWriter` ..> `record.Record` : receives
    `libsq.RecordWriter` ..> `record.Meta` : uses
    `output.Writers` --> `output.RecordWriter` : contains
    `output.Writers` ..> `libsq.RecordWriter` : consumes

    %% Kind relationships
    `record.FieldMeta` --> `kind.Kind` : has
    `metadata.Column` --> `kind.Kind` : has

    %% Dialect relationships
    `driver.SQLDriver` --> `dialect.Dialect` : has
    `render.Renderer` --> `dialect.Dialect` : uses

    %% Files relationships
    `run.Run` *-- `files.Files` : contains
```

---

## Project Structure

```text
sq/
├── cli/                          # Command-line interface & commands
│   ├── run.go                    # Bootstrap & driver registration (FinishRunInit)
│   ├── cmd_*.go                  # Individual command implementations
│   ├── config/                   # Configuration management
│   └── output/                   # Output formatting
│
├── libsq/                        # Core library (main logic)
│   ├── driver/                   # Driver framework & registry
│   │   ├── driver.go             # Core Driver & SQLDriver interfaces
│   │   ├── registry.go           # Driver provider registry
│   │   ├── dialect/              # SQL dialect definitions
│   │   │   └── dialect.go        # Dialect struct & operations
│   │   └── grip.go               # Connection wrapper interface
│   │
│   ├── ast/                      # Abstract Syntax Tree
│   │   ├── ast.go                # Query AST structure
│   │   ├── parser.go             # Query parser
│   │   └── render/               # SQL code generator
│   │       ├── render.go         # Core rendering logic
│   │       ├── function.go       # Function rendering
│   │       └── selectcols.go     # SELECT clause rendering
│   │
│   ├── core/                     # Core utilities
│   │   ├── kind/                 # Data type abstraction layer
│   │   │   └── kind.go           # Generic Kind enum (Text, Int, Bool, etc.)
│   │   ├── sqlz/                 # SQL utilities
│   │   └── schema/               # Schema definitions
│   │
│   └── source/                   # Source definitions
│       └── drivertype/           # Driver type constants
│           └── drivertype.go     # Defines: SQLite, Rqlite, DuckDB, Pg, MSSQL, etc.
│
├── drivers/                      # Driver implementations
│   ├── sqlite3/                  # SQLite driver (embedded SQL)
│   │   ├── sqlite3.go            # Provider, driver & Dialect
│   │   └── metadata.go           # Both type mappings (kindFromDBTypeName, DBTypeForKind)
│   │
│   ├── duckdb/                   # DuckDB driver (embedded SQL)
│   │   ├── duckdb.go             # Provider & driver
│   │   ├── render.go             # Dialect
│   │   ├── metadata.go           # DBType→Kind (kindFromDBTypeName)
│   │   └── alter.go              # Kind→DBType (dbTypeNameFromKind)
│   │
│   ├── rqlite/                   # rqlite driver (SQLite SQL over HTTP)
│   │   ├── rqlite.go             # Provider, driver & Dialect
│   │   └── metadata.go           # Both type mappings (mirrors sqlite3)
│   │
│   ├── postgres/                 # PostgreSQL driver
│   │   ├── postgres.go           # Provider, driver & Dialect
│   │   ├── metadata.go           # DBType→Kind (kindFromDBTypeName)
│   │   └── render.go             # Kind→DBType (dbTypeNameFromKind)
│   │
│   ├── mysql/                    # MySQL driver
│   │   ├── mysql.go              # Provider, driver & Dialect
│   │   ├── metadata.go           # DBType→Kind
│   │   └── render.go             # Kind→DBType
│   │
│   ├── sqlserver/                # SQL Server driver
│   │   ├── sqlserver.go          # Provider, driver & Dialect
│   │   ├── metadata.go           # DBType→Kind
│   │   └── render.go             # Kind→DBType
│   │
│   ├── clickhouse/               # ClickHouse driver
│   │   ├── clickhouse.go         # Provider, driver & Dialect
│   │   ├── metadata.go           # DBType→Kind (kindFromClickHouseType)
│   │   └── render.go             # Kind→DBType
│   │
│   ├── oracle/                   # Oracle driver
│   │   ├── oracle.go             # Provider, driver & Dialect
│   │   ├── render.go             # Both type mappings & SQL rendering
│   │   └── metadata.go           # Schema extraction (data dictionary queries)
│   │
│   ├── databricks/               # Databricks driver (hosted; no transactions)
│   │   ├── databricks.go         # Provider, driver & Dialect
│   │   ├── dsn.go                # Location parameter allowlist, DSN
│   │   ├── connector.go          # Error-scrubbing connector
│   │   ├── metadata.go           # DBType→Kind (kindFromDBTypeName), information_schema
│   │   ├── ddl.go                # Kind→DBType (dbTypeForKind), CREATE/COPY/TRUNCATE/ALTER
│   │   └── write.go              # Insert bind plan, batch error classification
│   │
│   ├── csv/                      # CSV/TSV driver (document)
│   ├── json/                     # JSON/JSONA/JSONL driver (document)
│   ├── xlsx/                     # Excel driver (document)
│   └── userdriver/               # User-defined driver framework
│       └── xmlud/                # XML user driver implementation
│
└── testh/                        # Test helpers
```

> [!NOTE]
> SQLite and DuckDB are the two embedded SQL drivers: they read a local file and need no server.
> rqlite executes SQLite SQL but is a network service, so it is a client/server driver.
> Databricks is a hosted service: there is no container to test it against, and it has no
> transactions (its dialect's `TxSupport` is `TxNone`). Its `AlterTableColumnKinds` returns an
> unsupported-operation error, since Delta tables can't change a column's type in place. See
> [DRIVERS.md](./DRIVERS.md).

---

## SQL Dialects

### Dialect Definition

**Location:** [`libsq/driver/dialect/dialect.go`](../libsq/driver/dialect/dialect.go)

The `Dialect` struct defines SQL dialect-specific behavior for each database. Each SQL driver
returns one from its `Dialect()` method.

```go
type Dialect struct {
    // Placeholders returns a string a SQL placeholders string.
    // For example "(?, ?, ?)" or "($1, $2, $3), ($4, $5, $6)".
    Placeholders func(numCols, numRows int) string

    // Enquote quotes and escapes an identifier (such as a table or
    // column name). Typically double-quote, although MySQL and
    // ClickHouse use backtick.
    Enquote func(string) string

    // ExecModeFor returns the ExecMode for a SQL string. The default
    // implementation is DefaultExecModeFor, which handles standard SQL.
    ExecModeFor func(sql string) (ExecMode, error)

    // Ops maps an SLQ operator (e.g. "==" or "!=") to its SQL rendering.
    // The default implementation is DefaultOps.
    Ops map[string]string

    // Type is the dialect's driver type.
    Type drivertype.Type

    // Joins is the set of JOIN types that the dialect supports. Not all
    // drivers support each join type: MySQL lacks jointype.FullOuter.
    Joins []jointype.Type

    // StableRead describes how to read all of a table's rows in an order
    // that repeats from one read to the next. The zero value means that
    // the table is read as is, with a plain read.
    StableRead StableRead

    // MaxBatchValues is the maximum number of values in a batch insert.
    MaxBatchValues int

    // SingleWriter indicates that a database of this dialect permits only
    // one write transaction at a time, so writers must be serialized.
    SingleWriter bool

    // IntBool is true if BOOLEAN is handled as an INT by the DB driver.
    IntBool bool

    // Catalog indicates that the database supports the catalog concept,
    // in addition to schema.
    Catalog bool

    // IsRowsAffectedUnsupported indicates that this dialect does not
    // reliably report rows affected via sql.Result.RowsAffected().
    IsRowsAffectedUnsupported bool

    // TxSupport indicates whether the database driver supports
    // transactions: TxFull (the zero value), TxNoOp (the client fakes
    // them) or TxNone (BeginTx fails).
    TxSupport TxSupport
}
```

### Dialect Implementations

Every SQL driver implements `Dialect()`. The PostgreSQL implementation is representative:

**Location:** [`drivers/postgres/postgres.go`](../drivers/postgres/postgres.go), `driveri.Dialect`

```go
func (d *driveri) Dialect() dialect.Dialect {
	return dialect.Dialect{
		Type:           drivertype.Pg,
		Placeholders:   placeholders,
		Enquote:        stringz.DoubleQuote,
		MaxBatchValues: 1000,
		Ops:            dialect.DefaultOps(),
		ExecModeFor:    dialect.DefaultExecModeFor,
		Joins:          jointype.All(),
		Catalog:        true,
		StableRead:     dialect.StableRead{TxStmts: stableReadTxStmts},
	}
}
```

The other eight follow the same shape; read them in `drivers/{driver}/`. The table below is the
authoritative cross-driver comparison.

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

#### Dialect outliers

`StableRead` is set only by **PostgreSQL** and **ClickHouse**. It tells `sq diff --data` how to
read a table without a usable key in an order that repeats from one read to the next, because it
pairs such rows by position ([#1598](https://github.com/neilotoole/sq/issues/1598)). PostgreSQL
sets `TxStmts` to turn off `synchronize_seqscans` and parallel scans for the read, which covers
a sequential scan of a table, but not every view, and ClickHouse sets `OrderByColumns`,
`Unsortable`, `SortType` and `StoredOrder`, because it reads a table's parts in parallel. A new
driver whose plain table read can come back in a different order (parallel or shared scans) must
set it.
See the [`sq diff` internals](../cli/diff/README.md#stable-reads).

A few fields are set by only a few drivers. They are easy to miss when adding a driver:

- **`SingleWriter`** is true only for **SQLite**. Its rollback journal serializes writers, so
  concurrent table copies (such as those populating a cross-source join DB) otherwise contend on
  the file lock and fail with "database is locked" ([#975](https://github.com/neilotoole/sq/issues/975)).
- **`IsRowsAffectedUnsupported`** is true only for **ClickHouse**, which always returns 0 from
  `sql.Result.RowsAffected()` for INSERT, UPDATE and DELETE because of protocol-level limits.
  Callers must read a 0 from `ExecSQL` as "unknown", not "zero rows".
- **`Enquote`** is a plain `stringz.DoubleQuote` for every driver except MySQL and Databricks
  (backtick), **ClickHouse**, which backtick-quotes and also doubles backslashes because it reads
  backslash escapes inside a quoted identifier, and **Oracle**, which double-quotes _and_
  uppercases, because Oracle stores quoted identifiers case-sensitively while folding unquoted ones
  to uppercase.
- **`TxSupport`** is `TxFull` (real transactions) for every driver except **ClickHouse** and
  **rqlite** (`TxNoOp`: the client fakes transactions) and **Databricks** (`TxNone`: `BeginTx`
  fails). For those three, `libsq.DBWriter` writes through one pinned connection without a
  transaction. `driver.DefaultNewBatchInsert` counts the affected rows the driver reports, or, for
  a dialect that sets `CountSubmittedRows` (Databricks, whose driver reports a missing count as
  0), the rows of each batch the server acknowledged. A driver can classify a failed batch's
  error as rejected, unconfirmed or local (Databricks implements
  `driver.ExecErrClassifierProvider`; without one, a failure after submission is unconfirmed). A
  failed write isn't rolled back, so its error says what was written:
  `insert into <tbl>: N rows written[; M rows in an unconfirmed batch][; the table may have been
  created by this command]: <cause>`. ClickHouse uses its own batch inserter, which counts a
  failed send as unconfirmed unless the server rejected it.
- **`MaxBatchValues`** is a count of values. **Databricks** also caps the combined size of a
  statement's parameters, so its driver implements `driver.BatchByteLimiter`, which
  `DefaultNewBatchInsert` honors by splitting a batch early.
- **`ExecModeFor`** is `dialect.DefaultExecModeFor` for every driver except **Databricks**, whose
  `execModeFor` (`drivers/databricks/exec.go`) sends statements that return rows on Databricks,
  such as `SHOW`, `DESCRIBE`, `OPTIMIZE` and `VACUUM`, to query mode. It classifies a statement
  after a `WITH` clause by its outer verb, and `EXECUTE IMMEDIATE` by its literal statement.

---

## Data Type System

### Generic Type Abstraction (Kind)

**Location:** [`libsq/core/kind/kind.go`](../libsq/core/kind/kind.go)

The `Kind` type provides a generic abstraction over all data types. This is the canonical type
system that all drivers map to and from:

```go
type Kind int

const (
    Unknown  Kind = iota // 0: unknown kind
    Null                 // 1: NULL
    Text                 // 2: text/string
    Int                  // 3: integer
    Float                // 4: floating point
    Decimal              // 5: decimal
    Bool                 // 6: boolean
    Bytes                // 7: bytes/BLOB
    Datetime             // 8: date + time
    Date                 // 9: date only
    Time                 // 10: time only
    UUID                 // 11: UUID, canonical text is lowercase 8-4-4-4-12 hex
)
```

### Type Mapping Architecture

Each SQL driver implements **bidirectional type mapping**:

1. **DB Type → Kind**: used during schema inspection, typically `kindFromDBTypeName`.
2. **Kind → DB Type**: used during table creation, typically `dbTypeNameFromKind`.

Three drivers deviate from those names: ClickHouse uses `kindFromClickHouseType`, SQLite and
rqlite both export `DBTypeForKind` (the sqlite3 one is called by other packages), and Databricks
uses `dbTypeForKind`. See the [file reference](#file-reference) for where each lives.

#### Worked example: PostgreSQL

**DB Type → Kind.** The driver receives a database type name from the `database/sql` column
metadata and maps it onto a `Kind`. Excerpt from
[`drivers/postgres/metadata.go`](../drivers/postgres/metadata.go), `kindFromDBTypeName`:

```go
func kindFromDBTypeName(log *slog.Logger, colName, dbTypeName string) kind.Kind {
	var knd kind.Kind
	dbTypeName = strings.ToUpper(dbTypeName)

	switch dbTypeName {
	default:
		log.Warn(
			"Unknown Postgres column type: using alt type",
			lga.DBType, dbTypeName,
			lga.Col, colName,
			lga.Alt, kind.Unknown,
		)
		knd = kind.Unknown
	case "INT", "INTEGER", "INT2", "INT4", "INT8", "SMALLINT", "BIGINT":
		knd = kind.Int
	case "CHAR", "CHARACTER", "VARCHAR", "TEXT", "BPCHAR", "CHARACTER VARYING":
		knd = kind.Text
	case "BOOL", "BOOLEAN":
		knd = kind.Bool
	// ... remaining cases
	}

	return knd
}
```

**Kind → DB Type.** The reverse direction is a total function over `Kind`, used to emit DDL.
From [`drivers/postgres/render.go`](../drivers/postgres/render.go), `dbTypeNameFromKind`:

```go
func dbTypeNameFromKind(knd kind.Kind) string {
	switch knd { //nolint:exhaustive
	default:
		panic(fmt.Sprintf("unsupported datatype {%s}", knd))
	case kind.Unknown:
		return "TEXT"
	case kind.Text:
		return "TEXT"
	case kind.Int:
		return "BIGINT"
	case kind.Float:
		return "DOUBLE PRECISION"
	// ... remaining cases
	}
}
```

Alongside it, each driver keeps a `createTblKindDefaults` map supplying the `DEFAULT` clause per
`Kind`, because the sensible default is dialect-specific (Postgres uses `DEFAULT 'epoch'::date`
for `kind.Date`; Oracle cannot use `EMPTY_BLOB()` as a default at all).

#### Kind → native type, all drivers

This is what `dbTypeNameFromKind` (or `DBTypeForKind`, or `dbTypeForKind`) returns for each
`Kind`:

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
| `Time`     | `TIME`          | `TIME`          | `TIME`          | `TIME`             | `TIME`             | `TIME`       | `DateTime`      | `TIMESTAMP`      | `STRING`        |
| `UUID`     | `UUID TEXT`[^1] | `UUID TEXT`[^1] | `UUID`          | `UUID`             | `UNIQUEIDENTIFIER` | `CHAR(36)`   | `UUID`          | `VARCHAR2(36)`   | `STRING`        |

[^1]: The CREATE TABLE builders, `AlterTableAddColumn` and the `AlterTableColumnKinds` rebuild
    of SQLite and rqlite append `COLLATE NOCASE`, so the column is declared
    `UUID TEXT COLLATE NOCASE`. The declared type contains `TEXT`, so the column has TEXT
    affinity, and SQLite stores a non-UUID value such as `00123` unchanged. When the rebuild
    changes a UUID column to another kind, it removes the `COLLATE NOCASE`, so the column is
    declared as `CREATE TABLE` would declare that kind.

Notes on the gaps that table papers over:

- **No native `Time`.** ClickHouse and Oracle have no standalone time type, so both widen
  `kind.Time` to a datetime. Round-tripping a time-only value through either engine is lossy.
  Databricks has none either, and stores `kind.Time` as `STRING`, so it reads back as text.
- **No native `Bool`.** SQL Server uses `BIT`; MySQL uses `TINYINT(1)`; Oracle emulates with
  `NUMBER(1,0)`. MySQL and Oracle therefore set `IntBool: true` in their dialect so that value
  scanning reads the column as an integer.
- **No native `Bytes`.** ClickHouse stores binary data as `String`.
- **No native `UUID`.** SQLite and rqlite declare the column `UUID TEXT` (TEXT affinity, with
  `COLLATE NOCASE`); MySQL uses `CHAR(36)`; Oracle uses `VARCHAR2(36)`; Databricks uses `STRING`.
  MariaDB has a native `UUID` type, but sq doesn't use it when creating a table: it uses
  `CHAR(36)`, as for MySQL.
- **`Unknown` and `Null`** are handled inconsistently by design. SQLite, rqlite, DuckDB,
  ClickHouse, Oracle and Databricks fall back to their text type; PostgreSQL and SQL Server map
  `Unknown` to text but panic on `Null`; MySQL panics on both. A driver only meets `Null` or
  `Unknown` here if an earlier stage failed to resolve a column's kind, so the panic is a
  deliberate assertion.
- **Oracle `NUMBER`** is ambiguous on the wire: a computed `NUMBER` carries no precision or scale,
  so `kindFromDBTypeName` cannot tell an integer from a fractional value and returns
  `kind.Decimal`. See `kindFromOracleNumber` and
  [#844](https://github.com/neilotoole/sq/issues/844).

### Type System Integration Points

1. **Column Type Detection** (during schema inspection)
   - Driver queries database metadata
   - Converts DB-specific types to `Kind` using `kindFromDBTypeName()`
   - Stores in schema metadata

2. **Table Creation**
   - Input: `schema.Table` with `Col.Kind` values
   - Uses `dbTypeNameFromKind()` to generate CREATE TABLE DDL
   - Each driver generates its own SQL dialect

3. **Value Scanning**
   - `RecordMeta()` creates scanners based on column `Kind`
   - Handles database-specific quirks (e.g., MySQL BOOLEAN as INT)

---

## Driver Framework

### Core Interfaces

**Location:** [`libsq/driver/driver.go`](../libsq/driver/driver.go)

#### Provider Interface (Factory Pattern)

```go
type Provider interface {
    // DriverFor creates a Driver instance for the given type
    DriverFor(typ drivertype.Type) (Driver, error)
}
```

Each driver package implements a `Provider` struct that acts as a factory.

#### Driver Interface (Base)

```go
type Driver interface {
    // Open opens a connection to the data source
    Open(ctx context.Context, src *source.Source) (Grip, error)

    // Ping verifies connectivity to the data source
    Ping(ctx context.Context, src *source.Source) error

    // DriverMetadata returns metadata about the driver
    DriverMetadata() Metadata

    // ValidateSource validates and normalizes a source
    ValidateSource(src *source.Source) (*source.Source, error)
}
```

#### SQLDriver Interface (SQL-specific)

```go
type SQLDriver interface {
    Driver

    // Dialect returns the SQL dialect for this driver
    Dialect() dialect.Dialect

    // Renderer returns the SQL renderer with any overrides
    Renderer() *render.Renderer

    // Schema operations
    CurrentSchema(ctx context.Context, db sqlz.DB) (string, error)
    ListSchemas(ctx context.Context, db sqlz.DB) ([]string, error)

    // Metadata operations
    TableColumnTypes(ctx context.Context, db sqlz.DB, tblName string) ([]*sql.ColumnType, error)
    RecordMeta(ctx context.Context, colTypes []*sql.ColumnType) (record.Meta, NewRecordFunc, error)

    // DDL operations
    CreateTable(ctx context.Context, db sqlz.DB, tblDef *schema.Table) error
    AlterTableAddColumn(ctx context.Context, db sqlz.DB, tblName, colName string, knd kind.Kind) error
    DropTable(ctx context.Context, db sqlz.DB, tbl string, ifExists bool) error

    // Insert operations
    PrepareInsertStmt(ctx context.Context, db sqlz.DB, destTbl string,
                     destCols []string, numRows int) (*StmtExecer, error)
    PrepareUpdateStmt(ctx context.Context, db sqlz.DB, destTbl string,
                     destCols []string, where string) (*StmtExecer, error)

    // ... 10+ other methods for various SQL operations
}
```

### Driver Registration

**Location:** [`cli/run.go`](../cli/run.go), `FinishRunInit`

Driver providers are registered during application bootstrap. Every driver `sq` ships is wired up
here, so this function is the definitive list:

```go
func FinishRunInit(ctx context.Context, ru *run.Run) error {
	// ... setup elided

	ru.DriverRegistry = driver.NewRegistry(log)
	dr := ru.DriverRegistry

	ru.Grips = driver.NewGrips(dr, ru.Files, ru.SecretRegistry, scratchSrcFunc)

	// SQL drivers.
	dr.AddProvider(drivertype.SQLite, &sqlite3.Provider{Log: log})
	dr.AddProvider(drivertype.Rqlite, &rqlite.Provider{Log: log})
	dr.AddProvider(drivertype.DuckDB, &duckdb.Provider{Log: log})
	dr.AddProvider(drivertype.Pg, &postgres.Provider{Log: log})
	dr.AddProvider(drivertype.MSSQL, &sqlserver.Provider{Log: log})
	dr.AddProvider(drivertype.MySQL, &mysql.Provider{Log: log})
	dr.AddProvider(drivertype.ClickHouse, &clickhouse.Provider{Log: log})
	dr.AddProvider(drivertype.Oracle, &oracle.Provider{Log: log})
	dr.AddProvider(drivertype.Databricks, &databricks.Provider{Log: log})

	// Document drivers. Note that one provider can serve several types,
	// and that each registers a detector so that `sq add` can infer the
	// type from the file itself.
	csvp := &csv.Provider{Log: log, Ingester: ru.Grips, Files: ru.Files}
	dr.AddProvider(drivertype.CSV, csvp)
	dr.AddProvider(drivertype.TSV, csvp)
	ru.Files.AddDriverDetectors(csv.DetectCSV, csv.DetectTSV)

	jsonp := &json.Provider{Log: log, Ingester: ru.Grips, Files: ru.Files}
	dr.AddProvider(drivertype.JSON, jsonp)
	dr.AddProvider(drivertype.JSONA, jsonp)
	dr.AddProvider(drivertype.JSONL, jsonp)
	sampleSize := driver.OptIngestSampleSize.Get(cfg.Options)
	ru.Files.AddDriverDetectors(
		json.DetectJSON(sampleSize),
		json.DetectJSONA(sampleSize),
		json.DetectJSONL(sampleSize),
	)

	dr.AddProvider(drivertype.XLSX, &xlsx.Provider{Log: log, Ingester: ru.Grips, Files: ru.Files})
	ru.Files.AddDriverDetectors(xlsx.DetectXLSX)

	// User-defined drivers, from config.
	for _, udd := range cfg.Ext.UserDrivers {
		// ...
		ru.DriverRegistry.AddProvider(drivertype.Type(udd.Name), udp)
	}

	return nil
}
```

SQL drivers take only a logger. Document drivers additionally take an `Ingester` and `Files`,
because they ingest into a scratch database rather than querying in place.

### Example: PostgreSQL Driver Structure

**Location:** [`drivers/postgres/postgres.go`](../drivers/postgres/postgres.go)

```go
// Provider is the factory
type Provider struct {
    Log *slog.Logger
}

func (p *Provider) DriverFor(typ drivertype.Type) (driver.Driver, error) {
    if typ != drivertype.Pg {
        return nil, errz.Errorf("unsupported driver type {%s}", typ)
    }
    return &driveri{log: p.Log}, nil
}

// driveri implements SQLDriver interface
type driveri struct {
    log *slog.Logger
}

// SQLDriver method implementations
func (d *driveri) DriverMetadata() driver.Metadata {
    return driver.Metadata{
        Type:        drivertype.Pg,
        Description: "PostgreSQL",
        Doc:         "https://github.com/jackc/pgx",
        IsSQL:       true,
        DefaultPort: 5432,
    }
}

func (d *driveri) Dialect() dialect.Dialect {
    // Returns PostgreSQL-specific dialect (see SQL Dialects section)
}

func (d *driveri) Renderer() *render.Renderer {
    r := render.NewDefaultRenderer()
    // Customize function names
    r.FunctionNames[ast.FuncNameSchema] = "current_schema"
    r.FunctionNames[ast.FuncNameCatalog] = "current_database"
    return r
}

func (d *driveri) Open(ctx context.Context, src *source.Source,
    _ driver.AccessMode) (driver.Grip, error) {
    // Opens PostgreSQL connection
}

func (d *driveri) CreateTable(ctx context.Context, db sqlz.DB, tblDef *schema.Table) error {
    // Generates and executes CREATE TABLE statement
}

// ... 20+ other SQLDriver methods
```

---

## Query Building & Rendering

### AST (Abstract Syntax Tree)

**Location:** `libsq/ast/ast.go`

`sq` parses queries into an AST structure:

```text
SelectNode (root)
  ├─ TblSelectorNode (FROM table)
  ├─ Columns (SELECT columns)
  │   ├─ ColSelectorNode
  │   └─ FuncNode
  ├─ WhereNode (WHERE conditions)
  │   └─ OperatorNode
  ├─ GroupByNode (GROUP BY)
  ├─ HavingNode (HAVING)
  ├─ OrderByNode (ORDER BY)
  │   └─ OrderByTermNode
  ├─ JoinNode[] (JOINs)
  │   ├─ JoinConstraintNode
  │   └─ TblSelectorNode
  └─ RowRangeNode (LIMIT/OFFSET)

ExprNode (expressions)
  ├─ FuncNode (function calls)
  ├─ OperatorNode (operators)
  ├─ LiteralNode (values)
  └─ SelectorNode (columns)
```

### Renderer (AST → SQL)

**Location:** `libsq/ast/render/render.go`

The `Renderer` struct holds dialect-specific rendering functions:

```go
type Renderer struct {
    // Dialect provides DB-specific operations
    Dialect dialect.Dialect

    // FunctionNames maps AST function names to SQL function names
    // e.g., FuncNameSchema → "current_schema" (Postgres) or "DATABASE" (MySQL)
    FunctionNames map[string]string

    // FunctionOverrides provides custom function rendering
    FunctionOverrides map[string]FuncRenderer

    // Other rendering customizations
    // ...
}

type FuncRenderer func(ctx *Context, fn *ast.FuncNode) (string, error)
```

#### Rendering Process

1. **Parse Query** → AST (SLQ syntax → SelectNode tree)
2. **Build Context** → Includes dialect, args, fragments
3. **Render Fragments**:
   - Columns → `SelectCols()`
   - From → `FromTable()`
   - Where → `Where()`
   - Joins → `Join()`
   - Group By → `GroupBy()`
   - Order By → `OrderBy()`
4. **Assemble SQL** → Combine fragments into final SQL string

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
them. The moved `ORDER BY` sorts on the subquery's columns by name, and so does `rownum()`. The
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

#### Custom Rendering per Driver

Each driver can customize the renderer by overriding function names or supplying a render func.

**PostgreSQL** ([`drivers/postgres/postgres.go`](../drivers/postgres/postgres.go), `driveri.Renderer`):

```go
func (d *driveri) Renderer() *render.Renderer {
	r := render.NewDefaultRenderer()
	r.FunctionNames[ast.FuncNameSchema] = "current_schema"
	r.FunctionNames[ast.FuncNameCatalog] = "current_database"
	// avg() returns a portable float64 instead of Postgres's native numeric
	// (which sq surfaces as a decimal.Decimal). See issue #594.
	r.FunctionOverrides[ast.FuncNameAvg] = render.FuncOverrideCastResult("DOUBLE PRECISION")
	// ... further overrides
	return r
}
```

**MySQL** ([`drivers/mysql/mysql.go`](../drivers/mysql/mysql.go), `driveri.Renderer`):

```go
func (d *driveri) Renderer() *render.Renderer {
	r := render.NewDefaultRenderer()
	r.FunctionNames[ast.FuncNameSchema] = "DATABASE"
	r.FunctionOverrides[ast.FuncNameAvg] = renderFuncAvg
	// ... further overrides
	return r
}
```

**SQLite** and **rqlite** go further: neither engine has a real schema or catalog concept, so both
substitute a SQL fragment for `schema()` rather than renaming a function:

```go
const schemaFrag = `(SELECT name FROM pragma_database_list ORDER BY seq limit 1)`
r.FunctionOverrides[ast.FuncNameSchema] = render.FuncOverrideString(schemaFrag)
```

This lets each database have its own SQL generation logic while sharing the common AST structure.
Overrides also carry cross-driver harmonization: `avg()` is cast to a float and `sum()` to a
decimal on the engines whose native return type would otherwise differ (issues
[#594](https://github.com/neilotoole/sq/issues/594) and
[#839](https://github.com/neilotoole/sq/issues/839)).

---

## Extension Guide

### Adding a New SQL Database Driver

This guide walks the [`oracle`](../drivers/oracle) driver, which is a good reference because it
has to work around more engine quirks than most. Read it
alongside the source; every excerpt below is real code, so when the two disagree, the source wins.

For the full list of artifacts a new driver must ship (not just code), see the
[driver ship checklist](DRIVERS.md#driver-ship-checklist) in DRIVERS.md.

#### Step 1: Create the driver package

```text
drivers/oracle/
├── oracle.go      # Provider, driveri, DriverMetadata, Dialect, Open
├── grip.go        # Grip implementation (connection wrapper)
├── metadata.go    # Schema introspection via the data dictionary
├── render.go      # Both type mappings & SQL rendering
├── errors.go      # Driver-specific error wrapping
├── internal_test.go # Exports unexported funcs to the external test package
└── oracle_test.go   # Integration tests
```

See [DRIVERS.md](DRIVERS.md#package-structure) for the conventional package layout and the
`internal_test.go` export pattern.

#### Step 2: Define the driver type

**File:** [`libsq/source/drivertype/drivertype.go`](../libsq/source/drivertype/drivertype.go)

```go
// Oracle is for Oracle Database.
Oracle = Type("oracle")
```

The string value is load-bearing: it is the value shown by `sq driver ls`, the connection URL
scheme, and the `sakiladb/{driver}` Docker image name.

#### Step 3: Implement Provider and Driver

**File:** [`drivers/oracle/oracle.go`](../drivers/oracle/oracle.go)

The `Provider` is a factory that returns a driver for its one type:

```go
type Provider struct {
	Log *slog.Logger
}

// DriverFor implements driver.Provider.
func (p *Provider) DriverFor(typ drivertype.Type) (driver.Driver, error) {
	if typ != drivertype.Oracle {
		return nil, errz.Errorf("unsupported driver type {%s}", typ)
	}

	return &driveri{log: p.Log}, nil
}

var _ driver.SQLDriver = (*driveri)(nil)

// driveri is the Oracle implementation of driver.Driver.
type driveri struct {
	log *slog.Logger
}
```

`DriverMetadata` describes the driver to `sq driver ls`:

```go
func (d *driveri) DriverMetadata() driver.Metadata {
	return driver.Metadata{
		Type:        drivertype.Oracle,
		Description: "Oracle",
		Doc:         "https://github.com/sijms/go-ora",
		IsSQL:       true,
		DefaultPort: 1521,
	}
}
```

`Dialect` is covered in [SQL Dialects](#sql-dialects) above. `Open` connects, pings to capture the
server version, and wraps the handle in a `Grip`:

```go
func (d *driveri) Open(ctx context.Context, src *source.Source, _ driver.AccessMode) (driver.Grip, error) {
	lg.FromContext(ctx).Debug(lgm.OpenSrc, lga.Src, src)

	db, err := d.doOpen(ctx, src)
	if err != nil {
		return nil, err
	}

	ver, err := driver.OpeningPing(ctx, src, db, d.DBSemver)
	if err != nil {
		return nil, err
	}

	g := &grip{log: d.log, db: db, src: src, drvr: d}
	g.semver.Prime(ver)
	return g, nil
}
```

> [!NOTE]
> `Open` takes a `driver.AccessMode`. The Oracle driver ignores it (hence the `_`), but embedded
> file-based drivers such as DuckDB use it to open read-only versus read-write.

#### Step 4: Define the type mapping

**File:** [`drivers/oracle/render.go`](../drivers/oracle/render.go)

Implement both directions, as described in
[Type Mapping Architecture](#type-mapping-architecture). Oracle shows why this is rarely a flat
lookup: `NUMBER` carries no precision or scale when it is computed, so `kindFromDBTypeName`
delegates to `kindFromOracleNumber` and falls back to `kind.Decimal`
([#844](https://github.com/neilotoole/sq/issues/844)).

```go
func kindFromDBTypeName(log *slog.Logger, colName, dbTypeName string) kind.Kind {
	dbTypeName = strings.ToUpper(dbTypeName)

	// NUMBER's kind depends on its precision/scale, so it's parsed
	// specially before the generic param-strip below.
	if strings.HasPrefix(dbTypeName, "NUMBER(") {
		return kindFromOracleNumber(dbTypeName)
	}

	// Strip parameter parens so e.g. "VARCHAR2(91)" or
	// "TIMESTAMP(6) WITH TIME ZONE" match their bare form below.
	dbTypeName = stripTypeParams(dbTypeName)

	switch dbTypeName {
	case "VARCHAR2", "NVARCHAR2", "CHAR", "NCHAR", "VARCHAR", "LONG", "LONGVARCHAR":
		return kind.Text
	// ... remaining cases
	}
}
```

The reverse direction must cover every `Kind`, substituting where the engine has no native type:

```go
func dbTypeNameFromKind(knd kind.Kind) string {
	switch knd {
	case kind.Bool:
		// Oracle has no native BOOLEAN type, use NUMBER(1,0)
		return "NUMBER(1,0)"
	case kind.Time:
		// Oracle has no standalone TIME type, use TIMESTAMP
		return "TIMESTAMP"
	// ... remaining cases
	}
	return "VARCHAR2(4000)"
}
```

When you substitute like this, check whether the dialect needs a matching flag. Because Oracle
emulates `BOOLEAN` as `NUMBER(1,0)`, its dialect sets `IntBool: true` so value scanning reads the
column as an integer.

#### Step 5: Register the driver

**File:** [`cli/run.go`](../cli/run.go), in `FinishRunInit`

```go
import "github.com/neilotoole/sq/drivers/oracle"

dr.AddProvider(drivertype.Oracle, &oracle.Provider{Log: log})
```

Unlike document drivers, a SQL driver's provider needs no `Ingester` or `Files`, because it
queries the source in place rather than ingesting it into a scratch database.

#### Step 6: Testing

Drivers are tested through the `testh` harness. See [DRIVERS.md](DRIVERS.md) and
[SAKILA.md](SAKILA.md); for SQL drivers this means a `sakiladb/{driver}` image carrying the Sakila
dataset, so the same integration suite runs against every engine.

Unexported functions such as `kindFromDBTypeName` are reached from the external test package via
the `internal_test.go` export pattern documented in
[DRIVERS.md](DRIVERS.md#test-file-organization).

#### Step 7: Documentation and agent skill

Complete the [driver ship checklist](DRIVERS.md#driver-ship-checklist): an sq.io page under
`site/content/en/docs/drivers/`, plus `skills/sq/references/{driver}.md` and an entry in
`skills/sq/SKILL.md`.

### Adding a New Data Type

These steps add support for a new data type, such as `JSON` or `Geometry`. Steps 1 to 3 cover
the driver side. Step 4 lists the rest of what a new kind touches: `UUID` (kind 11) needed all of
it.

#### Step 1: Add to Kind Enum

**File:** `libsq/core/kind/kind.go`

```go
const (
    Unknown Kind = iota // 0
    Null                // 1
    // ... existing kinds, through UUID (11)
    Geometry            // 12: new kind
)

func (k Kind) String() string {
    switch k {
    // ... existing cases
    case Geometry:
        return "geometry"
    default:
        return "unknown"
    }
}

func (k Kind) MarshalText() ([]byte, error) {
    // Add marshaling for new types
    switch k {
    case Geometry:
        return []byte("geometry"), nil
    // ... existing cases
    }
}
```

#### Step 2: Update Each Driver

For **each** SQL driver, update the type mapping functions:

**PostgreSQL** (`drivers/postgres/metadata.go`):

```go
func kindFromDBTypeName(log *slog.Logger, colName, dbTypeName string) kind.Kind {
    switch strings.ToUpper(dbTypeName) {
    // ... existing cases
    case "GEOMETRY", "GEOGRAPHY":
        return kind.Geometry
    // ... rest of cases
    }
}
```

**PostgreSQL** (`drivers/postgres/render.go`):

```go
func dbTypeNameFromKind(knd kind.Kind) string {
    switch knd {
    // ... existing cases
    case kind.Geometry:
        return "GEOMETRY"
    // ... rest of cases
    }
}
```

**MySQL** (`drivers/mysql/metadata.go`):

```go
func kindFromDBTypeName(colName, dbTypeName string) kind.Kind {
    dbTypeName = strings.ToUpper(dbTypeName)
    switch {
    // ... existing cases
    case strings.HasPrefix(dbTypeName, "GEOMETRY"),
         strings.HasPrefix(dbTypeName, "POINT"),
         strings.HasPrefix(dbTypeName, "POLYGON"):
        return kind.Geometry
    // ... rest of cases
    }
}
```

**MySQL** (`drivers/mysql/render.go`):

```go
func dbTypeNameFromKind(knd kind.Kind) string {
    switch knd {
    // ... existing cases
    case kind.Geometry:
        return "GEOMETRY"
    // ... rest of cases
    }
}
```

Repeat for every SQL driver: `sqlite3`, `rqlite`, `duckdb`, `postgres`, `sqlserver`, `mysql`,
`clickhouse`, `oracle` and `databricks`. A new `Kind` is only as good as its least-complete driver,
so an engine with no native equivalent still needs a deliberate substitution (as Oracle does for
`kind.Bool`) rather than being skipped.

#### Step 3: Update Value Scanning

If the new type requires special scanning logic, update:

**File:** `drivers/postgres/metadata.go` (or respective driver)

```go
func (d *driveri) RecordMeta(ctx context.Context,
                             colTypes []*sql.ColumnType) (record.Meta, NewRecordFunc, error) {
    // ... existing code

    for i, colType := range colTypes {
        knd := kindFromDBTypeName(d.log, colType.Name(), colType.DatabaseTypeName())

        // Special handling for new types
        switch knd {
        case kind.Geometry:
            scanDests[i] = &[]byte{}  // Scan as bytes
        default:
            // ... existing logic
        }
    }
}
```

#### Step 4: Update Ingest, Output and the Rest

A new kind reaches further than the drivers. Check each of these:

- **Ingest detection:** `kind.Detector` in `libsq/core/kind/detect.go`, and its munge func, if
  ingested values need to be normalized.
- **Header row detection:** CSV and XLSX compare the kinds of the first row with those of the
  rest (`calcKindHash` in `drivers/csv/detect_header.go`, `uuidAsText` in
  `drivers/xlsx/detect.go`). A kind that free text can't be mistaken for may need to count as
  `Text` there.
- **Output writers:** the record writers under `cli/output/` that switch on kind, such as
  `tablew`, `xlsxw`, `xmlw` and `yamlw`.
- **Insert munging:** `DefaultInsertMungeFunc` and `mungeSetZeroValue` in
  `libsq/driver/record.go`. The MySQL driver has its own copies, `newInsertMungeFunc` and
  `mungeSetZeroValue` in `drivers/mysql/metadata.go`, which need the same change. The Databricks
  driver's `mungeFunc` never substitutes zero values, and its bind plan (`bindFor`, both in
  `drivers/databricks/write.go`) keys on the destination column's native type, not its kind.
- **Column defaults:** the `createTblKindDefaults` map of each driver that has one.
- **SQLite and rqlite table rebuild:** `AlterTableColumnKinds` in `drivers/sqlite3/alter.go` and
  `drivers/rqlite/rqlite.go`, if the kind's column declaration carries more than a type name.
- **Ingest cache version:** if ingest output changes, bump `cacheDBName` in
  `libsq/files/cache.go`, so that sources ingested by an older version are ingested again.

### Adding a Non-SQL Document Driver

Document drivers do not execute queries against the source. They **ingest** it into a scratch
database and hand back a `Grip` pointing at that. This guide walks the [`csv`](../drivers/csv)
driver, which is the simplest complete example; [`json`](../drivers/json) and
[`xlsx`](../drivers/xlsx) follow the same shape.

#### Step 1: Create the driver package

```text
drivers/csv/
├── csv.go                  # Provider, driveri, DriverMetadata, Open
├── ingest.go               # Reads the source into the scratch DB
├── insert.go               # Batch insert machinery
├── detect_type.go          # DetectCSV / DetectTSV (files.TypeDetectFunc)
├── detect_header.go        # Header-row heuristic
├── detect_field_kinds.go   # Per-column kind.Kind inference
└── csv_test.go             # Tests
```

#### Step 2: Implement the driver

**File:** [`drivers/csv/csv.go`](../drivers/csv/csv.go)

A document `Provider` takes an `Ingester` and `Files` in addition to the logger. One provider can
serve several driver types; the CSV provider serves both `csv` and `tsv`:

```go
type Provider struct {
	Log      *slog.Logger
	Ingester driver.GripOpenIngester
	Files    *files.Files
}

// DriverFor implements driver.Provider.
func (d *Provider) DriverFor(typ drivertype.Type) (driver.Driver, error) {
	switch typ { //nolint:exhaustive
	case drivertype.CSV:
		return &driveri{log: d.Log, typ: drivertype.CSV, ingester: d.Ingester, files: d.Files}, nil
	case drivertype.TSV:
		return &driveri{log: d.Log, typ: drivertype.TSV, ingester: d.Ingester, files: d.Files}, nil
	}

	return nil, errz.Errorf("unsupported driver type {%s}", typ)
}
```

Because one `driveri` serves two types, it carries its type and branches in `DriverMetadata`.
Note `Monotable: true`: a CSV file is a single table, unlike a SQL source or an XLSX workbook.

```go
func (d *driveri) DriverMetadata() driver.Metadata {
	md := driver.Metadata{Type: d.typ, Monotable: true}
	if d.typ == drivertype.CSV {
		md.Description = "Comma-Separated Values"
		md.Doc = "https://en.wikipedia.org/wiki/Comma-separated_values"
	} else {
		md.Description = "Tab-Separated Values"
		md.Doc = "https://en.wikipedia.org/wiki/Tab-separated_values"
	}
	return md
}
```

`Open` is where document drivers diverge from SQL drivers. Rather than connecting, it hands an
ingest func to `OpenIngest`, which manages the scratch database and the ingest cache:

```go
func (d *driveri) Open(ctx context.Context, src *source.Source, _ driver.AccessMode) (driver.Grip, error) {
	log := lg.FromContext(ctx)
	log.Debug(lgm.OpenSrc, lga.Src, src)

	g := &grip{
		log:   d.log,
		src:   src,
		files: d.files,
	}

	allowCache := driver.OptIngestCache.Get(options.FromContext(ctx))

	ingestFn := func(ctx context.Context, destGrip driver.Grip) error {
		log.Debug("Ingest func invoked", lga.Src, src)
		return d.ingestCSV(ctx, src, destGrip)
	}

	var err error
	if g.impl, err = d.ingester.OpenIngest(ctx, src, allowCache, ingestFn); err != nil {
		return nil, err
	}

	return g, nil
}
```

Note that a document driver implements `driver.Driver`, not `driver.SQLDriver`: it has no
`Dialect` and no `Kind`→DB-type mapping of its own. The scratch database it ingests into supplies
those. What it does need is the opposite inference, guessing a `kind.Kind` per column from the
raw data, which is what `detect_field_kinds.go` does.

#### Step 3: Implement detection

**File:** [`drivers/csv/detect_type.go`](../drivers/csv/detect_type.go)

Detection lets `sq add` infer a source's type from the file itself. A detector implements
`files.TypeDetectFunc` and returns a type plus a confidence score, so that competing detectors can
be ranked:

```go
var (
	_ files.TypeDetectFunc = DetectCSV
	_ files.TypeDetectFunc = DetectTSV
)

// DetectCSV implements files.TypeDetectFunc.
func DetectCSV(ctx context.Context, newRdrFn files.NewReaderFunc) (detected drivertype.Type, score float32,
	err error,
) {
	return detectType(ctx, drivertype.CSV, newRdrFn)
}
```

The shared `detectType` opens a reader, parses a sample with the appropriate delimiter, and scores
the result. A format with magic bytes (as XLSX has) can be far more decisive than CSV, which has
to guess from structure.

#### Step 4: Register the driver

**File:** [`cli/run.go`](../cli/run.go), in `FinishRunInit`

Register the provider for each type it serves, then register its detectors:

```go
csvp := &csv.Provider{Log: log, Ingester: ru.Grips, Files: ru.Files}
dr.AddProvider(drivertype.CSV, csvp)
dr.AddProvider(drivertype.TSV, csvp)
ru.Files.AddDriverDetectors(csv.DetectCSV, csv.DetectTSV)
```

---

## Key Design Patterns

### 1. Provider/Factory Pattern

- `Provider` interface creates `Driver` instances
- Enables lazy instantiation and polymorphism
- Supports dependency injection

### 2. Strategy Pattern (Dialect)

- `Dialect` encapsulates database-specific behavior
- Placeholders, quoting, operators vary by database
- Renderer uses Dialect for code generation

### 3. Adapter Pattern (Kind)

- `Kind` provides universal type abstraction
- Each driver adapts DB types ↔ Kind
- Enables cross-database operations

### 4. Template Method (Rendering)

- Base `Renderer` provides structure
- Drivers override specific methods
- Flexible for future extensions

### 5. Bridge Pattern (Grip)

- `Grip` decouples driver from connection
- Allows multiple connection implementations
- Supports caching, pooling, transformation

---

## File Reference

Symbol names are given instead of line numbers, because line numbers go stale on the next edit.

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

`Dialect` is always the `driveri.Dialect` method in the listed file.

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

Paths in the last two columns are relative to the driver's own package directory.

---

## Summary

The `sq` architecture is built on several key principles:

1. **Universal Type Abstraction**: The `Kind` enum provides a common type system that all
   drivers map to, enabling cross-database compatibility.

2. **Dialect-Aware Rendering**: Each database defines its `Dialect` with specific placeholder
   styles, quoting rules, and operator mappings. The renderer uses these to generate correct SQL.

3. **Pluggable Driver System**: The Provider/Factory pattern with centralized registration makes
   it easy to add new databases and document formats.

4. **Bidirectional Type Mapping**: Every SQL driver implements both DB Type → Kind and Kind → DB
   Type conversions, ensuring seamless data flow.

5. **Clean Separation of Concerns**:
   - **AST**: Query structure (database-agnostic)
   - **Dialect**: Database-specific syntax rules
   - **Driver**: Database-specific implementation
   - **Renderer**: SQL code generation

To extend `sq` with new databases or types, follow the patterns established in existing drivers,
focusing on the three critical components: **Dialect definition**, **Type mapping**, and
**Driver implementation**.
