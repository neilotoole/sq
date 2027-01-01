package cassandra

import (
	"context"
	"database/sql/driver"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"time"

	gocql "github.com/apache/cassandra-gocql-driver/v2"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/shutdown"
	"github.com/neilotoole/sq/libsq/core/sqlz"
)

// This file implements a database/sql driver on top of gocql, since
// driver.Grip provides a sql.DB. Its conns share one gocql session, which has
// its own pool of connections to the servers.

var (
	_ driver.Connector = (*connector)(nil)
	_ io.Closer        = (*connector)(nil)
)

// connector is a driver.Connector that opens its gocql session on the first
// call to Connect. sql.DB.Close closes it.
type connector struct {
	cfg     *gocql.ClusterConfig
	log     *gocqlLogger
	grace   *shutdown.Grace
	session *gocql.Session
	mu      sync.Mutex
	closed  bool
	closing sync.WaitGroup // The sessions that are being closed.

	// cancelLimit is how long to wait for the outcome of a write that was canceled.
	cancelLimit time.Duration
}

// newConnector returns a connector for cfg. Arg grace can be nil.
func newConnector(cfg *gocql.ClusterConfig, log *slog.Logger, grace *shutdown.Grace) *connector {
	cfg.NumConns = 1
	cfg.Metadata.CacheMode = gocql.Disabled
	cfg.Events.DisableNodeStatusEvents = true
	cfg.Events.DisableTopologyEvents = true
	cfg.Events.DisableSchemaEvents = true
	cfg.RetryPolicy = retryPolicy{}
	c := &connector{cfg: cfg, log: &gocqlLogger{log: log}, grace: grace, cancelLimit: defaultCancelLimit}
	cfg.Logger = c.log
	return c
}

// Driver implements driver.Connector.
func (c *connector) Driver() driver.Driver { return sqlDriver{} }

// Connect implements driver.Connector.
func (c *connector) Connect(ctx context.Context) (driver.Conn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, errz.New("cassandra: connector is closed")
	}
	if c.session == nil {
		session, err := openSession(ctx, *c.cfg)
		if err != nil {
			return nil, err
		}
		c.session = session
	}
	return &conn{
		connector: c, cfg: c.cfg, shared: c.session, session: c.session, keyspace: c.cfg.Keyspace,
	}, nil
}

// openSession returns a new session, or an error that says why the hosts didn't
// accept one.
func openSession(ctx context.Context, cfg gocql.ClusterConfig) (*gocql.Session, error) {
	errs := &connectErrs{}
	cfg.ConnectObserver = errs
	session, err := createSession(ctx, cfg)
	switch {
	case err == nil:
		return session, nil
	case errors.Is(ctx.Err(), context.Canceled):
		return nil, err
	case ctx.Err() == nil && cfg.Keyspace != "" && errors.Is(err, gocql.ErrNoConnectionsStarted):
		// A host accepted the connection, but maybe not the keyspace.
		noKeyspace := cfg
		noKeyspace.Keyspace = ""
		if session, err2 := createSession(ctx, noKeyspace); err2 == nil {
			missing := isKeyspaceMissing(ctx, session, cfg.Keyspace)
			closeSession(session)
			if missing {
				return nil, errz.Errorf("keyspace {%s} does not exist", cfg.Keyspace)
			}
		}
	}
	if best := errs.best(); best != nil {
		return nil, best
	}
	return nil, err
}

// isKeyspaceMissing returns true if the server says that it doesn't have keyspace,
// and false if it can't tell.
func isKeyspaceMissing(ctx context.Context, session *gocql.Session, keyspace string) bool {
	if strings.HasPrefix(keyspace, "system_v") {
		return false // The table doesn't have the virtual ones, such as system_views.
	}
	var name string
	err := session.Query("SELECT keyspace_name FROM system_schema.keyspaces WHERE keyspace_name = ?", keyspace).
		Idempotent(true).ScanContext(ctx, &name)
	return errors.Is(err, gocql.ErrNotFound)
}

// closeSession closes session, but doesn't wait for long. If a server has stopped
// answering, gocql waits for the location's timeout, which can be minutes.
func closeSession(session *gocql.Session) { waitClosed(session.Close) }

// waitClosed calls fn, which closes sessions or waits for that, but returns after closeTimeout at
// the latest.
func waitClosed(fn func()) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(closeTimeout):
	}
}

// closeTimeout limits how long waitClosed waits. Together with defaultCancelLimit, it must be less
// than shutdown.HoldLimit, or else there's no time to report the outcome of a canceled write.
const closeTimeout = time.Second

// createSession returns a new session, unless ctx is done first: gocql's
// CreateSession doesn't take a context. Each session has its own host policy,
// and its own copy of cfg, which gocql may still use after ctx is done.
func createSession(ctx context.Context, cfg gocql.ClusterConfig) (*gocql.Session, error) {
	cfg.PoolConfig.HostSelectionPolicy = gocql.SingleHostReadyPolicy(&hostPolicy{})

	type result struct {
		session *gocql.Session
		err     error
	}
	ch := make(chan result, 1)
	go func() {
		session, err := cfg.CreateSession()
		ch <- result{session: session, err: err}
	}()

	select {
	case res := <-ch:
		return res.session, errz.Err(res.err)
	case <-ctx.Done():
		go func() {
			if res := <-ch; res.session != nil {
				res.session.Close()
			}
		}()
		return nil, errz.Err(ctx.Err())
	}
}

// Close implements io.Closer.
func (c *connector) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if c.session != nil {
		c.closing.Go(c.session.Close)
		c.session = nil
	}
	waitClosed(c.closing.Wait)
	c.log.close()
	return nil
}

// closeLater closes session in the background. Close waits for it, but for all sessions together,
// it waits no longer than for one.
func (c *connector) closeLater(session *gocql.Session) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		go session.Close()
		return
	}
	c.closing.Go(session.Close)
}

// sqlDriver implements driver.Driver, which driver.Connector requires.
type sqlDriver struct{}

// Open implements driver.Driver.
func (sqlDriver) Open(string) (driver.Conn, error) {
	return nil, errz.New("cassandra: use a connector")
}

// readOption is an arg of a query that changes how conn executes it. It isn't
// a value of the statement.
type readOption interface{ readOption() }

type (
	// skipRows skips the first rows of the result. CQL has no OFFSET.
	skipRows int

	// describeOnly returns the columns of the result, and no rows. The
	// statement is only prepared.
	describeOnly struct{}

	// currentKeyspace returns the name of the connection's keyspace, in place
	// of executing a statement. CQL has no function for it.
	currentKeyspace struct{}
)

func (skipRows) readOption()        {}
func (describeOnly) readOption()    {}
func (currentKeyspace) readOption() {}

var (
	_ driver.Conn               = (*conn)(nil)
	_ driver.ConnBeginTx        = (*conn)(nil)
	_ driver.ConnPrepareContext = (*conn)(nil)
	_ driver.ExecerContext      = (*conn)(nil)
	_ driver.NamedValueChecker  = (*conn)(nil)
	_ driver.Pinger             = (*conn)(nil)
	_ driver.QueryerContext     = (*conn)(nil)
	_ driver.SessionResetter    = (*conn)(nil)
)

// conn is a driver.Conn. It's only a handle to the connector's session, until a
// USE statement gives it one of its own.
type conn struct {
	connector *connector

	cfg      *gocql.ClusterConfig // That of the connector.
	shared   *gocql.Session       // That of the connector.
	session  *gocql.Session       // The one that conn uses.
	keyspace string               // That of session.
}

// CheckNamedValue implements driver.NamedValueChecker. It accepts a value of any
// type: bindValue converts it to the type of its column.
func (c *conn) CheckNamedValue(val *driver.NamedValue) error {
	if val.Name != "" {
		return errz.Errorf("cassandra: named arg {%s} isn't supported", val.Name)
	}
	return nil
}

// Ping implements driver.Pinger.
func (c *conn) Ping(ctx context.Context) error {
	return errz.Err(c.session.Query("SELECT key FROM system.local").ExecContext(ctx))
}

// Close implements driver.Conn. The shared session stays open: see
// connector.Close.
func (c *conn) Close() error {
	c.useShared()
	return nil
}

// ResetSession implements driver.SessionResetter. It undoes a USE statement
// before the conn is used again.
func (c *conn) ResetSession(context.Context) error {
	c.useShared()
	return nil
}

func (c *conn) useShared() {
	if c.session != c.shared {
		c.connector.closeLater(c.session)
		c.session, c.keyspace = c.shared, c.cfg.Keyspace
	}
}

// use executes "USE keyspace". A session has several connections to the servers,
// and can replace them, so gocql doesn't accept the statement. Instead, conn gets
// a new session. gocql sends USE on each of its connections.
func (c *conn) use(ctx context.Context, keyspace string) error {
	cfg := *c.cfg
	cfg.Keyspace = keyspace
	session, err := openSession(ctx, cfg)
	if err != nil {
		return err
	}
	c.useShared()
	c.session, c.keyspace = session, keyspace
	return nil
}

// Begin implements driver.Conn.
func (c *conn) Begin() (driver.Tx, error) {
	return nil, errz.New("cassandra: transactions aren't supported")
}

// BeginTx implements driver.ConnBeginTx.
func (c *conn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return c.Begin()
}

// Prepare implements driver.Conn.
func (c *conn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

// PrepareContext implements driver.ConnPrepareContext. The server checks the
// statement, and rejects one that needs ALLOW FILTERING.
func (c *conn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if _, err := c.session.StatementMetadata(ctx, query, ""); err != nil {
		return nil, queryErr(query, err)
	}
	return &stmt{conn: c, query: query}, nil
}

// ExecContext implements driver.ExecerContext.
func (c *conn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if keyspace, ok := useKeyspace(query); ok {
		if err := c.use(ctx, keyspace); err != nil {
			return nil, err
		}
		return execResult{}, nil
	}
	vals, _ := splitArgs(args)
	err := c.write(ctx, query, func(ctx context.Context) error {
		return c.session.Query(query, vals...).ExecContext(ctx)
	})
	if err != nil {
		return nil, errz.Err(err)
	}
	return execResult{}, nil
}

// QueryContext implements driver.QueryerContext.
func (c *conn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	vals, opts := splitArgs(args)
	var skip int
	for _, opt := range opts {
		switch opt := opt.(type) {
		case skipRows:
			skip = int(opt)
		case currentKeyspace:
			return &valueRows{val: c.keyspace}, nil
		case describeOnly:
			return c.describe(ctx, query)
		}
	}

	// gocql fetches the next page while the caller reads this one, and
	// Iter.Close doesn't stop that.
	ctx, cancel := context.WithCancel(ctx)
	r := &rows{cancel: cancel}
	err := c.write(ctx, query, func(ctx context.Context) error {
		r.iter = c.session.Query(query, vals...).Idempotent(isRead(query)).
			RetryPolicy(retryPolicy{isTableAggregate: aggregatesTable(query)}).IterContext(ctx)
		if r.cols = r.iter.Columns(); len(r.cols) > 0 {
			return nil
		}
		// The statement failed, or returns nothing.
		err := r.iter.Close()
		r.iter = nil
		return err
	})
	if err != nil {
		cancel()
		return nil, queryErr(query, err)
	}
	if len(r.cols) == 0 {
		cancel()
		return r, nil
	}
	r.cells, r.dest = newCells(r.cols)
	for range skip {
		if !r.iter.Scan(r.dest...) {
			break
		}
	}
	return r, nil
}

// describe returns the columns of the result of query, and no rows.
func (c *conn) describe(ctx context.Context, query string) (driver.Rows, error) {
	var version gocql.UUID
	if err := c.session.Query(schemaVersionQuery).Idempotent(true).ScanContext(ctx, &version); err != nil {
		return nil, errz.Err(err)
	}
	md, err := c.session.StatementMetadata(ctx, query+schemaComment(version.String()), "")
	if err != nil {
		return nil, queryErr(query, err)
	}
	return &rows{cols: md.ResultColumns, cancel: func() {}}, nil
}

// queryErr returns the error for err, from gocql, for a statement that should
// return rows.
func queryErr(query string, err error) error {
	if errors.Is(err, gocql.ErrUseStmt) {
		if _, ok := useKeyspace(query); ok {
			return errz.New("cassandra: USE is not a query")
		}
	}
	return errz.Err(err)
}

// schemaVersionQuery returns the version of the schema, a UUID that changes
// with every change to it.
const schemaVersionQuery = "SELECT schema_version FROM system.local"

// schemaComment returns a comment to append to a statement that's prepared to
// learn something from the server, and not to be executed.
//
// gocql keeps what it learned when it first prepared a statement, by its text,
// until the server rejects an execution of it. For a statement that's never
// executed, that would hide a later change to the table. The version of the
// schema makes the text new after a change.
func schemaComment(version string) string { return " /* schema " + version + " */" }

// schemaTag returns the schemaComment for the current schema of db.
func schemaTag(ctx context.Context, db sqlz.DB) (string, error) {
	var version string
	err := db.QueryRowContext(ctx, schemaVersionQuery).Scan(&version)
	return schemaComment(version), errw(err)
}

// splitArgs returns the values and the options of args.
func splitArgs(args []driver.NamedValue) (vals []any, opts []readOption) {
	for _, arg := range args {
		if opt, ok := arg.Value.(readOption); ok {
			opts = append(opts, opt)
		} else {
			vals = append(vals, bindValue{val: arg.Value})
		}
	}
	return vals, opts
}

// execResult is the result of a statement that returns no rows. Cassandra
// doesn't report how many rows a statement affects.
type execResult struct{}

// LastInsertId implements driver.Result.
func (execResult) LastInsertId() (int64, error) {
	return 0, errz.New("cassandra: LastInsertId isn't supported")
}

// RowsAffected implements driver.Result.
func (execResult) RowsAffected() (int64, error) { return rowsAffectedUnknown, nil }

var (
	_ driver.Stmt             = (*stmt)(nil)
	_ driver.StmtExecContext  = (*stmt)(nil)
	_ driver.StmtQueryContext = (*stmt)(nil)
)

// stmt is a driver.Stmt. gocql keeps the prepared statement, by its text.
type stmt struct {
	conn  *conn
	query string
}

// Close implements driver.Stmt.
func (s *stmt) Close() error { return nil }

// NumInput implements driver.Stmt.
func (s *stmt) NumInput() int { return -1 }

// Exec implements driver.Stmt.
func (s *stmt) Exec([]driver.Value) (driver.Result, error) {
	return nil, errz.New("cassandra: use ExecContext")
}

// Query implements driver.Stmt.
func (s *stmt) Query([]driver.Value) (driver.Rows, error) {
	return nil, errz.New("cassandra: use QueryContext")
}

// ExecContext implements driver.StmtExecContext.
func (s *stmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	return s.conn.ExecContext(ctx, s.query, args)
}

// QueryContext implements driver.StmtQueryContext.
func (s *stmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	return s.conn.QueryContext(ctx, s.query, args)
}

var (
	_ driver.Rows                           = (*rows)(nil)
	_ driver.RowsColumnTypeDatabaseTypeName = (*rows)(nil)
	_ driver.RowsColumnTypeNullable         = (*rows)(nil)
	_ driver.RowsColumnTypeScanType         = (*rows)(nil)
)

// rows is a driver.Rows over a gocql.Iter.
type rows struct {
	iter   *gocql.Iter // Nil if there are no rows.
	cancel context.CancelFunc
	cols   []gocql.ColumnInfo
	cells  [][]cell // By column. A tuple has a cell for each element.
	dest   []any    // Pointers to cells, for gocql.Iter.Scan.
}

// newCells returns the cells to scan a row of cols into, and pointers to them.
func newCells(cols []gocql.ColumnInfo) (cells [][]cell, dest []any) {
	cells = make([][]cell, len(cols))
	for i, col := range cols {
		n := 1
		if tuple, ok := col.TypeInfo.(gocql.TupleTypeInfo); ok {
			// gocql scans a tuple as if each element were a column.
			n = len(tuple.Elems)
		}
		cells[i] = make([]cell, n)
		for j := range cells[i] {
			dest = append(dest, &cells[i][j])
		}
	}
	return cells, dest
}

// Columns implements driver.Rows.
func (r *rows) Columns() []string {
	names := make([]string, len(r.cols))
	for i, col := range r.cols {
		names[i] = col.Name
	}
	return names
}

// Next implements driver.Rows.
func (r *rows) Next(dest []driver.Value) error {
	if r.iter == nil {
		return io.EOF
	}
	if !r.iter.Scan(r.dest...) {
		err := r.iter.Close()
		r.iter = nil
		if err != nil {
			return errz.Err(err)
		}
		return io.EOF
	}
	for i, col := range r.cols {
		var err error
		if dest[i], err = decodeColumn(col.TypeInfo, r.cells[i]); err != nil {
			return errz.Wrapf(err, "cassandra: column {%s}", col.Name)
		}
	}
	return nil
}

// Close implements driver.Rows.
func (r *rows) Close() error {
	r.cancel()
	if r.iter == nil {
		return nil
	}
	err := r.iter.Close()
	r.iter = nil
	if errors.Is(err, context.Canceled) {
		// That's from r.cancel.
		return nil
	}
	return errz.Err(err)
}

// ColumnTypeDatabaseTypeName implements driver.RowsColumnTypeDatabaseTypeName.
func (r *rows) ColumnTypeDatabaseTypeName(i int) string {
	return typeName(r.cols[i].TypeInfo)
}

// ColumnTypeNullable implements driver.RowsColumnTypeNullable. The protocol
// doesn't say which columns are in the primary key.
func (r *rows) ColumnTypeNullable(int) (nullable, ok bool) { return true, false }

// ColumnTypeScanType implements driver.RowsColumnTypeScanType.
func (r *rows) ColumnTypeScanType(i int) reflect.Type {
	return scanType(kindFromType(r.ColumnTypeDatabaseTypeName(i)))
}

// valueRows is a driver.Rows of one row that holds one string.
type valueRows struct {
	val  string
	done bool
}

// Columns implements driver.Rows.
func (r *valueRows) Columns() []string { return []string{"value"} }

// Close implements driver.Rows.
func (r *valueRows) Close() error { return nil }

// Next implements driver.Rows.
func (r *valueRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	dest[0] = r.val
	return nil
}
