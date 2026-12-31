package driver

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/neilotoole/sq/libsq/core/cleanup"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/source"
)

// ScratchEngine is a type of database that sq can use for its scratch
// databases: those that it ingests documents into, and those that execute a
// query, such as a cross-source join. It has what sq needs to know of the
// database beyond its [SQLDriver]. A ScratchEngine must be safe for concurrent
// use.
type ScratchEngine interface {
	// NewSource returns the source of a new scratch database, whose file is at
	// path fpath. It doesn't create the file: opening the source does. The
	// source's location has no secret placeholders. The caller is responsible for
	// invoking cleanFn, which deletes the file, once it has opened the source.
	NewSource(ctx context.Context, fpath string) (src *source.Source, cleanFn func() error, err error)

	// QueryDriver returns the driver for a scratch database that executes a query,
	// given drvr, the driver for the database's type. It's drvr, or one like it
	// that differs where the database's defaults for a query don't suit sq.
	QueryDriver(drvr SQLDriver) SQLDriver

	// CreateCopyTable creates tblDef in db, a scratch database, for rows that are
	// copied from a source. It differs from [SQLDriver.CreateTable] in that a
	// column of kind.Unknown should, if the database allows it, hold each value as
	// it is, whatever its type.
	CreateCopyTable(ctx context.Context, db sqlz.DB, tblDef *schema.Table) error

	// Literal returns val, a value of a record, as SQL. A column of a table from
	// CreateCopyTable that holds val must be equal to the result. If there's no
	// SQL for val, ok is false. A date must be a time at midnight in UTC.
	Literal(val any) (lit string, ok bool)

	// Holds returns true if a column of kind knd, in a table from CreateCopyTable,
	// can hold val, a value of a record, without changing it. A column of
	// kind.Text or kind.Unknown can hold a number or a bool as its text.
	Holds(knd kind.Kind, val any) bool

	// ChecksCopies returns true if a copy of any table to the database fails if
	// there's a value that Holds returns false for. If ChecksCopies returns false,
	// that's so only for a table whose source's driver is a TableReadPlanner, and
	// the database may change the values of others.
	ChecksCopies() bool
}

// TableAttacher is an optional interface that a [ScratchEngine] implements if its
// database can read a table in the file of another database, which saves a copy.
type TableAttacher interface {
	// AttachTables makes each of tbls that it can available in db, a scratch
	// database, as a view that reads the table where it is. A query must have the
	// same result with the view as with a copy of the table. The result has an
	// element for each of tbls, which is false if the caller has to copy the table.
	// That includes a table that could be attached in principle, but for which
	// the database returned an error. AttachTables itself returns an error only
	// if ctx is done.
	//
	// The database holds the tables' files open until it's closed.
	AttachTables(ctx context.Context, db sqlz.DB, tbls []AttachTable) (attached []bool, err error)
}

// AttachTable is a table for [TableAttacher] to attach.
type AttachTable struct {
	// Grip is on the table's source. It must stay open until the scratch database
	// is closed.
	Grip Grip

	// From is the table's name in the source: see Grip.QualifyTable.
	From tablefq.T

	// To is the name of the view.
	To tablefq.T
}

// ScratchEngines holds the engine for each use of a scratch database.
type ScratchEngines struct {
	// Ingest is the engine of the databases that documents are ingested into.
	Ingest ScratchEngine

	// Join is the engine of the databases that execute a query: those of
	// ScratchJoin and ScratchEphemeral.
	Join ScratchEngine
}

const (
	// JoinEngineSQLite is the value of OptJoinEngine for SQLite.
	JoinEngineSQLite = "sqlite"

	// JoinEngineDuckDB is the value of OptJoinEngine for DuckDB.
	JoinEngineDuckDB = "duckdb"
)

// OptJoinEngine is the engine of the database that executes a query that no
// single source can, such as a cross-source join: see ScratchEngines.Join. It's
// hidden while DuckDB is being compared with SQLite.
var OptJoinEngine = options.NewString(
	"join.engine",
	nil,
	JoinEngineSQLite,
	func(s string) error {
		switch s {
		case JoinEngineSQLite, JoinEngineDuckDB:
			return nil
		default:
			return errz.Errorf("option {join.engine} must be {%s} or {%s}, but got {%s}",
				JoinEngineSQLite, JoinEngineDuckDB, s)
		}
	},
	"Database engine for cross-source joins",
	`Database engine that sq uses to execute a query that no single source can,
such as a join of tables from different sources. The engine is "sqlite" or
"duckdb". DuckDB is experimental.`,
	options.TagSQL,
	options.TagHidden,
)

// ScratchRole is what a [Scratch] database is for.
type ScratchRole string

const (
	// ScratchJoin is the role of a join DB, which executes a query on tables that
	// are loaded from the query's sources.
	ScratchJoin ScratchRole = "join"

	// ScratchEphemeral is the role of a database that executes a query that has no
	// table.
	ScratchEphemeral ScratchRole = "ephemeral"
)

// Scratch is a scratch database that executes one query. It doesn't exist until
// Open is called, but its source and driver are known before then, so that a
// query can be planned and rendered for it. See [Grips.NewScratch].
type Scratch struct {
	gs      *Grips
	engine  ScratchEngine
	src     *source.Source
	drvr    SQLDriver
	cleanFn func() error

	// grip is set by Open. It's guarded by gs.mu.
	grip Grip

	role ScratchRole
	dir  string
}

// NewScratch returns a new scratch database for role. It creates nothing: see
// [Scratch.Open].
func (gs *Grips) NewScratch(ctx context.Context, role ScratchRole) (*Scratch, error) {
	dir := filepath.Join(gs.files.TempDir(), fmt.Sprintf("%sdb_%s_%d", role, stringz.Uniq8(), os.Getpid()))
	src, cleanFn, err := gs.engines.Join.NewSource(ctx, filepath.Join(dir, string(role)+".db"))
	if err != nil {
		return nil, err
	}
	src.Handle = "@" + string(role) + "_" + stringz.Uniq8()

	drvr, err := gs.drvrs.DriverFor(src.Type())
	if err != nil {
		return nil, err
	}
	sqlDrvr, ok := drvr.(SQLDriver)
	if !ok {
		return nil, errz.Errorf("scratch db: driver {%s} is not a SQL driver", src.Type())
	}
	return &Scratch{
		gs:      gs,
		engine:  gs.engines.Join,
		src:     src,
		drvr:    gs.engines.Join.QueryDriver(sqlDrvr),
		cleanFn: cleanFn,
		role:    role,
		dir:     dir,
	}, nil
}

// Source returns the database's source. Its handle is unique.
func (s *Scratch) Source() *source.Source { return s.src }

// Engine returns the database's engine.
func (s *Scratch) Engine() ScratchEngine { return s.engine }

// SQLDriver returns the database's driver.
func (s *Scratch) SQLDriver() SQLDriver { return s.drvr }

// Open creates the database, and returns a Grip on it that's open for writing.
// If the database is already open, Open returns the same Grip. The database is
// deleted when the Grip is closed, which [Grips.Close] does if the caller
// doesn't. Grips closes the grips that it opened before this one after it, so
// if the database reads from a source's file, open that source first.
func (s *Scratch) Open(ctx context.Context) (Grip, error) {
	s.gs.mu.Lock()
	defer s.gs.mu.Unlock()
	if s.grip != nil {
		return s.grip, nil
	}

	log := lg.FromContext(ctx)
	if err := ioz.RequireDir(s.dir); err != nil {
		return nil, err
	}

	clnup := cleanup.New()
	clnup.AddE(func() error {
		if err := os.RemoveAll(s.dir); err != nil {
			log.Warn("Failed to remove scratch db dir", lga.Path, s.dir, lga.Err, err)
			return errz.Wrapf(err, "remove %s db dir", s.role)
		}
		log.Debug("Removed scratch db dir", lga.Path, s.dir)
		return nil
	})
	clnup.AddE(s.cleanFn)

	log.Debug("Opening scratch db", lga.Src, s.src, lga.Path, s.dir)
	grip, err := s.drvr.Open(ctx, s.src, ModeReadWrite)
	if err != nil {
		lg.WarnIfFuncError(log, "Remove scratch db after failed open", clnup.Run)
		return nil, err
	}

	s.grip = &cleanOnCloseGrip{Grip: grip, clnup: clnup}
	s.gs.clnup.AddC(s.grip)
	s.gs.grips[newGripCacheKey(s.src, ModeReadWrite)] = s.grip
	return s.grip, nil
}

// OpenEphemeral opens a new scratch database. The caller needn't
// close the returned Grip: [Grips.Close] does.
func (gs *Grips) OpenEphemeral(ctx context.Context) (Grip, error) {
	scratch, err := gs.NewScratch(ctx, ScratchEphemeral)
	if err != nil {
		return nil, err
	}
	return scratch.Open(ctx)
}
