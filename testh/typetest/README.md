# `testh/typetest`

A shared harness for testing how a SQL driver handles each of its database's
column types. Every SQL driver has a `TestColumnTypes` in `coltype_test.go`
built on it, other than Cassandra: CQL has no `NOT NULL` or `DEFAULT`. See
[`drivers/mysql/coltype_test.go`](../../drivers/mysql/coltype_test.go) for a
complete example, and [#1368](https://github.com/neilotoole/sq/issues/1368) for
the background.

This README covers what the tests prove and how to write them. The package doc
in [`typetest.go`](./typetest.go) describes the harness's model (the rows each
table holds, the variants, and how expectations layer) in more detail.

## What the tests prove

The tests record what `sq` does today, not what it should do. A green run
means `sq` behaves as recorded, on that server version. Expectations known to
be wrong are recorded on purpose, so that the fix shows up as a reviewed change
to the expected value (see [Recording current behavior](#recording-current-behavior)).

For each column, on the server version under test, a run checks:

- **Inspect metadata**, from both `TableMetadata` and `SourceMetadata` (the
  paths behind `sq inspect @src.tbl` and `sq inspect @src`): `base_type`,
  `type_schema`, `column_type`, `type_params`, `underlying_type`, `kind`,
  `nullable`, `default_value`, the `identity`,
  `auto_increment` and `generated` flags, `generated_expr`, and `collation`
  where a case sets it. The flags default to false or empty, so a flag reported
  where it shouldn't be fails too. The column names and their order are
  checked, and the test table must report no view definition or triggers, and
  no check constraints beyond those the database adds on its own
  (`Config.ImplicitChecks`, such as MariaDB's `json_valid` on a `JSON` column).
- **The query result**, read through `sq`'s query pipeline (`libsq.QuerySQL`,
  as `sq sql` does), one query per column and then all columns in one query:
  the kind of the result column, which must be the inspect kind unless the
  case records a known mismatch (see
  [Inspect and query kinds](#inspect-and-query-kinds)), and the Go type and
  value read back in each row. Every query orders by `row_id`,
  and `row_id` must read back 1, 2 and 3, so a value failure is about the
  value, not the row order. Where querying a column fails today, the expected
  error is checked instead.
- **The rebuild rule**, for a driver that sets `Config.Rebuild`: the
  `column_type` rebuilt from each column's type fields is the one the case
  expects (see [Type fields and the rebuild rule](#type-fields-and-the-rebuild-rule)).
- **Declared defaults**: the value the database fills in for a column left out
  of the `INSERT`.
- **The default round trip**, for a driver that sets `Config.DefaultRoundTrip`:
  each reported `default_value` is DDL-ready, and declaring a column with it
  reports it again (see [Declared defaults](#declared-defaults)).
- **SQL literals**: the `ddl` subtest creates the tables again from the
  generated DDL's literals, on a session in an odd time zone, and checks that
  they read back the same as the bound inputs.
- **The server settings** the expectations assume, through
  `Config.CheckSettings`, so that a differently configured server fails with a
  message naming the setting rather than with value diffs.

`TestColumnTypesDDL` also checks, under `-short` and with no database, that
`testdata/coltypes.ddl` is up to date with the case table.

CI runs the tests against every server version in
[`.github/sakila-db.json`](../../.github/sakila-db.json) (see
[`docs/CI.md`](../../docs/CI.md)). `Resolve` picks each case's expectations
for the server's version, and rejects a case it can't run as declared.

## What they don't prove

- That the recorded behavior is right. Known-wrong values are tracked in
  [#1388](https://github.com/neilotoole/sq/issues/1388) and in each case's
  `Issue`.
- `sq`'s write paths. The harness inserts its rows through `database/sql` with
  bound arguments, not through `sq`'s insert or copy code, and doesn't
  exercise `sq`'s DDL emission.
- Query output formatting. Values are checked as the Go values in each record,
  before any output writer formats them. (The rebuild rule's check does go
  through the table JSON writer: see
  [Type fields and the rebuild rule](#type-fields-and-the-rebuild-rule).)
- SLQ. The queries are native SQL.
- That `coltypes.ddl` loads with the database's own client. The `ddl` subtest
  loads the statements through the Go driver, rendered for the connected
  server's version, while the committed file is rendered for the newest one.
- Server versions CI doesn't run, and types no case declares.
- Document drivers (CSV, JSON, XLSX), whose column types are detected rather
  than declared. They're out of scope.

## The `coltype_test.go` layout

Every driver's `coltype_test.go` uses the same layout, so that a reader who
knows one knows them all. Keep to it when adding a driver or a hook:

1. A comment introducing the file and this layout.
2. `TestColumnTypes` and `TestColumnTypesDDL`, the entry points.
3. The `typetest.Config` (`pgConfig`, `mysqlConfig`, ...), which names every
   other element in the file.
4. The case table (`pgTypeCases`, ...), then the values and helpers its cases
   use.
5. Any `TestColumnTypes_<TYPE>` test, with its own config and case.
6. The `Config` hooks (`Literal`, `DefaultExpr`, `CheckSettings`, ...), each
   followed by its test.

## Writing cases

The driver declares a table of cases, one per type declaration (`VARCHAR(16)`,
`DECIMAL(5,2)`, ...), and passes it to `typetest.Run` in a `typetest.Config`.
Build each case with `typetest.NewCase`, which takes the inputs and the inspect
expectations every case needs, then chain `With` methods for the rest
(`WithWantVal`, `WithPerVariant`, `WithVersionOverrides`, `WithIssue`, ...).
For each case the harness creates three columns: `NOT NULL`, nullable, and
`NOT NULL` with a declared default (`col_<name>_d`, the `Defaulted` variant).
It inserts three rows (a zero value, a non-zero or edge value, and NULL for the
nullable column), leaving the defaulted column out so it takes its default.

### Recording current behavior

Expectations record what `sq` does today, including values known to be wrong. A
known-wrong expectation sets `Issue` to the issue tracking it, so that the fix
shows up as a reviewed change to the expected value. Where no issue exists yet,
a `candidate issue (#1388):` comment on the case says what looks wrong, and
[#1388](https://github.com/neilotoole/sq/issues/1388) lists it. A case is never
skipped because it fails. If querying a column fails today, `QueryErr` records
the error, which must contain both the expected text and the column name. The
name usually comes from `database/sql`'s Scan error. Where the driver fails while
executing the query, before any row is scanned, nothing adds the name, and
`UnnamedQueryErr` checks the text only, outside the query text. Say why on the
case.

### Inspect and query kinds

A column's query result kind is expected to be its inspect kind, as
[#1365](https://github.com/neilotoole/sq/issues/1365)'s spec requires (D8): a
difference is a bug, apart from the SQLite and rqlite columns whose kind comes
from their values, which D8 excepts. Where one is known, record it with
`WithKnownKindMismatch`, citing the issue that tracks it, and say what differs
in a comment on the case:

```go
// candidate issue (#1388): MONEY is kind decimal in inspect, but its query result
// kind is unknown, and its values come back as formatted text.
typetest.NewCase("money", "MONEY", fixt.MoneyZ, fixt.Money, "money", "money", kind.Decimal).
	WithKnownKindMismatch(kind.Unknown, "#1388").
```

Where only one variant differs, set `KindMismatch` in its `PerVariant`, with
`typetest.KnownKindMismatch(kind.Text, "#1388")`. `Resolve` rejects a mismatch
that doesn't cite one issue (`#1388`, or `owner/repo#123`), and one whose query
kind is the inspect kind, so a mismatch that's fixed has its record removed.
There's no other way to expect a different query kind, so every tolerated
mismatch is listed with its issue, and a new one fails the test. Phase A of
#1365 ships only with no new mismatch on any driver. Nothing tells the
mismatches recorded before phase A from one added since, so a new
`WithKnownKindMismatch` is for review to catch.

### Server versions and settings

- `MinVer` excludes a case on servers that don't have the type, or can't create
  it as declared. Say why in a comment on the case.
- `VersionOverrides` overrides expectations on older servers. Each `Override`
  applies to servers older than its `Before` version, for example MySQL before
  8.0.19 reporting `int(11)` where newer servers report `int`.
- A hosted database can have no version. Its handle is in `sakila.Versionless`,
  and none of its cases can have a `MinVer` or `VersionOverrides`. Every other
  handle must report a valid version.
- `Config.CheckSettings` verifies the server settings the expectations assume
  (MySQL's `explicit_defaults_for_timestamp` and `sql_mode`, for example), so a
  differently configured server fails with a message naming the setting. If
  the database reads a time literal in the session's time zone, it must also
  check that the zone is UTC: the defaulted columns' default literals are read
  when the table is created, on the connection `CheckSettings` gets, where
  `Config.DDLPrelude` doesn't run. MySQL's check requires a `time_zone` of
  `+00:00` or `UTC`, or `SYSTEM` on a server whose system time zone is UTC.

### Types that need a test of their own

A type that can't share the main table goes in a test of its own, in the
same `coltype_test.go`, named `TestColumnTypes_<TYPE>`:

- If the type only needs a table of its own, the test calls `typetest.Run`
  with a `Config` holding just that case, so it gets the same checks. MySQL's
  `TestColumnTypes_TIMESTAMP6` does this: on the 5.x images, a second
  `TIMESTAMP NOT NULL` column in a table gets an implicit default that
  `CREATE TABLE` rejects.
- If the type breaks the harness's model (at most one such column per table,
  values the database generates), the test is written by hand and reuses
  `typetest.DiffMeta` for its inspect checks, and `typetest.DiffRebuild` with
  the driver's rule once it has one. SQL Server's `TestColumnTypes_ROWVERSION`
  does this.

An expected `default_value` that contains the generated table name (a Postgres
serial column's `nextval('public.<table>_col_serial_seq'::regclass)`, for example)
uses `typetest.TableToken` in its place.

### Declared defaults

The defaulted column's default is the SQL literal for the case's `Val`.
`Config.DefaultExpr` rewrites it where the dialect needs another form for a
default (MySQL's parenthesized `('seven')` for a `TEXT` column, SQLite's
parentheses around an expression), and `WithDefaultExpr` replaces it for one
case. Every case states the `default_value` the driver reports for it, with
`WithWantDefault`, written out even where the text follows a pattern, so a
change in what the driver reports shows up as a changed expectation. Dump mode
drafts them. A type that can't take a default leaves `Defaulted` out with
`WithVariants`; one that can't on older servers lists the variants to create
there in its version override, for example
`typetest.Override{Before: "v8.0.13", Variants: []typetest.Variant{typetest.NotNull, typetest.Nullable}}`.

### The default round trip

[#1365](https://github.com/neilotoole/sq/issues/1365)'s spec (D18) makes
`default_value` DDL-ready: `DEFAULT` followed by it is valid in a column
definition, and the column it creates reports the same `default_value`. A driver
that sets `Config.DefaultRoundTrip` has that checked. After the other checks,
`Run` creates one more table, declaring each Defaulted column as its type with
`DEFAULT` and the `default_value` that column reports, and requires each to
report the same `default_value` again, from both `TableMetadata` and
`SourceMetadata`. A failure names the column and shows its declaration, the
reported `default_value` and the one read back. Generated columns, which have no
default, and Identity columns, whose default names a sequence created for their
own table, aren't redeclared. The cases should cover the defaults D18 names:
general expressions, `CURRENT_TIMESTAMP` or the engine's equivalent, and string
literals that are empty, contain a quote, or contain a backslash. A driver whose
`default_value` isn't DDL-ready yet leaves `DefaultRoundTrip` false; its phase A
change turns it on.

The round trip's table holds the tested table's other columns too, declared as
before, so that a default that refers to another column still works. It's
created after `Config.CheckSettings`, as the tested table is. If it can't be
created, each redeclared column is tried in a table of its own, and each that
fails alone is reported.

### Expression defaults

An expression default, such as `now()` or `(1 + 6)`, is a case of its own,
built by `typetest.NewExprCase`: a defaulted column only, whose default is the
expression, used as is. An expression that always gives the same value expects
that value. One that gives a new value each row (the current time, a generated
UUID, a random number) expects a `typetest.Matcher`: `NotNullOf[T]()` checks
that the value isn't NULL and has Go type `T`, and nothing more. No case checks
a time or UUID value against the clock, so no result depends on when, or in
which time zone, the test runs. For example:

```go
typetest.NewExprCase("expr_now", "TIMESTAMPTZ", "now()", typetest.NotNullOf[time.Time](),
	"timestamp", "timestamp with time zone", kind.Datetime).
	WithWantTypeParams(pgWithTZ).
	WithWantDefault("now()"),
```

Expression cases go at the end of the driver's case table, after an
`// Expression defaults.` comment, and their names start with `expr_`.

### Generated columns

A generated column is a case of its own too, built by
`typetest.NewGeneratedCase`: a `Generated` column only (`col_<name>_g`),
declared with its generation clause and never inserted. The expression computes
from `row_id`, so each row's value is known: `row_id * 2` reads back 2, 4 and 6.
The case states the `generated_expr` the driver reports, with `WithWant`. A
driver with its own `Config.ColumnDecl` declares the `Generated` variant as the
type followed by the clause.

### Identity, auto-increment and sequence columns

An identity, auto-increment or sequence-default column is built by
`typetest.NewIdentityCase`: an `Identity` column only (`col_<name>_i`), never
inserted, whose rows read back 1, 2 and 3. Most databases allow one such column
per table, so each identity case gets a table of its own, with the same checks,
in a subtest named after the case. `Config.IdentityRowIDDecl` declares that
table's `row_id` where the identity column must be the primary key itself
(SQLite's `INTEGER PRIMARY KEY AUTOINCREMENT`). A sequence the column uses is
created by the case's `Setup` statements and dropped by its `Teardown`
statements (`WithSetup` and `WithTeardown`), with `typetest.TableToken` for the
table's name. This is Postgres's:

```go
typetest.NewIdentityCase("seq_int", "INTEGER DEFAULT nextval('{table}_seq')", "integer", "integer",
	kind.Int).
	WithWant(typetest.Want{Default: typetest.Is("nextval('public." + typetest.TableToken + "_seq'::regclass)")}).
	WithSetup("CREATE SEQUENCE {table}_seq").
	WithTeardown("DROP SEQUENCE {table}_seq"),
```

These cases go at the end of the case table, after an
`// Identity, sequences and generated columns.` comment. Their names start with
`ident_`, `seq_` or `gen_`, and a collation case's with `coll_`. An identity
case's name is at most 20 characters, so that its table's name and a sequence
named after it fit every database's identifier limit; `Resolve` rejects a
longer one.

### Type fields and the rebuild rule

[#1365](https://github.com/neilotoole/sq/issues/1365) defines the fields in
which `sq inspect` reports a column's type, and drivers are adopting them one at
a time: `base_type`, the bare type name; `column_type`, the type as the
engine's DDL writes it; `type_params`, its parameters and modifiers; and, for a
user-defined type, `type_schema` and, where it has a built-in type under it,
`underlying_type` (a Postgres enum has none). A case expects `type_params`,
`type_schema` and `underlying_type` to be absent unless it says otherwise, with
`WithWantTypeParams`, `WithWantTypeSchema` and `WithWantUnderlyingType`. For
example, a `DECIMAL(5,2)` column:

```go
typetest.NewCase("decimal_5_2", "DECIMAL(5,2)", fixt.DecimalZ, msDecimal5_2Max, "decimal", "decimal(5,2)",
	kind.Decimal).
	WithWantTypeParams(sqlz.TypeParams{Precision: new(int64(5)), Scale: new(int64(2))}),
```

A driver's `Config.Rebuild` is its rule for writing `column_type` from
`base_type`, `type_params`, `type_schema` and `nullable`. When it's set, every
column's `column_type` must be rebuilt from those fields, and the result must
equal the `column_type` the case expects. The fields are read from the column
as `sq inspect --json` prints a table: the harness writes the column with the
table JSON writer and decodes the output, so a field that output drops can't be
used. Each field is read only under its exact key, as a client reads it: a
field printed as `TYPE_SCHEMA` reads as no `type_schema`. Columns from both
inspect paths go through the table writer, so a field dropped only from the
source output (`sq inspect --json @src`) isn't caught. The expectation is
written out in the case rather than taken from what the driver reports, so
that a bug in the driver's formatter can't pass its own test. An
`underlying_type`'s `column_type` is rebuilt the same way, from its own
`base_type` and `type_params`.

Where the database keeps a declared type as written, the rebuild is its
canonical spelling instead: SQLite reports a column declared `DECIMAL(05,+02)`
as written, and it rebuilds as `DECIMAL(5,2)`. The case states the rebuilt
form with `WithWantRebuiltColumnType`.

The rebuild checks the structured fields. For SQLite and rqlite, replay the
original `column_type` to preserve storage behavior. SQLite uses the entire
declaration to determine affinity, so `VARCHAR /* INT */ (16)` stores `'007'`
as integer `7`, while its rebuild `VARCHAR(16)` stores text `'007'`.

A column whose type is outside the `type_params` vocabulary is exempt from the
rebuild rule, and so is its `underlying_type`: the types #1365's spec lists in
D7 (enums, arrays, composites and intervals), and free-form SQLite type names
such as `WHATEVER(7, 2)`. Exempt it with `WithRebuildExempt`, giving the reason,
which must cite the issue that tracks the gap, such as `"interval fields have no
type_params field (#1835)"`; `Resolve` rejects a reason that cites none. The
spec's out-of-scope types have theirs: interval fields
([#1835](https://github.com/neilotoole/sq/issues/1835)), arrays
([#1836](https://github.com/neilotoole/sq/issues/1836)), enum and set value
lists ([#1833](https://github.com/neilotoole/sq/issues/1833)), composites
([#609](https://github.com/neilotoole/sq/issues/609)) and vectors
([#1309](https://github.com/neilotoole/sq/issues/1309)). An enum that is a
named type, such as a Postgres enum, has no value list in its `column_type`, and
isn't exempt: its `base_type` and `type_schema` rebuild it. A gap D7 accepts for
good, such as a free-form SQLite name, cites the spec's issue,
[#1365](https://github.com/neilotoole/sq/issues/1365). An exempt column isn't
required to fail the rebuild. A driver that doesn't report `type_params` yet
leaves `Config.Rebuild` nil, and nothing is rebuilt.

## Dump mode

To write or update a case table, run the test with the `SQ_TYPETEST_DUMP`
envar set to 1. The harness then logs what every column actually reports
(inspect fields, query kind, and values as Go literals) before checking
anything. Run it against each server version and read the expectations off
the log:

```shell
SQ_TYPETEST_DUMP=1 go test -v -run '^TestColumnTypes$' ./drivers/postgres/
```

## The generated DDL file

The case tables also generate `testdata/coltypes.ddl`: the tables the
column-type tests create and their three rows, as a SQL script to load with the
database's own client (`psql`, `mysql`, `sqlcmd`, `sqlplus`, ...) for manual
testing. `TestColumnTypesDDL` fails, under `-short` and with no database, if the
file is out of date with the case table. `Config.Literal` writes the inputs
the dialect spells differently from `typetest.DefaultLiteral`, bytes at least,
in the form the driver binds them. `Config.DDLPrelude` starts the file with any
session settings its literals assume (MySQL's and ClickHouse's time zone).
Regenerate the file after changing a case:

```shell
SQ_TYPETEST_UPDATE_DDL=1 go test -run '^TestColumnTypesDDL$' ./drivers/postgres/
```

Both envars take a boolean (`1`, `true`, `0`, `false`); any other value fails
the test.

`TestColumnTypes` also loads the generated statements into the database under
test and checks the values they read back. `Config.DDLCheckSession` sets that
session to an odd time zone (`typetest.CheckTimeZone`), so a time literal that
depends on the loader's zone fails too; set it for every database with a
session time zone. A literal that reads back differently from the bound input
fails there, as does a column with an expected query error whose literal
queries differently. If the difference is real, such as the driver losing
precision on a bound value that the literal stores intact, record it with
`WithWantLiteralVal` and a comment on the case. A later layer (a
`PerVariant` or a version override) that sets `Val` without `LiteralVal`
clears it, since it says what both paths read back; set both to keep them
apart.
