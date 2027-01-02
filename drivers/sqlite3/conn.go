package sqlite3

import (
	"context"
	sqldriver "database/sql/driver"
	"net/url"
	"strings"
	"time"

	msqlite3 "github.com/mattn/go-sqlite3"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlz"
)

// wrappedConn wraps go-sqlite3's connection to read columns of a date or time type.
// SQLite lets such a column hold any text. If go-sqlite3 can't parse the text,
// it returns the zero time, and the text is lost. So wrappedRows makes
// go-sqlite3 return the stored value, and then converts it.
type wrappedConn struct {
	*msqlite3.SQLiteConn

	// loc is the location's _loc param, or nil.
	loc *time.Location
}

// wrapConn returns a wrappedConn for c, which was opened with dsn.
func wrapConn(c sqldriver.Conn, dsn string) (*wrappedConn, error) {
	sqliteConn, ok := c.(*msqlite3.SQLiteConn)
	if !ok {
		return nil, errz.Errorf("unexpected SQLite connection type %T", c)
	}
	loc, err := dsnLoc(dsn)
	if err != nil {
		return nil, err
	}
	return &wrappedConn{SQLiteConn: sqliteConn, loc: loc}, nil
}

// QueryContext implements [sqldriver.QueryerContext].
func (c *wrappedConn) QueryContext(ctx context.Context, query string, args []sqldriver.NamedValue,
) (sqldriver.Rows, error) {
	r, err := c.SQLiteConn.QueryContext(ctx, query, args)
	return wrapRows(r, c.loc), err
}

// PrepareContext implements [sqldriver.ConnPrepareContext].
func (c *wrappedConn) PrepareContext(ctx context.Context, query string) (sqldriver.Stmt, error) {
	s, err := c.SQLiteConn.PrepareContext(ctx, query)
	if sqliteStmt, ok := s.(*msqlite3.SQLiteStmt); ok && sqliteStmt != nil {
		return &wrappedStmt{SQLiteStmt: sqliteStmt, loc: c.loc}, err
	}
	return s, err
}

// wrappedStmt wraps go-sqlite3's prepared statement. See wrappedConn.
type wrappedStmt struct {
	*msqlite3.SQLiteStmt
	loc *time.Location
}

// QueryContext implements [sqldriver.StmtQueryContext].
func (s *wrappedStmt) QueryContext(ctx context.Context, args []sqldriver.NamedValue) (sqldriver.Rows, error) {
	r, err := s.SQLiteStmt.QueryContext(ctx, args)
	return wrapRows(r, s.loc), err
}

// wrappedRows wraps go-sqlite3's rows. It converts the values of the columns of a date
// or time type as go-sqlite3 does, except that it reads more forms of offset (see
// offsetFormats), and returns text that it can't parse as it's stored, instead of
// the zero time.
type wrappedRows struct {
	*msqlite3.SQLiteRows
	loc *time.Location

	// timeCols are the indexes of the columns to convert.
	timeCols []int
}

// wrapRows returns r, wrapped if it has a column of a date or time type.
func wrapRows(r sqldriver.Rows, loc *time.Location) sqldriver.Rows {
	sqliteRows, ok := r.(*msqlite3.SQLiteRows)
	if !ok || sqliteRows == nil {
		return r
	}

	// DeclTypes returns the slice that go-sqlite3 itself reads, for each value,
	// to decide whether to convert it. So clearing a column's type there makes
	// it return the stored value. This doesn't change the types that
	// database/sql reports, as ColumnTypeDatabaseTypeName and
	// ColumnTypeScanType ask SQLite. The slice can be shared with later queries
	// of a cached statement, which is why the check uses ColumnTypeScanType.
	//
	// If a new version of go-sqlite3 returns a copy, then it converts the values
	// as before, and TestQueryTimeColumn_Unparseable fails.
	var timeCols []int
	declTypes := sqliteRows.DeclTypes()
	for i := range declTypes {
		if sqliteRows.ColumnTypeScanType(i) == sqlz.RTypeNullTime {
			declTypes[i] = ""
			timeCols = append(timeCols, i)
		}
	}
	if len(timeCols) == 0 {
		return r
	}
	return &wrappedRows{SQLiteRows: sqliteRows, loc: loc, timeCols: timeCols}
}

// Next implements [sqldriver.Rows].
func (r *wrappedRows) Next(dest []sqldriver.Value) error {
	if err := r.SQLiteRows.Next(dest); err != nil {
		return err // It can be io.EOF.
	}

	for _, i := range r.timeCols {
		var t time.Time
		switch v := dest[i].(type) {
		case int64:
			t = epochToTime(v)
		case string:
			var ok bool
			if t, ok = parseTimeText(v); !ok {
				continue
			}
		default:
			continue
		}
		if r.loc != nil {
			t = t.In(r.loc)
		}
		dest[i] = t
	}
	return nil
}

// dsnLoc returns the time zone of dsn's _loc param, or nil if it has none. It
// reads dsn as go-sqlite3 does.
func dsnLoc(dsn string) (*time.Location, error) {
	_, query, _ := strings.Cut(dsn, "?")
	params, err := url.ParseQuery(query)
	if err != nil {
		return nil, errz.New("invalid SQLite location params") // err could have a secret.
	}
	switch name := params.Get("_loc"); strings.ToLower(name) {
	case "":
		return nil, nil //nolint:nilnil
	case "auto":
		return time.Local, nil
	default:
		return errz.Return(time.LoadLocation(name))
	}
}
