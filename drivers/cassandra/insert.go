package cassandra

import (
	"context"
	"database/sql"
	"strings"
	"time"

	gocql "github.com/apache/cassandra-gocql-driver/v2"
	"github.com/samber/lo"
	"go.uber.org/atomic"
	"golang.org/x/sync/errgroup"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/langz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

const (
	// insertConcurrency is the number of rows that NewBatchInsert inserts at once.
	insertConcurrency = 64

	// insertGrace is how long NewBatchInsert waits, after it's canceled or an
	// insert fails, for the rows that it has already sent, so that it can report
	// whether they were written. It's less than the time that sq has to exit
	// after an interrupt.
	insertGrace = time.Second
)

// destTable describes the table and columns of an INSERT.
type destTable struct {
	name  string
	cols  []string
	types []string // The CQL type of each of cols.
	meta  record.Meta
}

// loadDestTable returns the destTable for cols of tbl.
func (d *driveri) loadDestTable(ctx context.Context, db sqlz.DB, tbl string, cols []string) (*destTable, error) {
	colTypes, err := d.TableColumnTypes(ctx, db, tbl, cols)
	if err != nil {
		return nil, err
	}
	dest := &destTable{name: tbl, cols: cols}
	dest.types = lo.Map(colTypes, func(ct *sql.ColumnType, _ int) string { return ct.DatabaseTypeName() })
	dest.meta, _, err = d.RecordMeta(ctx, colTypes, nil)
	return dest, err
}

// insertCQL returns the INSERT of one row.
func (dt *destTable) insertCQL() string {
	marks := langz.Apply(dt.types, placeholderFor)
	return "INSERT INTO " + stringz.DoubleQuote(dt.name) +
		" (" + strings.Join(langz.Apply(dt.cols, stringz.DoubleQuote), driver.Comma) + ")" +
		" VALUES (" + strings.Join(marks, driver.Comma) + ")"
}

// placeholderFor returns the placeholder of a value of a column of type typ.
func placeholderFor(typ string) string {
	if needsFromJSON(typ) {
		return "fromJson(?)"
	}
	return "?"
}

// munge implements driver.InsertMungeFunc. The values are converted to the
// types of their columns, so that a value that can't be is an error before the
// row is sent. A NULL stays NULL, even for a key column, which the server
// rejects.
func (dt *destTable) munge(rec record.Record) error {
	if len(rec) != len(dt.cols) {
		return errz.Errorf("insert record has %d vals but dest table %s has %d cols (%s)",
			len(rec), dt.name, len(dt.cols), strings.Join(dt.cols, driver.Comma))
	}
	for i, val := range rec {
		var err error
		if needsFromJSON(dt.types[i]) {
			rec[i], err = jsonArg(dt.types[i], val)
		} else {
			var converted any
			converted, err = convertValue(dt.types[i], val)
			rec[i] = convertedValue{val: converted}
		}
		if err != nil {
			return errz.Wrapf(err, "insert into %s: column {%s}", dt.name, dt.cols[i])
		}
	}
	return nil
}

// isIdempotent returns true if inserting a row twice, with one timestamp, is the
// same as inserting it once. It isn't for a list that isn't frozen: the second
// insert appends the elements again.
func (dt *destTable) isIdempotent() bool {
	for _, typ := range dt.types {
		if strings.HasPrefix(typ, "list<") {
			return false
		}
	}
	return true
}

// NewBatchInsert implements driver.SQLDriver. It inserts each row with its own
// statement, and many at once. In Cassandra, a multi-row batch is slower than
// that, since one node has to coordinate the writes of every row.
//
// Rows can have the same primary key, and then the last one should win, however
// the server orders the writes. So each row has a later write timestamp than
// the row before it.
func (d *driveri) NewBatchInsert(ctx context.Context, msg string, _ *sql.Conn, db sqlz.DB,
	_ *source.Source, destTbl string, destColNames []string,
) (*driver.BatchInsert, error) {
	if err := sqlz.RequireSingleConn(db); err != nil {
		return nil, err
	}
	dest, err := d.loadDestTable(ctx, db, destTbl, destColNames)
	if err != nil {
		return nil, err
	}
	session, err := sessionOf(db)
	if err != nil {
		return nil, err
	}
	query := dest.insertCQL()
	if _, err = session.StatementMetadata(ctx, query, ""); err != nil {
		return nil, errw(err)
	}

	var (
		recCh       = make(chan []any, insertConcurrency)
		errCh       = make(chan error, 1)
		written     = atomic.NewInt64(0)
		unconfirmed = atomic.NewInt64(0)
		idempotent  = dest.isIdempotent()
	)
	ins := &rowInserter{
		exec: func(ctx context.Context, rec []any, timestamp int64) error {
			vals := langz.Apply(rec, func(val any) any { return bindValue{val: val} })
			return session.Query(query, vals...).WithTimestamp(timestamp).Idempotent(idempotent).ExecContext(ctx)
		},
		recCh:       recCh,
		written:     written,
		unconfirmed: unconfirmed,
		pbar:        progress.FromContext(ctx).NewUnitCounter(msg, "rec"),
		now:         time.Now,
	}
	go driver.RunBatchInsert(lg.FromContext(ctx), errCh, func() error { return ins.run(ctx) }, nil)

	return driver.NewBatchInsert(recCh, errCh, written, dest.munge).WithUnconfirmed(unconfirmed), nil
}

// rowInserter is the goroutine side of the BatchInsert returned by
// driveri.NewBatchInsert.
type rowInserter struct {
	// exec executes the INSERT of the row rec, with the given write timestamp.
	exec        func(ctx context.Context, rec []any, timestamp int64) error
	recCh       <-chan []any
	written     *atomic.Int64
	unconfirmed *atomic.Int64
	pbar        progress.Bar

	// now is time.Now, except in tests.
	now func() time.Time
}

// run inserts the records received on recCh until recCh is closed, ctx is done, or
// an insert fails. It returns once every insert has ended, so that the counts are
// final.
func (ri *rowInserter) run(ctx context.Context) error {
	defer ri.pbar.Stop()
	log := lg.FromContext(ctx)

	groupCtx, cancelGroup := context.WithCancel(ctx)
	defer cancelGroup()
	g, gCtx := errgroup.WithContext(groupCtx)
	g.SetLimit(insertConcurrency)
	execCtx, cancelExec := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelExec()
	stopGrace := context.AfterFunc(gCtx, func() {
		select {
		case <-time.After(insertGrace):
			cancelExec()
		case <-execCtx.Done():
		}
	})
	defer stopGrace()

	insert := func(rec []any, timestamp int64) error {
		if gCtx.Err() != nil {
			// An insert failed while this one waited for its turn.
			return errz.Err(gCtx.Err())
		}
		// If gocql panics, the outcome of the row is unknown.
		err := errz.Guard(log, "insert row", func() error { return ri.exec(execCtx, rec, timestamp) })
		if err != nil {
			if classifyExecErr(err, true) == driver.ExecErrUnconfirmed {
				ri.unconfirmed.Inc()
			}
			return errw(err)
		}
		ri.written.Inc()
		ri.pbar.Incr(1)
		return nil
	}

	panicErr := errz.Guard(log, "insert rows", func() error {
		var timestamp int64
		for open := true; open; {
			var rec []any
			select {
			case <-gCtx.Done():
				open = false
			case rec, open = <-ri.recCh:
				if open {
					timestamp = max(ri.now().UnixMicro(), timestamp+1)
					ts := timestamp
					// The errgroup doesn't recover a panic.
					g.Go(func() error {
						return errz.Guard(log, "insert row", func() error { return insert(rec, ts) })
					})
				}
			}
		}
		return nil
	})
	if panicErr != nil {
		cancelGroup()
	}

	// Wait for every insert, even after a panic, so that the counts are final.
	err := g.Wait()
	switch {
	case panicErr != nil:
		return panicErr
	case err != nil:
		return err
	default:
		return errz.Err(ctx.Err())
	}
}

// sessionOf returns the gocql session of db.
func sessionOf(db sqlz.DB) (session *gocql.Session, err error) {
	sqlConn, ok := db.(*sql.Conn)
	if !ok {
		return nil, errz.Errorf("cassandra: sql.Conn required, but was %T", db)
	}
	err = sqlConn.Raw(func(driverConn any) error {
		c, ok := driverConn.(*conn)
		if !ok {
			return errz.Errorf("cassandra: unexpected conn type %T", driverConn)
		}
		session = c.session
		return nil
	})
	return session, errz.Err(err)
}

// PrepareInsertStmt implements driver.SQLDriver. CQL inserts one row at a time,
// so the statement executes numRows times.
func (d *driveri) PrepareInsertStmt(ctx context.Context, db sqlz.DB, destTbl string, destColNames []string,
	numRows int,
) (*driver.StmtExecer, error) {
	if numRows <= 0 {
		return nil, errz.Errorf("numRows must be a positive integer but got %d", numRows)
	}
	dest, err := d.loadDestTable(ctx, db, destTbl, destColNames)
	if err != nil {
		return nil, err
	}
	stmt, err := db.PrepareContext(ctx, dest.insertCQL())
	if err != nil {
		return nil, errw(err)
	}
	execFn := func(ctx context.Context, args ...any) (int64, error) {
		for i := range numRows {
			if _, err := stmt.ExecContext(ctx, args[i*len(destColNames):(i+1)*len(destColNames)]...); err != nil {
				return int64(i), errw(err)
			}
		}
		return int64(numRows), nil
	}
	return driver.NewStmtExecer(stmt, dest.munge, execFn, dest.meta), nil
}

// PrepareUpdateStmt implements driver.SQLDriver. CQL requires that where names
// every column of the primary key.
func (d *driveri) PrepareUpdateStmt(ctx context.Context, db sqlz.DB, destTbl string, destColNames []string,
	where string,
) (*driver.StmtExecer, error) {
	dest, err := d.loadDestTable(ctx, db, destTbl, destColNames)
	if err != nil {
		return nil, err
	}
	sets := make([]string, len(dest.cols))
	for i, col := range dest.cols {
		sets[i] = stringz.DoubleQuote(col) + " = " + placeholderFor(dest.types[i])
	}
	query := "UPDATE " + stringz.DoubleQuote(destTbl) + " SET " + strings.Join(sets, driver.Comma)
	if where != "" {
		query += " WHERE " + where
	}
	stmt, err := db.PrepareContext(ctx, query)
	if err != nil {
		return nil, errw(err)
	}
	execFn := func(ctx context.Context, args ...any) (int64, error) {
		_, err := stmt.ExecContext(ctx, args...)
		return rowsAffectedUnknown, errw(err)
	}
	return driver.NewStmtExecer(stmt, dest.munge, execFn, dest.meta), nil
}
