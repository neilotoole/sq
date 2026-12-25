package databricks

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net/url"
	"reflect"
	"testing"

	dbsqlerr "github.com/databricks/databricks-sql-go/v2/errors"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
)

// patWeird is a fake PAT whose escaped forms differ from the raw one.
const patWeird = "dapi/SE CRET+?&"

func TestScrubText(t *testing.T) {
	secrets := secretForms(patWeird)
	require.Contains(t, secrets, patWeird)
	require.Contains(t, secrets, url.QueryEscape(patWeird))
	require.Contains(t, secrets, url.PathEscape(patWeird))

	for _, s := range secrets {
		got := scrubText("token "+s+" here", secrets)
		require.NotContains(t, got, s)
		require.NotContains(t, got, "SE")
		require.Equal(t, "token xxxxx here", got)
	}

	got := scrubText(`Get "https://bkt.s3.amazonaws.com/a/b?X-Amz-Signature=SIG&X-Amz-Security-Token=TOK": `+
		`dial tcp: i/o timeout`, nil)
	require.NotContains(t, got, "SIG")
	require.NotContains(t, got, "TOK")
	require.NotContains(t, got, "X-Amz")
	require.Equal(t, `Get "https://bkt.s3.amazonaws.com/a/b": dial tcp: i/o timeout`, got)

	got = scrubText("parse https://u:pw@h/p#frag bad", nil)
	require.NotContains(t, got, "pw")
	require.NotContains(t, got, "frag")
	require.Equal(t, "parse https://h/p bad", got)

	got = scrubText(`parse "https://token:`+pat+`@h:x/sql/1.0/warehouses/abc?catalog=c": invalid port`,
		secretForms(pat))
	require.NotContains(t, got, "dapi")
	require.NotContains(t, got, "SECRET")

	const plain = "no such table: actor (SQLSTATE 42P01)"
	require.Equal(t, plain, scrubText(plain, secretForms(pat)))
}

func TestScrub_PassThroughSentinels(t *testing.T) {
	secrets := secretForms(pat)
	for _, err := range []error{nil, io.EOF, sqldriver.ErrSkip, sqldriver.ErrRemoveArgument} {
		require.True(t, err == scrub(err, secrets), "%v", err) //nolint:errorlint,testifylint // Identity.
	}
}

// TestScrub_TrimsTrailingSpace checks that the scrubbed text of an error
// whose message ends in a newline, as the server's messages do, has no
// trailing whitespace, so that no blank line follows it when printed. Other
// whitespace is kept.
func TestScrub_TrimsTrailingSpace(t *testing.T) {
	secrets := secretForms(pat)
	orig := errors.New("execution error: [DELTA_X] line one.\nline two. " + pat + "\n \t\n")
	scrubbed := scrub(orig, secrets)
	require.Equal(t, "execution error: [DELTA_X] line one.\nline two. "+redacted, scrubbed.Error())
	require.True(t, errors.Is(scrubbed, orig))
	require.Equal(t, "databricks: query: execution error: [DELTA_X] line one.\nline two. "+redacted,
		errz.Wrap(scrubbed, "databricks: query").Error())
}

func TestScrub_Unwrap(t *testing.T) {
	secrets := secretForms(pat)
	// orig's own Format prints the PAT, so %+v must not reach it.
	orig := formatterError{fmt.Errorf("x %s: %w", pat, sqldriver.ErrBadConn)}
	scrubbed := scrub(orig, secrets)
	require.Error(t, scrubbed)
	require.True(t, errors.Is(scrubbed, sqldriver.ErrBadConn))
	require.NotContains(t, scrubbed.Error(), pat)
	require.NotContains(t, scrubbed.Error(), "dapi")
	require.NotContains(t, fmt.Sprintf("%+v", scrubbed), "dapi")

	wrapped := errz.Wrap(scrubbed, "databricks: query")
	require.True(t, errors.Is(wrapped, sqldriver.ErrBadConn))
	for _, s := range []string{wrapped.Error(), fmt.Sprintf("%+v", wrapped), fmt.Sprintf("%v", wrapped)} {
		require.NotContains(t, s, "dapi")
	}
	require.NotContains(t, fmt.Sprintf("%+v", errz.Err(scrubbed)), "dapi")

	// Scrubbing an already scrubbed error doesn't nest.
	require.Same(t, scrubbed, scrub(scrubbed, secrets))
}

// TestNewConnector_MalformedDSN checks that the error from the driver's
// OpenConnector, which quotes the DSN, is scrubbed.
func TestNewConnector_MalformedDSN(t *testing.T) {
	secrets := secretForms(pat)
	_, err := newConnector("token:"+pat+"@h.cloud.databricks.com:x/sql/1.0/warehouses/abc", secrets)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "dapi")
	require.NotContains(t, fmt.Sprintf("%+v", errz.Err(err)), "dapi")
}

// TestNewConnector_ValidDSN checks that a valid DSN yields a scrubbing
// connector. Nothing here touches the network.
func TestNewConnector_ValidDSN(t *testing.T) {
	dsn, err := buildDSN(base+"?catalog=c", "", "", nil)
	require.NoError(t, err)
	c, err := newConnector(dsn, secretForms(pat))
	require.NoError(t, err)
	require.IsType(t, &scrubConnector{}, c)
	require.NotNil(t, c.Driver())

	db := sql.OpenDB(c)
	require.NoError(t, db.Close())
}

func TestScrubConn_Interfaces(t *testing.T) {
	secrets := secretForms(pat)
	ctx := context.Background()
	fc := &fakeConn{}
	var conn sqldriver.Conn = &scrubConn{impl: fc, secrets: secrets}

	require.Implements(t, (*sqldriver.Validator)(nil), conn)
	require.Implements(t, (*sqldriver.SessionResetter)(nil), conn)
	require.Implements(t, (*sqldriver.NamedValueChecker)(nil), conn)
	require.Implements(t, (*sqldriver.Pinger)(nil), conn)
	require.Implements(t, (*sqldriver.QueryerContext)(nil), conn)
	require.Implements(t, (*sqldriver.ExecerContext)(nil), conn)
	require.Implements(t, (*sqldriver.ConnBeginTx)(nil), conn)
	require.Implements(t, (*sqldriver.ConnPrepareContext)(nil), conn)

	// Errors are scrubbed and bad-conn matching still works, so the pool
	// evicts the conn.
	err := conn.(sqldriver.Pinger).Ping(ctx)
	require.True(t, errors.Is(err, sqldriver.ErrBadConn))
	require.NotContains(t, err.Error(), "dapi")
	err = conn.(sqldriver.SessionResetter).ResetSession(ctx)
	require.True(t, errors.Is(err, sqldriver.ErrBadConn))
	require.NotContains(t, err.Error(), "dapi")
	require.False(t, conn.(sqldriver.Validator).IsValid())
	err = conn.(sqldriver.NamedValueChecker).CheckNamedValue(&sqldriver.NamedValue{})
	require.True(t, err == sqldriver.ErrSkip) //nolint:errorlint,testifylint // Identity.
	_, err = conn.(sqldriver.ExecerContext).ExecContext(ctx, "fail", nil)
	require.NotContains(t, err.Error(), "dapi")
	_, err = conn.(sqldriver.ConnBeginTx).BeginTx(ctx, sqldriver.TxOptions{})
	require.NotContains(t, err.Error(), "dapi")

	stmt, err := conn.(sqldriver.ConnPrepareContext).PrepareContext(ctx, "q")
	require.NoError(t, err)
	require.Implements(t, (*sqldriver.StmtExecContext)(nil), stmt)
	require.Implements(t, (*sqldriver.StmtQueryContext)(nil), stmt)
	_, err = stmt.(sqldriver.StmtExecContext).ExecContext(ctx, nil)
	require.NotContains(t, err.Error(), "dapi")

	rows, err := stmt.(sqldriver.StmtQueryContext).QueryContext(ctx, nil)
	require.NoError(t, err)
	checkRows(t, rows)

	rows, err = conn.(sqldriver.QueryerContext).QueryContext(ctx, "q", nil)
	require.NoError(t, err)
	checkRows(t, rows)

	_, err = conn.(sqldriver.QueryerContext).QueryContext(ctx, "fail", nil)
	require.NotContains(t, err.Error(), "dapi")
	require.NotContains(t, fmt.Sprintf("%+v", errz.Err(err)), "dapi")
}

// checkRows checks that rows, from a fakeRows, is a scrubbing wrapper that
// forwards the column-type interfaces, and passes io.EOF through.
func checkRows(t *testing.T, rows sqldriver.Rows) {
	t.Helper()
	require.IsType(t, &scrubRows{}, rows)
	require.Implements(t, (*sqldriver.RowsColumnTypeScanType)(nil), rows)
	require.Implements(t, (*sqldriver.RowsColumnTypeDatabaseTypeName)(nil), rows)
	require.Implements(t, (*sqldriver.RowsColumnTypeLength)(nil), rows)
	require.Implements(t, (*sqldriver.RowsColumnTypeNullable)(nil), rows)
	require.Implements(t, (*sqldriver.RowsColumnTypePrecisionScale)(nil), rows)

	require.Equal(t, "INT", rows.(sqldriver.RowsColumnTypeDatabaseTypeName).ColumnTypeDatabaseTypeName(0))
	require.Equal(t, reflect.TypeFor[int32](), rows.(sqldriver.RowsColumnTypeScanType).ColumnTypeScanType(0))
	n, ok := rows.(sqldriver.RowsColumnTypeLength).ColumnTypeLength(0)
	require.True(t, ok)
	require.Equal(t, int64(7), n)
	nullable, ok := rows.(sqldriver.RowsColumnTypeNullable).ColumnTypeNullable(0)
	require.True(t, ok)
	require.True(t, nullable)
	_, _, ok = rows.(sqldriver.RowsColumnTypePrecisionScale).ColumnTypePrecisionScale(0)
	require.False(t, ok)

	dest := make([]sqldriver.Value, 1)
	require.NoError(t, rows.Next(dest))
	err := rows.Next(dest)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "SIG")
	require.NotContains(t, err.Error(), "dapi")
	require.True(t, io.EOF == rows.Next(dest)) //nolint:errorlint // Identity.
	require.NoError(t, rows.Close())
}

// formatterError is an error with a Format method that prints the fake PAT.
type formatterError struct{ error }

func (e formatterError) Format(s fmt.State, _ rune) { _, _ = fmt.Fprintf(s, "formatted %s", pat) }

func (e formatterError) Unwrap() error { return e.error }

// fakeExecError implements dbsqlerr.DBExecutionError. Only Error and
// SqlState are called; the embedded interface is nil.
type fakeExecError struct {
	dbsqlerr.DBExecutionError
	msg      string
	sqlState string
}

func (e *fakeExecError) Error() string    { return e.msg }
func (e *fakeExecError) SqlState() string { return e.sqlState } //nolint:revive // Upstream name.

func TestErrw_NotExist(t *testing.T) {
	secrets := secretForms(pat)

	// The message doesn't name the error class, so the mapping can only come
	// from the typed SQLSTATE.
	notFound := &fakeExecError{msg: "boom " + pat, sqlState: "42P01"}
	err := errw(scrub(notFound, secrets))
	require.True(t, errz.Has[*driver.NotExistError](err))
	require.NotContains(t, err.Error(), "dapi")
	require.NotContains(t, fmt.Sprintf("%+v", err), "dapi")

	// SQLSTATE 42704 doesn't map: AMBIGUOUS_REFERENCE and other classes that
	// aren't a missing object share it with SCHEMA_NOT_FOUND.
	ambiguous := &fakeExecError{msg: "[AMBIGUOUS_REFERENCE] boom", sqlState: "42704"}
	err = errw(scrub(ambiguous, secrets))
	require.Error(t, err)
	require.False(t, errz.Has[*driver.NotExistError](err))

	// The error class in the text, with another SQLSTATE, doesn't map.
	other := &fakeExecError{msg: "[TABLE_OR_VIEW_NOT_FOUND] 42P01", sqlState: "42601"}
	err = errw(scrub(other, secrets))
	require.Error(t, err)
	require.False(t, errz.Has[*driver.NotExistError](err))

	require.False(t, errz.Has[*driver.NotExistError](errw(errors.New("TABLE_OR_VIEW_NOT_FOUND 42P01"))))
	require.NoError(t, errw(nil))
}

// fakeConn implements every optional interface that scrubConn forwards. Its
// errors carry the fake PAT, and its methods named "fail" fail.
type fakeConn struct{}

var (
	_ sqldriver.Conn               = (*fakeConn)(nil)
	_ sqldriver.Validator          = (*fakeConn)(nil)
	_ sqldriver.SessionResetter    = (*fakeConn)(nil)
	_ sqldriver.NamedValueChecker  = (*fakeConn)(nil)
	_ sqldriver.Pinger             = (*fakeConn)(nil)
	_ sqldriver.QueryerContext     = (*fakeConn)(nil)
	_ sqldriver.ExecerContext      = (*fakeConn)(nil)
	_ sqldriver.ConnBeginTx        = (*fakeConn)(nil)
	_ sqldriver.ConnPrepareContext = (*fakeConn)(nil)
)

func fakeErr() error { return fmt.Errorf("token %s rejected", pat) } //nolint:err113 // Test fake.

func (c *fakeConn) Prepare(query string) (sqldriver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

func (c *fakeConn) PrepareContext(_ context.Context, query string) (sqldriver.Stmt, error) {
	if query == "fail" {
		return nil, fakeErr()
	}
	return &fakeStmt{}, nil
}

func (c *fakeConn) Close() error                 { return nil }
func (c *fakeConn) Begin() (sqldriver.Tx, error) { return nil, fakeErr() }

func (c *fakeConn) BeginTx(context.Context, sqldriver.TxOptions) (sqldriver.Tx, error) {
	return nil, fakeErr()
}

func (c *fakeConn) IsValid() bool { return false }

func (c *fakeConn) ResetSession(context.Context) error {
	return fmt.Errorf("reset %s: %w", pat, sqldriver.ErrBadConn)
}

func (c *fakeConn) CheckNamedValue(*sqldriver.NamedValue) error { return sqldriver.ErrSkip }

func (c *fakeConn) Ping(context.Context) error {
	return fmt.Errorf("ping %s: %w", pat, sqldriver.ErrBadConn)
}

func (c *fakeConn) QueryContext(_ context.Context, query string, _ []sqldriver.NamedValue) (sqldriver.Rows, error) {
	if query == "fail" {
		return nil, fakeErr()
	}
	return &fakeRows{}, nil
}

func (c *fakeConn) ExecContext(context.Context, string, []sqldriver.NamedValue) (sqldriver.Result, error) {
	return nil, fakeErr()
}

// fakeStmt implements sqldriver.Stmt with the context methods.
type fakeStmt struct{}

func (s *fakeStmt) Close() error  { return nil }
func (s *fakeStmt) NumInput() int { return -1 }

func (s *fakeStmt) Exec([]sqldriver.Value) (sqldriver.Result, error) {
	return nil, errors.New("not implemented") //nolint:err113 // Test fake.
}

func (s *fakeStmt) Query([]sqldriver.Value) (sqldriver.Rows, error) {
	return nil, errors.New("not implemented") //nolint:err113 // Test fake.
}

func (s *fakeStmt) ExecContext(context.Context, []sqldriver.NamedValue) (sqldriver.Result, error) {
	return nil, fakeErr()
}

func (s *fakeStmt) QueryContext(context.Context, []sqldriver.NamedValue) (sqldriver.Rows, error) {
	return &fakeRows{}, nil
}

// fakeRows yields one row, then a Cloud Fetch style error with a presigned
// URL, then io.EOF.
type fakeRows struct{ n int }

func (r *fakeRows) Columns() []string { return []string{"a"} }
func (r *fakeRows) Close() error      { return nil }

func (r *fakeRows) Next(dest []sqldriver.Value) error {
	r.n++
	switch r.n {
	case 1:
		dest[0] = int32(1)
		return nil
	case 2:
		return &url.Error{
			Op:  "Get",
			URL: "https://bkt.s3.amazonaws.com/a/b?X-Amz-Signature=SIG&X-Amz-Security-Token=" + pat,
			Err: errors.New("i/o timeout"), //nolint:err113 // Test fake.
		}
	default:
		return io.EOF
	}
}

func (r *fakeRows) ColumnTypeScanType(int) reflect.Type        { return reflect.TypeFor[int32]() }
func (r *fakeRows) ColumnTypeDatabaseTypeName(int) string      { return "INT" }
func (r *fakeRows) ColumnTypeLength(int) (int64, bool)         { return 7, true }
func (r *fakeRows) ColumnTypeNullable(int) (nullable, ok bool) { return true, true }

// fakeRows deliberately doesn't implement RowsColumnTypePrecisionScale, so
// the wrapper's fallback is exercised.
