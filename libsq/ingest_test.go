package libsq_test

import (
	"context"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"

	"github.com/neilotoole/sq/drivers/csv"
	"github.com/neilotoole/sq/drivers/json"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// newIngestDB opens a scratch database with the same settings as the ingest cache.
func newIngestDB(t *testing.T) (context.Context, driver.SQLDriver, *sql.DB) {
	t.Helper()
	th := testh.New(t)
	grip, err := th.Grips().OpenEphemeral(th.Context)
	require.NoError(t, err)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	return th.Context, grip.SQLDriver(), db
}

// ingestDriver records how many rows had reached the table at each ALTER.
// If fail is set, the second ALTER returns that error after changing the table.
type ingestDriver struct {
	driver.SQLDriver
	onRestart func(context.Context) error
	fail      error
	counts    []int
}

func (d *ingestDriver) NewBatchInsert(ctx context.Context, msg string, conn *sql.Conn, db sqlz.DB, src *source.Source,
	tbl string, names []string,
) (*driver.BatchInsert, error) {
	if len(d.counts) > 0 && d.onRestart != nil {
		if err := d.onRestart(ctx); err != nil {
			return nil, err
		}
	}
	return d.SQLDriver.NewBatchInsert(ctx, msg, conn, db, src, tbl, names)
}

func (d *ingestDriver) AlterTableColumnKinds(ctx context.Context, db sqlz.DB, tbl string,
	names []string, kinds []kind.Kind,
) error {
	var n int
	q := "SELECT count(*) FROM " + d.Dialect().Enquote(tbl)
	if err := db.QueryRowContext(ctx, q).Scan(&n); err != nil {
		return errz.Err(err)
	}
	d.counts = append(d.counts, n)
	if err := d.SQLDriver.AlterTableColumnKinds(ctx, db, tbl, names, kinds); err != nil {
		return err
	}
	if len(d.counts) == 2 {
		return d.fail
	}
	return nil
}

// TestIngestWriter_Widen verifies that each ALTER sees exactly the preceding
// rows, even when a row changes two columns. A failed ALTER must roll back
// both the earlier inserts and the schema changes.
func TestIngestWriter_Widen(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail error
	}{
		{name: "commit"},
		{name: "rollback", fail: errz.New("failed to widen")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, drvr, db := newIngestDB(t)
			d := &ingestDriver{SQLDriver: drvr, fail: tc.fail}
			grip := &stubGrip{db: db, sqlDriver: d}
			tbl := schema.NewTable("data", []string{"a", "b"}, []kind.Kind{kind.Int, kind.Date})
			require.NoError(t, drvr.CreateTable(ctx, db, tbl))

			rows := []record.Record{
				{"0001", "2025-01-01"},
				{"2", "2025-01-02"},
				{"1.5", "2025-01-03"},
				{"word", "007"},
				{"0002", "1e5"},
			}
			n, err := writeIngestRows(t, ctx, grip, tbl, rows)
			require.Zero(t, db.Stats().InUse)
			require.Equal(t, []int{2, 3}, d.counts)
			if tc.fail != nil {
				require.ErrorIs(t, err, tc.fail)
				require.Zero(t, n)
				var count int
				require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM data").Scan(&count))
				require.Zero(t, count)
				cols, metaErr := drvr.TableColumnTypes(ctx, db, tbl.Name, tbl.ColNames())
				require.NoError(t, metaErr)
				require.Equal(t, "INTEGER", cols[0].DatabaseTypeName())
				require.Equal(t, "DATE", cols[1].DatabaseTypeName())
				return
			}

			require.NoError(t, err)
			require.Equal(t, int64(len(rows)), n)
			var a, b string
			const q = "SELECT group_concat(a), group_concat(b) FROM (SELECT a, b FROM data ORDER BY rowid)"
			require.NoError(t, db.QueryRowContext(ctx, q).Scan(&a, &b))
			require.Equal(t, "1,2,1.5,word,0002", a)
			require.Equal(t, "2025-01-01,2025-01-02,2025-01-03,007,1e5", b)
		})
	}
}

// TestIngestWriter_NoTx uses a scratch connection that rejects BeginTx.
func TestIngestWriter_NoTx(t *testing.T) {
	for _, support := range []dialect.TxSupport{dialect.TxNoOp, dialect.TxNone} {
		for _, tc := range []struct {
			name string
			rows []record.Record
			want string
		}{
			{"fits", []record.Record{{"0001"}, {"2"}}, "1,2"},
			{"widen", []record.Record{{"0001"}, {"2"}, {"word"}, {"0002"}}, "1,2,word,0002"},
		} {
			t.Run(support.String()+"/"+tc.name, func(t *testing.T) {
				ctx := t.Context()
				grip, drvr, begins := newNoTxGrip(t, 3)
				drvr.txSupport = support
				tbl := schema.NewTable("data", []string{"a"}, []kind.Kind{kind.Int})
				require.NoError(t, drvr.CreateTable(ctx, grip.db, tbl))

				n, err := writeIngestRows(t, ctx, grip, tbl, tc.rows)
				require.NoError(t, err)
				require.Equal(t, int64(len(tc.rows)), n)
				require.Zero(t, begins.Load())
				require.Zero(t, grip.db.Stats().InUse)
				var got string
				const q = "SELECT group_concat(a) FROM (SELECT a FROM data ORDER BY rowid)"
				require.NoError(t, grip.db.QueryRowContext(ctx, q).Scan(&got))
				require.Equal(t, tc.want, got)
			})
		}
	}
}

// boolIngestDriver is a SQLDriver whose ConvertIngestBools records the columns
// that it's called with, calls conv, and then returns fail if it's set.
type boolIngestDriver struct {
	driver.SQLDriver
	conv  driver.IngestBoolConverter
	fail  error
	calls [][]string
}

func (d *boolIngestDriver) ConvertIngestBools(ctx context.Context, db sqlz.DB, tbl string, cols []string) error {
	d.calls = append(d.calls, cols)
	if err := d.conv.ConvertIngestBools(ctx, db, tbl, cols); err != nil {
		return err
	}
	return d.fail
}

// TestIngestWriter_ConvertBools verifies that the writer converts only the
// columns that are still boolean at the end, and that hold a string. If that
// fails, a transaction rolls back the rows, and without one they stay.
func TestIngestWriter_ConvertBools(t *testing.T) {
	errFail := errz.New("failed to convert")
	rows := func() []record.Record {
		return []record.Record{
			{"yes", true, "TRUE", int64(1)},
			{"F", false, "maybe", int64(0)},
			{nil, nil, nil, nil},
		}
	}
	tbl := schema.NewTable("data", []string{"str", "native", "late text", "num"},
		[]kind.Kind{kind.Bool, kind.Bool, kind.Bool, kind.Int})
	const q = "SELECT group_concat(typeof(str) || ' ' || ifnull(str, '')) FROM (SELECT * FROM data ORDER BY rowid)"

	for _, tx := range []bool{true, false} {
		for _, wantErr := range []error{nil, errFail} {
			t.Run(tu.Name("tx", tx, "fail", wantErr != nil), func(t *testing.T) {
				ctx, sqlDrvr, db := newIngestDB(t)
				d := &boolIngestDriver{SQLDriver: sqlDrvr, conv: sqlDrvr.(driver.IngestBoolConverter), fail: wantErr}
				if !tx {
					noTxGrip, noTxDrvr, _ := newNoTxGrip(t, 3)
					db, d.SQLDriver = noTxGrip.db, noTxDrvr
				}
				require.NoError(t, d.CreateTable(ctx, db, tbl))

				n, err := writeIngestRows(t, ctx, &stubGrip{db: db, sqlDriver: d}, tbl, rows())
				require.Equal(t, [][]string{{"str"}}, d.calls)
				require.Zero(t, db.Stats().InUse)
				var count int
				require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM data").Scan(&count))
				if wantErr != nil {
					require.ErrorIs(t, err, wantErr)
					require.Zero(t, n)
					if tx {
						require.Zero(t, count)
					} else {
						require.Equal(t, 3, count)
					}
					return
				}

				require.NoError(t, err)
				require.Equal(t, int64(3), n)
				var got string
				require.NoError(t, db.QueryRowContext(ctx, q).Scan(&got))
				require.Equal(t, "integer 1,integer 0,null ", got)
			})
		}
	}
}

// An ALTER can fail after a previous batch has already been replaced.
// The partial write must include the rows acknowledged by both batches.
func TestIngestWriter_NoTxPartialWrite(t *testing.T) {
	ctx := t.Context()
	grip, drvr, begins := newNoTxGrip(t, 3)
	// Simulate a driver that reports zero affected rows on success.
	drvr.execScript = func(_ int64, run func() (int64, error)) (int64, error) {
		_, err := run()
		return 0, err
	}
	wantErr := errz.New("failed to widen")
	grip.sqlDriver = &ingestDriver{SQLDriver: drvr, fail: wantErr}
	tbl := schema.NewTable("data", []string{"a"}, []kind.Kind{kind.Int})
	require.NoError(t, drvr.CreateTable(ctx, grip.db, tbl))

	rows := []record.Record{{"1"}, {"2"}, {"1.5"}, {"word"}}
	_, err := writeIngestRows(t, ctx, grip, tbl, rows)
	require.ErrorIs(t, err, wantErr)
	var partial *libsq.PartialWriteError
	require.ErrorAs(t, err, &partial)
	require.Equal(t, int64(3), partial.Written)
	require.Zero(t, partial.Unconfirmed)
	require.Zero(t, begins.Load())
	require.Zero(t, grip.db.Stats().InUse)
	var n int64
	require.NoError(t, grip.db.QueryRowContext(ctx, "SELECT count(*) FROM data").Scan(&n))
	require.Equal(t, partial.Written, n)
}

// A read failure can't roll back a batch already committed without a transaction.
func TestIngestWriter_NoTxReadError(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	grip, drvr, begins := newNoTxGrip(t, 1)
	tbl := schema.NewTable("data", []string{"a"}, []kind.Kind{kind.Int})
	require.NoError(t, drvr.CreateTable(ctx, grip.db, tbl))
	written := make(chan struct{})
	drvr.execScript = func(_ int64, run func() (int64, error)) (int64, error) {
		n, err := run()
		close(written)
		return n, err
	}
	wantErr := errz.New("malformed input")
	w := libsq.NewIngestWriter(libsq.MsgIngestRecords, grip, tbl, libsq.IngestOptions{})
	read := func(ctx context.Context, send func(record.Record) error) error {
		if err := send(record.Record{"1"}); err != nil {
			return err
		}
		select {
		case <-written:
			return wantErr
		case <-ctx.Done():
			return errz.Err(ctx.Err())
		}
	}
	_, err := libsq.WriteIngestRecords(ctx, w, tbl, nil, read)
	require.ErrorIs(t, err, wantErr)
	var partial *libsq.PartialWriteError
	require.ErrorAs(t, err, &partial)
	require.Equal(t, int64(1), partial.Written)
	require.Zero(t, partial.Unconfirmed)
	require.Zero(t, begins.Load())
	require.Zero(t, grip.db.Stats().InUse)
	var n int64
	require.NoError(t, grip.db.QueryRowContext(ctx, "SELECT count(*) FROM data").Scan(&n))
	require.Equal(t, partial.Written, n)
}

// TestIngestWriter_PanicCounts verifies the counts if the writer panics while the
// first batch after an ALTER is executing, and that batch doesn't end in time. Only
// its row is unconfirmed, and not that of the batch before the ALTER.
func TestIngestWriter_PanicCounts(t *testing.T) {
	ctx := t.Context()
	grip, drvr, _ := newNoTxGrip(t, 1) // Batches of 1 row.
	tbl := schema.NewTable("data", []string{"a"}, []kind.Kind{kind.Int})
	require.NoError(t, drvr.CreateTable(ctx, grip.db, tbl))
	entered, release := make(chan struct{}), make(chan struct{})
	drvr.execScript = func(n int64, run func() (int64, error)) (int64, error) {
		if n == 2 {
			close(entered)
			<-release
		}
		return run()
	}
	drvr.mungeFailAt = 3
	drvr.mungePanic = func() {
		<-entered
		panic("bug")
	}

	altering := &ingestDriver{SQLDriver: drvr}
	grip.sqlDriver = altering
	detector := kind.NewDetector()
	detector.Sample("1")
	w := libsq.NewIngestWriter(libsq.MsgIngestRecords, grip, tbl, libsq.IngestOptions{
		Detectors: []*kind.Detector{detector},
	})
	w.SetPanicWait(stuckWait)
	read := func(_ context.Context, send func(record.Record) error) error {
		for _, v := range []string{"1", "word", "x"} {
			if err := send(record.Record{v}); err != nil {
				return err
			}
		}
		return nil
	}
	_, err := libsq.WriteIngestRecords(ctx, w, tbl, nil, read)
	close(release)
	require.Equal(t, []int{1}, altering.counts)
	require.ErrorContains(t, err, "write records: panic: bug")
	require.ErrorContains(t, err, "stop batch insert: did not return within")
	partial, ok := errz.As[*libsq.PartialWriteError](err)
	require.True(t, ok, "got: %v", err)
	require.EqualValues(t, 1, partial.Written)
	require.EqualValues(t, 1, partial.Unconfirmed)
	require.Eventually(t, func() bool { return grip.db.Stats().InUse == 0 }, 10*time.Second, time.Millisecond)
}

// TestIngestWriter_FlushError checks that a failed batch stops the ALTER.
func TestIngestWriter_FlushError(t *testing.T) {
	ctx, drvr, db := newIngestDB(t)
	d := &ingestDriver{SQLDriver: drvr}
	grip := &stubGrip{db: db, sqlDriver: d}
	tbl := schema.NewTable("data", []string{"a"}, []kind.Kind{kind.Int})
	_, err := db.ExecContext(ctx, "CREATE TABLE data (a INTEGER UNIQUE)")
	require.NoError(t, err)

	// The duplicate violates the constraint when "word" forces a flush.
	rows := []record.Record{{"1"}, {"1"}, {"word"}}
	n, err := writeIngestRows(t, ctx, grip, tbl, rows)
	require.ErrorContains(t, err, "UNIQUE constraint failed")
	require.Zero(t, n)
	require.Empty(t, d.counts)
	require.Zero(t, db.Stats().InUse)
}

// TestIngestWriter_Interrupted checks both directions of cancellation while
// the writer is opening the new batch. A reader can be waiting for more
// input when the writer fails, or fail while the writer is still busy.
func TestIngestWriter_Interrupted(t *testing.T) {
	for _, from := range []string{"reader", "writer"} {
		t.Run(from, func(t *testing.T) {
			parent, drvr, db := newIngestDB(t)
			ctx, cancel := context.WithTimeout(parent, 10*time.Second)
			defer cancel()
			tbl := schema.NewTable("data", []string{"a"}, []kind.Kind{kind.Int})
			require.NoError(t, drvr.CreateTable(ctx, db, tbl))

			wantErr := errz.New("interrupted by " + from)
			restarting := make(chan struct{})
			d := &ingestDriver{SQLDriver: drvr}
			d.onRestart = func(ctx context.Context) error {
				close(restarting)
				if from == "writer" {
					return wantErr
				}
				<-ctx.Done()
				return errz.Err(ctx.Err())
			}
			grip := &stubGrip{db: db, sqlDriver: d}
			detector := kind.NewDetector()
			detector.Sample("1")
			w := libsq.NewIngestWriter(libsq.MsgIngestRecords, grip, tbl, libsq.IngestOptions{
				Detectors: []*kind.Detector{detector},
			})
			read := func(ctx context.Context, send func(record.Record) error) error {
				if err := send(record.Record{"1"}); err != nil {
					return err
				}
				if err := send(record.Record{"word"}); err != nil {
					return err
				}
				if from == "reader" {
					select {
					case <-restarting:
						return wantErr
					case <-ctx.Done():
					}
				}
				<-ctx.Done()
				return errz.Err(ctx.Err())
			}
			n, err := libsq.WriteIngestRecords(ctx, w, tbl, nil, read)
			require.ErrorIs(t, err, wantErr)
			require.Zero(t, n)
			require.Equal(t, []int{1}, d.counts)
			require.Zero(t, db.Stats().InUse)
			var count int
			require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM data").Scan(&count))
			require.Zero(t, count)
			cols, err := drvr.TableColumnTypes(ctx, db, tbl.Name, tbl.ColNames())
			require.NoError(t, err)
			require.Equal(t, "INTEGER", cols[0].DatabaseTypeName())
		})
	}
}

// scratchIngester lets a document driver ingest into the test's scratch DB.
type scratchIngester struct{ driver.Grip }

func (s scratchIngester) OpenIngest(ctx context.Context, _ *source.Source, _ bool,
	ingest func(context.Context, driver.Grip) error,
) (driver.Grip, error) {
	return s.Grip, ingest(ctx, s.Grip)
}

// TestIngestWriter_BlockedStdin leaves the write end of stdin open after
// the row that fails. A writer failure must interrupt the driver's next read.
func TestIngestWriter_BlockedStdin(t *testing.T) {
	for _, tc := range []struct {
		typ   drivertype.Type
		input string
	}{
		{drivertype.CSV, "1\nword\n"},
		{drivertype.JSONA, "[1]\n[\"word\"]\n"},
	} {
		t.Run(tc.typ.String(), func(t *testing.T) {
			th := testh.New(t)
			ctx := th.Context
			grip, err := th.Grips().OpenEphemeral(ctx)
			require.NoError(t, err)
			db, err := grip.DB(ctx)
			require.NoError(t, err)
			wantErr := errz.New("failed to restart batch")
			d := &ingestDriver{SQLDriver: grip.SQLDriver(), onRestart: func(context.Context) error {
				return wantErr
			}}
			err = openBlockedStdin(t, th, &stubGrip{db: db, sqlDriver: d}, tc.typ, tc.input)
			require.ErrorIs(t, err, wantErr)
			require.Equal(t, []int{1}, d.counts)
			require.Zero(t, db.Stats().InUse)
			var n int
			require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM data").Scan(&n))
			require.Zero(t, n)
		})
	}

	t.Run("jsona_sample", func(t *testing.T) {
		// There is exactly one row in the sample. Waiting for a second
		// line before starting the writer would hide the first row's error.
		grip, drvr, begins := newNoTxGrip(t, 1)
		drvr.mungeErr = errz.New("failed on the first row")
		drvr.mungeFailAt = 1
		err := openBlockedStdin(t, testh.New(t), grip, drivertype.JSONA, "[1]\n")
		require.ErrorIs(t, err, drvr.mungeErr)
		require.Zero(t, begins.Load())
		require.Zero(t, grip.db.Stats().InUse)
	})
}

func openBlockedStdin(t *testing.T, th *testh.Helper, grip driver.Grip, typ drivertype.Type, input string) error {
	t.Helper()
	ingester := scratchIngester{grip}
	var provider driver.Provider = &csv.Provider{Ingester: ingester, Files: th.Files()}
	if typ == drivertype.JSONA {
		provider = &json.Provider{Ingester: ingester, Files: th.Files()}
	}
	doc, err := provider.DriverFor(typ)
	require.NoError(t, err)
	src := &source.Source{
		Handle: source.StdinHandle, Location: location.Parse(typ, source.StdinHandle),
		Options: options.Options{driver.OptIngestSampleSize.Key(): 1, driver.OptIngestHeader.Key(): false},
	}

	r, w, err := os.Pipe()
	require.NoError(t, err)
	defer w.Close()
	require.NoError(t, th.Files().AddStdin(th.Context, r))
	_, err = io.WriteString(w, input)
	require.NoError(t, err)

	// Release a stuck reader on failure so the test can clean up.
	timer := time.AfterFunc(5*time.Second, func() { _ = w.Close() })
	_, err = doc.Open(th.Context, src, driver.ModeReadOnly)
	require.True(t, timer.Stop(), "ingest waited for EOF after the writer failed")
	return err
}

// TestIngestWriter_NilRecord checks that a missing row can't end the
// input early and commit a partial table.
func TestIngestWriter_NilRecord(t *testing.T) {
	ctx, drvr, db := newIngestDB(t)
	grip := &stubGrip{db: db, sqlDriver: drvr}
	tbl := schema.NewTable("data", []string{"a"}, []kind.Kind{kind.Int})
	require.NoError(t, drvr.CreateTable(ctx, db, tbl))
	n, err := writeIngestRows(t, ctx, grip, tbl, []record.Record{{"1"}, {"word"}, nil, {"0002"}})
	require.ErrorContains(t, err, "row 3 has 0 values, expected 1")
	require.Zero(t, n)
	var count int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM data").Scan(&count))
	require.Zero(t, count)
}

// cancelOnlyDriver starts an inserter that waits for its context to be
// canceled. BatchInsert.Cancel is a no-op for this constructor.
type cancelOnlyDriver struct {
	writableSQLDriver
}

func (cancelOnlyDriver) NewBatchInsert(ctx context.Context, _ string, _ *sql.Conn, _ sqlz.DB, _ *source.Source,
	_ string, _ []string,
) (*driver.BatchInsert, error) {
	errCh := make(chan error)
	go func() {
		<-ctx.Done()
		close(errCh)
	}()
	return driver.NewBatchInsert(make(chan []any), errCh, atomic.NewInt64(0), nil), nil
}

// TestIngestWriter_NoCancelFunc checks that a munge failure stops the batch
// even when the caller didn't pass a cancel function to Open.
func TestIngestWriter_NoCancelFunc(t *testing.T) {
	grip := newStubGrip(t)
	grip.sqlDriver = cancelOnlyDriver{}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	tbl := schema.NewTable("data", []string{"a"}, []kind.Kind{kind.Text})
	wantErr := errz.New("failed to munge")
	w := libsq.NewIngestWriter(libsq.MsgIngestRecords, grip, tbl, libsq.IngestOptions{
		MungeFuncs: []kind.MungeFunc{func(any) (any, error) { return nil, wantErr }},
	})
	ch, _, err := w.Open(ctx, nil, nil)
	require.NoError(t, err)
	ch <- record.Record{"bad"}
	close(ch)
	_, err = w.Wait()
	require.ErrorIs(t, err, wantErr)
	require.NoError(t, ctx.Err())
	require.Zero(t, grip.db.Stats().InUse)
}

// writeIngestRows samples the first row, then sends all the rows to the writer.
func writeIngestRows(t *testing.T, ctx context.Context, grip driver.Grip, tbl *schema.Table,
	rows []record.Record,
) (int64, error) {
	t.Helper()
	opts := libsq.IngestOptions{}
	for _, v := range rows[0] {
		detector := kind.NewDetector()
		detector.Sample(v)
		_, fn, err := detector.Detect()
		require.NoError(t, err)
		opts.Detectors = append(opts.Detectors, detector)
		opts.MungeFuncs = append(opts.MungeFuncs, fn)
	}

	w := libsq.NewIngestWriter(libsq.MsgIngestRecords, grip, tbl, opts)
	return libsq.WriteIngestRecords(ctx, w, tbl, nil, func(_ context.Context, send func(record.Record) error) error {
		for _, row := range rows {
			if err := send(row); err != nil {
				return err
			}
		}
		return nil
	})
}

func TestIngestDecimalRanges(t *testing.T) {
	th := testh.New(t)
	for _, tc := range []struct {
		typ    drivertype.Type
		values []string
		want   kind.Kind
	}{
		{drivertype.Oracle, []string{"12345678901234567890123"}, kind.Decimal},
		{drivertype.Oracle, []string{"12345678901234567890123456789012345678.9"}, kind.Text},
		{drivertype.ClickHouse, []string{"12345678901234.1234"}, kind.Decimal},
		{drivertype.ClickHouse, []string{"12345678901234.12345"}, kind.Text},
		{drivertype.ClickHouse, []string{"123456789012345", "12345678901234.1234"}, kind.Text},
	} {
		d := th.SQLDriverFor(&source.Source{Location: location.Parse(tc.typ, "")}).Dialect()
		det := kind.NewDetectorWithDecimal(d.IngestDecimal)
		for _, v := range tc.values {
			det.Sample(v)
		}
		got, _, err := det.Detect()
		require.NoError(t, err)
		require.Equal(t, tc.want, got, "%s %v", tc.typ, tc.values)
	}
}

type fixedSchemaDriver struct{ driver.SQLDriver }

func (d fixedSchemaDriver) Dialect() dialect.Dialect {
	dl := d.SQLDriver.Dialect()
	dl.CanWidenIngest = false
	return dl
}

// TestIngest_JSONBatch checks that sparse objects fill the right columns
// and that the last partial batch is sent without a transaction.
func TestIngest_JSONBatch(t *testing.T) {
	th := testh.New(t)
	grip, d, begins := newNoTxGrip(t, 4)
	grip.sqlDriver = fixedSchemaDriver{d}
	provider := json.Provider{Files: th.Files(), Ingester: scratchIngester{grip}}
	doc, err := provider.DriverFor(drivertype.JSON)
	require.NoError(t, err)
	path := filepath.Join(tu.TempDir(t), "values.json")
	data := `[{"a":1},{"b":{"x":2}},{"b":{"x":4},"a":3}]`
	require.NoError(t, os.WriteFile(path, []byte(data), 0o600))
	src := &source.Source{Handle: "@values", Location: location.Parse(drivertype.JSON, path)}
	_, err = doc.Open(th.Context, src, driver.ModeReadOnly)
	require.NoError(t, err)
	require.Zero(t, begins.Load())
	require.NotNil(t, d.bi)
	require.EqualValues(t, 3, d.bi.Written())
	var got string
	const q = `SELECT group_concat(coalesce(a,'-') || ':' || coalesce(b_x,'-'))
        FROM (SELECT a,b_x FROM data ORDER BY rowid)`
	require.NoError(t, grip.db.QueryRowContext(th.Context, q).Scan(&got))
	require.Equal(t, "1:-,-:2,3:4", got)
}

// namedScratchDriver gives the document driver's "data" table a unique
// name on a shared test server.
type namedScratchDriver struct {
	driver.SQLDriver
	name    string
	created bool
}

func (d *namedScratchDriver) CreateTable(ctx context.Context, db sqlz.DB, tbl *schema.Table) error {
	tbl.Name = d.name
	if err := d.SQLDriver.CreateTable(ctx, db, tbl); err != nil {
		return err
	}
	d.created = true
	return nil
}

type namedScratchGrip struct {
	driver.Grip
	drvr *namedScratchDriver
}

func (g namedScratchGrip) SQLDriver() driver.SQLDriver { return g.drvr }

func TestIngest_ScratchDecimal(t *testing.T) {
	for _, tc := range []struct {
		typ                   drivertype.Type
		handle, first, second string
	}{
		{drivertype.CSV, sakila.RQ, "-2175.9952394839715", "-2175.9952394839716"},
		{drivertype.JSONL, sakila.RQ, "-2175.9952394839715", "-2175.9952394839716"},
		{drivertype.CSV, sakila.Maria, "1.5", "0.1234567890123456789"},
		{drivertype.JSONL, sakila.Pg, "1.5", "12345678901234567890123"},
		{drivertype.CSV, sakila.My, "1.5", "0.1234567890123456789"},
		{drivertype.CSV, sakila.MS, "1.5", "0.1234567890123456789"},
		{drivertype.CSV, sakila.Ora, "1.5", "12345678901234567890123"},
		{drivertype.CSV, sakila.Ora, "1e+200", "1e-200"},
		{drivertype.JSONL, sakila.Ora, "1e+200", "1e-200"},
		{drivertype.JSONL, sakila.Ora, "1.5", "-2.5"},
		{drivertype.CSV, sakila.Ora, "1.25e+200", "-1.25e-200"},
		{drivertype.JSONL, sakila.CH, "1", "0.1234567890123456789"},
		{drivertype.CSV, sakila.CH, "1.5", "12345678901234.1234"},
		{drivertype.CSV, sakila.CH, "0.12345", "1.5"},
		{drivertype.JSONL, sakila.CH, "1", "2"},
		{drivertype.JSON, sakila.CH, "1", "12345678901234.1234"},
		{drivertype.JSONA, sakila.CH, "1", "0.1234567890123456789"},
		{drivertype.JSONA, sakila.CH, "1", "12345678901234.1234"},
		{drivertype.JSONL, sakila.Pg, "1", "1.234567890123456789e12"},
	} {
		t.Run(tc.handle+"/"+tc.typ.String(), func(t *testing.T) {
			th, _, drvr, grip, db := testh.NewWith(t, tc.handle)
			ctx := th.Context
			if tc.handle == sakila.Ora {
				// Keep the ALTER SESSION and the ingest on the same connection.
				db.SetMaxOpenConns(1)
				_, err := db.ExecContext(ctx, "ALTER SESSION SET NLS_NUMERIC_CHARACTERS = ',.'")
				require.NoError(t, err)
			}
			d := &namedScratchDriver{SQLDriver: drvr, name: "ingest_" + stringz.Uniq8()}
			defer func() {
				if d.created {
					require.NoError(t, drvr.DropTable(ctx, db, tablefq.T{Table: d.name}, true))
				}
			}()
			ingester := scratchIngester{namedScratchGrip{grip, d}}
			var provider driver.Provider = &csv.Provider{Files: th.Files(), Ingester: ingester}
			data := "a\n" + tc.first + "\n" + tc.second + "\n"
			if tc.typ != drivertype.CSV {
				provider = &json.Provider{Files: th.Files(), Ingester: ingester}
				switch tc.typ { //nolint:exhaustive
				case drivertype.JSONL:
					data = `{"a":` + tc.first + "}\n" + `{"a":` + tc.second + "}\n"
				case drivertype.JSON:
					// The second object adds a field, so the two inserts have different shapes.
					data = `[{"a":` + tc.first + `},{"a":` + tc.second + `,"b":2}]`
				case drivertype.JSONA:
					data = "[" + tc.first + "]\n[" + tc.second + "]\n"
				}
			}
			doc, err := provider.DriverFor(tc.typ)
			require.NoError(t, err)
			path := filepath.Join(tu.TempDir(t), "values."+tc.typ.String())
			require.NoError(t, os.WriteFile(path, []byte(data), 0o600))
			src := &source.Source{
				Handle: "@values", Location: location.Parse(tc.typ, path),
				Options: options.Options{driver.OptIngestSampleSize.Key(): 1, driver.OptIngestHeader.Key(): true},
			}
			_, err = doc.Open(ctx, src, driver.ModeReadOnly)
			require.NoError(t, err)
			q := drvr.Dialect().Enquote
			rows, err := db.QueryContext(ctx, "SELECT "+q("a")+" FROM "+q(d.name))
			require.NoError(t, err)
			defer rows.Close()
			var got []string
			for rows.Next() {
				var s string
				require.NoError(t, rows.Scan(&s))
				got = append(got, s)
			}
			require.NoError(t, rows.Err())
			require.ElementsMatch(t, []string{tc.first, tc.second}, got)
		})
	}
}

// TestWriteIngestRecords_ReadPanics verifies that a panic while reading the input
// is reported as an error, and that the writer rolls back. It crashed sq.
func TestWriteIngestRecords_ReadPanics(t *testing.T) {
	for _, txSupport := range []dialect.TxSupport{dialect.TxFull, dialect.TxNone} {
		t.Run(txSupport.String(), func(t *testing.T) {
			grip, sdb, _ := newScripted(t, txSupport)
			tbl := schema.NewTable(noTxTbl, []string{"a"}, []kind.Kind{kind.Int})
			w := libsq.NewIngestWriter(libsq.MsgIngestRecords, grip, tbl, libsq.IngestOptions{
				MungeFuncs: []kind.MungeFunc{nil},
			})
			var interrupted bool
			_, err := libsq.WriteIngestRecords(t.Context(), w, tbl, func() { interrupted = true },
				func(_ context.Context, send func(record.Record) error) error {
					if err := send(record.Record{int64(1)}); err != nil {
						return err
					}
					panic("bug")
				})
			require.True(t, errz.Has[*errz.PanicError](err), "got: %v", err)
			require.ErrorContains(t, err, "ingest: read records: panic: bug")
			require.False(t, interrupted, "the reader had already stopped")
			require.Zero(t, sdb.commits.Load())
			require.Zero(t, grip.db.Stats().InUse)
		})
	}
}
