package duckdb

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"encoding/hex"
	"log/slog"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"

	duckdbdriver "github.com/duckdb/duckdb-go/v2"
	"github.com/shopspring/decimal"
	"go.uber.org/atomic"

	"github.com/neilotoole/sq/libsq/core/debugz"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/core/uuidz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

// NewBatchInsert implements driver.SQLDriver. It uses DuckDB's Appender API,
// which is many times faster than the multi-row INSERT of
// driver.DefaultNewBatchInsert (gh2230).
//
// The Appender works on the raw DuckDB connection, which it gets from conn. Its
// rows are part of the transaction, if any, that's open on conn.
//
// Unlike INSERT, the Appender doesn't cast a value to the column's type. So the
// inserter converts each value itself (see appendConverter), but only where the
// result is the same as that of the INSERT. If it can't convert every value of
// a chunk of rows, it writes that chunk with INSERT. If it can't convert to one
// of the column types at all, such as an enum, or the Appender doesn't accept
// the table, it uses driver.DefaultNewBatchInsert.
func (d *driveri) NewBatchInsert(ctx context.Context, msg string, conn *sql.Conn, db sqlz.DB,
	_ *source.Source, destTbl string, destColNames []string,
) (*driver.BatchInsert, error) {
	if err := sqlz.RequireSingleConn(db); err != nil {
		return nil, err
	}

	destMeta, err := d.getTableRecordMeta(ctx, db, destTbl, destColNames)
	if err != nil {
		return nil, err
	}

	log := lg.FromContext(ctx)
	useInsert := func(reason string, err error) (*driver.BatchInsert, error) {
		log.Debug("Not using DuckDB Appender", lga.Table, destTbl, "reason", reason, lga.Err, err)
		return driver.DefaultNewBatchInsert(ctx, msg, d, db, destTbl, destColNames)
	}

	converters := make([]appendConverter, len(destMeta))
	for i, fm := range destMeta {
		if converters[i] = newAppendConverter(fm.DatabaseTypeName()); converters[i] == nil {
			return useInsert("column type "+fm.DatabaseTypeName(), nil)
		}
	}

	tbl, err := d.qualify(tablefq.New(destTbl))
	if err != nil {
		return nil, err
	}
	appender, err := newAppender(log, conn, tbl, destMeta.Names())
	if errz.Has[*errz.PanicError](err) {
		return nil, err
	}
	if err != nil {
		// For example, a column named twice. If the table can't be written at
		// all, the INSERT returns DuckDB's usual error.
		return useInsert("create appender", err)
	}

	recCh := make(chan []any, appendChunkRows)
	errCh := make(chan error, 1)
	bi := &appendInserter{
		drvr:       d,
		conn:       conn,
		db:         db,
		tbl:        destTbl,
		cols:       destColNames,
		converters: converters,
		appender:   appender,
		written:    atomic.NewInt64(0),
		stmts:      map[int]*driver.StmtExecer{},
	}

	insert := func() error { return bi.run(ctx, msg, recCh) }
	cleanup := func() error { return bi.close(log) }
	go driver.RunBatchInsert(log, errCh, insert, cleanup)

	return driver.NewBatchInsert(recCh, errCh, bi.written, newInsertMungeFunc(destTbl, destMeta)), nil
}

// rawConn calls fn with the driver's connection behind conn, and returns an error
// if fn panics. Always use it here in place of conn.Raw. If fn panics, conn.Raw
// closes conn, in a defer, and that waits for the transaction to end. So the panic
// must be recovered before conn.Raw sees it: anywhere else is too late, since
// conn.Raw doesn't return.
func rawConn(log *slog.Logger, conn *sql.Conn, desc string, fn func(driverConn any) error) error {
	return conn.Raw(func(driverConn any) error {
		return errz.Guard(log, "duckdb: "+desc, func() error { return fn(driverConn) })
	})
}

// createAppender creates an Appender. A test replaces it.
var createAppender = duckdbdriver.NewAppenderWithColumns

// newAppender returns an Appender for cols of tbl. DuckDB finds tbl, which may
// have a catalog and schema, as it does for the same name in SQL. A column that
// isn't in cols gets its default.
func newAppender(log *slog.Logger, conn *sql.Conn, tbl tablefq.T, cols []string) (*duckdbdriver.Appender, error) {
	var appender *duckdbdriver.Appender
	err := rawConn(log, conn, "create appender", func(driverConn any) error {
		c, ok := driverConn.(sqldriver.Conn)
		if !ok {
			return errz.Errorf("unexpected DuckDB connection type: %T", driverConn)
		}
		var err error
		appender, err = createAppender(c, tbl.Catalog, tbl.Schema, tbl.Table, cols)
		return err
	})
	return appender, errw(err)
}

// appendChunkRows is the number of rows that appendInserter writes at a time.
// It must not be more than the Appender buffers in Go, which is DuckDB's vector
// size: see appendInserter.appendChunk.
const appendChunkRows = 2048

// appendInserter is the goroutine side of the BatchInsert returned by
// driveri.NewBatchInsert.
type appendInserter struct {
	drvr       *driveri
	conn       *sql.Conn
	db         sqlz.DB
	appender   *duckdbdriver.Appender
	written    *atomic.Int64
	stmts      map[int]*driver.StmtExecer // INSERT statements by row count.
	tbl        string
	cols       []string
	converters []appendConverter
}

// run writes the records received on recCh until recCh is closed, ctx is done,
// or a write fails. The caller must then call close.
func (bi *appendInserter) run(ctx context.Context, msg string, recCh <-chan []any) error {
	pbar := progress.FromContext(ctx).NewUnitCounter(msg, "rec")
	defer pbar.Stop()

	chunk := make([][]any, 0, appendChunkRows)
	flush := func() error {
		if len(chunk) == 0 {
			return nil
		}
		n, writeErr := bi.writeChunk(ctx, chunk)
		if writeErr != nil {
			return writeErr
		}
		bi.written.Add(n)
		pbar.Incr(int(n))
		debugz.DebugSleep(ctx)
		clear(chunk) // Release the records.
		chunk = chunk[:0]
		return nil
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case rec, ok := <-recCh:
			if !ok {
				return flush()
			}
			if len(rec) != len(bi.converters) {
				return errz.Errorf("batch insert: record should have %d values but found %d",
					len(bi.converters), len(rec))
			}
			chunk = append(chunk, rec)
			if len(chunk) == appendChunkRows {
				if err := flush(); err != nil {
					return err
				}
			}
		}
	}
}

// writeChunk writes chunk to the table, and returns the number of rows written.
func (bi *appendInserter) writeChunk(ctx context.Context, chunk [][]any) (int64, error) {
	if rows, ok := bi.convertChunk(chunk); ok {
		appended, err := bi.appendChunk(ctx, rows)
		if err != nil {
			return 0, err
		}
		if appended {
			return int64(len(chunk)), nil
		}
	}
	return bi.insertChunk(ctx, chunk)
}

// convertChunk returns the rows of chunk as values for the Appender. It returns
// false if there's a value that it can't convert. It doesn't change chunk.
func (bi *appendInserter) convertChunk(chunk [][]any) ([][]sqldriver.Value, bool) {
	numCols := len(bi.converters)
	vals := make([]sqldriver.Value, len(chunk)*numCols)
	rows := make([][]sqldriver.Value, len(chunk))
	for i, rec := range chunk {
		row := vals[i*numCols : (i+1)*numCols : (i+1)*numCols]
		for j, v := range rec {
			if v == nil {
				continue
			}
			var ok bool
			if row[j], ok = bi.converters[j](v); !ok {
				return nil, false
			}
		}
		rows[i] = row
	}
	return rows, true
}

// appendChunk writes rows with the Appender. If the Appender rejects a value,
// appendChunk writes nothing and returns false.
func (bi *appendInserter) appendChunk(ctx context.Context, rows [][]sqldriver.Value) (appended bool, err error) {
	// The Appender uses the connection directly, so hold the connection's
	// lock, which Raw does.
	err = rawConn(lg.FromContext(ctx), bi.conn, "append rows", func(any) error {
		for _, row := range rows {
			// The Appender buffers a whole chunk in Go, so an error here is
			// about a value. DuckDB hasn't seen any of the rows.
			if bi.appender.AppendRow(row...) != nil {
				return bi.appender.Clear()
			}
		}
		appended = true
		return bi.appender.FlushWithCancel(ctx)
	})
	if err != nil {
		return false, errw(err)
	}
	return appended, nil
}

// insertChunk writes chunk with INSERT statements.
func (bi *appendInserter) insertChunk(ctx context.Context, chunk [][]any) (int64, error) {
	if len(bi.stmts) == 0 { // Log it only once.
		lg.FromContext(ctx).Debug("Not using DuckDB Appender for some rows", lga.Table, bi.tbl)
	}

	numCols := len(bi.cols)
	maxRows := max(bi.drvr.Dialect().MaxBatchValues/numCols, 1)

	var written int64
	for len(chunk) > 0 {
		n := min(maxRows, len(chunk))
		stmt, ok := bi.stmts[n]
		if !ok {
			var err error
			if stmt, err = bi.drvr.PrepareInsertStmt(ctx, bi.db, bi.tbl, bi.cols, n); err != nil {
				return 0, err
			}
			// Every chunk but the last has the same number of rows, so there
			// are only a few distinct values of n.
			bi.stmts[n] = stmt
		}

		vals := make([]any, 0, n*numCols)
		for _, rec := range chunk[:n] {
			vals = append(vals, rec...)
		}
		affected, err := stmt.Exec(ctx, vals...)
		if err != nil {
			return 0, err
		}
		written += affected
		chunk = chunk[n:]
	}
	return written, nil
}

// close releases the Appender and the INSERT statements. It returns the first
// error.
func (bi *appendInserter) close(log *slog.Logger) error {
	var firstErr error
	for _, stmt := range bi.stmts {
		if err := stmt.Close(); err != nil && firstErr == nil {
			firstErr = errz.Err(err)
		}
	}

	err := rawConn(log, bi.conn, "close appender", func(any) error {
		// Close would write any rows still buffered after a failed flush, and
		// return that flush's error again.
		clearErr := bi.appender.Clear()
		closeErr := bi.appender.Close()
		if clearErr != nil {
			return clearErr
		}
		return closeErr
	})
	if err != nil && firstErr == nil {
		firstErr = errw(err)
	}
	return firstErr
}

// appendConverter converts v, which isn't nil, to a value that the Appender
// accepts for a column. It returns false unless the stored value is certain to
// be the same as if v were an INSERT parameter. For example, it returns false
// for a number that's out of range for the column: the INSERT returns an error,
// but the Appender doesn't check.
type appendConverter func(v any) (sqldriver.Value, bool)

// newAppendConverter returns the appendConverter for a column type, or nil if
// the type isn't supported. JSON, for example, isn't: the Appender doesn't check
// that the text is valid JSON.
func newAppendConverter(dbTypeName string) appendConverter {
	switch dbTypeName {
	case "BOOLEAN":
		return convertBool
	case "TINYINT":
		return convertInt(math.MinInt8, math.MaxInt8)
	case "SMALLINT":
		return convertInt(math.MinInt16, math.MaxInt16)
	case "INTEGER":
		return convertInt(math.MinInt32, math.MaxInt32)
	case "BIGINT":
		return convertInt(math.MinInt64, math.MaxInt64)
	case "UTINYINT":
		return convertInt(0, math.MaxUint8)
	case "USMALLINT":
		return convertInt(0, math.MaxUint16)
	case "UINTEGER":
		return convertInt(0, math.MaxUint32)
	case "UBIGINT":
		return convertUint64
	case "HUGEINT":
		return convertHugeint
	case "FLOAT":
		return convertFloat32
	case "DOUBLE":
		return convertFloat64
	case "VARCHAR":
		return convertText
	case "BLOB":
		return convertBytes
	case "DATE":
		return convertDate
	case "TIME":
		return convertTime
	case "TIMESTAMP", "TIMESTAMP_S", "TIMESTAMP_MS", "TIMESTAMP_NS", "TIMESTAMPTZ":
		return convertSame[time.Time]
	case "UUID":
		return convertUUID
	default:
		if typ, ok := parseDecimalType(dbTypeName); ok {
			return typ.convertAppend
		}
		return nil
	}
}

// convertSame accepts only a T, which it returns as is.
func convertSame[T any](v any) (sqldriver.Value, bool) {
	_, ok := v.(T)
	return v, ok
}

// convertBool accepts text because that's how ingest passes a bool that it
// detected from text, such as in a CSV file (see kind.Detector). Text other than
// these forms is left to INSERT.
func convertBool(v any) (sqldriver.Value, bool) {
	switch v := v.(type) {
	case bool:
		return v, true
	case string:
		switch strings.ToLower(v) {
		case "true", "t", "1":
			return true, true
		case "false", "f", "0":
			return false, true
		}
	}
	return nil, false
}

// decimalToBigInt returns d as an integer. It returns false if d has a fraction,
// or more digits than any DuckDB integer type can hold.
func decimalToBigInt(d decimal.Decimal) (*big.Int, bool) {
	const maxDigits = 39 // Of a HUGEINT.
	if d.IsZero() {
		return new(big.Int), true
	}
	// Check the size first, because a huge exponent is expensive to expand.
	if int64(d.NumDigits())+int64(d.Exponent()) > maxDigits || !d.IsInteger() {
		return nil, false
	}
	return d.BigInt(), true
}

// convertInt returns an appendConverter for an integer column that holds minVal
// to maxVal.
func convertInt(minVal, maxVal int64) appendConverter {
	return func(v any) (sqldriver.Value, bool) {
		var n int64
		switch v := v.(type) {
		case int64:
			n = v
		case decimal.Decimal:
			i, ok := decimalToBigInt(v)
			if !ok || !i.IsInt64() {
				return nil, false
			}
			n = i.Int64()
		default:
			return nil, false
		}
		return n, n >= minVal && n <= maxVal
	}
}

func convertUint64(v any) (sqldriver.Value, bool) {
	switch v := v.(type) {
	case int64:
		return v, v >= 0
	case decimal.Decimal:
		if i, ok := decimalToBigInt(v); ok && i.IsUint64() {
			return i.Uint64(), true
		}
	}
	return nil, false
}

func convertHugeint(v any) (sqldriver.Value, bool) {
	switch v := v.(type) {
	case int64:
		return v, true
	case decimal.Decimal:
		// The Appender returns an error if the value is out of range.
		return decimalToBigInt(v)
	}
	return nil, false
}

func convertFloat32(v any) (sqldriver.Value, bool) {
	switch v := v.(type) {
	case float64:
		f := float32(v)
		// DuckDB returns an error if the value is too large.
		return f, math.IsInf(v, 0) || !math.IsInf(float64(f), 0)
	case int64:
		return float32(v), true
	}
	return nil, false
}

func convertFloat64(v any) (sqldriver.Value, bool) {
	switch v := v.(type) {
	case float64:
		return v, true
	case int64:
		return float64(v), true
	}
	return nil, false
}

func convertText(v any) (sqldriver.Value, bool) {
	switch v := v.(type) {
	case string:
		return v, true
	case int64:
		return strconv.FormatInt(v, 10), true
	case bool:
		return strconv.FormatBool(v), true
	case decimal.Decimal:
		return v.String(), true
	}
	return nil, false
}

func convertBytes(v any) (sqldriver.Value, bool) {
	b, ok := v.([]byte)
	return b, ok && b != nil
}

func convertDate(v any) (sqldriver.Value, bool) {
	switch v := v.(type) {
	case time.Time:
		return v, true
	case string:
		if len(v) != len(time.DateOnly) {
			return nil, false
		}
		t, err := time.Parse(time.DateOnly, v)
		return t, err == nil
	}
	return nil, false
}

// convertTime accepts text because that's how some sources represent a time.
func convertTime(v any) (sqldriver.Value, bool) {
	switch v := v.(type) {
	case time.Time:
		return v, true
	case string:
		// Go also accepts a single-digit hour, a comma before the fraction, and
		// more digits than the microseconds that DuckDB stores.
		const n = len(time.TimeOnly)
		if len(v) < n || len(v) > n+len(".000000") || v[2] != ':' || (len(v) > n && v[n] != '.') {
			return nil, false
		}
		t, err := time.Parse(time.TimeOnly, v)
		return t, err == nil
	}
	return nil, false
}

func convertUUID(v any) (sqldriver.Value, bool) {
	s, ok := v.(string)
	if !ok {
		return nil, false
	}
	s, err := uuidz.Canonical(s)
	if err != nil {
		return nil, false
	}
	b, err := hex.DecodeString(strings.ReplaceAll(s, "-", ""))
	return b, err == nil
}

// convertAppend is an appendConverter for a column of type t.
func (t decimalType) convertAppend(v any) (sqldriver.Value, bool) {
	switch v := v.(type) {
	case duckdbdriver.Decimal:
		// The insert munge func has already converted it to type t.
		return v, v.Width == t.width && v.Scale == t.scale
	case int64:
		return t.convert(decimal.NewFromInt(v))
	case decimal.Decimal:
		return t.convert(v)
	case string:
		return t.parse(v)
	}
	return nil, false
}

// parse returns s as a DuckDB decimal of type t. Ingest passes a decimal that
// it detected from text as a string (see kind.Detector).
//
// It accepts only ASCII digits, with an optional sign and decimal point, such as
// "-1.50", ".5" or "5.". It returns false for any other text, or if t can't hold
// the value exactly. Then the INSERT decides whether to convert the text, round
// it or return an error.
func (t decimalType) parse(s string) (sqldriver.Value, bool) {
	neg := strings.HasPrefix(s, "-")
	if neg || strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" && frac == "" || !isDigits(whole) || !isDigits(frac) {
		return nil, false
	}

	// Without the zeros that don't matter, the length is at most t.width.
	whole = strings.TrimLeft(whole, "0")
	frac = strings.TrimRight(frac, "0")
	if len(whole) > int(t.width)-int(t.scale) || len(frac) > int(t.scale) {
		return nil, false
	}

	unscaled := "0" + whole + frac + strings.Repeat("0", int(t.scale)-len(frac))
	n, ok := new(big.Int).SetString(unscaled, 10)
	if !ok {
		return nil, false
	}
	if neg {
		n.Neg(n)
	}
	return duckdbdriver.Decimal{Width: t.width, Scale: t.scale, Value: n}, true
}

// isDigits returns true if s has only ASCII digits, or is empty.
func isDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
