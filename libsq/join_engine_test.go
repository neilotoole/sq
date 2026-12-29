package libsq_test

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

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
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// attachingEngine is a joinEngine for a DuckDB scratch database. It attaches the
// DuckDB files that the reads' sources have open read-only, and copies the
// other reads. It checks that the joinEngine interface has what an engine that
// attaches needs.
type attachingEngine struct {
	attached, copied []string // The names of the tables.
}

func (e *attachingEngine) open(ctx context.Context, scratch *driver.Scratch, reads []libsq.JoinRead) (
	driver.Grip, error,
) {
	var (
		copies []libsq.JoinRead
		stmts  []string
		dbs    = map[string]string{} // The names of attached databases, by file path.
	)
	for _, read := range reads {
		src, readOnly := read.FromGrip().BackingSource()
		from := read.FromTbl()
		if src.Type() != drivertype.DuckDB || !readOnly || read.IsNative() || from.Catalog != "" {
			copies = append(copies, read)
			e.copied = append(e.copied, read.ToTbl().Table)
			continue
		}

		fpath, err := duckdb.PathFromLocation(src)
		if err != nil {
			return nil, err
		}
		if dbs[fpath] == "" {
			dbs[fpath] = fmt.Sprintf("src_%d", len(dbs))
			stmts = append(stmts, fmt.Sprintf("ATTACH %s AS %s (READ_ONLY)", stringz.SingleQuote(fpath), dbs[fpath]))
		}
		from.Catalog = dbs[fpath]
		if from.Schema == "" {
			from.Schema = "main"
		}
		stmts = append(stmts, fmt.Sprintf("CREATE VIEW %s AS SELECT * FROM %s", read.ToTbl(), from))
		e.attached = append(e.attached, read.ToTbl().Table)
	}

	grip, err := libsq.CopyJoinReads(ctx, scratch, copies)
	if err != nil {
		return nil, err
	}
	db, err := grip.DB(ctx)
	if err != nil {
		return nil, err
	}
	for _, stmt := range stmts {
		if _, err = db.ExecContext(ctx, stmt); err != nil {
			return nil, err
		}
	}
	return grip, nil
}

// TestJoinEngine_attach executes a join of a CSV, a SQLite and a DuckDB source on
// a DuckDB scratch database, with an engine that attaches the DuckDB files. One
// of those is the database that the CSV is ingested into. The results must be
// the same as when every table is copied.
func TestJoinEngine_attach(t *testing.T) {
	const query = sakila.CSVActor + ".data | join(" + sakila.SL3 + ".film_actor, .actor_id)" +
		" | join(" + sakila.Duck + ".film, .film_id) | join(" + sakila.Duck + ".language, .language_id)" +
		" | order_by(.data.actor_id, .film.film_id) | .first_name, .title, .name:lang | .[0:500]"

	testCases := []struct {
		name         string
		wantAttached []string
		wantCopied   []string
		mode         driver.AccessMode
	}{
		{
			name:         "read_only",
			mode:         driver.ModeReadOnly,
			wantAttached: []string{"data", "film", "language"},
			wantCopied:   []string{"film_actor"},
		},
		{
			// DuckDB can't attach a file that's open for writing in the same process.
			// The database that the CSV is ingested into is read-only in any mode.
			name:         "read_write",
			mode:         driver.ModeReadWrite,
			wantAttached: []string{"data"},
			wantCopied:   []string{"film_actor", "film", "language"},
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

			qc := &libsq.QueryContext{
				Collection: th.NewCollection(sakila.CSVActor, sakila.SL3, sakila.Duck),
				Grips:      grips,
				AccessMode: tc.mode,
			}

			exec := func(engine libsq.JoinEngineFunc) *testh.RecordSink {
				sink := &testh.RecordSink{}
				recw := output.NewRecordWriterAdapter(ctx, sink)
				require.NoError(t, libsq.ExecSLQWithJoinEngine(ctx, qc, query, recw, engine))
				_, err := recw.Wait()
				require.NoError(t, err)
				return sink
			}

			want := exec(libsq.CopyJoinReads)
			require.Len(t, want.Recs, 500)

			engine := &attachingEngine{}
			got := exec(engine.open)
			require.Equal(t, tc.wantAttached, engine.attached)
			require.Equal(t, tc.wantCopied, engine.copied)
			require.Equal(t, want.Recs, got.Recs)
			require.Equal(t, want.RecMeta.Kinds(), got.RecMeta.Kinds())

			// The scratch database, which has the files attached, is closed first.
			require.NoError(t, grips.Close())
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
