package driver

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/neilotoole/sq/libsq/core/cleanup"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source"
)

// ScratchSrcFunc is a function that returns the source of a new scratch
// database, whose file is at path fpath. It doesn't create the file: opening
// the source does. The source's location has no secret placeholders. The caller
// is responsible for invoking cleanFn, which deletes the file, once it has
// opened the source. A ScratchSrcFunc must be safe for concurrent use.
type ScratchSrcFunc func(ctx context.Context, fpath string) (src *source.Source, cleanFn func() error, err error)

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
	src, cleanFn, err := gs.scratchSrcFn(ctx, filepath.Join(dir, string(role)+".db"))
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
	return &Scratch{gs: gs, src: src, drvr: sqlDrvr, cleanFn: cleanFn, role: role, dir: dir}, nil
}

// Source returns the database's source. Its handle is unique.
func (s *Scratch) Source() *source.Source { return s.src }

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
