package parquet

import (
	"context"
	"database/sql"
	"log/slog"
	"net/url"
	"path"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

var _ driver.Grip = (*grip)(nil)

// grip implements driver.Grip for a Parquet source. It wraps an in-memory
// DuckDB grip that holds a "data" view pointing at read_parquet(<path>).
// SourceMetadata is rewritten so the source reports as drivertype.Parquet
// rather than the underlying DuckDB, and the "data" view reports as a table
// (see asMonotable).
type grip struct {
	log    *slog.Logger
	src    *source.Source
	files  *files.Files
	dbGrip driver.Grip
}

// DB implements driver.Grip.
func (g *grip) DB(ctx context.Context) (*sql.DB, error) {
	db, err := g.dbGrip.DB(ctx)
	return db, errw(err)
}

// SQLDriver implements driver.Grip.
func (g *grip) SQLDriver() driver.SQLDriver {
	return g.dbGrip.SQLDriver()
}

// Source implements driver.Grip.
func (g *grip) Source() *source.Source {
	return g.src
}

// SourceMetadata implements driver.Grip.
func (g *grip) SourceMetadata(ctx context.Context, noSchema bool) (*metadata.Source, error) {
	md, err := g.dbGrip.SourceMetadata(ctx, noSchema)
	if err != nil {
		return nil, errw(err)
	}

	md.Handle = g.src.Handle
	md.Driver = drivertype.Parquet
	md.Location = g.src.Location
	for _, tbl := range md.Tables {
		asMonotable(tbl)
	}
	md.RecomputeTableCounts()

	if isRemote(g.src.Location) {
		// DuckDB's httpfs reads remote files directly, so sq's download
		// cache never holds them and files.Filesize can't report a size:
		// for http(s) it looks in that cache, and for s3://, gs:// etc. it
		// calls os.Stat on the URL. Derive the name from the URL path, and
		// leave Size nil rather than make an extra request to find it.
		md.Name = remoteFileName(g.src.Location)
		md.FQName = md.Name
		return md, nil
	}

	if md.Name, err = location.Filename(g.src.Location); err != nil {
		return nil, err
	}
	md.FQName = md.Name

	var size int64
	if size, err = g.files.Filesize(ctx, g.src); err != nil {
		return nil, err
	}
	md.Size = &size

	return md, nil
}

// remoteFileName returns the file name of a remote location: the last segment
// of its path. If the location has no path, it returns the host. If the
// location doesn't parse, it returns the redacted location. It never returns
// credentials from the location's userinfo or query string.
//
// For an object store, DuckDB uses everything after the bucket as the object
// key, so '%', '?' and '#' in the name are literal, and are kept. For any
// other URL, the query string and fragment are dropped, and the segment is
// decoded after it's split from the path, so that an encoded slash ("%2F")
// stays part of the name.
func remoteFileName(loc string) string {
	u, err := url.Parse(loc)
	if err != nil {
		return location.RedactLiteral(loc)
	}
	if u.Path == "" || u.Path == "/" {
		return u.Host
	}
	if location.IsObjectStore(loc) {
		return objectName(loc)
	}
	name := path.Base(u.EscapedPath())
	if unescaped, err := url.PathUnescape(name); err == nil {
		name = unescaped
	}
	return name
}

// objectName returns the last segment of an object-store location's key. Any
// text from the first '?' or '#' on is taken from the redacted location. The
// text before it isn't, because redacting a URL also re-encodes its path: a
// space would become "%20".
func objectName(loc string) string {
	_, key, _ := strings.Cut(loc, "://")
	_, key, _ = strings.Cut(key, "/")
	i := strings.IndexAny(key, "?#")
	if i < 0 {
		return path.Base(key)
	}
	name := path.Base(key[:i])
	redacted := location.RedactLiteral(loc)
	if j := strings.IndexAny(redacted, "?#"); j >= 0 {
		name += redacted[j:]
	}
	return name
}

// TableMetadata implements driver.Grip.
func (g *grip) TableMetadata(ctx context.Context, tblName string) (*metadata.Table, error) {
	if tblName != source.MonotableName {
		return nil, errz.Errorf("parquet: table name should be %q, but got: %s",
			source.MonotableName, tblName)
	}
	md, err := g.dbGrip.TableMetadata(ctx, tblName)
	if err != nil {
		return nil, errw(err)
	}
	asMonotable(md)
	return md, nil
}

// asMonotable makes the "data" view that backs a parquet source report as a
// table, like the monotable of the other document drivers. The view is how
// the driver reads the file (lazily, with pushdown), not something the user
// created, so TableType says "table" while DBTableType keeps DuckDB's "VIEW".
// ViewDefinition is cleared: it holds sq's own read_parquet SQL, and the
// path or URL in it is already in the source's location.
func asMonotable(tbl *metadata.Table) {
	if tbl == nil || tbl.Name != source.MonotableName {
		return
	}
	tbl.TableType = sqlz.TableTypeTable
	tbl.ViewDefinition = ""
}

// DBSemver implements driver.Grip.
func (g *grip) DBSemver(ctx context.Context) (string, error) {
	ver, err := g.dbGrip.DBSemver(ctx)
	return ver, errw(err)
}

// Close implements driver.Grip.
func (g *grip) Close() error {
	g.log.Debug(lgm.CloseDB, lga.Handle, g.src.Handle)
	return errw(g.dbGrip.Close())
}
