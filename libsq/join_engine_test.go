package libsq_test

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/drivers/csv"
	"github.com/neilotoole/sq/drivers/duckdb"
	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// loadedBy returns an engine that loads reads as load does, and then sets
// attached and copied to the names of the tables in the DuckDB scratch database
// that were attached and copied.
func loadedBy(load libsq.JoinEngineFunc, attached, copied *[]string) libsq.JoinEngineFunc {
	return func(ctx context.Context, scratch *driver.Scratch, reads []libsq.JoinRead) (driver.Grip, error) {
		grip, err := load(ctx, scratch, reads)
		if err != nil {
			return nil, err
		}
		db, err := grip.DB(ctx)
		if err != nil {
			return nil, err
		}
		const where = " WHERE NOT internal AND database_name = current_database() ORDER BY 1"
		if *attached, err = queryStrings(ctx, db, "SELECT view_name FROM duckdb_views()"+where); err != nil {
			return nil, err
		}
		*copied, err = queryStrings(ctx, db, "SELECT table_name FROM duckdb_tables()"+where)
		return grip, err
	}
}

// queryStrings returns the values of query's only column.
func queryStrings(ctx context.Context, db sqlz.DB, query string) ([]string, error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var vals []string
	for rows.Next() {
		var val string
		if err = rows.Scan(&val); err != nil {
			return nil, err
		}
		vals = append(vals, val)
	}
	return vals, rows.Err()
}

// TestJoinEngine_attach checks which tables a join on DuckDB attaches, and which
// it copies, and that the results are the same as when it copies them all.
func TestJoinEngine_attach(t *testing.T) {
	// The path and names have characters that must be quoted.
	dir := filepath.Join(tu.TempDir(t), "it's a dir")
	require.NoError(t, os.Mkdir(dir, 0o750))
	fpath := filepath.Join(dir, "my db.duckdb")
	loc := "duckdb://" + filepath.ToSlash(fpath)
	setupDuckDB(t, loc,
		"CREATE TABLE t AS SELECT * FROM (VALUES (1, 'one'), (2, 'two'), (300, 'none')) x(id, v)",
		`CREATE TABLE "a ""b"" c" AS SELECT * FROM t`,
		"CREATE VIEW vw AS SELECT id, current_database() AS v FROM t",
		"CREATE SCHEMA sales",
		"CREATE TABLE sales.t AS SELECT 2 AS id, 'sales' AS v",
		"CREATE TABLE sales.only_sales AS SELECT 3 AS id, 'only' AS v",
		"CREATE TABLE sales.vw AS SELECT 3 AS id, 'a table, not the view' AS v",
		"CREATE TABLE gen (id INTEGER, v VARCHAR GENERATED ALWAYS AS (current_database()))",
		"INSERT INTO gen (id) VALUES (1), (2)",
		// DuckDB ignores the case of only the ASCII letters in a name.
		`CREATE TABLE "TÄ" AS SELECT 1 AS id, 'table' AS v`,
		`CREATE VIEW "tä" AS SELECT 1 AS id, current_database() AS v`,
		`CREATE VIEW "SALES_Ä" AS SELECT 1 AS id, 'view' AS v`,
		`CREATE TABLE "sales_ä" AS SELECT 1 AS id, 'table' AS v`,
		`CREATE SCHEMA "SÄ"`,
		`CREATE TABLE "SÄ".t AS SELECT 1 AS id, 'table' AS v`,
		`CREATE SCHEMA "sä"`,
		`CREATE VIEW "sä".t AS SELECT 1 AS id, current_database() AS v`,
	)
	before, err := os.ReadFile(fpath)
	require.NoError(t, err)

	const joinActor = " | join(" + sakila.SL3 + ".actor:a, .x.id == .a.actor_id)" +
		" | .x.id, .x.v, .last_name | order_by(.x.id)"
	testCases := []struct {
		name string
		in   string

		// params, catalog and schema are those of the source @d.
		params, catalog, schema string

		writeHandle  string
		wantAttached []string
		wantCopied   []string
		wantRows     int
		mode         driver.AccessMode
	}{
		{
			// The database that the CSV is ingested into is a DuckDB file too.
			name: "read_only",
			in: sakila.CSVActor + ".data | join(" + sakila.SL3 + ".film_actor, .actor_id)" +
				" | join(" + sakila.Duck + ".film, .film_id) | join(" + sakila.Duck + ".language, .language_id)" +
				" | order_by(.data.actor_id, .film.film_id) | .first_name, .title, .name:lang | .[0:500]",
			mode:         driver.ModeReadOnly,
			wantAttached: []string{"data", "film", "language"},
			wantCopied:   []string{"film_actor"},
			wantRows:     500,
		},
		{
			// DuckDB can't attach a file that's open for writing in the same process.
			// The database that the CSV is ingested into is read-only in any mode.
			name: "read_write",
			in: sakila.CSVActor + ".data | join(" + sakila.Duck + ".film_actor, .actor_id)" +
				" | order_by(.data.actor_id, .film_id) | .first_name, .film_id | .[0:500]",
			mode:         driver.ModeReadWrite,
			wantAttached: []string{"data"},
			wantCopied:   []string{"film_actor"},
			wantRows:     500,
		},
		{
			name: "only_duckdb", in: "@d.t:x | join(" + sakila.Duck + ".actor:a, .x.id == .a.actor_id) | .x.v, .a.last_name",
			mode: driver.ModeReadOnly, wantAttached: []string{"a", "x"}, wantRows: 2,
		},
		{
			name: "insert_dest", in: "@d.t:x" + joinActor, writeHandle: "@d",
			mode: driver.ModeReadOnly, wantCopied: []string{"a", "x"}, wantRows: 2,
		},
		{
			name: "same_table_twice",
			in: "@d.t:x | join(@d.t:y, .x.id == .y.id) | join(" + sakila.SL3 + ".actor:a, .x.id == .a.actor_id)" +
				" | .x.v, .y.v:w | order_by(.x.id)",
			mode: driver.ModeReadOnly, wantAttached: []string{"x", "y"}, wantCopied: []string{"a"}, wantRows: 2,
		},
		{
			name: "quoted_name", in: `@d."a \"b\" c":x` + joinActor,
			mode: driver.ModeReadOnly, wantAttached: []string{"x"}, wantCopied: []string{"a"}, wantRows: 2,
		},
		{
			name: "other_case", in: "@d.T:x" + joinActor,
			mode: driver.ModeReadOnly, wantAttached: []string{"x"}, wantCopied: []string{"a"}, wantRows: 2,
		},
		{
			// In an attached database, current_database() is the scratch database.
			name: "view", in: "@d.vw:x" + joinActor,
			mode: driver.ModeReadOnly, wantCopied: []string{"a", "x"}, wantRows: 2,
		},
		{
			// A generated column is computed when it's read.
			name: "generated_column", in: `@d.gen:x` + joinActor + ` | where(.v == "my db")`,
			mode: driver.ModeReadOnly, wantCopied: []string{"a", "x"}, wantRows: 2,
		},
		{
			name: "view_named_as_table", in: `@d."tä":x` + joinActor,
			mode: driver.ModeReadOnly, wantCopied: []string{"a", "x"}, wantRows: 1,
		},
		{
			name: "table_named_as_view", in: `@d."Sales_ä":x` + joinActor,
			mode: driver.ModeReadOnly, wantAttached: []string{"x"}, wantCopied: []string{"a"}, wantRows: 1,
		},
		{
			name: "schema", in: "@d.t:x" + joinActor, schema: "SALES",
			mode: driver.ModeReadOnly, wantAttached: []string{"x"}, wantCopied: []string{"a"}, wantRows: 1,
		},
		{
			name: "view_in_schema_named_as_other", in: "@d.t:x" + joinActor, schema: "sä",
			mode: driver.ModeReadOnly, wantCopied: []string{"a", "x"}, wantRows: 1,
		},
		{
			name: "catalog", in: "@d.only_sales:x" + joinActor, catalog: "My DB", schema: "sales",
			mode: driver.ModeReadOnly, wantAttached: []string{"x"}, wantCopied: []string{"a"}, wantRows: 1,
		},
		{
			name: "access_mode_param", in: "@d.t:x" + joinActor, params: "?ACCESS_MODE=read_only",
			mode: driver.ModeReadWrite, wantAttached: []string{"x"}, wantCopied: []string{"a"}, wantRows: 2,
		},
		{
			name: "other_param", in: "@d.t:x" + joinActor, params: "?threads=2",
			mode: driver.ModeReadOnly, wantCopied: []string{"a", "x"}, wantRows: 2,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			// The ingest cache expects SQLite.
			ctx := options.NewContext(th.Context, options.Options{driver.OptIngestCache.Key(): false})

			reg := driver.NewRegistry(th.Log())
			for _, typ := range []drivertype.Type{drivertype.SQLite, drivertype.DuckDB} {
				reg.AddProvider(typ, th.Registry().ProviderFor(typ))
			}
			grips := driver.NewGrips(reg, th.Files(), nil,
				driver.ScratchEngines{Ingest: duckdb.ScratchEngine{}, Join: duckdb.ScratchEngine{}})
			t.Cleanup(func() { _ = grips.Close() })
			reg.AddProvider(drivertype.CSV, &csv.Provider{Log: th.Log(), Ingester: grips, Files: th.Files()})

			coll := th.NewCollection(sakila.CSVActor, sakila.SL3, sakila.Duck)
			require.NoError(t, coll.Add(&source.Source{
				Handle: "@d", Catalog: tc.catalog, Schema: tc.schema,
				Location: location.Parse(drivertype.DuckDB, loc+tc.params),
			}))
			qc := &libsq.QueryContext{
				Collection: coll, Grips: grips, AccessMode: tc.mode, WriteHandle: tc.writeHandle,
			}

			var attached, copied []string
			exec := func(engine libsq.JoinEngineFunc) *testh.RecordSink {
				sink := &testh.RecordSink{}
				recw := output.NewRecordWriterAdapter(ctx, sink)
				require.NoError(t, libsq.ExecSLQWithJoinEngine(ctx, qc, tc.in, recw, loadedBy(engine, &attached, &copied)))
				_, err := recw.Wait()
				require.NoError(t, err)
				return sink
			}

			want := exec(libsq.CopyJoinReads)
			require.Empty(t, attached)
			require.Len(t, want.Recs, tc.wantRows)

			got := exec(libsq.LoadJoinReads)
			require.Equal(t, tc.wantAttached, attached)
			require.Equal(t, tc.wantCopied, copied)
			require.Equal(t, want.Recs, got.Recs)
			require.Equal(t, want.RecMeta.Kinds(), got.RecMeta.Kinds())

			// The scratch database, which has the files attached, is closed first.
			require.NoError(t, grips.Close())
		})
	}

	after, err := os.ReadFile(fpath)
	require.NoError(t, err)
	require.Equal(t, before, after, "the source's file changed")
}

// attachRecorder is a DuckDB engine that records the tables that it's asked to
// attach.
type attachRecorder struct {
	duckdb.ScratchEngine
	asked *[]string
}

func (e attachRecorder) AttachTables(ctx context.Context, db sqlz.DB, tbls []driver.AttachTable) ([]bool, error) {
	for _, tbl := range tbls {
		*e.asked = append(*e.asked, tbl.Grip.Source().Handle+"."+tbl.From.Table)
	}
	return e.ScratchEngine.AttachTables(ctx, db, tbls)
}

// TestJoinEngine_attachPlanned checks that a read which the source's driver
// planned is never attached. It can leave out rows that the query's where clause
// excludes, and the join DB then doesn't evaluate that clause.
func TestJoinEngine_attachPlanned(t *testing.T) {
	var asked []string
	th, qc := newPlannerContextWithEngine(t, &plannerDriver{}, attachRecorder{asked: &asked})
	sink, err := th.QuerySLQWithContext("@pl.actor:a | join(@sakila_sl3.film_actor:f, .a.actor_id == .f.actor_id)"+
		" | where(.a.actor_id == 1) | .a.last_name, .f.film_id", qc)
	require.NoError(t, err)
	require.Len(t, sink.Recs, 19)
	require.Equal(t, []string{"@sakila_sl3.film_actor"}, asked)
}

// setupDuckDB executes stmts on the DuckDB database at loc, creating it if it
// doesn't exist, and closes it.
func setupDuckDB(t *testing.T, loc string, stmts ...string) {
	t.Helper()
	th := testh.New(t)
	drvr, err := th.Registry().DriverFor(drivertype.DuckDB)
	require.NoError(t, err)
	grip, err := drvr.Open(th.Context,
		&source.Source{Handle: "@setup", Location: location.Parse(drivertype.DuckDB, loc)}, driver.ModeReadWrite)
	require.NoError(t, err)
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	for _, stmt := range stmts {
		_, err = db.ExecContext(th.Context, stmt)
		require.NoError(t, err, stmt)
	}
	require.NoError(t, grip.Close())
}

// TestJoin_duckDBAttachedValues checks that a join on DuckDB has the same values
// from a DuckDB table as a query on the table's source has, and sorts and
// compares them in the same way. A copy of the table fails on some of them, and
// loses the type of others.
func TestJoin_duckDBAttachedValues(t *testing.T) {
	loc := "duckdb://" + filepath.ToSlash(filepath.Join(tu.TempDir(t), "d.duckdb"))
	stmts := []string{"CREATE TYPE mood AS ENUM ('sad', 'ok', 'happy')"}
	columns := []struct{ name, typ, vals string }{
		{name: "hugeint", typ: "HUGEINT", vals: "(1, 99999999999999999999999999999999999), (2, 1), (3, NULL)"},
		{name: "time_max", typ: "TIME", vals: "(1, '24:00:00'), (2, '10:11:12.5'), (3, NULL)"},
		{name: "timetz", typ: "TIMETZ", vals: "(1, '10:11:12+05'), (2, '10:11:12+00'), (3, NULL)"},
		{name: "nanos", typ: "TIMESTAMP_NS", vals: "(1, '2024-01-02 03:04:05.123456789'), (2, NULL), (3, NULL)"},
		{name: "enum", typ: "mood", vals: "(1, 'happy'), (2, 'sad'), (3, 'ok')"},
		{name: "nocase", typ: "VARCHAR COLLATE NOCASE", vals: "(1, 'a'), (2, 'B'), (3, 'c')"},
		{name: "float", typ: "FLOAT", vals: "(1, 1.1), (2, 2.5), (3, NULL)"},
		{name: "decimal", typ: "DECIMAL(5,2)", vals: "(1, 1.50), (2, 2.25), (3, NULL)"},
	}
	for _, col := range columns {
		stmts = append(stmts,
			fmt.Sprintf(`CREATE TABLE "%s" (id INTEGER, v %s)`, col.name, col.typ),
			fmt.Sprintf(`INSERT INTO "%s" VALUES %s`, col.name, col.vals))
	}
	setupDuckDB(t, loc, stmts...)

	th := testh.New(t, testh.OptJoinEngine(duckdb.ScratchEngine{}))
	coll := th.NewCollection(sakila.SL3)
	require.NoError(t, coll.Add(&source.Source{Handle: "@d", Location: location.Parse(drivertype.DuckDB, loc)}))
	qc := &libsq.QueryContext{Collection: coll, Grips: th.Grips(), AccessMode: driver.ModeReadOnly}
	query := func(slq string) *testh.RecordSink {
		sink, err := th.QuerySLQWithContext(slq, qc)
		require.NoError(t, err)
		return sink
	}

	const join = " | join(@sakila_sl3.actor:a, .t.id == .a.actor_id)"
	for _, col := range columns {
		t.Run(col.name, func(t *testing.T) {
			for _, rest := range []string{
				" | .t.id, .t.v | order_by(.t.v, .t.id)",
				" | max(.t.v):v",
				" | count_unique(.t.v):n",
			} {
				from := "@d." + col.name + ":t"
				want, got := query(from+rest), query(from+join+rest)
				require.NotEmpty(t, want.Recs)
				require.Equal(t, want.Recs, got.Recs, rest)
				require.Equal(t, want.RecMeta.Kinds(), got.RecMeta.Kinds(), rest)
			}
		})
	}

	for from, wantRows := range map[string]int{
		`@d.nocase:t%s | where(.t.v == "b") | .t.id`: 1,
		`@d.float:t%s | where(.t.v == 1.1) | .t.id`:  1,
		`@d.enum:t%s | where(.t.v == "x") | .t.id`:   0,
	} {
		require.Len(t, query(fmt.Sprintf(from, "")).Recs, wantRows, from)
		require.Len(t, query(fmt.Sprintf(from, join)).Recs, wantRows, from)
	}
}

// TestJoin_duckDBColumnText checks that a join on DuckDB of a DuckDB table with
// another source matches a column of each type with the text that sq has for it.
func TestJoin_duckDBColumnText(t *testing.T) {
	const enum = "ENUM ('b)[]', 'a')"
	testCases := []struct {
		name, typ, vals string
		wantAttached    bool
	}{
		{name: "varchar", typ: "VARCHAR", vals: "('a'), ('b')", wantAttached: true},
		{name: "enum", typ: enum, vals: "('a'), ('b)[]')", wantAttached: true},
		{name: "decimal", typ: "DECIMAL(5,2)", vals: "(1.50), (2.25)", wantAttached: true},
		{name: "uuid", typ: "UUID", vals: "(uuid()), (uuid())", wantAttached: true},
		{name: "bit", typ: "BIT", vals: "('101'), ('0011')", wantAttached: true},
		{name: "interval", typ: "INTERVAL", vals: "(INTERVAL 90 MINUTE), (INTERVAL 1 MONTH)", wantAttached: true},
		{name: "bignum", typ: "BIGNUM", vals: "('123456789012345678901234567890'), ('5')", wantAttached: true},
		{name: "list", typ: "INTEGER[]", vals: "([1, 2]), ([3])"},
		{name: "enum_list", typ: enum + "[]", vals: "(['a']), (['b)[]'])"},
		{name: "array", typ: "INTEGER[2]", vals: "([1, 2]), ([3, 4])"},
		{name: "struct", typ: "STRUCT(x INTEGER)", vals: "({'x': 1}), ({'x': 2})"},
		{name: "map", typ: "MAP(VARCHAR, INTEGER)", vals: "(MAP {'a': 1}), (MAP {'b': 2})"},
		{name: "union", typ: "UNION(a INTEGER, b VARCHAR)", vals: "(5), ('x')"},
		{name: "json", typ: "JSON", vals: `('{"a": 1}'), ('{"b": 2}')`},
	}
	dir := filepath.ToSlash(tu.TempDir(t))
	duckLoc := "duckdb://" + dir + "/d.duckdb"
	var stmts []string
	for _, tc := range testCases {
		stmts = append(stmts, fmt.Sprintf(`CREATE TABLE "%s" (v %s)`, tc.name, tc.typ),
			fmt.Sprintf(`INSERT INTO "%s" VALUES %s`, tc.name, tc.vals))
	}
	setupDuckDB(t, duckLoc, stmts...)

	th := testh.New(t, testh.OptJoinEngine(duckdb.ScratchEngine{}))
	coll := th.NewCollection()
	for handle, loc := range map[string]string{"@d": duckLoc, "@text": "sqlite3://" + dir + "/text.db"} {
		typ := drivertype.DuckDB
		if handle == "@text" {
			typ = drivertype.SQLite
			require.NoError(t, os.WriteFile(dir+"/text.db", nil, 0o600))
		}
		require.NoError(t, coll.Add(&source.Source{Handle: handle, Location: location.Parse(typ, loc)}))
	}
	textGrip, err := th.Grips().Open(th.Context, lo.Must(coll.Get("@text")), driver.ModeReadWrite)
	require.NoError(t, err)
	textDB, err := textGrip.DB(th.Context)
	require.NoError(t, err)
	qc := &libsq.QueryContext{Collection: coll, Grips: th.Grips(), AccessMode: driver.ModeReadOnly}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			sink, err := th.QuerySLQWithContext("@d."+tc.name+" | .v", qc)
			require.NoError(t, err)
			require.Len(t, sink.Recs, 2)
			_, err = textDB.ExecContext(th.Context, fmt.Sprintf(`CREATE TABLE "%s" (v TEXT)`, tc.name))
			require.NoError(t, err)
			for _, rec := range sink.Recs {
				_, err = textDB.ExecContext(th.Context,
					fmt.Sprintf(`INSERT INTO "%s" VALUES (?)`, tc.name), fmt.Sprint(rec[0]))
				require.NoError(t, err)
			}

			var attached, copied []string
			sink = &testh.RecordSink{}
			recw := output.NewRecordWriterAdapter(th.Context, sink)
			require.NoError(t, libsq.ExecSLQWithJoinEngine(th.Context, qc,
				fmt.Sprintf("@d.%[1]s:x | join(@text.%[1]s:y, .x.v == .y.v) | .x.v", tc.name),
				recw, loadedBy(libsq.LoadJoinReads, &attached, &copied)))
			_, err = recw.Wait()
			require.NoError(t, err)
			require.Len(t, sink.Recs, 2)
			require.Equal(t, tc.wantAttached, len(attached) == 1, "attached: %v", attached)
		})
	}
}

// TestScratchEngine_values checks that a table from
// driver.ScratchEngine.CreateCopyTable holds the values that the engine says it
// holds, without changing them, and that each is equal to its
// driver.ScratchEngine.Literal.
func TestScratchEngine_values(t *testing.T) {
	engines := []struct {
		engine driver.ScratchEngine
		typ    drivertype.Type
	}{
		{typ: drivertype.SQLite, engine: sqlite3.ScratchEngine{}},
		{typ: drivertype.DuckDB, engine: duckdb.ScratchEngine{}},
	}

	dec := decimal.RequireFromString
	east := time.FixedZone("east", 5*60*60+30*60)
	onlySQLite, onlyDuck := []drivertype.Type{drivertype.DuckDB}, []drivertype.Type{drivertype.SQLite}
	testCases := []struct {
		val any
		// want is what the database returns for val, if that has another form.
		want any
		// wantDuck is the same for DuckDB, if that differs.
		wantDuck any
		// notHeld are the engines that can't hold val.
		notHeld []drivertype.Type
		kind    kind.Kind
		// noLiteral is true if val has no literal that's equal to the column.
		noLiteral bool
	}{
		{kind: kind.Text, val: "it's \"text\""},
		{kind: kind.Text, val: ""},
		{kind: kind.Text, val: `a\nb`},
		{kind: kind.Unknown, val: "001"},
		{kind: kind.Bool, val: true},
		{kind: kind.Bool, val: false},
		{kind: kind.Int, val: int64(math.MaxInt64)},
		{kind: kind.Int, val: int64(-7)},
		{kind: kind.Float, val: 0.1},
		{kind: kind.Float, val: -1.5e300},
		{kind: kind.Float, val: math.Inf(1)},
		{kind: kind.Float, val: math.Inf(-1)},
		{kind: kind.Float, val: math.NaN(), notHeld: onlyDuck},
		{kind: kind.Decimal, val: dec("10.50")},
		{kind: kind.Decimal, val: dec("-0.25")},
		{kind: kind.Decimal, val: dec("9007199254740993")},
		// ClickHouse's driver returns a decimal as text.
		{kind: kind.Decimal, val: "0.123456789", want: dec("0.123456789"), noLiteral: true},
		{
			kind: kind.Decimal, val: dec("0.12345678901234567890123"),
			notHeld: []drivertype.Type{drivertype.SQLite, drivertype.DuckDB},
		},
		{kind: kind.Datetime, val: time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)},
		{kind: kind.Datetime, val: time.Date(2024, 1, 2, 3, 4, 5, 678901000, time.UTC)},
		{kind: kind.Datetime, val: time.Date(2024, 1, 2, 3, 4, 5, 0, east)},
		{
			kind: kind.Datetime, val: time.Date(2024, 1, 2, 3, 4, 5, 678901234, time.UTC),
			notHeld: onlySQLite,
		},
		{
			kind: kind.Datetime, val: time.Date(12024, 1, 2, 3, 4, 5, 0, time.UTC),
			notHeld: onlyDuck,
		},
		{
			kind: kind.Datetime, val: time.Date(294246, 1, 2, 3, 4, 5, 0, time.UTC),
			notHeld: onlyDuck,
		},
		{
			// The year is 294247 in UTC.
			kind: kind.Datetime, val: time.Date(294246, 12, 31, 23, 0, 0, 0, time.FixedZone("west", -5*60*60)),
			notHeld: []drivertype.Type{drivertype.SQLite, drivertype.DuckDB},
		},
		{kind: kind.Date, val: time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)},
		{
			kind: kind.Date, val: time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC),
			notHeld: onlySQLite,
		},
		{kind: kind.Time, val: "10:11:12"},
		{kind: kind.Time, val: "10:11:12.123456"},
		{
			kind: kind.Time, val: "10:11:12.123456789",
			notHeld: onlySQLite,
		},
		{kind: kind.UUID, val: "8f3e9c2a-0000-4000-8000-0000000000ab"},
		{
			kind: kind.UUID, val: "8F3E9C2A-0000-4000-8000-0000000000AB",
			notHeld: onlySQLite,
		},
		// DuckDB has no untyped column, so it holds these as text.
		{kind: kind.Unknown, val: int64(math.MaxInt64), wantDuck: "9223372036854775807"},
		{kind: kind.Unknown, val: 2.5, wantDuck: "2.5"},
		{kind: kind.Unknown, val: true, want: int64(1), wantDuck: "true"},
		{
			kind: kind.Unknown, val: dec("1234567890123456789012345678901234567890"),
			wantDuck: "1234567890123456789012345678901234567890", notHeld: onlyDuck, noLiteral: true,
		},
		{kind: kind.Unknown, val: []byte("ab"), notHeld: onlySQLite},
		{kind: kind.Bytes, val: []byte{0x00, 0xff, 'a', '\''}},
		{kind: kind.Bytes, val: []byte{}},
	}

	for _, e := range engines {
		t.Run(e.typ.String(), func(t *testing.T) {
			typ, engine := e.typ, e.engine
			th := testh.New(t)
			grips := driver.NewGrips(th.Registry(), th.Files(), nil, driver.ScratchEngines{Join: engine})
			t.Cleanup(func() { require.NoError(t, grips.Close()) })
			scratch, err := grips.NewScratch(th.Context, driver.ScratchJoin)
			require.NoError(t, err)
			require.Equal(t, engine, scratch.Engine())
			grip, err := scratch.Open(th.Context)
			require.NoError(t, err)
			require.Equal(t, typ, grip.Source().Type())
			db, err := grip.DB(th.Context)
			require.NoError(t, err)

			for i, tc := range testCases {
				t.Run(fmt.Sprintf("%s/%v", tc.kind, tc.val), func(t *testing.T) {
					for _, notHeld := range tc.notHeld {
						if notHeld == typ {
							require.False(t, engine.Holds(tc.kind, tc.val))
							return
						}
					}
					require.True(t, engine.Holds(tc.kind, tc.val))

					tbl := tablefq.New(fmt.Sprintf("t%d", i))
					w := libsq.NewDBWriter("test", grip, tbl.Table, 1, libsq.NewCopyTableHook(engine, tbl))
					recMeta := record.Meta{
						record.NewFieldMeta(&record.ColumnTypeData{Name: "c", Kind: tc.kind}, "c"),
					}
					ctx, cancel := context.WithCancel(th.Context)
					recCh, _, err := w.Open(ctx, cancel, recMeta)
					require.NoError(t, err)
					recCh <- record.Record{tc.val}
					close(recCh)
					affected, err := w.Wait()
					require.NoError(t, err)
					require.Equal(t, int64(1), affected)

					sink := &testh.RecordSink{}
					recw := output.NewRecordWriterAdapter(th.Context, sink)
					require.NoError(t, libsq.QuerySQL(th.Context, grip, nil, recw, nil, "SELECT c FROM "+tbl.String()))
					_, err = recw.Wait()
					require.NoError(t, err)
					require.Len(t, sink.Recs, 1)
					want := tc.val
					switch {
					case tc.wantDuck != nil && typ == drivertype.DuckDB:
						want = tc.wantDuck
					case tc.want != nil:
						want = tc.want
					}
					requireSameValue(t, want, sink.Recs[0][0])

					if tc.noLiteral {
						return
					}
					lit, ok := engine.Literal(tc.val)
					require.True(t, ok)
					var count int
					query := fmt.Sprintf("SELECT count(*) FROM %s WHERE c = %s", tbl, lit)
					require.NoError(t, db.QueryRowContext(th.Context, query).Scan(&count), query)
					require.Equal(t, 1, count, query)
				})
			}

			_, ok := engine.Literal(struct{}{})
			require.False(t, ok)
		})
	}

	_, ok := sqlite3.ScratchEngine{}.Literal(math.NaN())
	require.False(t, ok, "SQLite would read NaN as a column's name")
}

// requireSameValue checks that got, a value of a record, is the same as want,
// whatever its form. A number or a bool isn't the same as its text.
func requireSameValue(t *testing.T, want, got any) {
	t.Helper()
	switch want := want.(type) {
	case time.Time:
		require.IsType(t, want, got)
		require.True(t, want.Equal(got.(time.Time)), "want %v, got %v", want, got)
	case decimal.Decimal:
		require.IsType(t, want, got)
		require.True(t, want.Equal(got.(decimal.Decimal)), "want %v, got %v", want, got)
	case float64:
		require.InDelta(t, want, got, 0) // NaN is equal to NaN.
	default:
		if tm, ok := got.(time.Time); ok {
			// DuckDB's TIME, which some drivers return as text.
			got = tm.Format("15:04:05.999999999")
		}
		require.Equal(t, want, got)
	}
}
