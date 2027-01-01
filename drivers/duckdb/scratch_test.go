package duckdb_test

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/duckdb"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// TestScratchEngine_NewSource verifies that the scratch source's DB can be written
// to, and that cleanup deletes its files, whether or not they exist.
func TestScratchEngine_NewSource(t *testing.T) {
	th := testh.New(t)
	dir := tu.TempDir(t)
	if runtime.GOOS != "windows" {
		// The path must not be taken for a secret placeholder. A Windows path can't
		// have one, as it can't have a colon.
		dir = filepath.Join(dir, "${env:SQ_TEST_NOT_A_SECRET}")
		require.NoError(t, os.Mkdir(dir, 0o700))
	}
	fpath := filepath.Join(dir, "scratch.db")

	src, clnup, err := duckdb.ScratchEngine{}.NewSource(th.Context, fpath)
	require.NoError(t, err)
	require.Equal(t, drivertype.DuckDB, src.Type())
	require.Equal(t, source.ScratchHandle, src.Handle)
	require.NoFileExists(t, fpath)
	require.NoError(t, clnup(), "nothing to delete")

	drvr := th.DriverFor(src)
	grip, err := drvr.Open(th.Context, src, driver.ModeReadWrite)
	require.NoError(t, err)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	_, err = db.ExecContext(th.Context, "CREATE TABLE t (id INTEGER)")
	require.NoError(t, err)
	require.NoError(t, grip.Close())
	require.FileExists(t, fpath)

	// DuckDB leaves a write-ahead log if it isn't closed cleanly.
	require.NoError(t, os.WriteFile(fpath+".wal", nil, 0o600))
	require.NoError(t, clnup())
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries)
}

// TestScratchEngine_QueryDriver checks that a scratch database that executes a
// query has its own null order and LIKE operands, on every connection, and that
// a DuckDB source doesn't.
func TestScratchEngine_QueryDriver(t *testing.T) {
	th := testh.New(t, testh.OptJoinEngine(duckdb.ScratchEngine{}))
	nullOrder := func(grip driver.Grip) string {
		db, err := grip.DB(th.Context)
		require.NoError(t, err)
		var conns [2]*sql.Conn // Both connections are open at once.
		var orders [2]string
		for i := range conns {
			conns[i], err = db.Conn(th.Context)
			require.NoError(t, err)
			require.NoError(t, conns[i].QueryRowContext(th.Context,
				"SELECT current_setting('default_null_order')").Scan(&orders[i]))
		}
		for _, conn := range conns {
			require.NoError(t, conn.Close())
		}
		require.Equal(t, orders[0], orders[1])
		return strings.ToLower(orders[0])
	}

	scratch, err := th.Grips().NewScratch(th.Context, driver.ScratchJoin)
	require.NoError(t, err)
	grip, err := scratch.Open(th.Context)
	require.NoError(t, err)
	require.Equal(t, "nulls_first_on_asc_last_on_desc", nullOrder(grip))
	require.NotNil(t, scratch.SQLDriver().Renderer().LikeOperand)
	require.NotNil(t, grip.SQLDriver().Renderer().LikeOperand)

	srcGrip := th.Open(th.Source(sakila.Duck))
	require.Equal(t, "nulls_last", nullOrder(srcGrip))
	require.Nil(t, srcGrip.SQLDriver().Renderer().LikeOperand)
}

// TestScratchEngine_Holds_time checks which times DuckDB's scratch columns hold.
// The times are those that drivers return for a DATE or a TIME.
func TestScratchEngine_Holds_time(t *testing.T) {
	east := time.FixedZone("east", 5*60*60)
	testCases := []struct {
		val  time.Time
		kind kind.Kind
		want bool
	}{
		{kind: kind.Time, val: time.Date(1, 1, 1, 10, 11, 12, 123456000, time.UTC), want: true},
		{kind: kind.Time, val: time.Date(1, 1, 1, 10, 11, 12, 123456700, time.UTC)},
		{kind: kind.Time, val: time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC), want: true},
		{kind: kind.Time, val: time.Date(1, 1, 2, 0, 0, 0, 0, time.UTC)}, // 24:00:00.
		{kind: kind.Time, val: time.Date(1, 1, 1, 10, 11, 12, 0, east)},
		{kind: kind.Date, val: time.Date(2024, 1, 2, 0, 0, 0, 0, east), want: true},
		{kind: kind.Date, val: time.Date(2024, 1, 2, 5, 0, 0, 0, east)}, // Midnight in UTC.
		{kind: kind.Date, val: time.Date(400000, 1, 1, 0, 0, 0, 0, time.UTC), want: true},
		{kind: kind.Date, val: time.Date(5881580, 7, 10, 0, 0, 0, 0, east), want: true},
		{kind: kind.Date, val: time.Date(5881580, 7, 11, 0, 0, 0, 0, time.UTC)},
		{kind: kind.Date, val: time.Date(-5877641, 6, 25, 0, 0, 0, 0, time.UTC), want: true},
		{kind: kind.Date, val: time.Date(-5877641, 6, 24, 0, 0, 0, 0, time.UTC)},
	}

	th := testh.New(t)
	engine := duckdb.ScratchEngine{}
	src, clnup, err := engine.NewSource(th.Context, filepath.Join(tu.TempDir(t), "scratch.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, clnup()) })
	grip, err := th.DriverFor(src).Open(th.Context, src, driver.ModeReadWrite)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, grip.Close()) })
	db, err := grip.DB(th.Context)
	require.NoError(t, err)

	for i, tc := range testCases {
		t.Run(fmt.Sprintf("%s/%s", tc.kind, tc.val), func(t *testing.T) {
			require.Equal(t, tc.want, engine.Holds(tc.kind, tc.val))
			if !tc.want {
				return
			}
			tbl := fmt.Sprintf("t%d", i)
			def := schema.NewTable(tbl, []string{"c"}, []kind.Kind{tc.kind})
			require.NoError(t, engine.CreateCopyTable(th.Context, db, def))
			_, err := db.ExecContext(th.Context, "INSERT INTO "+tbl+" VALUES ($1)", tc.val)
			require.NoError(t, err)

			var got time.Time
			require.NoError(t, db.QueryRowContext(th.Context, "SELECT c FROM "+tbl).Scan(&got))
			const layout = "2006-01-02 15:04:05.999999999" // The time zone can differ.
			require.Equal(t, tc.val.Format(layout), got.Format(layout))
		})
	}

	_, ok := engine.Literal(time.Date(400000, 1, 1, 0, 0, 0, 0, time.UTC))
	require.False(t, ok, "a TIMESTAMP literal can't have the year")
}

// TestScratchEngine_Holds_converted checks that Holds returns false for a value
// that DuckDB, or sq when it writes the value, would convert to another one, or
// fail to write.
func TestScratchEngine_Holds_converted(t *testing.T) {
	datetime := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	for knd, vals := range map[kind.Kind][]any{
		kind.Unknown:  {datetime, []byte("a"), "\xffa"},
		kind.Null:     {datetime},
		kind.Text:     {datetime, []byte("a"), "\xffa"},
		kind.Bool:     {int64(5), "true"},
		kind.Int:      {2.5, "2", "2.5", true, decimal.New(25, -1)},
		kind.Float:    {int64(1<<53 + 1), int64(-1<<53 - 1), "2.5", decimal.New(1, -1)},
		kind.Decimal:  {"", "0.1234567896", "1e-12", "NaN", " 1", 1e-12, true},
		kind.Bytes:    {"a"},
		kind.UUID:     {"", []byte("8f3e9c2a00004000")},
		kind.Date:     {"", "2024-1-2", "2024-01-02", "2024-01-02 03:04:05+05", datetime},
		kind.Datetime: {"", "2024-1-2", "2024-01-02 03:04:05+05", datetime.Add(1)},
		kind.Time: {
			"", "1:11:12", "1:11:12.5", "10:11", "10:11:12,5", "10:11:12.1234567", "10:11:12+05",
			"-01:00:00", "24:00:00", "838:59:59", int64(1),
		},
	} {
		for _, val := range vals {
			require.False(t, duckdb.ScratchEngine{}.Holds(knd, val), "%s: %#v", knd, val)
		}
	}
	for _, knd := range kind.All() {
		require.True(t, duckdb.ScratchEngine{}.Holds(knd, nil), knd)
	}
}
