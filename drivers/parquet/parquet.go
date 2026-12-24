// Package parquet implements the sq driver for Apache Parquet files.
// Parquet is a columnar binary format; this driver delegates reads to an
// in-memory DuckDB grip. DuckDB's "parquet" extension is statically linked.
// Remote locations are read by its "httpfs" extension, which is not: DuckDB
// downloads it on first use, so the first remote read needs network access.
package parquet

import (
	"context"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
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
	log.Debug(lgm.OpenSrc, lga.Src, src)

	parquetPath, dsnQuery, err := parseLocation(src.Location)
	if err != nil {
		return nil, errw(err)
	}
	if err = checkNoWildcard(parquetPath); err != nil {
		return nil, err
	}
	if err = checkNotDir(parquetPath); err != nil {
		return nil, err
	}

	// Build an in-memory DuckDB source whose DSN forwards the user's options.
	memLoc := "duckdb://:memory:"
	if dsnQuery != "" {
		memLoc += "?" + dsnQuery
	}
	memSrc := &source.Source{
		Type:     drivertype.DuckDB,
		Handle:   src.Handle + "_pq",
		Location: memLoc,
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

	if err := createParquetView(ctx, dbGrip, parquetPath); err != nil {
		lg.WarnIfCloseError(log, lgm.CloseDB, dbGrip)
		return nil, err
	}

	log.Debug("Opened parquet source", lga.Src, src)
	return &grip{
		log:    d.log,
		src:    src,
		files:  d.files,
		dbGrip: dbGrip,
	}, nil
}

// createParquetView runs CREATE VIEW "data" AS SELECT * FROM
// read_parquet('<path>') on dbGrip, then forces a DESCRIBE so any parquet
// footer / file-existence errors surface at Open time rather than first
// query. The path is escaped for splicing into a single-quoted SQL literal.
func createParquetView(ctx context.Context, dbGrip driver.Grip, parquetPath string) error {
	db, err := dbGrip.DB(ctx)
	if err != nil {
		return errw(err)
	}

	// parquetPath is user-controlled (it comes from src.Location), but
	// escapeSingleQuotes implements SQL-standard '' escaping; DuckDB does not
	// treat backslash as an escape character in single-quoted string literals,
	// so doubling the quote is sufficient to neutralize any injection attempt.
	//nolint:gosec // G202: path is escaped via escapeSingleQuotes; see comment above.
	stmt := `CREATE VIEW "data" AS SELECT * FROM read_parquet('` +
		escapeSingleQuotes(parquetPath) + `')`
	if _, err := db.ExecContext(ctx, stmt); err != nil {
		return errz.Wrapf(scrubErr(err, parquetPath), "parquet: create view for %q",
			location.RedactLiteral(parquetPath))
	}

	// Force eager footer read so errors surface here rather than at first query.
	if _, err := db.ExecContext(ctx, `DESCRIBE "data"`); err != nil {
		return errz.Wrapf(scrubErr(err, parquetPath), "parquet: describe view for %q",
			location.RedactLiteral(parquetPath))
	}

	return nil
}

// scrubErr returns err with credentials from a remote parquetPath removed
// from its message. DuckDB's errors quote the URL they failed to read, once
// in full and again, possibly cut short mid-credential, in an excerpt of the
// failed statement ("LINE 1: ..."). The excerpt is dropped (sq wrote that
// statement, so it adds nothing), and each full copy of the URL is replaced
// with its redacted form. As a backstop, any other copy of the password, or of
// a query value that the redacted form masks, is masked too; values shorter than four characters are
// skipped there, as masking them would garble the rest of the message.
//
// If parquetPath is local, or the message has nothing to remove, err is
// returned unchanged.
func scrubErr(err error, parquetPath string) error {
	if err == nil || !isRemote(parquetPath) {
		return err
	}

	msg := err.Error()
	if i := strings.Index(msg, "\nLINE "); i >= 0 {
		msg = strings.TrimSpace(msg[:i])
	}
	redacted := location.RedactLiteral(parquetPath)
	msg = strings.ReplaceAll(msg, parquetPath, redacted)

	if u, parseErr := url.Parse(parquetPath); parseErr == nil {
		var secrets []string
		if pw, ok := u.User.Password(); ok {
			secrets = append(secrets, pw)
		}
		if u2, parseErr2 := url.Parse(redacted); parseErr2 == nil {
			shown := u2.Query()
			for k, vals := range u.Query() {
				if !slices.Equal(vals, shown[k]) {
					secrets = append(secrets, vals...)
				}
			}
		}
		for _, v := range secrets {
			if len(v) >= 4 {
				msg = strings.ReplaceAll(msg, v, "xxxxx")
			}
		}
	}

	if msg == err.Error() {
		return err
	}
	return errz.New(msg)
}

// ValidateSource implements driver.Driver.
func (d *driveri) ValidateSource(src *source.Source) (*source.Source, error) {
	d.log.Debug("Validating source", lga.Src, src)
	if src.Type != drivertype.Parquet {
		return nil, errz.Errorf("expected driver type {%s} but got {%s}",
			drivertype.Parquet, src.Type)
	}
	parquetPath, _, err := parseLocation(src.Location)
	if err != nil {
		return nil, errw(err)
	}
	if err = checkNoWildcard(parquetPath); err != nil {
		return nil, err
	}
	return src, nil
}

// checkNoWildcard returns an error if parquetPath, the path or URL handed to
// read_parquet, contains a character that DuckDB treats as glob syntax. DuckDB
// would match the name as a pattern, and so could read a different file, or
// several. A parquet source is a single file, so such a location is rejected.
// (DuckDB can match these characters literally, e.g. "[*]", but sq doesn't
// rewrite the location to do so.)
//
// Which characters are glob syntax depends on the kind of location:
//
//   - Object store (s3://, gs://, etc.): '*', '[' and '\' anywhere after the
//     bucket. DuckDB treats the query string and fragment as part of the
//     object key, so they're checked too. '?' is matched literally.
//   - http(s): DuckDB refuses a '*' anywhere in the URL, with an error about a
//     setting that sq doesn't expose, and reads the others literally. The raw
//     URL is checked, so an encoded "%2A", which DuckDB sends as is, passes.
//   - Anything else is a local path, including a file:// URL: '*' (and "**"),
//     '?', and '[' opening a character class.
func checkNoWildcard(parquetPath string) error {
	p, chars := parquetPath, "*?["
	switch {
	case isHTTP(p):
		chars = "*"
	case location.IsObjectStore(p):
		chars = `*[\`
		// Skip the scheme and the bucket (and any userinfo before it).
		_, p, _ = strings.Cut(p, "://")
		_, p, _ = strings.Cut(p, "/")
	}

	if i := strings.IndexAny(p, chars); i >= 0 {
		return errz.Errorf("parquet: location %s: '%c' is a wildcard character for DuckDB, "+
			"so a location can't contain it",
			location.RedactLiteral(parquetPath), p[i])
	}
	return nil
}

// checkNotDir returns an error if parquetPath is a local directory. DuckDB
// reads a directory as all of the files in it, but a parquet source is a
// single file. DuckDB doesn't list a remote "directory", so a remote location
// isn't checked.
func checkNotDir(parquetPath string) error {
	p := parquetPath
	if after, ok := strings.CutPrefix(p, "file://"); ok {
		// DuckDB reads a file:// URL as a local path.
		p = strings.TrimPrefix(after, "localhost")
	}
	if fi, err := os.Stat(p); err == nil && fi.IsDir() {
		return errz.Errorf("parquet: location is a directory, not a file: %s", parquetPath)
	}
	return nil
}

// isHTTP reports whether loc is an http:// or https:// URL.
func isHTTP(loc string) bool {
	l := strings.ToLower(loc)
	return strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://")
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
	if !isRemote(src.Location) {
		if err := checkNotDir(src.Location); err != nil {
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

// isRemote reports whether loc is a URL (http://, https://, s3://, gs://,
// etc.) rather than a local file path. DuckDB's httpfs reads remote locations
// directly, so sq's files package (download cache, HEAD-based ping, os.Stat)
// never sees their content.
func isRemote(loc string) bool {
	return strings.Contains(loc, "://")
}

// errw wraps err with the package's standard boundary prefix. Errors crossing
// from DuckDB or the filesystem into sq go through here so the stack trace
// anchors at the parquet-side caller.
func errw(err error) error {
	return errz.Wrap(err, "parquet")
}

// parseLocation splits a parquet source location into the file/URL path that
// will be passed to read_parquet(...) and the DSN query string forwarded to
// the underlying DuckDB connection.
//
// For local file paths, a "?key=val&..." suffix is treated as DuckDB
// connection options; everything before it is the path. Exception: '?' is a
// legal filename character, so if the whole location names an existing file,
// the literal path wins and no options are extracted.
//
// For remote URLs (any location containing "://", such as https://, s3://,
// or gs://), the query string belongs to the URL itself. Presigned S3 URLs,
// for example, carry signature/expiry as query parameters that must reach
// read_parquet(...) intact. The full location is returned as the path and
// no DSN query is extracted, so there's no way yet to set DuckDB connection
// options for a remote source.
func parseLocation(loc string) (path, dsnQuery string, err error) {
	if loc == "" {
		// No "parquet:" prefix here; callers wrap via errw.
		return "", "", errz.New("location must not be empty")
	}
	if isRemote(loc) {
		return loc, "", nil
	}
	if i := strings.LastIndex(loc, "?"); i >= 0 {
		if _, err := os.Stat(loc); err == nil {
			return loc, "", nil
		}
		return loc[:i], loc[i+1:], nil
	}
	return loc, "", nil
}

// escapeSingleQuotes doubles every ' in s, suitable for splicing inside a
// SQL single-quoted string literal. This is defense-in-depth: callers should
// have already validated path is a clean file path or parsed URL before
// reaching here.
func escapeSingleQuotes(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}
