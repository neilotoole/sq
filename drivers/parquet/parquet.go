// Package parquet implements the sq driver for Apache Parquet files.
// Parquet is a columnar binary format; this driver delegates reads to an
// in-memory DuckDB grip. DuckDB's "parquet" extension is statically linked.
// Remote locations are read by its "httpfs" extension, which is not: DuckDB
// downloads it on first use, so the first remote read needs network access.
package parquet

import (
	"context"
	"log/slog"
	"os"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// Provider implements driver.Provider.
type Provider struct {
	Log      *slog.Logger
	Registry *driver.Registry
	Files    *files.Files
}

// DriverFor implements driver.Provider.
func (p *Provider) DriverFor(typ drivertype.Type) (driver.Driver, error) {
	if typ != drivertype.Parquet {
		return nil, errz.Errorf("unsupported driver type {%s}", typ)
	}
	return &driveri{
		log:      p.Log,
		registry: p.Registry,
		files:    p.Files,
	}, nil
}

// driveri implements driver.Driver for Parquet files.
type driveri struct {
	log      *slog.Logger
	registry *driver.Registry
	files    *files.Files
}

// DriverMetadata implements driver.Driver.
func (d *driveri) DriverMetadata() driver.Metadata {
	return driver.Metadata{
		Type:        drivertype.Parquet,
		Description: "Apache Parquet",
		Doc:         "https://parquet.apache.org",
		Monotable:   true,
		ReadOnly:    true,
	}
}

// Open implements driver.Driver. The mode argument is ignored: a parquet
// source is always read-only (it's a view over read_parquet), and the
// in-memory DuckDB scaffold that backs it must be opened read-write so the
// view can be created.
func (d *driveri) Open(ctx context.Context, src *source.Source, _ driver.AccessMode) (driver.Grip, error) {
	log := lg.FromContext(ctx).With(lga.Src, src)
	log.Debug(lgm.OpenSrc)

	fpath, err := readPath(src)
	if err != nil {
		return nil, err
	}

	memSrc := &source.Source{
		Handle:   src.Handle + "_pq",
		Location: location.ParseLiteral(drivertype.DuckDB, duckdbMemory),
		Options:  src.Options,
	}

	duckdbDrvr, err := d.registry.DriverFor(drivertype.DuckDB)
	if err != nil {
		return nil, errw(err)
	}

	dbGrip, err := duckdbDrvr.Open(ctx, memSrc, driver.ModeReadWrite)
	if err != nil {
		return nil, errw(err)
	}

	if err = createParquetView(ctx, dbGrip, fpath); err != nil {
		lg.WarnIfCloseError(log, lgm.CloseDB, dbGrip)
		return nil, errz.Wrapf(err, "parquet: open %s", src.Handle)
	}

	log.Debug("Opened parquet source")
	return &grip{
		log:    d.log,
		src:    src,
		files:  d.files,
		dbGrip: dbGrip,
	}, nil
}

// duckdbMemory is the location of the in-memory DuckDB that backs a source.
const duckdbMemory = "duckdb://:memory:"

// createParquetView runs CREATE VIEW "data" AS SELECT * FROM
// read_parquet('<path>') on dbGrip, then forces a DESCRIBE so any parquet
// footer / file-existence errors surface at Open time rather than first
// query. The path is escaped for splicing into a single-quoted SQL literal.
func createParquetView(ctx context.Context, dbGrip driver.Grip, fpath string) error {
	db, err := dbGrip.DB(ctx)
	if err != nil {
		return err
	}

	// DuckDB doesn't treat a backslash as an escape in a string literal, so
	// it's enough to double each single quote.
	stmt := `CREATE VIEW "data" AS SELECT * FROM read_parquet(` + stringz.SingleQuote(fpath) + `)` //nolint:gosec
	if _, err = db.ExecContext(ctx, stmt); err != nil {
		return trimExcerpt(err)
	}

	// Force eager footer read so errors surface here rather than at first query.
	_, err = db.ExecContext(ctx, `DESCRIBE "data"`)
	return trimExcerpt(err)
}

// trimExcerpt returns err, an error from DuckDB, without the excerpt of the
// statement that failed ("LINE 1: ..."). The user didn't write that statement.
// Also, the excerpt can be cut short in the middle of a secret in the location,
// and then the scrubber, which masks the secrets in errors, can't find it.
func trimExcerpt(err error) error {
	if err == nil {
		return nil
	}
	msg, _, ok := strings.Cut(err.Error(), "\nLINE ")
	if !ok {
		return errz.Err(err)
	}
	return errz.New(strings.TrimSpace(msg))
}

// ValidateSource implements driver.Driver.
func (d *driveri) ValidateSource(src *source.Source) (*source.Source, error) {
	d.log.Debug("Validating source", lga.Src, src)
	if src.Type() != drivertype.Parquet {
		return nil, errz.Errorf("expected driver type {%s} but got {%s}",
			drivertype.Parquet, src.Type())
	}
	if refs, err := src.Location.Refs(); err != nil || len(refs) > 0 {
		// The location isn't known until its placeholders are resolved. Ping
		// and Open check it then.
		return src, nil //nolint:nilerr // The error is reported when it's resolved.
	}
	if err := checkNoWildcard(src); err != nil {
		return nil, err
	}
	return src, nil
}

// readPath returns the path or URL of src's file, in the form to give to
// DuckDB's read_parquet. It returns an error if DuckDB would read it as
// anything other than one file.
func readPath(src *source.Source) (string, error) {
	if err := checkNoWildcard(src); err != nil {
		return "", err
	}

	loc := src.Location.Reveal()
	if isRemote(loc) {
		// DuckDB doesn't recognize a scheme in upper case.
		scheme, rest, _ := strings.Cut(loc, "://")
		return strings.ToLower(scheme) + "://" + rest, nil
	}

	const fileScheme = "file:"
	if len(loc) >= len(fileScheme) && strings.EqualFold(loc[:len(fileScheme)], fileScheme) {
		// As for other document sources, a file's location is its path. DuckDB
		// would read this as a URL.
		return "", errz.Errorf("parquet: location of %s: unsupported scheme", src.Handle)
	}
	if fi, err := os.Stat(loc); err == nil && fi.IsDir() {
		// DuckDB would read every file in it. It doesn't list a remote directory.
		return "", errz.Errorf("parquet: location of %s is a directory, not a file: %s",
			src.Handle, src.Location)
	}
	return loc, nil
}

// checkNoWildcard returns an error if src's location contains a character that
// DuckDB treats as glob syntax. DuckDB would match the name as a pattern, and so
// could read a different file, or several. A parquet source is a single file, so
// such a location is rejected. (DuckDB can match these characters literally, e.g.
// "[*]", but sq doesn't rewrite the location to do so.)
//
// Which characters are glob syntax depends on the kind of location:
//
//   - Object store (s3://, gs://, etc.): '*', '[' and '\' anywhere after the
//     bucket. DuckDB treats the query string and fragment as part of the
//     object key, so they're checked too. '?' is matched literally.
//   - http(s): DuckDB refuses a '*' anywhere in the URL, with an error about a
//     setting that sq doesn't expose, and reads the others literally. The raw
//     URL is checked, so an encoded "%2A", which DuckDB sends as is, passes.
//   - Anything else is a local path: '*' (and "**"), '?', and '[' opening a
//     character class.
func checkNoWildcard(src *source.Source) error {
	p, chars := src.Location.Reveal(), "*?["
	switch {
	case src.Location.Kind() == location.KindHTTP:
		chars = "*"
	case location.IsObjectStore(p):
		chars = `*[\`
		// Skip the scheme and the bucket (and any userinfo before it).
		_, p, _ = strings.Cut(p, "://")
		_, p, _ = strings.Cut(p, "/")
	}

	if i := strings.IndexAny(p, chars); i >= 0 {
		return errz.Errorf("parquet: location of %s: '%c' is a wildcard character for DuckDB, "+
			"so a location can't contain it", src.Handle, p[i])
	}
	return nil
}

// Ping implements driver.Driver. For local files, ping is delegated to
// files.Ping. For remote locations, ping opens the grip, whose eager DESCRIBE
// reads the parquet footer via DuckDB's httpfs, surfacing auth and network
// errors. This costs a remote read, but ping's purpose is to verify that the
// file can be read.
//
// files.Ping can't be used for remote locations. It treats s3://, gs:// and
// similar as file paths and calls os.Stat on them. For http(s) it sends a HEAD
// request and requires 200 OK, which fails for an S3 presigned GET URL: the
// signature covers the HTTP method, so S3 answers HEAD with 403. DuckDB itself
// reads such URLs fine.
func (d *driveri) Ping(ctx context.Context, src *source.Source, mode driver.AccessMode) error {
	if !isRemote(src.Location.Reveal()) {
		if _, err := readPath(src); err != nil {
			return err
		}
		return d.files.Ping(ctx, src)
	}

	g, err := d.Open(ctx, src, mode)
	if err != nil {
		return err
	}
	return g.Close()
}

// isRemote reports whether loc is an HTTP or object-store URL, rather than a
// local file path. DuckDB's httpfs reads remote locations directly, so sq's
// files package (download cache, HEAD-based ping, os.Stat) never sees their
// content.
func isRemote(loc string) bool {
	return location.KindOf(loc) == location.KindHTTP || location.IsObjectStore(loc)
}

// errw wraps err with the package's standard boundary prefix. Errors crossing
// from DuckDB or the filesystem into sq go through here so the stack trace
// anchors at the parquet-side caller.
func errw(err error) error {
	return errz.Wrap(err, "parquet")
}
