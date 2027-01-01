package driver

import (
	"context"
	"database/sql"

	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// Grip is the link between a source and its database connection.
// Why is it named Grip? TLDR: all the other names were taken,
// including Handle, Conn, DB, Source, etc.
//
// Grip is conceptually equivalent to stdlib sql.DB, and in fact
// encapsulates a sql.DB instance. The realized sql.DB instance can be
// accessed via the DB method.
type Grip interface {
	// DB returns the sql.DB object for this Grip. This operation some time
	// to complete if opening the DB requires an ingest of data.
	DB(ctx context.Context) (*sql.DB, error)

	// SQLDriver returns the underlying database driver. The type of the SQLDriver
	// may be different from the driver type reported by the Source.
	SQLDriver() SQLDriver

	// TODO: Append a method: SourceDriver() Driver.

	// Source returns the source for which this Grip was opened. The caller must not
	// change it: QualifyTable, for one, depends on it.
	Source() *source.Source

	// BackingSource returns the source of the database that holds the data, and
	// that queries run against. That's Source, unless Source is a document, such
	// as a CSV file. Then it's the database that the document was ingested into.
	//
	// The readOnly result is true if this Grip has that database open read-only,
	// so that nothing can be written through it. A driver that ignores the
	// AccessMode that it's opened with returns false.
	BackingSource() (src *source.Source, readOnly bool)

	// QualifyTable returns the name that a query uses for a table of this source.
	// It adds the source's schema and catalog overrides to tblName, other than a
	// catalog that the database doesn't accept, or doesn't need, in a name. A
	// driver can add more, if its database could take the name to mean another
	// table. If the source has no overrides, the returned name has only the table,
	// and the database finds it as it normally would.
	//
	// A document source, such as CSV, returns the table's name in the database that
	// it was ingested into. Its own overrides don't apply there.
	//
	// The tblName arg is the table's own name, such as "actor", without a schema or
	// catalog, and without quotes. It isn't parsed: "main.actor" is a table whose
	// name contains a dot, not the table "actor" in the schema "main".
	//
	// QualifyTable is only for queries. Don't give its result to a method of
	// SQLDriver that changes a table, such as DropTable. Pass that a name from
	// tablefq.New: the driver adds any overrides that it has to.
	//
	// QualifyTable doesn't check that the table exists. It does no I/O, so it's
	// cheap to call repeatedly. A driver that needs a fact from the database reads
	// it when it opens the source.
	QualifyTable(tblName string) tablefq.T

	// SourceMetadata returns metadata about the Grip.
	// If noSchema is true, schema details are not populated
	// on the returned metadata.Source. Read settings through SQLDriver.DBProperties.
	// The opts arg says what to leave out of each table's metadata. It has no effect
	// if noSchema is true.
	SourceMetadata(ctx context.Context, noSchema bool, opts MetadataOpts) (*metadata.Source, error)

	// TableMetadata returns metadata for the specified table in the Grip. The
	// opts arg says what to leave out.
	TableMetadata(ctx context.Context, tblName string, opts MetadataOpts) (*metadata.Table, error)

	// DBSemver returns the version sq generates SQL for as a canonical semver
	// string (e.g. "v8.0.36"). See SQLDriver.DBSemver.
	DBSemver(ctx context.Context) (string, error)

	// Close is invoked to close and release any underlying resources.
	Close() error
}

// MetadataOpts says what [Grip.SourceMetadata] and [Grip.TableMetadata] leave out
// of a table's metadata, because the caller doesn't need it and it can be slow to
// get. The zero value leaves out nothing.
//
// Each field means the same on every driver: what it leaves out is never returned,
// even if the database has it at hand. MetadataOpts must stay comparable, because
// it's used in the key of cached metadata.
type MetadataOpts struct {
	// SkipRowCounts leaves each table's [metadata.Table.RowCount] as -1, unknown.
	// Many databases have to read the whole table, or run the query of a view, to
	// count its rows.
	//
	// Other metadata is the same with or without it, with one exception: if a table
	// or view can't be counted, counting it can return an error, or set
	// [metadata.Table.Error] and leave out the columns, where SkipRowCounts returns
	// its metadata. One that doesn't exist is still a [NotExistError].
	//
	// Getting the other metadata can still run the query of a view. SQLite has to,
	// to find the kind of a column that has no declared type, such as sum(x).
	SkipRowCounts bool

	// SkipForeignKeys leaves each table's [metadata.Table.FK] nil. Some databases
	// have to search every table for the foreign keys that reference one table, so
	// reading the metadata of many tables one at a time is slow with them.
	SkipForeignKeys bool
}

// DefaultQualifyTable implements [Grip.QualifyTable] for a source src whose
// database has the dialect dia, and needs only the overrides in a name.
//
// It leaves out the catalog if the dialect has none. That's also so if there's a
// catalog override and no schema override: the driver connects to that catalog,
// and the database finds the unqualified name as it normally would, if it can.
// The name CATALOG.TABLE would be read as SCHEMA.TABLE (sq#1840).
func DefaultQualifyTable(src *source.Source, dia dialect.Dialect, tblName string) tablefq.T {
	tbl := tablefq.T{Schema: src.Schema, Table: tblName}
	if dia.Catalog && src.Schema != "" {
		tbl.Catalog = src.Catalog
	}
	return tbl
}

// GripOpenIngester opens a Grip via an ingest function.
type GripOpenIngester interface {
	// OpenIngest opens a Grip for src by executing ingestFn, which is
	// responsible for ingesting data into dest. If allowCache is false,
	// ingest always occurs; if true, the cache is consulted first (and
	// ingestFn may not be invoked). ingestFn must not keep using dest after
	// it returns.
	//
	// The returned Grip is read-only, unless the driver of the database that
	// holds the data can't reopen it that way. See [Grips.OpenIngest].
	OpenIngest(ctx context.Context, src *source.Source, allowCache bool,
		ingestFn func(ctx context.Context, dest Grip) error) (Grip, error)
}
