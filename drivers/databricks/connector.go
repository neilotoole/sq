package databricks

import (
	"cmp"
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"io"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// The scrubbing connector wraps databricks-sql-go's connector, and the
// conns, stmts, rows and txs it returns, so that no driver error that reaches
// sq carries the access token or a presigned Cloud Fetch URL. Each error is
// replaced by a scrubError, whose text has the secrets and every URL's query
// and userinfo removed, and which unwraps to the original. Nothing in sq
// prints an unwrapped error's text.

// redacted replaces a secret in scrubbed text.
const redacted = "xxxxx"

// registeredDriver returns databricks-sql-go's registered driver. sql.Open
// calls the driver's OpenConnector at once, and the driver rejects an empty
// DSN, so this opens a minimal valid DSN. Neither call touches the network.
var registeredDriver = sync.OnceValues(func() (sqldriver.DriverContext, error) {
	db, err := sql.Open("databricks", "localhost:443")
	if err != nil {
		return nil, errz.Wrap(err, "databricks: load driver")
	}
	drvr := db.Driver()
	if err = db.Close(); err != nil {
		return nil, errz.Wrap(err, "databricks: load driver")
	}
	dc, ok := drvr.(sqldriver.DriverContext)
	if !ok {
		return nil, errz.Errorf("databricks: driver %T doesn't implement driver.DriverContext", drvr)
	}
	return dc, nil
})

// newConnector returns a connector for the databricks-sql-go DSN dsn, which
// scrubs secrets from every error that it, and the conns, stmts and rows it
// returns, produce. The returned error is scrubbed too.
func newConnector(dsn string, secrets []string) (sqldriver.Connector, error) {
	dc, err := registeredDriver()
	if err != nil {
		return nil, err
	}
	c, err := dc.OpenConnector(dsn)
	if err != nil {
		return nil, scrub(err, secrets)
	}
	return &scrubConnector{impl: c, secrets: secrets}, nil
}

// locationSecrets returns the forms of the access token in the sq location
// loc, for scrubbing. It returns nil if loc has no token.
func locationSecrets(loc string) []string {
	u, err := url.Parse(loc)
	if err != nil || u.User == nil {
		return nil
	}
	pat, _ := u.User.Password()
	return secretForms(pat)
}

// secretForms returns the forms of secret s that can appear in error text:
// s itself, its query and path escapes, and its userinfo escape. It returns
// nil if s is empty.
func secretForms(s string) []string {
	if s == "" {
		return nil
	}
	userinfo := strings.TrimPrefix(url.UserPassword("x", s).String(), "x:")
	forms := []string{s, url.QueryEscape(s), url.PathEscape(s), userinfo}
	slices.Sort(forms)
	return slices.Compact(forms)
}

// urlRe matches a URL with a scheme, up to whitespace, a quote or an angle
// bracket.
var urlRe = regexp.MustCompile("[A-Za-z][A-Za-z0-9+.-]*://[^\\s\"'`<>]+")

// scrubText returns s with each of secrets replaced, and every URL's
// userinfo, query and fragment removed.
func scrubText(s string, secrets []string) string {
	secrets = slices.Clone(secrets)
	// Longest first, so that a secret that contains another is replaced
	// whole.
	slices.SortFunc(secrets, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	for _, secret := range secrets {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, redacted)
		}
	}
	return urlRe.ReplaceAllStringFunc(s, scrubURL)
}

// scrubURL returns u, which urlRe matched, without its userinfo, query and
// fragment.
func scrubURL(u string) string {
	scheme, rest, _ := strings.Cut(u, "://")
	if i := strings.IndexAny(rest, "?#"); i >= 0 {
		rest = rest[:i]
	}
	authority := rest
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		authority = rest[:i]
	}
	if i := strings.LastIndexByte(authority, '@'); i >= 0 {
		rest = rest[i+1:]
	}
	return scheme + "://" + rest
}

// scrubError is an error whose text has been scrubbed of secrets. It unwraps
// to the original error, so that errors.Is and errors.As, including
// database/sql's driver.ErrBadConn checks, still work. It deliberately has no
// Format method, so every fmt verb, including %+v, prints only the scrubbed
// text.
type scrubError struct {
	err error
	msg string
}

// Error implements error. It returns the scrubbed text.
func (e *scrubError) Error() string { return e.msg }

// Unwrap returns the original error. Don't print its text.
func (e *scrubError) Unwrap() error { return e.err }

// scrub returns err as a *scrubError, with the text scrubbed of secrets and
// without trailing whitespace. The sentinels that database/sql compares by
// identity (io.EOF, driver.ErrSkip and driver.ErrRemoveArgument), and nil,
// are returned unchanged. So is an error that is already a *scrubError.
func scrub(err error, secrets []string) error {
	switch err { //nolint:errorlint // database/sql compares these by identity.
	case nil, io.EOF, sqldriver.ErrSkip, sqldriver.ErrRemoveArgument:
		return err
	}
	if se, ok := err.(*scrubError); ok { //nolint:errorlint // Only the outermost error.
		return se
	}
	// The server's messages end in a newline: trim it, so that no blank line
	// follows the error when printed.
	return &scrubError{err: err, msg: strings.TrimRightFunc(scrubText(err.Error(), secrets), unicode.IsSpace)}
}

var (
	_ sqldriver.Connector = (*scrubConnector)(nil)
	_ io.Closer           = (*scrubConnector)(nil)
)

// scrubConnector is a sqldriver.Connector that scrubs secrets from errors.
type scrubConnector struct {
	impl    sqldriver.Connector
	secrets []string
}

// Connect implements sqldriver.Connector.
func (c *scrubConnector) Connect(ctx context.Context) (sqldriver.Conn, error) {
	conn, err := c.impl.Connect(ctx)
	if err != nil {
		return nil, scrub(err, c.secrets)
	}
	return &scrubConn{impl: conn, secrets: c.secrets}, nil
}

// Driver implements sqldriver.Connector.
func (c *scrubConnector) Driver() sqldriver.Driver {
	return c.impl.Driver()
}

// Close implements io.Closer, which sql.DB.Close calls.
func (c *scrubConnector) Close() error {
	if closer, ok := c.impl.(io.Closer); ok {
		return scrub(closer.Close(), c.secrets)
	}
	return nil
}

var (
	_ sqldriver.Conn               = (*scrubConn)(nil)
	_ sqldriver.Validator          = (*scrubConn)(nil)
	_ sqldriver.SessionResetter    = (*scrubConn)(nil)
	_ sqldriver.NamedValueChecker  = (*scrubConn)(nil)
	_ sqldriver.Pinger             = (*scrubConn)(nil)
	_ sqldriver.QueryerContext     = (*scrubConn)(nil)
	_ sqldriver.ExecerContext      = (*scrubConn)(nil)
	_ sqldriver.ConnBeginTx        = (*scrubConn)(nil)
	_ sqldriver.ConnPrepareContext = (*scrubConn)(nil)
)

// scrubConn is a sqldriver.Conn that scrubs secrets from errors. It
// implements each optional interface that databricks-sql-go's conn does. If
// the wrapped conn doesn't implement one, the method behaves as database/sql
// does when the interface is absent.
type scrubConn struct {
	impl    sqldriver.Conn
	secrets []string

	// dropEmptyResult is true if QueryContext returns rows without any columns for a
	// statement that has no result. See isEmptyResult.
	dropEmptyResult bool
}

// Prepare implements sqldriver.Conn.
func (c *scrubConn) Prepare(query string) (sqldriver.Stmt, error) {
	stmt, err := c.impl.Prepare(query)
	if err != nil {
		return nil, scrub(err, c.secrets)
	}
	return &scrubStmt{impl: stmt, secrets: c.secrets}, nil
}

// PrepareContext implements sqldriver.ConnPrepareContext.
func (c *scrubConn) PrepareContext(ctx context.Context, query string) (sqldriver.Stmt, error) {
	pc, ok := c.impl.(sqldriver.ConnPrepareContext)
	if !ok {
		return c.Prepare(query)
	}
	stmt, err := pc.PrepareContext(ctx, query)
	if err != nil {
		return nil, scrub(err, c.secrets)
	}
	return &scrubStmt{impl: stmt, secrets: c.secrets}, nil
}

// Close implements sqldriver.Conn.
func (c *scrubConn) Close() error {
	return scrub(c.impl.Close(), c.secrets)
}

// Begin implements sqldriver.Conn.
func (c *scrubConn) Begin() (sqldriver.Tx, error) {
	tx, err := c.impl.Begin() //nolint:staticcheck // The fallback for a conn without BeginTx.
	if err != nil {
		return nil, scrub(err, c.secrets)
	}
	return &scrubTx{impl: tx, secrets: c.secrets}, nil
}

// BeginTx implements sqldriver.ConnBeginTx.
func (c *scrubConn) BeginTx(ctx context.Context, opts sqldriver.TxOptions) (sqldriver.Tx, error) {
	bt, ok := c.impl.(sqldriver.ConnBeginTx)
	if !ok {
		if opts.Isolation != 0 || opts.ReadOnly {
			return nil, errz.New("databricks: transaction options aren't supported")
		}
		return c.Begin()
	}
	tx, err := bt.BeginTx(ctx, opts)
	if err != nil {
		return nil, scrub(err, c.secrets)
	}
	return &scrubTx{impl: tx, secrets: c.secrets}, nil
}

// IsValid implements sqldriver.Validator.
func (c *scrubConn) IsValid() bool {
	if v, ok := c.impl.(sqldriver.Validator); ok {
		return v.IsValid()
	}
	return true
}

// ResetSession implements sqldriver.SessionResetter.
func (c *scrubConn) ResetSession(ctx context.Context) error {
	if sr, ok := c.impl.(sqldriver.SessionResetter); ok {
		return scrub(sr.ResetSession(ctx), c.secrets)
	}
	return nil
}

// CheckNamedValue implements sqldriver.NamedValueChecker.
func (c *scrubConn) CheckNamedValue(nv *sqldriver.NamedValue) error {
	if nvc, ok := c.impl.(sqldriver.NamedValueChecker); ok {
		return scrub(nvc.CheckNamedValue(nv), c.secrets)
	}
	return sqldriver.ErrSkip
}

// Ping implements sqldriver.Pinger.
func (c *scrubConn) Ping(ctx context.Context) error {
	if p, ok := c.impl.(sqldriver.Pinger); ok {
		return scrub(p.Ping(ctx), c.secrets)
	}
	return nil
}

// QueryContext implements sqldriver.QueryerContext.
func (c *scrubConn) QueryContext(ctx context.Context, query string, args []sqldriver.NamedValue,
) (sqldriver.Rows, error) {
	q, ok := c.impl.(sqldriver.QueryerContext)
	if !ok {
		return nil, sqldriver.ErrSkip
	}
	rows, err := q.QueryContext(ctx, query, args)
	if err != nil {
		return nil, scrub(err, c.secrets)
	}
	scrubbed := &scrubRows{impl: rows, secrets: c.secrets}
	if !c.dropEmptyResult || !isEmptyResult(scrubbed) {
		return scrubbed, nil
	}
	if err = scrubbed.peek(); errors.Is(err, io.EOF) {
		return noRows{}, scrubbed.Close()
	}
	if err != nil {
		_ = scrubbed.Close()
		return nil, err
	}
	return scrubbed, nil
}

// ExecContext implements sqldriver.ExecerContext.
func (c *scrubConn) ExecContext(ctx context.Context, query string, args []sqldriver.NamedValue,
) (sqldriver.Result, error) {
	e, ok := c.impl.(sqldriver.ExecerContext)
	if !ok {
		return nil, sqldriver.ErrSkip
	}
	res, err := e.ExecContext(ctx, query, args)
	if err != nil {
		return nil, scrub(err, c.secrets)
	}
	return &scrubResult{impl: res, secrets: c.secrets}, nil
}

var (
	_ sqldriver.Stmt             = (*scrubStmt)(nil)
	_ sqldriver.StmtExecContext  = (*scrubStmt)(nil)
	_ sqldriver.StmtQueryContext = (*scrubStmt)(nil)
)

// scrubStmt is a sqldriver.Stmt that scrubs secrets from errors. It
// implements sqldriver.StmtExecContext and sqldriver.StmtQueryContext, which
// databricks-sql-go needs: its stmt's Exec and Query aren't implemented.
type scrubStmt struct {
	impl    sqldriver.Stmt
	secrets []string
}

// Close implements sqldriver.Stmt.
func (s *scrubStmt) Close() error {
	return scrub(s.impl.Close(), s.secrets)
}

// NumInput implements sqldriver.Stmt.
func (s *scrubStmt) NumInput() int {
	return s.impl.NumInput()
}

// Exec implements sqldriver.Stmt.
func (s *scrubStmt) Exec(args []sqldriver.Value) (sqldriver.Result, error) {
	res, err := s.impl.Exec(args) //nolint:staticcheck // Required by sqldriver.Stmt.
	if err != nil {
		return nil, scrub(err, s.secrets)
	}
	return &scrubResult{impl: res, secrets: s.secrets}, nil
}

// Query implements sqldriver.Stmt.
func (s *scrubStmt) Query(args []sqldriver.Value) (sqldriver.Rows, error) {
	rows, err := s.impl.Query(args) //nolint:staticcheck // Required by sqldriver.Stmt.
	if err != nil {
		return nil, scrub(err, s.secrets)
	}
	return &scrubRows{impl: rows, secrets: s.secrets}, nil
}

// ExecContext implements sqldriver.StmtExecContext.
func (s *scrubStmt) ExecContext(ctx context.Context, args []sqldriver.NamedValue) (sqldriver.Result, error) {
	e, ok := s.impl.(sqldriver.StmtExecContext)
	if !ok {
		vals, err := namedValues(args)
		if err != nil {
			return nil, err
		}
		return s.Exec(vals)
	}
	res, err := e.ExecContext(ctx, args)
	if err != nil {
		return nil, scrub(err, s.secrets)
	}
	return &scrubResult{impl: res, secrets: s.secrets}, nil
}

// QueryContext implements sqldriver.StmtQueryContext.
func (s *scrubStmt) QueryContext(ctx context.Context, args []sqldriver.NamedValue) (sqldriver.Rows, error) {
	q, ok := s.impl.(sqldriver.StmtQueryContext)
	if !ok {
		vals, err := namedValues(args)
		if err != nil {
			return nil, err
		}
		return s.Query(vals)
	}
	rows, err := q.QueryContext(ctx, args)
	if err != nil {
		return nil, scrub(err, s.secrets)
	}
	return &scrubRows{impl: rows, secrets: s.secrets}, nil
}

// namedValues returns the values of args, for a stmt without the context
// methods. Like database/sql, it rejects named parameters.
func namedValues(args []sqldriver.NamedValue) ([]sqldriver.Value, error) {
	vals := make([]sqldriver.Value, len(args))
	for i, arg := range args {
		if arg.Name != "" {
			return nil, errz.New("databricks: named parameters aren't supported")
		}
		vals[i] = arg.Value
	}
	return vals, nil
}

var (
	_ sqldriver.Rows                           = (*scrubRows)(nil)
	_ sqldriver.RowsColumnTypeScanType         = (*scrubRows)(nil)
	_ sqldriver.RowsColumnTypeDatabaseTypeName = (*scrubRows)(nil)
	_ sqldriver.RowsColumnTypeLength           = (*scrubRows)(nil)
	_ sqldriver.RowsColumnTypeNullable         = (*scrubRows)(nil)
	_ sqldriver.RowsColumnTypePrecisionScale   = (*scrubRows)(nil)
)

// scrubRows is a sqldriver.Rows that scrubs secrets from errors, including
// Cloud Fetch download errors from Next. It implements the column-type
// interfaces. If the wrapped rows don't implement one, the method returns
// what database/sql uses when the interface is absent.
type scrubRows struct {
	impl    sqldriver.Rows
	secrets []string

	// peeked is the first row, if peek has read it and Next hasn't returned it yet.
	peeked []sqldriver.Value
}

// isEmptyResult returns true if rows have the column that the warehouse returns for a
// statement without a result, such as a BEGIN ... END block without a query. There's
// then no row either. With one, it's a query that named its column that way.
func isEmptyResult(rows *scrubRows) bool {
	cols := rows.Columns()
	return len(cols) == 1 && cols[0] == "Result" && rows.ColumnTypeDatabaseTypeName(0) == "STRING"
}

// peek reads the first row, which Next then returns. The error is io.EOF if there's
// none.
func (r *scrubRows) peek() error {
	row := make([]sqldriver.Value, len(r.Columns()))
	if err := r.Next(row); err != nil {
		return err
	}
	r.peeked = row
	return nil
}

// noRows is a sqldriver.Rows without columns.
type noRows struct{}

// Columns implements sqldriver.Rows.
func (noRows) Columns() []string { return nil }

// Close implements sqldriver.Rows.
func (noRows) Close() error { return nil }

// Next implements sqldriver.Rows.
func (noRows) Next([]sqldriver.Value) error { return io.EOF }

// Columns implements sqldriver.Rows.
func (r *scrubRows) Columns() []string {
	return r.impl.Columns()
}

// Close implements sqldriver.Rows.
func (r *scrubRows) Close() error {
	return scrub(r.impl.Close(), r.secrets)
}

// Next implements sqldriver.Rows. The io.EOF that ends the rows is returned
// unchanged.
func (r *scrubRows) Next(dest []sqldriver.Value) error {
	if r.peeked != nil {
		copy(dest, r.peeked)
		r.peeked = nil
		return nil
	}
	return scrub(r.impl.Next(dest), r.secrets)
}

// ColumnTypeScanType implements sqldriver.RowsColumnTypeScanType.
func (r *scrubRows) ColumnTypeScanType(index int) reflect.Type {
	if x, has := r.impl.(sqldriver.RowsColumnTypeScanType); has {
		return x.ColumnTypeScanType(index)
	}
	return reflect.TypeFor[any]()
}

// ColumnTypeDatabaseTypeName implements
// sqldriver.RowsColumnTypeDatabaseTypeName.
func (r *scrubRows) ColumnTypeDatabaseTypeName(index int) string {
	if x, has := r.impl.(sqldriver.RowsColumnTypeDatabaseTypeName); has {
		return x.ColumnTypeDatabaseTypeName(index)
	}
	return ""
}

// ColumnTypeLength implements sqldriver.RowsColumnTypeLength.
func (r *scrubRows) ColumnTypeLength(index int) (length int64, ok bool) {
	if x, has := r.impl.(sqldriver.RowsColumnTypeLength); has {
		return x.ColumnTypeLength(index)
	}
	return 0, false
}

// ColumnTypeNullable implements sqldriver.RowsColumnTypeNullable.
func (r *scrubRows) ColumnTypeNullable(index int) (nullable, ok bool) {
	if x, has := r.impl.(sqldriver.RowsColumnTypeNullable); has {
		return x.ColumnTypeNullable(index)
	}
	return false, false
}

// ColumnTypePrecisionScale implements
// sqldriver.RowsColumnTypePrecisionScale.
func (r *scrubRows) ColumnTypePrecisionScale(index int) (precision, scale int64, ok bool) {
	if x, has := r.impl.(sqldriver.RowsColumnTypePrecisionScale); has {
		return x.ColumnTypePrecisionScale(index)
	}
	return 0, 0, false
}

var _ sqldriver.Tx = (*scrubTx)(nil)

// scrubTx is a sqldriver.Tx that scrubs secrets from errors.
type scrubTx struct {
	impl    sqldriver.Tx
	secrets []string
}

// Commit implements sqldriver.Tx.
func (t *scrubTx) Commit() error {
	return scrub(t.impl.Commit(), t.secrets)
}

// Rollback implements sqldriver.Tx.
func (t *scrubTx) Rollback() error {
	return scrub(t.impl.Rollback(), t.secrets)
}

var _ sqldriver.Result = (*scrubResult)(nil)

// scrubResult is a sqldriver.Result that scrubs secrets from errors.
type scrubResult struct {
	impl    sqldriver.Result
	secrets []string
}

// LastInsertId implements sqldriver.Result.
func (r *scrubResult) LastInsertId() (int64, error) {
	n, err := r.impl.LastInsertId()
	return n, scrub(err, r.secrets)
}

// RowsAffected implements sqldriver.Result.
func (r *scrubResult) RowsAffected() (int64, error) {
	n, err := r.impl.RowsAffected()
	return n, scrub(err, r.secrets)
}
