package duckdb

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

var _ driver.ScratchSrcFunc = NewScratchSource

// NewScratchSource implements driver.ScratchSrcFunc. The returned source is a
// DuckDB database at fpath, which must be an absolute path. DuckDB creates the
// file when the source is opened. The returned clnup func deletes it.
//
// sq uses SQLite for its scratch databases. Only tests use DuckDB so far.
func NewScratchSource(_ context.Context, fpath string) (src *source.Source, clnup func() error, err error) {
	src = &source.Source{
		Type:   drivertype.DuckDB,
		Handle: source.ScratchHandle,
		// The path isn't a template, even if it looks like it has a placeholder.
		Location: location.ParseLiteral(drivertype.DuckDB, Prefix+filepath.ToSlash(fpath)),
	}

	clnup = func() error {
		// DuckDB deletes its write-ahead log on a clean close.
		var errs []error
		for _, name := range []string{fpath, fpath + ".wal"} {
			if err := os.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
		return errz.Err(errors.Join(errs...))
	}
	return src, clnup, nil
}
