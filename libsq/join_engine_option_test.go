package libsq_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/duckdb"
	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// TestJoin_engines checks that a join has the same rows whichever engine
// executes it.
func TestJoin_engines(t *testing.T) {
	for _, query := range []string{
		"@sakila_sl3.actor | join(@sakila_duck.film_actor, .actor_id) | join(@sakila_duck.film, .film_id)" +
			" | order_by(.actor.actor_id, .film.film_id) | .first_name, .last_name, .title, .film.film_id | .[0:200]",
		"@sakila_csv_actor.data | left_join(@sakila_sl3.film_actor, .actor_id)" +
			" | where(.film_id > 900) | .first_name, count | group_by(.first_name) | order_by(.first_name)",
		"@sakila_duck.customer:c | join(@sakila_sl3.payment:p, .customer_id) | where(.c.customer_id < 5)" +
			" | .last_name, count:n | group_by(.last_name) | order_by(.last_name)",
		"@sakila_sl3.actor:a | join(@sakila_duck.actor:b, .a.actor_id == .b.actor_id) | count",
	} {
		t.Run(tu.Name(query), func(t *testing.T) {
			var want *testh.RecordSink
			for _, engine := range []driver.ScratchEngine{sqlite3.ScratchEngine{}, duckdb.ScratchEngine{}} {
				th := testh.New(t, testh.OptJoinEngine(engine))
				coll := th.NewCollection(sakila.SL3, sakila.Duck, sakila.CSVActor)
				got, err := th.QuerySLQWithContext(query, &libsq.QueryContext{Collection: coll, Grips: th.Grips()})
				require.NoError(t, err)
				if want == nil {
					want = got
					require.NotEmpty(t, want.Recs)
					continue
				}
				require.Equal(t, len(want.Recs), len(got.Recs))
				require.Equal(t, want.RecMeta.MungedNames(), got.RecMeta.MungedNames())
				for i := range want.Recs {
					for j := range want.Recs[i] {
						requireSameValue(t, want.Recs[i][j], got.Recs[i][j])
					}
				}
			}
		})
	}
}

// TestJoin_duckDBInexact checks which values a join on DuckDB returns, and which
// it fails on because DuckDB can't hold them.
func TestJoin_duckDBInexact(t *testing.T) {
	testCases := []struct {
		name    string
		tbl     string // The definition of the column, in SQLite.
		vals    string
		wantErr string
		want    []any
	}{
		{name: "mixed", tbl: "v", vals: "('001'), (7), (2.5), (NULL)", want: []any{"001", "7", "2.5", nil}},
		// The kind of the first value isn't the column's.
		{name: "mixed_number_first", tbl: "v", vals: "(7), ('001')", want: []any{"7", "001"}},
		{name: "blob_last", tbl: "v", vals: "('a'), (x'ff00')", wantErr: "can't hold binary data exactly"},
		{name: "blob_first", tbl: "v", vals: "(x'6162'), ('a')", wantErr: "can't hold binary data exactly"},
		{name: "blob_column", tbl: "v BLOB", vals: "(x'ff00')", want: []any{[]byte{0xff, 0x00}}},
		{name: "date_text", tbl: "v DATETIME(6)", vals: "('2024-1-2')", wantErr: "can't hold 2024-1-2 exactly"},
		{name: "date_empty", tbl: "v DATETIME(6)", vals: "('')", wantErr: "@l: column {v}: the scratch database"},
		{
			name: "date_text_offset", tbl: "v DATETIME(6)", vals: "('2024-01-02 03:04:05+05')",
			wantErr: "can't hold 2024-01-02 03:04:05+05 exactly",
		},
		{
			name: "invalid_utf8", tbl: "v TEXT", vals: "(cast(x'ff61' AS TEXT))",
			wantErr: "@l: column {v}: the scratch database (duckdb) can't hold text that isn't UTF-8 exactly",
		},
		{
			name: "nanoseconds", tbl: "v DATETIME", vals: "('2024-01-02 03:04:05.123456789')",
			wantErr: "@l: column {v}: the scratch database (duckdb) can't hold 2024-01-02 03:04:05.123456789",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t, testh.OptJoinEngine(duckdb.ScratchEngine{}))
			src := &source.Source{Handle: "@l", Location: location.Parse(drivertype.SQLite,
				"sqlite3://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "l.db")))}
			grip, err := th.Grips().Open(th.Context, src, driver.ModeReadWrite)
			require.NoError(t, err)
			db, err := grip.DB(th.Context)
			require.NoError(t, err)
			for _, stmt := range []string{
				"CREATE TABLE t (id INTEGER PRIMARY KEY, " + tc.tbl + ")",
				"INSERT INTO t (v) VALUES " + tc.vals,
			} {
				_, err = db.ExecContext(th.Context, stmt)
				require.NoError(t, err)
			}

			coll := th.NewCollection(sakila.Duck)
			require.NoError(t, coll.Add(src))
			sink, err := th.QuerySLQWithContext(
				"@l.t | join(@sakila_duck.actor, .id == .actor_id) | .v, .id | order_by(.id)",
				&libsq.QueryContext{Collection: coll, Grips: th.Grips()},
			)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			var got []any
			for _, rec := range sink.Recs {
				got = append(got, rec[0])
			}
			require.Equal(t, tc.want, got)
		})
	}
}

// TestJoin_sqliteInexact checks that a join on SQLite doesn't fail if there's a
// value that SQLite can't hold: it stores NaN as NULL.
func TestJoin_sqliteInexact(t *testing.T) {
	th := testh.New(t)
	src := &source.Source{Handle: "@d", Location: location.Parse(drivertype.DuckDB,
		"duckdb://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "d.duckdb")))}
	grip, err := th.Grips().Open(th.Context, src, driver.ModeReadWrite)
	require.NoError(t, err)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	_, err = db.ExecContext(th.Context, "CREATE TABLE t AS SELECT 1 AS id, 'NaN'::DOUBLE AS v")
	require.NoError(t, err)

	coll := th.NewCollection(sakila.SL3)
	require.NoError(t, coll.Add(src))
	sink, err := th.QuerySLQWithContext("@d.t | join(@sakila_sl3.actor, .id == .actor_id) | .v",
		&libsq.QueryContext{Collection: coll, Grips: th.Grips()})
	require.NoError(t, err)
	require.Len(t, sink.Recs, 1)
	require.Nil(t, sink.Recs[0][0])
}

// TestJoin_duckDBTimeOffset checks that a join on DuckDB doesn't match times that
// have different UTC offsets. The scratch column has no offset.
func TestJoin_duckDBTimeOffset(t *testing.T) {
	src := &source.Source{Handle: "@d", Location: location.Parse(drivertype.DuckDB,
		"duckdb://"+filepath.ToSlash(filepath.Join(tu.TempDir(t), "d.duckdb")))}
	for _, engine := range []driver.ScratchEngine{sqlite3.ScratchEngine{}, duckdb.ScratchEngine{}} {
		th := testh.New(t, testh.OptJoinEngine(engine))
		grips := th.Grips()
		grip, err := grips.Open(th.Context, src, driver.ModeReadWrite)
		require.NoError(t, err)
		db, err := grip.DB(th.Context)
		require.NoError(t, err)
		_, err = db.ExecContext(th.Context, "CREATE OR REPLACE TABLE t AS SELECT * FROM "+
			"(VALUES (1, '10:11:12+05'::TIMETZ), (2, '10:11:12+00'::TIMETZ)) x(id, v)")
		require.NoError(t, err)

		coll := th.NewCollection(sakila.SL3)
		require.NoError(t, coll.Add(src))
		sink, err := th.QuerySLQWithContext("@d.t:a | join(@sakila_sl3.actor:b, .a.id == .b.actor_id)"+
			" | join(@d.t:c, .a.v == .c.v) | .a.id, .c.id", &libsq.QueryContext{Collection: coll, Grips: grips})
		if engine == (duckdb.ScratchEngine{}) {
			require.ErrorContains(t, err, "@d: column {v}: the scratch database (duckdb) can't hold")
		} else {
			require.NoError(t, err)
			require.Len(t, sink.Recs, 2)
		}
		require.NoError(t, grips.Close())
	}
}
