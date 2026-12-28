// Package metadata contains types that model source metadata.
package metadata

import (
	"encoding/json"
	"log/slog"
	"maps"
	"reflect"
	"sort"
	"sync"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

var _ slog.LogValuer = (*Source)(nil)

// Source holds metadata for a source. To encode it, first choose how the
// location is written, with [location.Loc.MarshalAs]: otherwise, encoding it is
// an error.
type Source struct { //nolint:govet // field alignment
	// Handle is the source handle.
	Handle string `json:"handle" yaml:"handle"`

	// Location is a connection string, path or URL. It may contain redacted
	// credentials or unresolved placeholders.
	Location location.Loc `json:"location" yaml:"location"`

	// Name is the database name or base filename, such as "sakila".
	Name string `json:"name" yaml:"name"`

	// FQName is the full name of the data source, typically
	// including the catalog and schema, such as "sakila.public".
	FQName string `json:"name_fq" yaml:"name_fq"`

	// Schema is the schema name, such as "public". Omitted when unavailable.
	Schema string `json:"schema,omitempty" yaml:"schema,omitempty"`

	// Catalog is the catalog name, for example "sakila".
	Catalog string `json:"catalog,omitempty" yaml:"catalog,omitempty"`

	// Driver identifies the driver that reads this source, for example "csv" or "postgres".
	Driver drivertype.Type `json:"driver" yaml:"driver"`

	// DBDriver identifies the underlying database engine. A document such as a CSV
	// file can use a different driver for its scratch database.
	DBDriver drivertype.Type `json:"db_driver" yaml:"db_driver"`

	// DBProduct is the database product string reported by the driver,
	// for example "PostgreSQL 9.6.17 on x86_64-pc-linux-gnu".
	DBProduct string `json:"db_product" yaml:"db_product"`

	// DBVersion is the version string reported by the database.
	DBVersion string `json:"db_version" yaml:"db_version"`

	// DBSemver is the database version in semantic version form, such as
	// "v8.0.36". Omitted when the version cannot be parsed.
	// When db_dialect is present, use db_dialect.semver for SQL features.
	DBSemver string `json:"db_semver,omitempty" yaml:"db_semver,omitempty"`

	// DBDialect describes the SQL dialect when it belongs to a different
	// product from the server, such as SQLite on rqlite.
	DBDialect *Dialect `json:"db_dialect,omitempty" yaml:"db_dialect,omitempty"`

	// User is the username, if applicable.
	User string `json:"user,omitempty" yaml:"user,omitempty"`

	// Size is the physical size of the source in bytes, such as the size of a database file.
	// Omitted if unavailable. A reported zero is a valid size.
	//
	// A nil value means the size is not reported by the driver, distinct
	// from a non-nil pointer to 0 (a genuinely zero-sized source).
	// Mirrors [Table.Size].
	Size *int64 `json:"size,omitempty" yaml:"size,omitempty"`

	// TableCount counts tables, including virtual tables. It excludes views.
	TableCount int64 `json:"table_count" yaml:"table_count"`

	// ViewCount counts views, including materialized views.
	ViewCount int64 `json:"view_count" yaml:"view_count"`

	// Tables lists the tables and views in the source. An empty source yields an empty array.
	Tables []*Table `json:"tables" yaml:"tables"`

	// DBProperties contains driver-specific settings in verbose output, when available.
	// Values may be scalars, objects, arrays or null.
	DBProperties map[string]any `json:"db_properties,omitempty" yaml:"db_properties,omitempty"`
}

// Dialect identifies the product whose SQL a source executes.
type Dialect struct {
	// Name is the product name, such as SQLite.
	Name string `json:"name" yaml:"name"`
	// Version is the reported dialect version.
	Version string `json:"version,omitempty" yaml:"version,omitempty"`
	// Semver is the dialect version in semantic version form, when available.
	Semver string `json:"semver,omitempty" yaml:"semver,omitempty"`
}

// Table returns the named table, or nil.
func (s *Source) Table(tblName string) *Table {
	if s == nil {
		return nil
	}

	for _, tbl := range s.Tables {
		if tbl != nil && tbl.Name == tblName {
			return tbl
		}
	}

	return nil
}

// clonePtr returns a pointer to a copy of *p, or nil if p is nil.
func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// Clone returns a deep copy of s. If s is nil, nil is returned.
//
// DBDialect, Size, and Tables are deep-copied. DBProperties is
// copied one level deep: the map itself is independent, but nested
// reference values (maps/slices stored as the any value) are shared
// with the original. Treat DBProperties values as read-only.
//
// Clone re-runs [LinkForeignKeys] with a nil logger on the result so
// the cloned tables' FK.Incoming slices point at the cloned outgoing
// FK objects rather than at the originals. Passing nil suppresses
// warnings about unresolved FK targets — callers that construct a
// *Source programmatically (i.e. not via a driver's
// getSourceMetadata) and want to surface those should call
// [LinkForeignKeys] themselves with a real logger before cloning, or
// after Clone to revalidate.
func (s *Source) Clone() *Source {
	if s == nil {
		return s
	}

	s2 := &Source{
		Handle:     s.Handle,
		Location:   s.Location,
		Name:       s.Name,
		FQName:     s.FQName,
		Schema:     s.Schema,
		Catalog:    s.Catalog,
		Driver:     s.Driver,
		DBDriver:   s.DBDriver,
		DBProduct:  s.DBProduct,
		DBVersion:  s.DBVersion,
		DBSemver:   s.DBSemver,
		DBDialect:  clonePtr(s.DBDialect),
		User:       s.User,
		Size:       clonePtr(s.Size),
		TableCount: s.TableCount,
		ViewCount:  s.ViewCount,
	}

	if s.DBProperties != nil {
		s2.DBProperties = make(map[string]any, len(s.DBProperties))
		maps.Copy(s2.DBProperties, s.DBProperties)
	}

	if s.Tables != nil {
		s2.Tables = make([]*Table, 0, len(s.Tables))
		for _, tbl := range s.Tables {
			if tbl != nil {
				s2.Tables = append(s2.Tables, tbl.Clone())
			}
		}

		// Per-table Clone() copies FK.Outgoing as independent values;
		// re-derive FK.Incoming so the clone's incoming list shares
		// identity with the cloned outgoing FKs rather than pointing
		// at the originals. A nil logger is fine here — the original
		// source was already validated when it was first linked.
		LinkForeignKeys(nil, s2)
	}

	return s2
}

// TableNames is a convenience method that returns the source's table names.
// If s is nil, a nil slice is returned. Nil table entries are skipped.
func (s *Source) TableNames() []string {
	if s == nil {
		return nil
	}

	names := make([]string, 0, len(s.Tables))
	for _, tblDef := range s.Tables {
		if tblDef != nil {
			names = append(names, tblDef.Name)
		}
	}
	return names
}

// RecomputeTableCounts derives TableCount and ViewCount from s.Tables.
// This is the single classification point for canonical table types;
// new types (external, snapshot, ...) extend the switch here rather
// than in every driver. Virtual tables count as tables, and materialized
// views count as views.
func (s *Source) RecomputeTableCounts() {
	s.TableCount, s.ViewCount = 0, 0
	for _, tbl := range s.Tables {
		if tbl == nil {
			continue
		}
		switch tbl.TableType {
		case sqlz.TableTypeTable, sqlz.TableTypeVirtual:
			s.TableCount++
		case sqlz.TableTypeView, sqlz.TableTypeMaterializedView:
			s.ViewCount++
		}
	}
}

// String returns a log/debug friendly representation, with the location
// redacted.
func (s *Source) String() string {
	if s == nil {
		return "null"
	}

	s2 := *s
	s2.Location = s.Location.MarshalAs(s.Location.String())
	bytes, _ := json.Marshal(&s2)
	return string(bytes)
}

// LogValue implements slog.LogValuer. The location is redacted.
func (s *Source) LogValue() slog.Value {
	if s == nil {
		return slog.Value{}
	}

	return slog.GroupValue(
		slog.String(lga.Handle, s.Handle),
		slog.String(lga.Driver, string(s.Driver)),
		slog.String(lga.Loc, s.Location.String()),
	)
}

// UnmarshalJSON implements json.Unmarshaler. The location's type is s.Driver.
func (s *Source) UnmarshalJSON(b []byte) error {
	return s.decode(func(v any) error { return json.Unmarshal(b, v) })
}

// UnmarshalYAML implements yaml.Unmarshaler. The location's type is s.Driver.
func (s *Source) UnmarshalYAML(unmarshal func(any) error) error {
	return s.decode(unmarshal)
}

// decode decodes s with unmarshal, which decodes the same data into any value.
// A [location.Loc] can't be decoded, because its type can come after it in the
// data, so the location is decoded separately.
func (s *Source) decode(unmarshal func(any) error) error {
	// A named type, so that a decode error doesn't spell out the struct.
	type sourceLocation struct {
		Location *string `json:"location" yaml:"location"`
	}

	var loc sourceLocation
	if err := unmarshal(&loc); err != nil {
		return err
	}

	rest := reflect.ValueOf(s).Convert(reflect.PointerTo(sourceWithoutLocation())).Interface()
	if err := unmarshal(rest); err != nil {
		return err
	}

	if loc.Location != nil {
		s.Location = location.Parse(s.Driver, *loc.Location)
	}
	return nil
}

// sourceWithoutLocation returns a type that a [Source] can be converted to. It
// has the same fields, but decoders ignore Location, and it has no methods.
var sourceWithoutLocation = sync.OnceValue(func() reflect.Type {
	fields := reflect.VisibleFields(reflect.TypeFor[Source]())
	for i := range fields {
		if fields[i].Name == "Location" {
			fields[i].Tag = `json:"-" yaml:"-"`
		}
	}
	return reflect.StructOf(fields)
})

// Table models table (or view) metadata.
type Table struct { //nolint:govet // field alignment
	// Name is the table name, such as "actor".
	Name string `json:"name" yaml:"name"`

	// FQName is the fully qualified name, such as "sakila.public.actor".
	FQName string `json:"name_fq,omitempty" yaml:"name_fq,omitempty"`

	// TableType identifies a table, view, virtual table or materialized view
	// using a driver-independent name.
	TableType string `json:"table_type,omitempty" yaml:"table_type,omitempty"`

	// DBTableType is the database-specific table type, such as "BASE TABLE" or "VIEW".
	DBTableType string `json:"table_type_db,omitempty" yaml:"table_type_db,omitempty"`

	// ViewDefinition is the original or reconstructed view definition in the
	// database dialect. Omitted for tables or when unavailable.
	ViewDefinition string `json:"view_definition,omitempty" yaml:"view_definition,omitempty"`

	// Error is the reason that the table couldn't be read, such as "no such
	// module: fts5" for a SQLite virtual table whose module is unavailable.
	// The table is still listed, but its columns and row count are unknown.
	// Omitted if the table was read.
	Error string `json:"error,omitempty" yaml:"error,omitempty"`

	// Definition is the statement that declares the table. It's reported only
	// for a table that couldn't be read, for which it may be the only
	// description available. Omitted otherwise.
	Definition string `json:"definition,omitempty" yaml:"definition,omitempty"`

	// RowCount is the number of rows in the table. A value of -1 means
	// the count is unknown: the driver didn't count the rows, for example
	// because counting them would be too costly, or the count failed. The
	// text table output shows an unknown count as an empty cell, the
	// Markdown and HTML summaries omit it, and JSON and YAML output -1.
	RowCount int64 `json:"row_count" yaml:"row_count"`

	// Size is the physical size of the table in bytes. Omitted if unavailable.
	Size *int64 `json:"size,omitempty" yaml:"size,omitempty"`

	// Comment is the table comment. Omitted when empty.
	Comment string `json:"comment,omitempty" yaml:"comment,omitempty"`

	// Columns lists the columns in order. A zero-column table yields an empty array.
	Columns []*Column `json:"columns" yaml:"columns"`

	// FK groups outgoing and incoming foreign keys. A self-referencing key
	// appears in both directions. Omitted when no relationships are reported.
	FK *FKGroup `json:"fk,omitempty" yaml:"fk,omitempty"`

	// UniqueConstraints lists declared UNIQUE constraints. Each constraint lists
	// its columns in declaration order. Primary keys are reported separately.
	UniqueConstraints []*UniqueConstraint `json:"unique_constraints,omitempty" yaml:"unique_constraints,omitempty"`

	// CheckConstraints are the CHECK constraint declarations on this table.
	CheckConstraints []*CheckConstraint `json:"check_constraints,omitempty" yaml:"check_constraints,omitempty"`

	// Triggers lists the triggers attached to this table or view.
	Triggers []*Trigger `json:"triggers,omitempty" yaml:"triggers,omitempty"`

	// Indexes lists the physical indexes on this table. The driver determines
	// whether to include indexes created implicitly for constraints.
	//
	// Driver coverage of implicit constraint-backing indexes varies:
	//
	//   - postgres, mysql, sqlserver, sqlite3: the implicit unique index
	//     that backs each primary key and unique constraint is reported.
	//   - oracle: only user-named indexes are reported (auto-named
	//     SYS_C… indexes from inline PRIMARY KEY / UNIQUE declarations
	//     are filtered out). PK membership is still available via
	//     [Column.PrimaryKey].
	//   - duckdb: only indexes from explicit CREATE INDEX statements are
	//     reported. PK / UNIQUE-backing indexes are not surfaced by the
	//     duckdb_indexes() catalog; PK / unique info is still available
	//     via [Column.PrimaryKey] and [Table.UniqueConstraints].
	Indexes []*Index `json:"indexes,omitempty" yaml:"indexes,omitempty"`

	// Layout is how the database arranges the table's rows: their sort
	// order, and the table's partitioning. Nil when the table has neither,
	// or the driver doesn't report them.
	Layout *Layout `json:"layout,omitempty" yaml:"layout,omitempty"`
}

// String returns a log/debug friendly representation.
func (t *Table) String() string {
	bytes, _ := json.Marshal(t)
	return string(bytes)
}

// Clone returns a deep copy of t. If t is nil, nil is returned.
//
// If t.FK.Incoming was previously populated by [LinkForeignKeys],
// the clone's FK.Incoming will be nil — see [FKGroup.Clone] for the
// rationale. Use [Source.Clone] to clone a table inside a source and
// have its incoming back-references re-derived automatically.
func (t *Table) Clone() *Table {
	if t == nil {
		return nil
	}

	c := &Table{
		Name:           t.Name,
		FQName:         t.FQName,
		TableType:      t.TableType,
		DBTableType:    t.DBTableType,
		ViewDefinition: t.ViewDefinition,
		Error:          t.Error,
		Definition:     t.Definition,
		RowCount:       t.RowCount,
		Size:           clonePtr(t.Size),
		Comment:        t.Comment,
		Columns:        nil,
	}

	if t.Columns != nil {
		c.Columns = make([]*Column, 0, len(t.Columns))
		for _, col := range t.Columns {
			if col != nil {
				c.Columns = append(c.Columns, col.Clone())
			}
		}
	}

	if t.FK != nil {
		c.FK = t.FK.Clone()
	}

	if t.UniqueConstraints != nil {
		c.UniqueConstraints = make([]*UniqueConstraint, len(t.UniqueConstraints))
		for i := range t.UniqueConstraints {
			c.UniqueConstraints[i] = t.UniqueConstraints[i].Clone()
		}
	}

	if t.CheckConstraints != nil {
		c.CheckConstraints = make([]*CheckConstraint, len(t.CheckConstraints))
		for i, cc := range t.CheckConstraints {
			c.CheckConstraints[i] = cc.Clone()
		}
	}

	if t.Triggers != nil {
		c.Triggers = make([]*Trigger, len(t.Triggers))
		for i, tr := range t.Triggers {
			c.Triggers[i] = tr.Clone()
		}
	}

	if t.Indexes != nil {
		c.Indexes = make([]*Index, len(t.Indexes))
		for i := range t.Indexes {
			c.Indexes[i] = t.Indexes[i].Clone()
		}
	}

	c.Layout = t.Layout.Clone()

	return c
}

// Column returns the named col or nil. If t is nil, nil is returned.
func (t *Table) Column(colName string) *Column {
	if t == nil {
		return nil
	}

	for _, col := range t.Columns {
		if col != nil && col.Name == colName {
			return col
		}
	}

	return nil
}

// PKCols returns a possibly empty slice of cols that are part
// of the table primary key. If t is nil, nil is returned.
func (t *Table) PKCols() []*Column {
	if t == nil {
		return nil
	}

	var pkCols []*Column
	for _, col := range t.Columns {
		if col != nil && col.PrimaryKey {
			pkCols = append(pkCols, col)
		}
	}

	return pkCols
}

// Column models metadata for a particular column of a data source.
//
// Column does not carry a foreign-key back-reference. The canonical
// outgoing-FK list lives on [Table.FK].Outgoing; consumers that want
// a per-column view can build one in two lines:
//
//	byCol := map[string][]*ForeignKey{}
//	if tbl.FK != nil {
//	    for _, fk := range tbl.FK.Outgoing {
//	        for _, c := range fk.Columns { byCol[c] = append(byCol[c], fk) }
//	    }
//	}
//
// Composite FKs stay grouped on the table where they belong (each
// member column lists the same composite ForeignKey pointer). A
// column that participates in multiple outgoing FK constraints —
// unusual but valid SQL — keeps every entry.
type Column struct { //nolint:govet // field alignment
	// Name is the column's name, unquoted.
	Name string `json:"name" yaml:"name"`

	// Position is the column's ordinal position in its table. It counts from
	// 1 on every driver, including document sources such as CSV or XLSX.
	Position int64 `json:"position" yaml:"position"`

	// PrimaryKey is true if the column is part of the table's primary key.
	// Each column of a composite key has it set. The ClickHouse driver always
	// reports false: a ClickHouse primary key doesn't enforce uniqueness.
	PrimaryKey bool `json:"primary_key" yaml:"primary_key"`

	// BaseType is the engine's bare type name, such as numeric for numeric(4,2).
	// For a domain, enum or alias with its own schema, it is the unqualified
	// name. SQLite and rqlite report an empty string when the catalog supplies no type.
	//
	// Collection types follow driver conventions (#1836). Postgres uses
	// the internal array name (_text for text[]). ClickHouse keeps the
	// full array type, such as Array(String).
	//
	// For example:
	//
	//	Engine      ColumnType                BaseType
	//	Oracle      NUMBER(5,2)               NUMBER
	//	SQL Server  varchar(16)               varchar
	//	MySQL       tinyint unsigned          tinyint
	//	ClickHouse  Decimal(5, 2)             Decimal
	//	ClickHouse  LowCardinality(String)    String
	//	Postgres    public.year               year
	BaseType string `json:"base_type" yaml:"base_type"`

	// TypeSchema is the unquoted schema name of a Postgres user-defined type
	// or a SQL Server alias type. It is omitted for built-in types.
	//
	// For example:
	//
	//	Engine      TypeSchema  BaseType     ColumnType
	//	Postgres    public      year         public.year         (domain)
	//	Postgres    public      mpaa_rating  public.mpaa_rating  (enum)
	//	SQL Server  dbo         ssn          dbo.ssn             (alias type)
	TypeSchema string `json:"type_schema,omitempty" yaml:"type_schema,omitempty"`

	// ColumnType is the full native type expression, including parameters
	// and modifiers, as reported by the database. Postgres and SQL Server
	// qualify user-defined type names with their schema. SQLite and rqlite
	// report an empty string when the catalog supplies no type.
	//
	// For example:
	//
	//	Engine      ColumnType                        BaseType
	//	Oracle      NUMBER(5,2)                       NUMBER
	//	Oracle      VARCHAR2(45 CHAR)                 VARCHAR2
	//	MySQL       int(5) unsigned zerofill          int
	//	Postgres    timestamp(3) with time zone       timestamp
	//	Postgres    public.year                       year
	//	SQL Server  datetime2(7)                      datetime2
	//	SQL Server  varchar(max)                      varchar
	//	ClickHouse  LowCardinality(Nullable(String))  String
	//	DuckDB      UTINYINT                          UTINYINT
	ColumnType string `json:"column_type" yaml:"column_type"`

	// TypeParams holds the parameters and modifiers the driver reports as
	// separate fields. It is omitted when none are available. A numeric
	// value of zero is preserved.
	//
	// For example:
	//
	//	Engine      ColumnType                   TypeParams
	//	Oracle      NUMBER(5,2)                  Precision 5, Scale 2
	//	Oracle      NUMBER(5,-2)                 Precision 5, Scale -2
	//	Oracle      NUMBER(*,0)                  PrecisionMax, Scale 0
	//	Oracle      VARCHAR2(45 CHAR)            Length 45, LengthUnit "char"
	//	Oracle      FLOAT(126)                   BinaryPrecision 126
	//	SQL Server  varchar(max)                 LengthMax
	//	SQL Server  datetime2(7)                 DatetimePrecision 7
	//	MySQL       int(5) unsigned zerofill     DisplayWidth 5, Unsigned, Zerofill
	//	Postgres    timestamp(3) with time zone  DatetimePrecision 3, TimeZone.Clause "with_time_zone"
	//	ClickHouse  DateTime64(3, 'UTC')         DatetimePrecision 3, TimeZone.Name "UTC"
	//	ClickHouse  LowCardinality(String)       LowCardinality
	//	Postgres    integer                      nil
	//
	// For supported types the driver can rebuild the canonical spelling
	// from BaseType and TypeParams, plus TypeSchema for user-defined types
	// and Nullable for ClickHouse. SQLite and rqlite preserve the catalog
	// spelling in ColumnType, such as DECIMAL(05,+02) for DECIMAL(5,2).
	// Some declarations have only partial information here. For example,
	// interval day to second(3) on Postgres reports fractional precision
	// but keeps the interval fields only in ColumnType.
	//
	//nolint:revive // revive doesn't recognize yaml omitzero yet
	TypeParams *sqlz.TypeParams `json:"type_params,omitzero" yaml:"type_params,omitzero"`

	// UnderlyingType describes the built-in type behind a Postgres domain
	// or SQL Server alias, including its parameters when available. A chain
	// of domains resolves to the final built-in type. The field is omitted
	// if there is no underlying built-in type.
	//
	// For example:
	//
	//	Engine      ColumnType          UnderlyingType
	//	Postgres    public.year         integer
	//	SQL Server  dbo.ssn             varchar(11), with TypeParams Length 11
	//	Postgres    public.mpaa_rating  nil (an enum has no underlying type)
	//	Postgres    integer             nil (a built-in type)
	UnderlyingType *sqlz.TypeInfo `json:"underlying_type,omitempty" yaml:"underlying_type,omitempty"`

	// Kind is sq's engine-independent kind of the column's data, such as
	// int, text or datetime, derived from the column's type.
	Kind kind.Kind `json:"kind" yaml:"kind"`

	// Nullable is true if the column accepts NULL.
	Nullable bool `json:"nullable" yaml:"nullable"`

	// DefaultValue is the column's default as a SQL expression, such as
	// 4.99, 'G' or CURRENT_TIMESTAMP. It is omitted when the database
	// reports no default. Databricks omits it even for columns with a
	// declared default.
	//
	// A quoted empty string ('') is distinct from an absent default.
	// An explicit DEFAULT NULL can appear as the SQL text NULL or be
	// absent, depending on what the catalog records.
	DefaultValue string `json:"default_value,omitempty" yaml:"default_value,omitempty"`

	// Comment is the column's comment, where the driver reports one.
	Comment string `json:"comment,omitempty" yaml:"comment,omitempty"`

	// Identity is true for an identity column: Postgres GENERATED ... AS
	// IDENTITY, SQL Server IDENTITY, or Oracle GENERATED ... AS IDENTITY.
	Identity bool `json:"identity,omitempty" yaml:"identity,omitempty"`

	// AutoIncrement is true for a MySQL AUTO_INCREMENT column, or a SQLite or
	// rqlite column declared with AUTOINCREMENT.
	AutoIncrement bool `json:"auto_increment,omitempty" yaml:"auto_increment,omitempty"`

	// Generated is true for a generated (computed) column, whose value the
	// engine computes from an expression. GeneratedExpr holds that expression
	// where the driver reports it, including ClickHouse MATERIALIZED and ALIAS
	// columns.
	Generated bool `json:"generated,omitempty" yaml:"generated,omitempty"`

	// GeneratedExpr is the expression of a generated column, as SQL text,
	// where the driver reports it. It can be empty even when Generated is
	// true.
	GeneratedExpr string `json:"generated_expr,omitempty" yaml:"generated_expr,omitempty"`

	// Collation is the column's collation name, such as utf8mb4_0900_ai_ci,
	// where the driver reports one. The SQLite and rqlite drivers don't, even
	// for a column declared with COLLATE.
	Collation string `json:"collation,omitempty" yaml:"collation,omitempty"`
}

// Clone returns a deep copy of c. If c is nil, nil is returned.
func (c *Column) Clone() *Column {
	if c == nil {
		return nil
	}

	return &Column{
		Name:           c.Name,
		Position:       c.Position,
		PrimaryKey:     c.PrimaryKey,
		BaseType:       c.BaseType,
		TypeSchema:     c.TypeSchema,
		ColumnType:     c.ColumnType,
		TypeParams:     c.TypeParams.Clone(),
		UnderlyingType: c.UnderlyingType.Clone(),
		Kind:           c.Kind,
		Nullable:       c.Nullable,
		DefaultValue:   c.DefaultValue,
		Comment:        c.Comment,
		Identity:       c.Identity,
		AutoIncrement:  c.AutoIncrement,
		Generated:      c.Generated,
		GeneratedExpr:  c.GeneratedExpr,
		Collation:      c.Collation,
	}
}

// FKGroup groups outgoing and incoming foreign keys for a table.
//
// The wrapper is omitted when both lists are empty.
// Drivers should construct one via [NewFKGroup] (or assign nil) so
// the wrapper is omitted entirely when both slices are empty.
type FKGroup struct {
	// Outgoing lists foreign keys declared on this table, including any
	// self-referencing foreign keys.
	Outgoing []*ForeignKey `json:"outgoing,omitempty" yaml:"outgoing,omitempty"`

	// Incoming lists constraints that reference this table, including any
	// self-referencing foreign keys.
	Incoming []*ForeignKey `json:"incoming,omitempty" yaml:"incoming,omitempty"`
}

// NewFKGroup returns a *FKGroup carrying the given outgoing and
// incoming slices. If both are empty it returns nil so the caller
// can assign directly to [Table.FK] without producing an empty
// `fk: {}` object in JSON / YAML output.
func NewFKGroup(outgoing, incoming []*ForeignKey) *FKGroup {
	if len(outgoing) == 0 && len(incoming) == 0 {
		return nil
	}
	return &FKGroup{Outgoing: outgoing, Incoming: incoming}
}

// Clone returns a deep copy of g. If g is nil, nil is returned.
//
// Only Outgoing is deep-copied; Incoming is left nil because it is a
// derived back-reference whose pointer identity must match the
// Outgoing entries on the (cloned) source's other tables — a
// requirement [Source.Clone] satisfies by re-running [LinkForeignKeys]
// over the cloned tables.
//
// Cloning an *FKGroup (or a parent *Table via [Table.Clone]) outside
// of a [Source.Clone] does NOT reconstruct Incoming, and cannot —
// [LinkForeignKeys] needs the whole source to know which other tables
// hold the corresponding outgoing FKs. Standalone clones therefore
// have Incoming == nil; if you need the incoming view, clone the
// owning *Source and read FK.Incoming from the cloned table.
func (g *FKGroup) Clone() *FKGroup {
	if g == nil {
		return nil
	}
	c := &FKGroup{}
	if g.Outgoing != nil {
		c.Outgoing = make([]*ForeignKey, len(g.Outgoing))
		for i := range g.Outgoing {
			c.Outgoing[i] = g.Outgoing[i].Clone()
		}
	}
	return c
}

// ForeignKey describes a foreign-key constraint, which may reference its own table.
//
// Constraints are populated by the driver from the perspective of the
// referencing table (as [Table.FK].Outgoing); the corresponding
// incoming entries on the referenced table's [Table.FK].Incoming slice
// are derived by [LinkForeignKeys] once all tables have been loaded.
//
// Composite foreign keys are represented by populating Columns and
// RefColumns with multiple entries in matching positional order.
type ForeignKey struct { //nolint:govet // field alignment
	// Name is the constraint name, such as "fk_film_language". Omitted when
	// the source does not report a name.
	Name string `json:"name,omitempty" yaml:"name,omitempty"`

	// Table is the unqualified name of the table declaring the constraint.
	Table string `json:"table" yaml:"table"`

	// Columns lists the column names in the table declaring the foreign key, in key order.
	Columns []string `json:"columns" yaml:"columns"`

	// RefCatalog is the catalog of the referenced table. Omitted when the source
	// does not report a catalog qualifier.
	RefCatalog string `json:"ref_catalog,omitempty" yaml:"ref_catalog,omitempty"`

	// RefSchema is the schema of the referenced table. Omitted when the source
	// does not report a schema qualifier.
	RefSchema string `json:"ref_schema,omitempty" yaml:"ref_schema,omitempty"`

	// RefTable is the name of the referenced table.
	RefTable string `json:"ref_table" yaml:"ref_table"`

	// RefColumns lists the target column names in key order. Each entry pairs
	// with the entry at the same position in columns.
	RefColumns []string `json:"ref_columns" yaml:"ref_columns"`

	// OnDelete is the referential action on DELETE, such as "CASCADE" or
	// "SET NULL". Omitted when the source does not report it.
	OnDelete string `json:"on_delete,omitempty" yaml:"on_delete,omitempty"`

	// OnUpdate is the referential action on UPDATE. Omitted when the source
	// does not report it.
	OnUpdate string `json:"on_update,omitempty" yaml:"on_update,omitempty"`
}

// Clone returns a deep copy of fk. If fk is nil, nil is returned.
func (fk *ForeignKey) Clone() *ForeignKey {
	if fk == nil {
		return nil
	}

	c := &ForeignKey{
		Name:       fk.Name,
		Table:      fk.Table,
		RefCatalog: fk.RefCatalog,
		RefSchema:  fk.RefSchema,
		RefTable:   fk.RefTable,
		OnDelete:   fk.OnDelete,
		OnUpdate:   fk.OnUpdate,
	}

	if fk.Columns != nil {
		c.Columns = append([]string(nil), fk.Columns...)
	}
	if fk.RefColumns != nil {
		c.RefColumns = append([]string(nil), fk.RefColumns...)
	}

	return c
}

// String returns a log/debug friendly representation.
func (fk *ForeignKey) String() string {
	bytes, _ := json.Marshal(fk)
	return string(bytes)
}

// UniqueConstraint models a UNIQUE constraint. Primary keys are reported separately.
//
// Composite unique constraints are returned as a single
// UniqueConstraint with Columns ordered as declared.
type UniqueConstraint struct {
	// Name is the constraint name, such as "address_postal_code_key". Omitted
	// when the source does not report a name.
	Name string `json:"name,omitempty" yaml:"name,omitempty"`

	// Table is the bare name of the owning table.
	Table string `json:"table" yaml:"table"`

	// Columns are the column names that participate in the constraint,
	// in declaration order.
	Columns []string `json:"columns" yaml:"columns"`
}

// Clone returns a deep copy of uc. If uc is nil, nil is returned.
func (uc *UniqueConstraint) Clone() *UniqueConstraint {
	if uc == nil {
		return nil
	}
	c := &UniqueConstraint{
		Name:  uc.Name,
		Table: uc.Table,
	}
	if uc.Columns != nil {
		c.Columns = append([]string(nil), uc.Columns...)
	}
	return c
}

// String returns a log/debug friendly representation.
func (uc *UniqueConstraint) String() string {
	bytes, _ := json.Marshal(uc)
	return string(bytes)
}

// CheckConstraint models a CHECK constraint on a table.
type CheckConstraint struct {
	// Name is the constraint name.
	Name string `json:"name,omitempty" yaml:"name,omitempty"`
	// Table is the owning table name.
	Table string `json:"table" yaml:"table"`
	// Clause is the raw, engine-specific CHECK expression text. It is
	// not comparable across engines. Empty when the database doesn't let the
	// user see it.
	Clause string `json:"clause" yaml:"clause"`
	// TODO(inspect-gaps): capture participating Columns []string where the
	// engine exposes them cheaply (pg via pg_attribute, sqlserver, oracle).
	// Deferred in phase 1 for a uniform clause-only model across drivers.
}

func (c *CheckConstraint) String() string { return c.Name }

func (c *CheckConstraint) Clone() *CheckConstraint {
	if c == nil {
		return nil
	}
	return &CheckConstraint{Name: c.Name, Table: c.Table, Clause: c.Clause}
}

// Trigger models a database trigger attached to a table or view.
type Trigger struct { //nolint:govet // field alignment
	// Name is the trigger name.
	Name string `json:"name" yaml:"name"`
	// Table is the name of the table or view that owns the trigger.
	Table string `json:"table" yaml:"table"`
	// Timing indicates when the trigger fires (BEFORE, AFTER or INSTEAD OF).
	// Omitted when unknown.
	Timing string `json:"timing,omitempty" yaml:"timing,omitempty"`
	// Events lists the operations that fire the trigger, such as INSERT,
	// UPDATE or DELETE.
	Events []string `json:"events,omitempty" yaml:"events,omitempty"`
	// Enabled reports whether the trigger is enabled. Omitted when unknown
	// or when the engine does not support disabling triggers.
	Enabled *bool `json:"enabled,omitempty" yaml:"enabled,omitempty"`
	// Definition is the original or reconstructed trigger definition in the
	// database dialect. Omitted when the database doesn't let the user see it.
	Definition string `json:"definition,omitempty" yaml:"definition,omitempty"`
}

func (t *Trigger) String() string { return t.Name }

func (t *Trigger) Clone() *Trigger {
	if t == nil {
		return nil
	}
	c := &Trigger{Name: t.Name, Table: t.Table, Timing: t.Timing, Definition: t.Definition}
	if t.Events != nil {
		c.Events = append([]string(nil), t.Events...)
	}
	if t.Enabled != nil {
		v := *t.Enabled
		c.Enabled = &v
	}
	return c
}

// Index models a physical index defined on a table.
//
// Indexes include implicit primary and unique indexes. Use the
// [Index.Primary] and [Index.Unique] flags to distinguish. Drivers that
// don't expose a meaningful access-method name leave [Index.Type]
// empty.
//
// Indexes are reported per table in [Table.Indexes].
type Index struct { //nolint:govet // field alignment
	// Name is the index name as reported by the source.
	Name string `json:"name" yaml:"name"`

	// Table is the bare name of the owning table.
	Table string `json:"table" yaml:"table"`

	// Columns lists index keys in order. An empty string marks the position
	// of an expression key. Indexes containing only expressions are omitted.
	// Included columns that are not keys do not appear here.
	Columns []string `json:"columns" yaml:"columns"`

	// Unique reports whether the index enforces uniqueness of its keys.
	Unique bool `json:"unique" yaml:"unique"`

	// Primary reports whether the index backs this table's primary key.
	Primary bool `json:"primary,omitempty" yaml:"primary,omitempty"`

	// Type is the driver-specific access method, such as "BTREE", "HASH",
	// "GIN" or "NONCLUSTERED". Omitted when unavailable.
	Type string `json:"type,omitempty" yaml:"type,omitempty"`
}

// Clone returns a deep copy of i. If i is nil, nil is returned.
func (i *Index) Clone() *Index {
	if i == nil {
		return nil
	}
	c := &Index{
		Name:    i.Name,
		Table:   i.Table,
		Unique:  i.Unique,
		Primary: i.Primary,
		Type:    i.Type,
	}
	if i.Columns != nil {
		c.Columns = append([]string(nil), i.Columns...)
	}
	return c
}

// String returns a log/debug friendly representation.
func (i *Index) String() string {
	bytes, _ := json.Marshal(i)
	return string(bytes)
}

// AllExpressionKeys reports whether every entry in an index's key
// columns is the empty-string expression sentinel — that is, the index
// has no plain-column key positions and should be omitted from reported
// metadata. It returns false for an empty slice (a degenerate keyless
// index is left for the caller to handle). See [Index.Columns].
func AllExpressionKeys(cols []string) bool {
	if len(cols) == 0 {
		return false
	}
	for _, c := range cols {
		if c != "" {
			return false
		}
	}
	return true
}

// assignByTable groups items by their owning-table name (via tableOf)
// and assigns each group to the matching entry in tables (via set),
// warning on orphans. It is the shared engine behind the public
// Assign* helpers: each fetches all of one metadata kind in a single
// source-wide query, then distributes the rows to the per-table model
// without repeating this grouping loop.
//
// Nil items are skipped (T is always a pointer type at the call sites,
// so the zero value is nil). Any item whose owning-table name does not
// match a table in tables is dropped; when log is non-nil, the dropped
// names are reported at warn level (see [warnOrphans]) so a driver
// case-folding mismatch or a table filtered out after the bulk loader
// ran doesn't silently lose data.
func assignByTable[T comparable](
	log *slog.Logger,
	tables []*Table,
	items []T,
	tableOf func(T) string,
	set func(tbl *Table, items []T),
	label string,
) {
	if len(items) == 0 {
		return
	}

	var zero T
	byTable := make(map[string][]T, len(items))
	for _, item := range items {
		if item == zero {
			continue
		}
		tblName := tableOf(item)
		byTable[tblName] = append(byTable[tblName], item)
	}

	for _, tbl := range tables {
		if tbl == nil {
			continue
		}
		if got, ok := byTable[tbl.Name]; ok {
			set(tbl, got)
			delete(byTable, tbl.Name)
		}
	}

	warnOrphans(log, label, byTable)
}

// AssignForeignKeys groups fks by their referencing-table name (the
// [ForeignKey.Table] field) and assigns each group to the matching
// entry's [Table.FK].Outgoing slice, replacing any previously-assigned
// outgoing slice on that table. Tables with no matching FKs are left
// untouched (their existing [Table.FK] is not modified).
//
// This helper exists so that driver implementations that fetch all
// foreign keys in a single source-wide query (postgres, mysql,
// sqlserver, oracle, duckdb) don't each have to repeat the same
// grouping loop.
//
// Any FK whose [ForeignKey.Table] does not match a table in tables
// is dropped. When log is non-nil, the names of the dropped FKs are
// reported at warn level so a driver case-folding mismatch or a
// table that was filtered out after the bulk loader ran doesn't
// silently lose FK data.
func AssignForeignKeys(log *slog.Logger, tables []*Table, fks []*ForeignKey) {
	assignByTable(
		log, tables, fks,
		func(fk *ForeignKey) string { return fk.Table },
		func(tbl *Table, got []*ForeignKey) {
			if tbl.FK == nil {
				tbl.FK = &FKGroup{}
			}
			tbl.FK.Outgoing = got
		},
		"foreign key",
	)
}

// AssignUniqueConstraints groups ucs by their owning-table name and
// assigns each group to the matching entry in tables. The analog of
// [AssignForeignKeys] for unique-constraint slices, including the
// warn-on-orphan behavior.
func AssignUniqueConstraints(log *slog.Logger, tables []*Table, ucs []*UniqueConstraint) {
	assignByTable(
		log, tables, ucs,
		func(uc *UniqueConstraint) string { return uc.Table },
		func(tbl *Table, got []*UniqueConstraint) { tbl.UniqueConstraints = got },
		"unique constraint",
	)
}

// AssignCheckConstraints groups checks by owning-table name and assigns
// each group to the matching entry in tables, warning on orphans.
func AssignCheckConstraints(log *slog.Logger, tables []*Table, checks []*CheckConstraint) {
	assignByTable(
		log, tables, checks,
		func(cc *CheckConstraint) string { return cc.Table },
		func(tbl *Table, got []*CheckConstraint) { tbl.CheckConstraints = got },
		"check constraint",
	)
}

// AssignTriggers groups triggers by owning-table name and assigns
// each group to the matching entry in tables, warning on orphans.
func AssignTriggers(log *slog.Logger, tables []*Table, triggers []*Trigger) {
	assignByTable(
		log, tables, triggers,
		func(tr *Trigger) string { return tr.Table },
		func(tbl *Table, got []*Trigger) { tbl.Triggers = got },
		"trigger",
	)
}

// AssignIndexes groups idxs by their owning-table name and assigns
// each group to the matching entry in tables. The analog of
// [AssignForeignKeys] for index slices, including the warn-on-orphan
// behavior.
func AssignIndexes(log *slog.Logger, tables []*Table, idxs []*Index) {
	assignByTable(
		log, tables, idxs,
		func(idx *Index) string { return idx.Table },
		func(tbl *Table, got []*Index) { tbl.Indexes = got },
		"index",
	)
}

// warnOrphans emits one log.Warn per owning-table name in orphans;
// callers pass label ("foreign key", "unique constraint", "index")
// to identify the kind via a structured attribute. orphans is the
// residual map left after the bulk loader's rows have been
// distributed — a non-empty map means the driver returned rows
// referencing a table that isn't in the source.
//
// In production this can fire on benign races (a table dropped
// between enumeration and per-table load — see the warn-suppress
// paths in the postgres and oracle source-level inspect) as well as
// on real driver bugs (case-folding mismatches, typos in bulk SQL).
// Both are worth surfacing; the structured attributes let operators
// disambiguate.
//
// The "dropped" attribute counts the number of metadata objects
// (composite-FK / UC / Index records, where one record may span
// multiple raw SQL rows) — not raw SQL rows.
//
// Owning-table names are sorted before emission so the log entry
// order is deterministic across runs.
func warnOrphans[T any](log *slog.Logger, label string, orphans map[string][]T) {
	if log == nil || len(orphans) == 0 {
		return
	}
	names := make([]string, 0, len(orphans))
	for name := range orphans {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		log.Warn(
			"metadata: dropped rows for unknown owning table",
			slog.String("kind", label),
			slog.String("table", name),
			slog.Int("dropped", len(orphans[name])),
		)
	}
}

// LinkForeignKeys derives [FKGroup.Incoming] and normalizes FK
// qualifiers after the per-table outgoing foreign keys
// ([FKGroup.Outgoing]) have been populated by the driver. Specifically:
//
//   - For every outgoing FK whose referenced table is in s, append the
//     same *[ForeignKey] pointer to that table's FK.Incoming slice.
//     This is the only step that genuinely requires a cross-table
//     view — drivers see one table at a time and can't know which
//     other tables point at it.
//   - Normalize [ForeignKey.RefCatalog] and [ForeignKey.RefSchema]:
//     when they equal s.Catalog / s.Schema the fields are cleared so
//     the JSON / YAML output omits them and the "same-schema
//     reference" invariant the resolver relies on holds (a non-empty
//     RefSchema after normalization marks the reference as pointing
//     outside this Source).
//
// Entries on FK.Incoming follow the iteration order of s.Tables, then
// the order of each table's FK.Outgoing slice. Drivers that load
// tables in name order (most do) therefore produce a deterministic
// shape; consumers that need a strict sort should sort the slice
// themselves.
//
// LinkForeignKeys is idempotent: any pre-existing values in
// FK.Incoming are cleared before re-deriving. It is safe to call
// against a nil or empty Source.
//
// As a final cleanup, any [Table.FK] whose Outgoing and Incoming
// slices are both empty is set back to nil so the wrapper object is
// omitted from JSON / YAML output entirely.
//
// When log is non-nil, an FK that appears to be in-source (empty
// RefCatalog / RefSchema after normalization) but whose RefTable
// isn't present in s is reported at warn level. This surfaces driver
// bugs (typos in bulk FK SQL, case-folding mismatches) and
// transiently dropped tables that would otherwise leave the
// inspect output silently inconsistent.
func LinkForeignKeys(log *slog.Logger, s *Source) {
	if s == nil || len(s.Tables) == 0 {
		return
	}

	byName := make(map[string]*Table, len(s.Tables))
	for _, tbl := range s.Tables {
		if tbl == nil {
			continue
		}
		byName[tbl.Name] = tbl
		if tbl.FK != nil {
			tbl.FK.Incoming = nil
		}
	}

	for _, tbl := range s.Tables {
		if tbl == nil || tbl.FK == nil {
			continue
		}
		for _, fk := range tbl.FK.Outgoing {
			if fk == nil {
				continue
			}

			// Normalize same-source qualifiers so they're omitted on
			// output and so the cross-schema check below is reliable.
			if fk.RefCatalog == s.Catalog {
				fk.RefCatalog = ""
			}
			if fk.RefSchema == s.Schema {
				fk.RefSchema = ""
			}

			// Only link to a local table when the reference is in
			// this Source's catalog+schema. A non-empty RefCatalog or
			// RefSchema after normalization means the target lives
			// elsewhere; treat it as external so we don't incorrectly
			// match a same-named table in the local schema.
			if fk.RefCatalog != "" || fk.RefSchema != "" {
				continue
			}
			if refTbl, ok := byName[fk.RefTable]; ok {
				if refTbl.FK == nil {
					refTbl.FK = &FKGroup{}
				}
				refTbl.FK.Incoming = append(refTbl.FK.Incoming, fk)
			} else if log != nil {
				// Benign in some production scenarios: a table dropped
				// between enumeration and the per-table errgroup load,
				// or (oracle) a parent table whose per-table fetch was
				// warn-suppressed. Also surfaces real driver bugs
				// (case-folding mismatches, typos in bulk FK SQL).
				log.Warn(
					"metadata: outgoing FK references unknown table",
					slog.String("constraint", fk.Name),
					slog.String("table", fk.Table),
					slog.String("ref_table", fk.RefTable),
				)
			}
		}
	}

	// Drop any empty wrapper so JSON / YAML omit `fk: {}`.
	for _, tbl := range s.Tables {
		if tbl != nil && tbl.FK != nil && len(tbl.FK.Outgoing) == 0 && len(tbl.FK.Incoming) == 0 {
			tbl.FK = nil
		}
	}
}

// String returns a log/debug friendly representation.
func (c *Column) String() string {
	bytes, _ := json.Marshal(c)
	return string(bytes)
}

// Schema models metadata for a schema.
type Schema struct {
	// Name is the schema name, such as "public".
	Name string `json:"schema" yaml:"schema"`

	// Catalog is the catalog name, such as "sakila".
	Catalog string `json:"catalog" yaml:"catalog"`

	// Owner is the schema owner, such as "alice".
	Owner string `json:"owner,omitempty" yaml:"owner,omitempty"`
}

// Clone returns a deep copy of s. If s is nil, nil is returned.
func (s *Schema) Clone() *Schema {
	if s == nil {
		return nil
	}

	s2 := *s
	return &s2
}

// LogValue implements slog.LogValuer.
func (s *Schema) LogValue() slog.Value {
	if s == nil {
		return slog.Value{}
	}

	attrs := make([]slog.Attr, 2, 3)
	attrs[0] = slog.String("name", s.Name)
	attrs[1] = slog.String("catalog", s.Catalog)
	if s.Owner != "" {
		attrs = append(attrs, slog.String("owner", s.Owner))
	}

	return slog.GroupValue(attrs...)
}
