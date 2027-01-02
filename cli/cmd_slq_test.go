package cli_test

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	goccy "github.com/goccy/go-yaml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/drivers/databricks"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// TestCmdSLQ_Insert_Create tests "sq QUERY --insert=@src.tbl".
func TestCmdSLQ_Insert_Create(t *testing.T) {
	th := testh.New(t)
	originSrc, destSrc := th.Source(sakila.SL3), th.Source(sakila.SL3)
	srcTbl := sakila.TblActor
	if th.IsMonotable(originSrc) {
		srcTbl = source.MonotableName
	}

	destTbl := stringz.UniqSuffix(sakila.TblActor + "_copy")

	tr := testrun.New(th.Context, t, nil).Add(*originSrc)
	if destSrc.Handle != originSrc.Handle {
		tr.Add(*destSrc)
	}

	insertTo := fmt.Sprintf("%s.%s", destSrc.Handle, destTbl)
	cols := stringz.PrefixSlice(sakila.TblActorCols(), ".")
	query := fmt.Sprintf("%s.%s | %s", originSrc.Handle, srcTbl, strings.Join(cols, ", "))

	err := tr.Exec("slq", "--insert="+insertTo, query)
	require.NoError(t, err)

	sink, err := th.QuerySQL(destSrc, nil, "select * from "+destTbl)
	require.NoError(t, err)
	require.Equal(t, sakila.TblActorCount, len(sink.Recs))
}

// TestCmdSLQ_Insert_FlagsNotAppliedToDest verifies that the query command
// applies option flags to the sources that the query reads, but not to the
// --insert destination, unless the query reads it too: the self-insert, and
// a query with no handle when the destination is the active source
// (gh1811). sq sql likewise applies flags only to the source it queries.
func TestCmdSLQ_Insert_FlagsNotAppliedToDest(t *testing.T) {
	ansiMode := databricks.OptAnsiMode
	flagArg := "--" + ansiMode.Flag().Name + "=false"
	active := source.ActiveHandle

	testCases := []struct {
		name string
		// query returns the query, and insertHandle the handle given to
		// --insert, given the origin and dest handles.
		query        func(origin, dest string) string
		insertHandle func(dest string) string
		activeDest   bool
		wantDest     bool
	}{
		{
			name:  "other_dest",
			query: func(origin, _ string) string { return origin + ".actor | .[0:1]" },
		},
		{
			name:         "other_dest_insert_active_alias",
			query:        func(origin, _ string) string { return origin + ".actor | .[0:1]" },
			insertHandle: func(string) string { return active },
			activeDest:   true,
		},
		{
			name:     "self_insert",
			query:    func(_, dest string) string { return dest + ".actor | .[0:1]" },
			wantDest: true,
		},
		{
			name:       "self_insert_query_active_alias",
			query:      func(_, _ string) string { return active + ".actor | .[0:1]" },
			activeDest: true,
			wantDest:   true,
		},
		{
			name:       "active_dest",
			query:      func(_, _ string) string { return ".actor | .[0:1]" },
			activeDest: true,
			wantDest:   true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t)
			origin, dest := th.Source(sakila.SL3), th.Source(sakila.Duck)
			destTbl := stringz.UniqSuffix("copy")
			insertHandle := dest.Handle
			if tc.insertHandle != nil {
				insertHandle = tc.insertHandle(dest.Handle)
			}

			tr := testrun.New(th.Context, t, nil).Add(*origin, *dest).Hush()
			activeHandle := origin.Handle
			if tc.activeDest {
				activeHandle = dest.Handle
			}
			_, err := tr.Run.Config.Collection.SetActive(activeHandle, false)
			require.NoError(t, err)

			require.NoError(t, tr.Exec("slq", flagArg, "--insert="+insertHandle+"."+destTbl,
				tc.query(origin.Handle, dest.Handle)))

			sink, err := th.QuerySQL(dest, nil, "select * from "+destTbl)
			require.NoError(t, err)
			require.Len(t, sink.Recs, 1)

			gotDest, err := tr.Run.Config.Collection.Get(dest.Handle)
			require.NoError(t, err)
			require.Equal(t, tc.wantDest, ansiMode.IsSet(gotDest.Options), "dest has the flag")

			if !tc.wantDest {
				// The query reads the origin.
				gotOrigin, err := tr.Run.Config.Collection.Get(origin.Handle)
				require.NoError(t, err)
				require.True(t, ansiMode.IsSet(gotOrigin.Options), "origin has the flag")
			}
		})
	}
}

// TestCmdSLQ_Insert_MultipleSchemas is an end-to-end regression test for
// https://github.com/neilotoole/sq/issues/484. Inserting into a table that
// also exists in another schema of the destination must succeed. Before the
// fix, the MySQL/Postgres TableExists check counted the table name across all
// schemas, so the create-if-not-exists hook (libsq.DBWriterCreateTableIfNotExistsHook)
// misjudged existence: with the name present in two schemas it reported the
// table as missing and tried to CREATE the already-existing table, failing
// with "table already exists" — exactly the symptom reported in #484.
//
// This drives the full --insert path (the hook -> TableExists -> CreateTable),
// which the unit test TestDriver_TableExists_MultipleSchemas does not exercise.
// Only MySQL and Postgres were affected, so only those are tested here, MySQL
// on both MySQL and MariaDB.
func TestCmdSLQ_Insert_MultipleSchemas(t *testing.T) {
	for _, dest := range []string{sakila.Pg, sakila.My, sakila.Maria} {
		t.Run(dest, func(t *testing.T) {
			th, destSrc, drvr, _, db := testh.NewWith(t, dest)
			ctx := th.Context

			conn, err := db.Conn(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, conn.Close()) })

			// destTbl is an empty actor copy in the current schema; it stands in
			// for the user's pre-existing destination table. th.CopyTable
			// registers its own cleanup.
			destTbl := th.CopyTable(true, destSrc, tablefq.New(sakila.TblActor), tablefq.T{}, false)

			// Create a same-named table in another schema to trigger #484: the
			// name now exists in two schemas at once.
			otherSchema := "test_schema_" + stringz.Uniq8()
			require.NoError(t, drvr.CreateSchema(ctx, conn, otherSchema))
			t.Cleanup(func() { assert.NoError(t, drvr.DropSchema(ctx, conn, otherSchema)) })
			_, err = drvr.CopyTable(ctx, conn, tablefq.New(sakila.TblActor),
				tablefq.T{Schema: otherSchema, Table: destTbl}, false)
			require.NoError(t, err)

			// Insert actor rows into the current-schema table. Before the fix
			// this failed with "table already exists" because TableExists saw
			// the name in both schemas and the hook tried to re-CREATE it.
			tr := testrun.New(ctx, t, nil).Add(*destSrc)
			insertTo := fmt.Sprintf("%s.%s", destSrc.Handle, destTbl)
			cols := stringz.PrefixSlice(sakila.TblActorCols(), ".")
			query := fmt.Sprintf("%s.%s | %s", destSrc.Handle, sakila.TblActor, strings.Join(cols, ", "))

			err = tr.Exec("slq", "--insert="+insertTo, query)
			require.NoError(t, err)

			sink, err := th.QuerySQL(destSrc, nil, "select * from "+destTbl)
			require.NoError(t, err)
			require.Equal(t, sakila.TblActorCount, len(sink.Recs))
		})
	}
}

// TestCmdSLQ_Insert tests the "sq slq QUERY --insert=@dest.tbl" functionality,
// which executes an SLQ query against one source and inserts the results into
// a table in another (or the same) source. This is similar to TestCmdSQL_Insert
// but uses SLQ (sq's query language) instead of raw SQL.
//
// The test performs the following for each origin/destination database combination:
//  1. Creates an empty copy of the actor table in the destination database
//  2. Executes an SLQ query against the origin database's actor table
//  3. Uses --insert to pipe results directly into the destination table
//  4. Verifies all 200 actor rows were successfully transferred
//
// This exercises:
//   - Cross-database querying via SLQ and insertion (e.g., SQLite → PostgreSQL)
//   - Same-database query-to-insert (e.g., PostgreSQL → PostgreSQL)
//   - The batch insert mechanism for efficiently transferring multiple rows
//   - SLQ query parsing and execution across different database backends
//   - The CLI's ability to manage multiple source connections simultaneously
//
// The test matrix pairs each engine with an embedded source (SQLite/DuckDB) as
// both origin and destination, plus same-source self-inserts. External x external
// cross pairs are excluded via sakila.CrossSourceDests because they don't scale
// (multiple external containers live at once, O(N^2) in the number of engines)
// and can't run under the per-engine CI model; see gh #964. The origin==dest
// cells are self-inserts; the @sakila_duck/@sakila_duck cell is the regression
// guard for the DuckDB self-insert path (handle+mode cache +
// QueryContext.WriteHandle, gh #779): without it, the source would open
// read-only while the destination holds the file read-write, which DuckDB
// rejects.
func TestCmdSLQ_Insert(t *testing.T) {
	for _, origin := range sakila.SQLAll() {
		t.Run("origin_"+origin, func(t *testing.T) {
			for _, dest := range sakila.CrossSourceDests(origin) {
				t.Run("dest_"+dest, func(t *testing.T) {
					t.Parallel()

					th := testh.New(t)
					originSrc, destSrc := th.Source(origin), th.Source(dest)
					srcTbl := sakila.TblActor
					if th.IsMonotable(originSrc) {
						srcTbl = source.MonotableName
					}

					// To avoid dirtying the destination table, we make a copy
					// of it (without data).
					tblName := th.CopyTable(
						true,
						destSrc,
						tablefq.New(sakila.TblActor),
						tablefq.T{},
						false,
					)

					tr := testrun.New(th.Context, t, nil).Add(*originSrc)
					if destSrc.Handle != originSrc.Handle {
						tr.Add(*destSrc)
					}

					insertTo := fmt.Sprintf("%s.%s", destSrc.Handle, tblName)
					cols := stringz.PrefixSlice(sakila.TblActorCols(), ".")
					query := fmt.Sprintf("%s.%s | %s", originSrc.Handle, srcTbl, strings.Join(cols, ", "))

					err := tr.Exec("slq", "--insert="+insertTo, query)
					require.NoError(t, err)

					sink, err := th.QuerySQL(destSrc, nil, "select * from "+tblName)
					require.NoError(t, err)
					require.Equal(t, sakila.TblActorCount, len(sink.Recs))
				})
			}
		})
	}
}

func TestCmdSLQ_CSV(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.CSVActor)
	tr := testrun.New(th.Context, t, nil).Add(*src)
	err := tr.Exec("slq", "--header=false", "--csv", src.Handle+".data")
	require.NoError(t, err)

	recs := tr.BindCSV()
	require.Equal(t, sakila.TblActorCount, len(recs))
}

// TestCmdSLQ_OutputFlag verifies that flag --output=<file> works.
func TestCmdSLQ_OutputFlag(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.SL3)
	tr := testrun.New(th.Context, t, nil).Add(*src)
	outputFile := filepath.Join(tu.TempDir(t), "out.csv")

	err := tr.Exec("slq",
		"--header=false", "--csv", fmt.Sprintf("%s.%s", src.Handle, sakila.TblActor),
		"--output", outputFile)
	require.NoError(t, err)

	got, err := os.ReadFile(outputFile)
	require.NoError(t, err)
	recs, err := csv.NewReader(bytes.NewReader(got)).ReadAll()
	require.NoError(t, err)
	require.Equal(t, sakila.TblActorCount, len(recs))
}

func TestCmdSLQ_Join_cross_source(t *testing.T) {
	const queryTpl = `%s.customer | join(%s.address, .address_id) | where(.customer_id == %d) | .[0] | .customer_id, .email, .city_id` //nolint:lll
	handles := sakila.SQLAll()

	// Attempt to join every SQL test source against every SQL test source.
	for _, h1 := range handles {
		t.Run("origin_"+h1, func(t *testing.T) {
			for _, h2 := range handles {
				t.Run("dest_"+h2, func(t *testing.T) {
					t.Parallel()

					th := testh.New(t)
					src1, src2 := th.Source(h1), th.Source(h2)

					tr := testrun.New(th.Context, t, nil).Add(*src1)
					if src2.Handle != src1.Handle {
						tr.Add(*src2)
					}

					query := fmt.Sprintf(queryTpl, src1.Handle, src2.Handle, sakila.MillerCustID)

					err := tr.Exec("slq", "--header=false", "--csv", query)
					require.NoError(t, err)

					recs := tr.BindCSV()
					require.Equal(t, 1, len(recs), "should only be one matching record")
					require.Equal(t, 3, len(recs[0]), "should have three fields")
					require.Equal(t, strconv.Itoa(sakila.MillerCustID), recs[0][0])
					require.Equal(t, sakila.MillerEmail, recs[0][1])
					require.Equal(t, strconv.Itoa(sakila.MillerCityID), recs[0][2])
				})
			}
		})
	}
}

// TestCmdSLQ_ActiveSrcHandle verifies that source.ActiveHandle is
// interpreted as the active src in a SLQ query.
func TestCmdSLQ_ActiveSrcHandle(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	// 1. Verify that the query works as expected using the actual src handle
	tr := testrun.New(th.Context, t, nil).Add(*src).Hush()

	require.Equal(t, src.Handle, tr.Run.Config.Collection.Active().Handle)
	err := tr.Exec("slq", "--header=false", "--csv", "@sakila_sl3.actor")
	require.NoError(t, err)
	recs := tr.BindCSV()
	require.Equal(t, sakila.TblActorCount, len(recs))

	// 2. Verify that it works using source.ActiveHandle as the src handle
	tr = testrun.New(th.Context, t, nil).Add(*src).Hush()
	require.Equal(t, src.Handle, tr.Run.Config.Collection.Active().Handle)
	err = tr.Exec("slq", "--header=false", "--csv", source.ActiveHandle+".actor")
	require.NoError(t, err)
	recs = tr.BindCSV()
	require.Equal(t, sakila.TblActorCount, len(recs))
}

// TestCmdSLQ_EmptyQueryArgs verifies that empty or whitespace-only query
// args return an error instead of panicking, and that an empty arg ahead
// of a real query is ignored. See:
// https://github.com/neilotoole/sq/issues/1544
func TestCmdSLQ_EmptyQueryArgs(t *testing.T) {
	t.Parallel()

	emptyArgs := map[string][]string{
		"empty":            {""},
		"whitespace":       {"   "},
		"tab_newline":      {"\t\n"},
		"two_empty":        {"", ""},
		"empty_whitespace": {"", "  "},
		"comment":          {"# a note"},
		"comments":         {"# a note\n  # another\r\n"},
		"empty_comment":    {"", "#"},
	}

	for name, args := range emptyArgs {
		for _, renderSQL := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/render-sql=%v", name, renderSQL), func(t *testing.T) {
				t.Parallel()

				cmdArgs := []string{"slq"}
				if renderSQL {
					cmdArgs = append(cmdArgs, "--render-sql")
				}
				cmdArgs = append(cmdArgs, args...)

				tr := testrun.New(context.Background(), t, nil).Hush()
				err := tr.Exec(cmdArgs...)
				require.Error(t, err)
				require.Contains(t, err.Error(), "query string is empty")
			})
		}
	}

	t.Run("leading_empty_arg_bad_handle", func(t *testing.T) {
		t.Parallel()

		tr := testrun.New(context.Background(), t, nil).Hush()
		err := tr.Exec("slq", "", "@not_a_handle.actor")
		require.Error(t, err)
		require.Contains(t, err.Error(), "@not_a_handle")
	})

	// An empty or whitespace-only arg between the pieces of a quoted
	// literal still contributes its separating space to the query.
	for name, mid := range map[string]string{"empty": "", "whitespace": "   "} {
		t.Run("literal_spans_"+name+"_arg", func(t *testing.T) {
			t.Parallel()

			tr := testrun.New(context.Background(), t, nil).Hush()
			require.NoError(t, tr.Exec("slq", "--json", `"a`, mid, `b"`))
			require.Contains(t, tr.OutString(), `"a  b"`)
		})
	}

	t.Run("leading_empty_arg", func(t *testing.T) {
		t.Parallel()

		th := testh.New(t)
		src := th.Source(sakila.Duck)

		tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
		err := tr.Exec("slq", "--header=false", "--csv", "", "  ", src.Handle+".actor")
		require.NoError(t, err)
		require.Equal(t, sakila.TblActorCount, len(tr.BindCSV()))
	})
}

// TestCmdSLQ_HandleThenWhitespace verifies that a query starting with a
// bare handle followed by a newline or tab, rather than a space, passes
// the handle check. Previously the check split on spaces only, so it
// looked up a handle such as "@src\n|" and failed with "unknown source".
func TestCmdSLQ_HandleThenWhitespace(t *testing.T) {
	t.Parallel()

	for name, sep := range map[string]string{"newline": "\n", "tab": "\t", "crlf": "\r\n"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(sakila.Duck)

			tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
			err := tr.Exec("slq", "--header=false", "--csv", src.Handle+sep+"| .actor")
			require.NoError(t, err)
			require.Equal(t, sakila.TblActorCount, len(tr.BindCSV()))
		})
	}
}

// TestCmdSLQ_CommentEndsAtArg verifies that a `#` comment ends at the end
// of its query arg. sq joins the args into one line, and a comment runs to
// the end of the line, so the comment would otherwise hide the args after
// it, such as a where clause. See:
// https://github.com/neilotoole/sq/issues/1565
func TestCmdSLQ_CommentEndsAtArg(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		args     []string
		wantRows int
	}{
		"filter_after_comment":         {args: []string{".actor # note", "| where(.actor_id < 0)"}, wantRows: 0},
		"filter_after_second_line":     {args: []string{".actor\n# note", "| where(.actor_id < 0)"}, wantRows: 0},
		"filter_after_comment_empty":   {args: []string{".actor # note", "", "| where(.actor_id < 0)"}, wantRows: 0},
		"comment_then_filter_then_end": {args: []string{".actor", "# note", "| where(.actor_id < 0)"}, wantRows: 0},
		"trailing_comment_arg":         {args: []string{".actor", "# note"}, wantRows: sakila.TblActorCount},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(sakila.Duck)

			args := append([]string{"slq", "--header=false", "--csv"}, tc.args...)
			args[3] = src.Handle + args[3]
			tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
			require.NoError(t, tr.Exec(args...))
			require.Equal(t, tc.wantRows, len(tr.BindCSV()))
		})
	}

	t.Run("comment_arg_then_query", func(t *testing.T) {
		t.Parallel()

		th := testh.New(t)
		src := th.Source(sakila.Duck)

		tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
		require.NoError(t, tr.Exec("slq", "--header=false", "--csv", "# note", src.Handle+".actor"))
		require.Equal(t, sakila.TblActorCount, len(tr.BindCSV()))
	})

	t.Run("hash_in_literal_spanning_args", func(t *testing.T) {
		t.Parallel()

		// The '#' is inside a string literal, not a comment, so the args
		// are still joined with a space.
		tr := testrun.New(context.Background(), t, nil).Hush()
		require.NoError(t, tr.Exec("slq", "--json", `"a #`, `b"`))
		require.Contains(t, tr.OutString(), `"a # b"`)
	})
}

// TestCmdSLQ_FlagArgValueIsCommandName verifies that a query runs when the
// value of "--arg NAME VALUE", which comes before the query, is the name of a
// command, such as "ls". See https://github.com/neilotoole/sq/issues/1834.
func TestCmdSLQ_FlagArgValueIsCommandName(t *testing.T) {
	t.Parallel()

	for _, val := range []string{"ls", "completion"} {
		t.Run(val, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(sakila.SL3)
			tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
			require.NoError(t, tr.Exec("--"+flag.Arg, "name", val, "--json",
				src.Handle+".actor | where(.first_name == $name) | .first_name"))
			require.Equal(t, "[]", strings.TrimSpace(tr.OutString()))
		})
	}

	// Only the query command accepts --arg, so --arg before inspect
	// makes the args a query, which here fails to parse. The error must not
	// report the --arg value as an unknown command.
	t.Run("before_cmd", func(t *testing.T) {
		t.Parallel()

		th := testh.New(t)
		src := th.Source(sakila.SL3)
		tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
		err := tr.Exec("--"+flag.Arg, "name", "PENELOPE", "inspect", src.Handle)
		require.Error(t, err)
		require.NotContains(t, err.Error(), "unknown command")
		require.Contains(t, err.Error(), "unexpected 'inspect'")
	})
}

func TestCmdSLQ_FlagArgForms(t *testing.T) {
	t.Parallel()

	const query = ".actor | where(.first_name == $first && .last_name == $last) | .actor_id"
	for cmd, prefix := range map[string][]string{"sq": nil, "sq_slq": {"slq"}} {
		for name, args := range map[string][]string{
			"space_before":  {"--arg", "first", "PENELOPE", "--arg", "last", "GUINESS", query},
			"space_after":   {query, "--arg", "first", "PENELOPE", "--arg", "last", "GUINESS"},
			"colon_before":  {"--arg", "first:PENELOPE", "--arg", "last:GUINESS", query},
			"colon_after":   {query, "--arg", "first:PENELOPE", "--arg", "last:GUINESS"},
			"equals_before": {"--arg=first:PENELOPE", "--arg=last:GUINESS", query},
			"equals_after":  {query, "--arg=first:PENELOPE", "--arg=last:GUINESS"},
			"mixed":         {"--arg", "first:PENELOPE", query, "--arg", "last", "GUINESS"},
		} {
			t.Run(cmd+"/"+name, func(t *testing.T) {
				t.Parallel()

				th := testh.New(t)
				tr := testrun.New(th.Context, t, nil).Add(*th.Source(sakila.SL3)).Hush()
				argv := slices.Concat(prefix, []string{"--csv", "--no-header"}, args)
				require.NoError(t, tr.Exec(argv...))
				require.Equal(t, [][]string{{"1"}}, tr.BindCSV())
			})
		}

		t.Run(cmd+"/missing_value", func(t *testing.T) {
			t.Parallel()
			tr := testrun.New(context.Background(), t, nil).Hush()
			argv := slices.Concat(prefix, []string{query, "--arg", "first"})
			require.ErrorContains(t, tr.Exec(argv...), "--arg key value")
		})
	}

	for name, binding := range map[string][]string{
		"space_before_slq":  {"--arg", "name", "T:OM"},
		"colon_before_slq":  {"--arg", "name:T:OM"},
		"equals_before_slq": {"--arg=name:T:OM"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tr := testrun.New(context.Background(), t, nil).Hush()
			args := slices.Concat(binding, []string{"slq", "--csv", "--no-header", "$name"})
			require.NoError(t, tr.Exec(args...))
			require.Equal(t, [][]string{{"T:OM"}}, tr.BindCSV())
		})
	}
}

func TestCmdSLQ_ArgJSON(t *testing.T) {
	t.Parallel()

	const query = ".actor | where(.actor_id + $n == 39) | .actor_id"
	for name, args := range map[string][]string{
		"space_before":     {"--argjson", "n", "1", query},
		"space_after":      {query, "--argjson", "n", "1"},
		"space_before_slq": {"--argjson", "n", "1", "slq", query},
		"slq_space_before": {"slq", "--argjson", "n", "1", query},
		"colon_before":     {"--argjson", "n:1", query},
		"colon_after":      {query, "--argjson", "n:1"},
		"equals_before":    {"--argjson=n:1", query},
		"equals_after":     {query, "--argjson=n:1"},
		"whitespace":       {"--argjson", "n", " 1\n", query},
		"with_arg":         {"--arg", "x", "a", "--argjson", "n", "1", "--arg", "y", "b", query},
		// The first value wins, in command-line order.
		"argjson_then_arg":     {"--argjson", "n", "1", "--arg", "n", "2", query},
		"argjson_then_argjson": {"--argjson", "n", "1", "--argjson", "n", "2", query},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			tr := testrun.New(th.Context, t, nil).Add(*th.Source(sakila.SL3)).Hush()
			require.NoError(t, tr.Exec(append(args, "--csv", "--no-header")...))
			require.Equal(t, [][]string{{"38"}}, tr.BindCSV())
		})
	}

	t.Run("arg_then_argjson", func(t *testing.T) {
		t.Parallel()

		tr := testrun.New(t.Context(), t, nil).Hush()
		require.NoError(t, tr.Exec("--arg", "n", "a", "--argjson", "n", "1", "--csv", "--no-header", "$n"))
		require.Equal(t, [][]string{{"a"}}, tr.BindCSV())
	})
}

func TestCmdSLQ_ArgJSON_types(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.SL3)
	tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
	require.NoError(t, tr.Exec("--render-sql", "--json",
		"--argjson", "i", "12345678901234567890",
		"--argjson", "d", "-1.50",
		"--argjson", "b", "true",
		"--argjson", "z", "null",
		"--argjson", "s", `"O'B\u00e9:\"x\""`,
		"$i:i, $d:d, $b:b, $z:z, $s:s"))

	var got output.SQLPayload
	dec := json.NewDecoder(tr.Out)
	dec.UseNumber()
	require.NoError(t, dec.Decode(&got))
	const wantSQL = `SELECT 12345678901234567890 AS "i", -1.50 AS "d", true AS "b", NULL AS "z", 'O''Bé:"x"' AS "s"`
	require.Equal(t, wantSQL, got.SQL)
	require.Equal(t, map[string]any{
		"i": json.Number("12345678901234567890"), "d": json.Number("-1.50"), "b": true, "z": nil, "s": `O'Bé:"x"`,
	}, got.Args)
}

func TestCmdSLQ_ArgJSON_invalid(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ value, wantErr string }{
		{"canary", "not valid JSON"},
		{"", "not valid JSON"},
		{" ", "not valid JSON"},
		{"nan", "not valid JSON"},
		{"01", "not valid JSON"},
		{"+1", "not valid JSON"},
		{"1 2", "not valid JSON"},
		{"1; canary", "not valid JSON"},
		{"'canary'", "not valid JSON"},
		{"\"canary\xff\"", "not valid JSON"},
		{`["canary"]`, "a JSON array isn't supported"},
		{`{"canary":1}`, "a JSON object isn't supported"},
	} {
		// The value is invalid even if the query doesn't use it, or an earlier
		// flag sets the variable. It's reported before the unknown source.
		for _, args := range [][]string{
			{"--argjson", "n", tc.value, "--src", "@nope", "$n"},
			{"--argjson", "n", tc.value, "--src", "@nope", "1"},
			{"--arg", "n", "a", "--argjson", "n", tc.value, "--src", "@nope", "$n"},
		} {
			tr := testrun.New(t.Context(), t, nil).Hush()
			err := tr.Exec(args...)
			require.EqualError(t, err, "invalid --argjson value for $n: "+tc.wantErr, "%q", args)
			require.NotContains(t, tr.ErrOut.String(), "canary")
		}
	}

	// The name is missing, so the value is where it should be.
	for _, value := range []string{`"canary:x"`, `{"canary":1}`} {
		for _, args := range [][]string{{"--argjson", value, "1"}, {"--argjson=" + value, "1"}} {
			tr := testrun.New(t.Context(), t, nil).Hush()
			require.EqualError(t, tr.Exec(args...), "invalid --argjson key", "%q", args)
			require.NotContains(t, tr.ErrOut.String(), "canary")
		}
	}

	tr := testrun.New(t.Context(), t, nil).Hush()
	require.ErrorContains(t, tr.Exec(".actor", "--argjson", "n"), "--argjson key value")
	tr = testrun.New(t.Context(), t, nil).Hush()
	require.ErrorContains(t, tr.Exec("--argjson", "bad.key", "1", ".actor"), "invalid --argjson key: bad.key")
	tr = testrun.New(t.Context(), t, nil).Hush()
	require.ErrorContains(t, tr.Exec("--argjson", "n", "1"), "maybe check flag --argjson usage")
}

func TestCmdSLQ_StringLiteralAndArg(t *testing.T) {
	t.Parallel()

	for _, handle := range sakila.SQLAll() {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle)
			const name = `O'Neil's "notes"`
			const path = `\\server\books\café\`
			const mixed = `C:\books\'Summer Notes'`
			query := src.Handle + `.actor | .[0] | ` +
				stringz.EncodeStringLiteral(name) + `:literal_name, ` +
				stringz.EncodeStringLiteral(path) + `:literal_path, ` +
				stringz.EncodeStringLiteral(mixed) + `:literal_mixed, ` +
				`$name:arg_name, $path:arg_path, $mixed:arg_mixed`
			tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
			require.NoError(t, tr.Exec("--csv", "--no-header", "--arg", "name", name,
				"--arg", "path", path, "--arg", "mixed", mixed, query))
			require.Equal(t, [][]string{{name, path, mixed, name, path, mixed}}, tr.BindCSV())
		})
	}
}

func TestCmdSLQ_StringComparison(t *testing.T) {
	for _, handle := range []string{sakila.My, sakila.Maria, sakila.CH} {
		t.Run(handle, func(t *testing.T) {
			th, src, drvr, _, db := testh.NewWith(t, handle)
			ctx := th.Context
			// Keep the temporary fixture and all comparisons on the same session.
			conn, err := db.Conn(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, conn.Close()) })

			tbl := stringz.UniqSuffix("test_slq_string")
			const path = `C:\Books\'Café Notes'`
			const other = `C:\Books\Other`
			value := path
			ddl := "CREATE TEMPORARY TABLE " + tbl + " (path String) ENGINE = Memory"
			args := []any{path, other}
			filter := ""
			if src.Type() == drivertype.MySQL {
				ddl = "CREATE TEMPORARY TABLE " + tbl + " (" +
					"path VARCHAR(100) CHARACTER SET utf8mb4 COLLATE utf8mb4_general_ci, " +
					"path_bin VARCHAR(100) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin) ENGINE = MEMORY"
				value = strings.ToLower(path)
				args = []any{path, path, other, other}
				// The differently cased value must obey each column's collation.
				filter = ` && .path_bin != $path`
			}
			_, err = conn.ExecContext(ctx, ddl)
			require.NoError(t, err)
			placeholders := drvr.Dialect().Placeholders(len(args)/2, 2)
			_, err = conn.ExecContext(ctx, "INSERT INTO "+tbl+" VALUES "+placeholders, args...)
			require.NoError(t, err)

			query := src.Handle + "." + tbl + ` | where(.path == ` +
				stringz.EncodeStringLiteral(value) + ` && .path == $path` + filter + `) | .path`
			tr := testrun.New(ctx, t, nil).Add(*src).Hush()
			require.NoError(t, tr.Exec("--render-sql", "--json", "--arg", "path", value, query))
			var rendered output.SQLPayload
			tr.Bind(&rendered)

			check := func(t *testing.T) {
				t.Helper()
				rows, err := conn.QueryContext(ctx, rendered.SQL)
				require.NoError(t, err)
				paths, err := sqlz.RowsScanColumn[string](ctx, rows)
				require.NoError(t, err)
				require.Equal(t, []string{path}, paths)
			}
			if src.Type() != drivertype.MySQL {
				check(t)
				return
			}

			literalQuery := src.Handle + "." + tbl + ` | .[0] | ("C:\\Books" == $path):same`
			require.NoError(t, tr.Reset().Exec("--render-sql", "--json", "--arg", "path", `c:\books`, literalQuery))
			var literalComparison output.SQLPayload
			tr.Bind(&literalComparison)

			for _, mode := range []struct{ name, value string }{
				{"backslash_escapes", ""},
				{"no_backslash_escapes", "NO_BACKSLASH_ESCAPES"},
			} {
				t.Run(mode.name, func(t *testing.T) {
					_, err := conn.ExecContext(ctx, "SET SESSION sql_mode = ?", mode.value)
					require.NoError(t, err)
					for _, collation := range []string{"utf8mb4_bin", "utf8mb4_unicode_ci"} {
						t.Run(collation, func(t *testing.T) {
							_, err := conn.ExecContext(ctx, "SET SESSION collation_connection = ?", collation)
							require.NoError(t, err)
							var sqlMode, connCollation string
							require.NoError(t, conn.QueryRowContext(ctx,
								"SELECT @@SESSION.sql_mode, @@SESSION.collation_connection").Scan(&sqlMode, &connCollation))
							require.Equal(t, mode.value, sqlMode)
							require.Equal(t, collation, connCollation)

							var same bool
							require.NoError(t, conn.QueryRowContext(ctx, literalComparison.SQL).Scan(&same))
							require.Equal(t, collation == "utf8mb4_unicode_ci", same)
							check(t)
						})
					}
				})
			}
		})
	}
}

func TestCmdSLQ_StringLiteralAndArg_MariaDBEmptyStringIsNull(t *testing.T) {
	th, src, _, _, db := testh.NewWith(t, sakila.Maria)
	if !th.DBSemverAtLeast(sakila.Maria, "v10.3.3") {
		t.Skip("EMPTY_STRING_IS_NULL requires MariaDB 10.3.3 or later")
	}
	ctx := th.Context
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close()) })
	_, err = conn.ExecContext(ctx, "SET SESSION sql_mode = 'EMPTY_STRING_IS_NULL,NO_BACKSLASH_ESCAPES'")
	require.NoError(t, err)
	var emptyIsNull bool
	require.NoError(t, conn.QueryRowContext(ctx, "SELECT '' IS NULL").Scan(&emptyIsNull))
	require.True(t, emptyIsNull)

	const path = `\\server\books\\`
	query := src.Handle + `.actor | .[0] | ` + stringz.EncodeStringLiteral(path) + `:literal_path, $path:arg_path`
	tr := testrun.New(ctx, t, nil).Add(*src).Hush()
	require.NoError(t, tr.Exec("--render-sql", "--json", "--arg", "path", path, query))
	var rendered output.SQLPayload
	tr.Bind(&rendered)
	var got [2]string
	require.NoError(t, conn.QueryRowContext(ctx, rendered.SQL).Scan(&got[0], &got[1]))
	require.Equal(t, [2]string{path, path}, got)
}

func TestCmdSLQ_JSONValueBackslash(t *testing.T) {
	for _, handle := range []string{sakila.My, sakila.Maria} {
		t.Run(handle, func(t *testing.T) {
			th, src, _, _, db := testh.NewWith(t, handle)
			ctx := th.Context
			conn, err := db.Conn(ctx)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, conn.Close()) })

			var probe string
			if err := conn.QueryRowContext(ctx, `SELECT JSON_VALUE('{"a":1}', '$.a')`).Scan(&probe); err != nil {
				t.Skip("JSON_VALUE is not available on this server")
			}

			const escapedPath = `$."\u0042ooks"`
			const plainPath = `$."Books"`
			doc := `_json_object("Books", 1)`
			literalQuery := src.Handle + `.actor | .[0] | _json_value(` + doc + `, ` +
				stringz.EncodeStringLiteral(escapedPath) + `):v`
			plainQuery := src.Handle + `.actor | .[0] | _json_value(` + doc + `, ` +
				stringz.EncodeStringLiteral(plainPath) + `):v`
			argQuery := src.Handle + `.actor | .[0] | _json_value(` + doc + `, $path):v`
			nullQuery := src.Handle + `.actor | .[0] | _json_value(` +
				stringz.EncodeStringLiteral(`{"Books": null}`) + `, ` +
				stringz.EncodeStringLiteral(escapedPath) + `):v`
			missingQuery := src.Handle + `.actor | .[0] | _json_value(` + doc + `, ` +
				stringz.EncodeStringLiteral(`$."\u004dissing"`) + `):v`
			wildcardQuery := src.Handle + `.actor | .[0] | _json_value(` +
				stringz.EncodeStringLiteral(`["a"]`) + `, ` +
				stringz.EncodeStringLiteral(`$[*]`) + `):v`

			execCSV := func(t *testing.T, args ...string) [][]string {
				t.Helper()
				tr := testrun.New(ctx, t, nil).Add(*src).Hush()
				require.NoError(t, tr.Exec(append([]string{"--csv", "--no-header"}, args...)...))
				return tr.BindCSV()
			}

			require.Equal(t, [][]string{{"1"}}, execCSV(t, plainQuery))
			require.Equal(t, [][]string{{"1"}}, execCSV(t, literalQuery))
			require.Equal(t, [][]string{{"1"}}, execCSV(t, "--arg", "path", escapedPath, argQuery))
			if handle == sakila.Maria {
				// MariaDB JSON_VALUE returns NULL when a wildcard path does not
				// select a scalar, so BindCSV is empty. MySQL 9 returns "a".
				require.Empty(t, execCSV(t, wildcardQuery))
			} else {
				require.Equal(t, [][]string{{"a"}}, execCSV(t, wildcardQuery))
			}

			trJSON := testrun.New(ctx, t, nil).Add(*src).Hush()
			require.NoError(t, trJSON.Exec("--json", nullQuery))
			require.Equal(t, []map[string]any{{"v": nil}}, trJSON.BindSliceMap())
			require.NoError(t, trJSON.Reset().Exec("--json", missingQuery))
			require.Equal(t, []map[string]any{{"v": nil}}, trJSON.BindSliceMap())

			trSQL := testrun.New(ctx, t, nil).Add(*src).Hush()
			require.NoError(t, trSQL.Exec("--render-sql", "--json", "--arg", "path", escapedPath, argQuery))
			var rendered output.SQLPayload
			trSQL.Bind(&rendered)
			if handle == sakila.Maria {
				require.Contains(t, rendered.SQL, "json_value")
				require.Contains(t, rendered.SQL, "CONCAT_WS")
				require.NotContains(t, rendered.SQL, "json_extract")
			} else {
				require.Contains(t, rendered.SQL, "json_extract")
				require.Contains(t, rendered.SQL, "CONCAT_WS")
			}

			for _, mode := range []struct{ name, value string }{
				{"backslash_escapes", ""},
				{"no_backslash_escapes", "NO_BACKSLASH_ESCAPES"},
			} {
				t.Run(mode.name, func(t *testing.T) {
					_, err := conn.ExecContext(ctx, "SET SESSION sql_mode = ?", mode.value)
					require.NoError(t, err)

					var got string
					require.NoError(t, conn.QueryRowContext(ctx, rendered.SQL).Scan(&got))
					require.Equal(t, "1", got)
				})
			}
		})
	}
}

func TestCmdSLQ_FlagArgAfterDoubleDash(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"--json"}, {"slq", "--json"}} {
		tr := testrun.New(context.Background(), t, nil).Hush()
		require.NoError(t, tr.Exec(append(args, "--", `"a`, "--arg", `b"`)...))
		require.Contains(t, tr.OutString(), `"a --arg b"`)
	}
}

func TestCmdSLQ_PreprocessFlagArgVars(t *testing.T) {
	testCases := []struct {
		name    string
		in      []string
		want    []string
		wantErr bool
	}{
		{
			name: "empty",
			in:   []string{},
			want: []string{},
		},
		{
			name: "no flags",
			in:   []string{".actor"},
			want: []string{".actor"},
		},
		{
			name: "non-arg flag",
			in:   []string{"--json", ".actor"},
			want: []string{"--json", ".actor"},
		},
		{
			name: "non-arg flag with value",
			in:   []string{"--json", "true", ".actor"},
			want: []string{"--json", "true", ".actor"},
		},
		{
			name: "arg as output file",
			in:   []string{"-o", "--arg", "--arg", "name", "TOM", ".actor"},
			want: []string{"-o", "--arg", "--arg", "name:TOM", ".actor"},
		},
		{
			name: "double dash as flag value",
			in:   []string{"--output", "--", "--arg", "name", "TOM", ".actor"},
			want: []string{"--output", "--", "--arg", "name:TOM", ".actor"},
		},
		{
			name: "single arg flag",
			in:   []string{"--arg", "name", "TOM", ".actor"},
			want: []string{"--arg", "name:TOM", ".actor"},
		},
		{
			name:    "invalid arg name",
			in:      []string{"--arg", "na me", "TOM", ".actor"},
			wantErr: true,
		},
		{
			name: "joined name and value",
			in:   []string{"--arg", "name:T:OM", ".actor"},
			want: []string{"--arg", "name:T:OM", ".actor"},
		},
		{
			name: "colon in value",
			in:   []string{"--arg", "name", "T:OM", ".actor"},
			want: []string{"--arg", "name:T:OM", ".actor"},
		},
		{
			name: "single arg flag with whitespace",
			in:   []string{"--arg", "name", "TOM DOWD", ".actor"},
			want: []string{"--arg", "name:TOM DOWD", ".actor"},
		},
		{
			name: "two arg flags",
			in:   []string{"--arg", "name", "TOM", "--arg", "eyes", "blue", ".actor"},
			want: []string{"--arg", "name:TOM", "--arg", "eyes:blue", ".actor"},
		},
		{
			name: "argjson flag",
			in:   []string{"--argjson", "id", "-38", "--arg", "name", "--argjson", ".actor"},
			want: []string{"--argjson", "id:-38", "--arg", "name:--argjson", ".actor"},
		},
		{
			name: "argjson joined name and value",
			in:   []string{"--argjson", `s:"a"`, "--argjson=n:1", ".actor"},
			want: []string{"--argjson", `s:"a"`, "--argjson=n:1", ".actor"},
		},
		{
			name:    "invalid argjson name",
			in:      []string{"--argjson", "na me", "1", ".actor"},
			wantErr: true,
		},
		{
			name: "two arg flags with interspersed flag",
			in:   []string{"--arg", "name", "TOM", "--json", "true", "--arg", "eyes", "blue", ".actor"},
			want: []string{"--arg", "name:TOM", "--json", "true", "--arg", "eyes:blue", ".actor"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, gotErr := cli.PreprocessFlagArgVars(tc.in)
			if tc.wantErr {
				require.Error(t, gotErr)
				return
			}

			require.NoError(t, gotErr)
			require.EqualValues(t, tc.want, got)
		})
	}
}

func TestCmdSLQ_FlagActiveSource(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tr := testrun.New(ctx, t, nil)

	// @sqlite will be the active source
	require.NoError(t, tr.Exec("add", proj.Abs(sakila.PathSL3), "--handle", "@sqlite"))

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("add", proj.Abs(sakila.PathCSVActor), "--handle", "@csv"))

	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec(
		"--csv",
		"--no-header",
		".actor",
	))
	require.Len(t, tr.BindCSV(), sakila.TblActorCount)

	// Now, use flag.ActiveSrc to switch the source.
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec(
		"--csv",
		"--no-header",
		"--src", "@csv",
		".data",
	))
	require.Len(t, tr.BindCSV(), sakila.TblActorCount)

	// Double check that we didn't change the persisted active source
	tr = testrun.New(ctx, t, tr)
	require.NoError(t, tr.Exec("src", "--json"))
	require.Equal(t, "@sqlite", tr.BindMap()["handle"])
}

func TestCmdSLQ_FlagActiveSchema(t *testing.T) {
	testCases := []struct {
		handle string

		// skipReason is the reason to skip the test case.
		skipReason string

		// defaultCatalog is the default catalog for the source.
		defaultCatalog string

		// defaultSchema is the default schema for the source,
		// e.g. "public" for Pg, or "dbo" for SQL Server.
		defaultSchema string

		// altCatalog is the name of a second catalog that
		// we know to exist in the source. For example, "model"
		// for SQL Server, or "postgres" for Postgres.
		altCatalog string

		// expectSchemaFuncValue is the value we expect
		// the SLQ "schema()" func to return. This is the schema
		// supplied to --src.schema, but SQL Server returns the
		// name as it's spelled in the catalog.
		expectSchemaFuncValue string
	}{
		{
			handle:                sakila.Pg,
			defaultCatalog:        "sakila",
			defaultSchema:         "public",
			altCatalog:            "postgres",
			expectSchemaFuncValue: "information_schema",
		},
		{
			handle:                sakila.MS,
			defaultCatalog:        "sakila",
			defaultSchema:         "dbo",
			altCatalog:            "model",
			expectSchemaFuncValue: "INFORMATION_SCHEMA",
		},
		{
			handle:                sakila.My,
			defaultCatalog:        "def",
			defaultSchema:         "sakila",
			altCatalog:            "model",
			expectSchemaFuncValue: "information_schema",
		},
		{
			handle:                sakila.Maria,
			defaultCatalog:        "def",
			defaultSchema:         "sakila",
			altCatalog:            "model",
			expectSchemaFuncValue: "information_schema",
		},
		{
			handle: sakila.SL3,
			skipReason: `SQLite 'schema' support requires implementing 'ATTACH DATABASE'.
See: https://github.com/neilotoole/sq/issues/324`,
		},
		{
			handle: sakila.Duck,
			skipReason: `DuckDB excludes information_schema from its referenceable schema
list, so --src.schema=information_schema is not supported.
See: https://github.com/neilotoole/sq/issues/437`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.handle, func(t *testing.T) {
			if tc.skipReason != "" {
				t.Skip(tc.skipReason)
				return
			}
			th := testh.New(t)
			src := th.Source(tc.handle)

			tr := testrun.New(th.Context, t, nil).
				Add(*th.Source(sakila.CSVActor), *src)

			// Confirm that sakila.CSVActor is the active source.
			require.NoError(t, tr.Exec("src"))
			require.Equal(t, sakila.CSVActor, tr.OutString())

			// Test combination of --src and --src.schema.
			//
			// The query filters on the default schema as well as the table
			// name. Tests in other packages run concurrently against the same
			// database, and some of them briefly create a table named "actor"
			// in another schema, which an unscoped query would also return.
			// See: https://github.com/neilotoole/sq/issues/1504
			qInfoSchemaActor := fmt.Sprintf(
				`.tables | .table_catalog, .table_schema, .table_name, .table_type | where(.table_name == "actor" && .table_schema == %q)`, //nolint:lll
				tc.defaultSchema,
			)
			require.NoError(t, tr.Reset().Exec(
				"--csv", "-H",
				"--src", tc.handle,
				"--src.schema", "information_schema",
				qInfoSchemaActor,
			))

			want := [][]string{{tc.defaultCatalog, tc.defaultSchema, "actor", "BASE TABLE"}}
			got := tr.BindCSV()
			require.Equal(t, want, got)

			require.NoError(t, tr.Reset().Exec("src", tc.handle))

			require.NoError(t, tr.Reset().Exec("-H", "schema()"))
			require.Equal(t, tc.defaultSchema, tr.OutString())

			// Test just --src.schema (schema part only)
			require.NoError(t, tr.Reset().Exec(
				"--csv", "-H",
				"--src.schema", "information_schema",
				qInfoSchemaActor,
			))
			got = tr.BindCSV()
			require.Equal(t, want, got)

			if th.SQLDriverFor(src).Dialect().Catalog {
				// Test --src.schema (catalog and schema parts)
				require.NoError(t, tr.Reset().Exec(
					"--csv", "-H",
					"--src.schema", tc.altCatalog+".information_schema",
					`.schemata | .catalog_name | unique`,
				))

				got = tr.BindCSV()
				require.Equal(t, tc.altCatalog, got[0][0])

				// With a catalog-only override, the connection's default
				// schema lookup finds actor. See:
				// https://github.com/neilotoole/sq/issues/1840
				require.NoError(t, tr.Reset().Exec(
					"--csv", "-H",
					"--src.schema", tc.defaultCatalog+".",
					`.actor | count`,
				))
				require.Equal(t, strconv.Itoa(sakila.TblActorCount), tr.OutString())

				// The alternate catalog has no actor table, so the same
				// query fails there rather than reading the source's own
				// catalog.
				err := tr.Reset().Exec(
					"--csv", "-H",
					"--src.schema", tc.altCatalog+".",
					`.actor | count`,
				)
				require.Error(t, err)
				require.True(t, errz.Has[*driver.NotExistError](err), "got: %v", err)
			}

			// The SLQ "schema()" func returns the schema supplied to --src.schema:
			// see expectSchemaFuncValue.
			require.NoError(t, tr.Reset().Exec("-H",
				"--src.schema", "information_schema",
				"schema()"))
			require.Equal(t, tc.expectSchemaFuncValue, tr.OutString())
		})
	}
}

// TestCmdSLQ_FlagActiveSchema_PostgresQueryDatabase checks that a catalog-only
// override switches databases even when the source URL names one in its query.
func TestCmdSLQ_FlagActiveSchema_PostgresQueryDatabase(t *testing.T) {
	const fixtureEnv = "SQ_TEST_POSTGRES_CATALOG_OVERRIDE_LOCATION"
	for _, param := range []string{"dbname", "database"} {
		t.Run(param, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(sakila.Pg).Clone()
			_, uri, ok := strings.Cut(src.Location.Reveal(), "://")
			require.True(t, ok, "PostgreSQL Sakila fixture requires a connection URL")
			// Skip userinfo before looking for a query delimiter. pgx
			// accepts a literal ? in userinfo before the first @.
			if i := strings.IndexAny(uri, "@/"); i >= 0 && uri[i] == '@' {
				uri = uri[i+1:]
			}
			sep := "?"
			if _, rawQuery, found := strings.Cut(uri, "?"); found {
				sep = ""
				if rawQuery != "" && !strings.HasSuffix(rawQuery, "&") {
					sep = "&"
				}
			}
			// pgx uses the last database setting. Escape literal hashes
			// so the location redactor sees them as part of the value.
			loc := strings.ReplaceAll(src.Location.Reveal(), "#", "%23") + sep + param + "=sakila"
			t.Setenv(fixtureEnv, loc)
			src.Location = location.Parse(src.Type(), "${env:"+fixtureEnv+"}")
			tr := testrun.New(th.Context, t, nil).Add(*src).Hush()

			require.NoError(t, tr.Exec("--csv", "-H", ".actor | count"))
			require.Equal(t, strconv.Itoa(sakila.TblActorCount), tr.OutString())
			require.NoError(t, tr.Reset().Exec("--csv", "-H", "--src.schema", "postgres.", "catalog()"))
			require.Equal(t, "postgres", tr.OutString())
			require.NoError(t, tr.Reset().Exec("-H", "--src.schema", "postgres.", "schema()"))
			defaultSchema := tr.OutString()
			err := tr.Reset().Exec("--src.schema", "postgres.", ".actor | count")
			require.Error(t, err)
			require.True(t, errz.Has[*driver.NotExistError](err), "got: %v", err)

			// A location can select a different schema directly or via
			// startup options. A catalog-only override clears either one,
			// even when the database stays the same.
			path := "search_path=information_schema"
			if param == "database" {
				// Postgres unescapes the backslash before the equals sign.
				path = "options=-c%20search_path%5C%3Dinformation_schema"
			}
			t.Setenv(fixtureEnv, loc+"&"+path)
			require.NoError(t, tr.Reset().Exec("-H", "schema()"))
			require.Equal(t, "information_schema", tr.OutString())
			require.NoError(t, tr.Reset().Exec("-H", "--src.schema", "sakila.", ".actor | count"))
			require.Equal(t, strconv.Itoa(sakila.TblActorCount), tr.OutString())
			require.NoError(t, tr.Reset().Exec("-H", "--src.schema", "postgres.", "schema()"))
			require.Equal(t, defaultSchema, tr.OutString())
			require.NoError(t, tr.Reset().Exec("sql", "--csv", "-H", "--src.schema", "sakila.public",
				"SELECT current_schema(), (current_schemas(false))[2]"))
			require.Equal(t, "public,information_schema", tr.OutString())
		})
	}
}

// TestCmdSLQ_RenderSQL_Text verifies that --render-sql with the default
// (text) format prints the rendered SQL without executing it.
func TestCmdSLQ_RenderSQL_Text(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
	require.NoError(t, tr.Exec("slq", "--render-sql", "--monochrome", src.Handle+".actor"))

	out := strings.TrimSpace(tr.OutString())
	require.True(t, strings.HasPrefix(strings.ToUpper(out), "SELECT"),
		"expected SQL starting with SELECT, got: %s", out)
	require.Contains(t, strings.ToLower(out), "actor")
}

// TestCmdSLQ_RenderSQL_JSON verifies that --render-sql --format=json
// emits the structured payload.
func TestCmdSLQ_RenderSQL_JSON(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
	require.NoError(t, tr.Exec("slq", "--render-sql", "--format=json", src.Handle+".actor"))

	var got output.SQLPayload
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &got))
	require.Equal(t, src.Handle+".actor", got.SLQ)
	require.Contains(t, strings.ToUpper(got.SQL), "SELECT")
	require.Contains(t, strings.ToLower(got.SQL), "actor")
	require.Equal(t, "sqlite3", got.Dialect)
	require.Equal(t, src.Handle, got.Sources.Target)
	require.Equal(t, []string{src.Handle}, got.Sources.Inputs)
}

// TestCmdSLQ_RenderSQL_JSONL verifies that --render-sql --format=jsonl
// emits a single-line JSON payload.
func TestCmdSLQ_RenderSQL_JSONL(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
	require.NoError(t, tr.Exec("slq", "--render-sql", "--format=jsonl", src.Handle+".actor"))

	// tr.Out.String() retains the trailing newline written by the JSONL writer;
	// tr.OutString() would strip it. Use the raw buffer to verify exactly one
	// newline (the trailing one), confirming compact single-line output.
	out := tr.Out.String()
	require.Equal(t, 1, strings.Count(out, "\n"))
	require.True(t, strings.HasSuffix(out, "\n"))

	var got output.SQLPayload
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(out)), &got))
	require.Equal(t, "sqlite3", got.Dialect)
}

// TestCmdSLQ_RenderSQL_YAML verifies that --render-sql --format=yaml
// emits the payload as YAML.
func TestCmdSLQ_RenderSQL_YAML(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
	require.NoError(t, tr.Exec("slq", "--render-sql", "--format=yaml", src.Handle+".actor"))

	var got output.SQLPayload
	require.NoError(t, goccy.Unmarshal(tr.Out.Bytes(), &got))
	require.Equal(t, "sqlite3", got.Dialect)
	require.Equal(t, src.Handle, got.Sources.Target)
}

// TestCmdSLQ_RenderSQL_CSV_FallsBackToText verifies that requesting a
// format with no SQL writer of its own (e.g. csv) falls back to the
// text writer, per the existing OptFormat fallback convention.
// execSLQRenderSQL logs a Warn when this happens; the test only
// asserts the user-visible output (plain SQL), since the log goes
// through the slog handler and is not surfaced on stderr.
func TestCmdSLQ_RenderSQL_CSV_FallsBackToText(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
	require.NoError(t, tr.Exec("slq", "--render-sql", "--format=csv", "--monochrome", src.Handle+".actor"))

	out := strings.TrimSpace(tr.OutString())
	require.True(t, strings.HasPrefix(strings.ToUpper(out), "SELECT"))
}

// TestCmdSLQ_RenderSQL_InsertConflict verifies that combining
// --render-sql with --insert is rejected.
func TestCmdSLQ_RenderSQL_InsertConflict(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
	err := tr.Exec("slq", "--render-sql", "--insert="+src.Handle+".foo", src.Handle+".actor")
	require.Error(t, err)
	require.Contains(t, err.Error(), "render-sql")
}

// TestCmdSLQ_RenderSQL_ArgSubstitution verifies that --arg values
// appear in both the rendered SQL and the JSON payload's args field.
func TestCmdSLQ_RenderSQL_ArgSubstitution(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
	require.NoError(t, tr.Exec("slq",
		"--render-sql", "--format=json",
		"--arg", "name:TOM",
		src.Handle+".actor | .first_name == $name"))

	var got output.SQLPayload
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &got))
	require.Equal(t, "TOM", got.Args["name"])
	require.Contains(t, got.SQL, "TOM")
}

func TestCmdSLQ_ArgLogging(t *testing.T) {
	const (
		canary = "slq_arg_log_canary"
		value  = canary + " O'Brien"
	)
	jsonValue, err := json.Marshal(value)
	require.NoError(t, err)

	for _, tc := range []struct{ handle, flag, value string }{
		{sakila.SL3, "--arg", value},
		{sakila.Duck, "--arg", value},
		{sakila.SL3, "--argjson", string(jsonValue)},
		{sakila.Duck, "--argjson", string(jsonValue)},
	} {
		handle := tc.handle
		t.Run(handle+tc.flag, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(handle)
			query := src.Handle + ".actor | .[0] | "
			newRun := func(t *testing.T) (*testrun.TestRun, *bytes.Buffer) {
				t.Helper()
				var logs bytes.Buffer
				ctx := lg.NewContext(t.Context(),
					slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
				return testrun.New(ctx, t, nil).Add(*src).Hush(), &logs
			}

			t.Run("execute", func(t *testing.T) {
				tr, logs := newRun(t)
				require.NoError(t, tr.Exec("--csv", "--no-header", tc.flag, "label", tc.value, query+"$label:label"))
				require.Equal(t, [][]string{{value}}, tr.BindCSV())
				require.Contains(t, logs.String(), `"msg":"Execute SQL query","src":{"handle":"`+src.Handle+`"`)
				require.NotContains(t, logs.String(), canary)
			})

			t.Run("failed_execution", func(t *testing.T) {
				tr, logs := newRun(t)
				err := tr.Exec("slq", tc.flag, "label", tc.value, query+"_sq_missing_function($label):label")
				failure := "SQL query against " + src.Handle + " failed"
				require.ErrorContains(t, err, failure)
				require.NotContains(t, err.Error(), failure+": SELECT")
				require.Contains(t, tr.ErrOut.String(), failure)
				require.Contains(t, tr.ErrOut.String(), "sq_missing_function")
				var found bool
				for line := range bytes.Lines(logs.Bytes()) {
					var record map[string]any
					require.NoError(t, json.Unmarshal(line, &record))
					if record["msg"] != "EXECUTION FAILED" {
						continue
					}
					found = true
					require.Equal(t, "slq", record["cmd"])
					require.NotContains(t, record, "error")
					require.NotContains(t, record, "stack")
				}
				require.True(t, found, "missing EXECUTION FAILED log record")
				require.NotContains(t, logs.String(), canary)
			})

			t.Run("render_sql", func(t *testing.T) {
				tr, logs := newRun(t)
				require.NoError(t, tr.Exec("--render-sql", "--json", tc.flag, "label", tc.value, query+"$label:label"))
				var got output.SQLPayload
				require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &got))
				require.Equal(t, value, got.Args["label"])
				require.Contains(t, got.SQL, "'"+canary+" O''Brien'")
				require.Contains(t, logs.String(), `"msg":"EXECUTE"`)
				require.NotContains(t, logs.String(), canary)
			})
		})
	}
}

// TestCmdSLQ_RenderSQL_CrossSource verifies that a cross-source SLQ
// (SQLite + CSV) renders against the synthetic join DB. Sources.Target
// should be the @join_<uniq> handle, Inputs should list both user-named
// handles, and Dialect should be the scratch SQLite dialect.
func TestCmdSLQ_RenderSQL_CrossSource(t *testing.T) {
	th := testh.New(t)
	sl3 := th.Source(sakila.SL3)
	csvSrc := th.Source(sakila.CSVActor)

	tr := testrun.New(th.Context, t, nil).Add(*sl3, *csvSrc).Hush()
	require.NoError(t, tr.Exec("slq",
		"--render-sql", "--format=json",
		"@sakila_sl3.actor | join(@sakila_csv_actor.data, .actor_id)"))

	var got output.SQLPayload
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &got))
	require.True(t, strings.HasPrefix(got.Sources.Target, "@join_"),
		"expected Sources.Target to start with @join_, got: %s", got.Sources.Target)
	require.ElementsMatch(t,
		[]string{sakila.SL3, sakila.CSVActor},
		got.Sources.Inputs)
	require.Equal(t, "sqlite3", got.Dialect,
		"join DB dialect should be the scratch sqlite3")
}

// TestCmdSLQ_RenderSQL_Text_dialect verifies that the text output names the SQL's
// dialect only for a query that the join DB executes.
func TestCmdSLQ_RenderSQL_Text_dialect(t *testing.T) {
	th := testh.New(t)
	sl3 := th.Source(sakila.SL3)
	csvSrc := th.Source(sakila.CSVActor)

	const label = "-- sqlite3:\n"
	testCases := []struct {
		query string
		want  bool
	}{
		{query: "@sakila_sl3.actor | join(@sakila_csv_actor.data, .actor_id)", want: true},
		{query: "@sakila_sl3.actor | join(.film_actor, .actor_id)"},
		{query: "@sakila_csv_actor.data"},
		{query: "1+2"}, // On the active source.
	}
	for _, tc := range testCases {
		t.Run(tc.query, func(t *testing.T) {
			tr := testrun.New(th.Context, t, nil).Add(*sl3, *csvSrc).Hush()
			require.NoError(t, tr.Exec("slq", "--render-sql", "--monochrome", tc.query))
			sql, labeled := strings.CutPrefix(tr.Out.String(), label)
			require.Equal(t, tc.want, labeled, tr.Out.String())
			require.True(t, strings.HasPrefix(sql, "SELECT "), tr.Out.String())
		})
	}
}

// TestCmdSLQ_RenderSQL_InvalidSLQ verifies that an unparseable SLQ
// surfaces an error and does not print partial SQL to stdout.
func TestCmdSLQ_RenderSQL_InvalidSLQ(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
	err := tr.Exec("slq", "--render-sql", "@no_such_handle.foo")
	require.Error(t, err)
	require.Empty(t, strings.TrimSpace(tr.OutString()),
		"stdout should be empty on error, got: %s", tr.OutString())
}

// TestRenderSQLSupportsFormat is a parity test pinning the
// renderSQLSupportsFormat allow-list to format.All(). Adding a new
// format.Format to format.All() will fail this test until the new
// format is added to the case table (and, importantly, until a
// corresponding writer dispatch is added to newWriters or the
// new format is explicitly listed as falling back to text).
func TestRenderSQLSupportsFormat(t *testing.T) {
	cases := []struct {
		fm        format.Format
		supported bool
	}{
		{format.Text, true},
		{format.Raw, true},
		{format.JSON, true},
		{format.JSONL, true},
		{format.YAML, true},
		{format.JSONA, false},
		{format.CSV, false},
		{format.TSV, false},
		{format.HTML, false},
		{format.Markdown, false},
		{format.XML, false},
		{format.XLSX, false},
	}

	seen := make(map[format.Format]bool, len(cases))
	for _, tc := range cases {
		t.Run(string(tc.fm), func(t *testing.T) {
			seen[tc.fm] = true
			require.Equal(t, tc.supported, cli.RenderSQLSupportsFormat(tc.fm))
		})
	}

	for _, fm := range format.All() {
		require.True(t, seen[fm],
			"format %q missing from TestRenderSQLSupportsFormat cases; "+
				"add it (and a writer dispatch in newWriters if appropriate)", fm)
	}
}

// TestCmdSLQ_RenderSQL_ExplicitFalse verifies that an explicit
// --render-sql=false does not trigger render-only mode; the query
// should execute normally and emit records, not SQL text.
func TestCmdSLQ_RenderSQL_ExplicitFalse(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
	require.NoError(t, tr.Exec("slq", "--render-sql=false", "--format=json", src.Handle+".actor"))

	// A real query result is a JSON array of records; a render-sql JSON
	// payload would be a single object starting with '{'.
	out := strings.TrimSpace(tr.OutString())
	require.True(t, strings.HasPrefix(out, "["),
		"expected query results (JSON array), got: %s", out)
}

// TestCmdSLQ_RenderSQL_NotOnSQLCmd verifies that --render-sql is not
// available on the sq sql command (different command, different flag
// set).
func TestCmdSLQ_RenderSQL_NotOnSQLCmd(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
	err := tr.Exec("sql", "--render-sql", "SELECT 1")
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown flag")
}

// TestCmdSLQ_NumericSchema tests SLQ query execution against tables in schemas
// with numeric or numeric-prefixed names. This validates the grammar fix for
// issue #470 in the actual query execution path.
// See: https://github.com/neilotoole/sq/issues/470
func TestCmdSLQ_NumericSchema(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	testCases := []struct {
		name   string
		schema string
	}{
		{"pure_numeric", "99999"},
		{"numeric_prefixed", "123query"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			ctx := th.Context
			src := th.Source(sakila.Pg)

			// Create unique schema name for this test.
			schemaName := tc.schema + "_" + stringz.Uniq8()

			// Create the numeric schema directly via SQL.
			db := th.OpenDB(src)
			_, err := db.ExecContext(ctx, fmt.Sprintf(`DROP SCHEMA IF EXISTS %q CASCADE`, schemaName))
			require.NoError(t, err)
			_, err = db.ExecContext(ctx, fmt.Sprintf(`CREATE SCHEMA %q`, schemaName))
			require.NoError(t, err)
			t.Cleanup(func() {
				_, _ = db.ExecContext(ctx, fmt.Sprintf(`DROP SCHEMA IF EXISTS %q CASCADE`, schemaName))
			})

			// Create a test table in the numeric schema.
			tblName := "query_test_tbl"
			_, err = db.ExecContext(ctx, fmt.Sprintf(
				`CREATE TABLE %q.%q (id serial PRIMARY KEY, name text, value int)`,
				schemaName, tblName,
			))
			require.NoError(t, err)

			// Insert test data.
			_, err = db.ExecContext(ctx, fmt.Sprintf(
				`INSERT INTO %q.%q (name, value) VALUES ('alice', 10), ('bob', 20), ('charlie', 30)`,
				schemaName, tblName,
			))
			require.NoError(t, err)

			// Execute SLQ query with --src.schema pointing to numeric schema.
			tr := testrun.New(ctx, t, nil).Hush().Add(*src)
			err = tr.Exec(
				"--csv", "-H",
				"--src.schema", schemaName,
				"."+tblName+" | .name, .value",
			)
			require.NoError(t, err, "sq query with --src.schema %q should succeed", schemaName)

			// Verify query results.
			got := tr.BindCSV()
			want := [][]string{
				{"alice", "10"},
				{"bob", "20"},
				{"charlie", "30"},
			}
			require.Equal(t, want, got, "query results should match expected data")

			// Also test with a filter to exercise more of the query path.
			tr2 := testrun.New(ctx, t, nil).Hush().Add(*src)
			err = tr2.Exec(
				"--csv", "-H",
				"--src.schema", schemaName,
				"."+tblName+" | .name, .value | where(.value > 15)",
			)
			require.NoError(t, err, "sq query with filter should succeed")

			got2 := tr2.BindCSV()
			want2 := [][]string{
				{"bob", "20"},
				{"charlie", "30"},
			}
			require.Equal(t, want2, got2, "filtered results should match")
		})
	}
}

// TestSLQ_DuckDB_DoesNotModifyMtime verifies that running an SLQ
// query against a DuckDB source does not touch the file's mtime.
func TestSLQ_DuckDB_DoesNotModifyMtime(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.Duck)
	path := strings.TrimPrefix(src.Location.Reveal(), "duckdb://")

	statBefore, err := os.Stat(path)
	require.NoError(t, err)

	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
	require.NoError(t, tr.Exec("slq", src.Handle+" | .actor | .first_name | .[0:5]"))

	statAfter, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, statBefore.ModTime(), statAfter.ModTime(),
		"DuckDB file mtime must not change after sq slq")
}

// TestCmdSLQ_FlagActiveSchema_ConfigCatalogIgnored verifies that a catalog in
// the source's config doesn't make --src.schema fail on a driver without
// catalogs (SQLite): SLQ ignores the catalog there, so the validation skips it.
//
// See: https://github.com/neilotoole/sq/issues/1777.
func TestCmdSLQ_FlagActiveSchema_ConfigCatalogIgnored(t *testing.T) {
	for _, catalog := range []string{"other", "default"} {
		t.Run(catalog, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(sakila.SL3)
			src.Handle = "@sl3_cat"
			src.Catalog = catalog

			tr := testrun.New(th.Context, t, nil).Add(*src)
			err := tr.Exec("slq", "@sl3_cat.actor | .[0:2]", "--src.schema", "main", "--json")
			require.NoError(t, err)
			require.Contains(t, tr.Out.String(), "actor_id")
		})
	}

	// The schema is still validated when the catalog check is skipped.
	t.Run("missing_schema", func(t *testing.T) {
		th := testh.New(t)
		src := th.Source(sakila.SL3)
		src.Handle = "@sl3_cat"
		src.Catalog = "other"

		tr := testrun.New(th.Context, t, nil).Add(*src)
		err := tr.Exec("slq", "@sl3_cat.actor | .[0:2]", "--src.schema", "does_not_exist", "--json")
		require.Error(t, err)
		require.Contains(t, err.Error(), "schema {does_not_exist} doesn't exist or not referenceable")
	})
}

// TestSLQ_DuckDB_SrcSchema_DoesNotModifyMtime verifies that --src.schema's
// catalog/schema validation (which pre-opens the source via Grips.Open)
// happens under the read-only context, not the implicit RW. Without the
// RO hint reaching the pre-open, verifySourceCatalogSchema caches a RW
// grip that later RO opens silently inherit.
func TestSLQ_DuckDB_SrcSchema_DoesNotModifyMtime(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.Duck)
	path := strings.TrimPrefix(src.Location.Reveal(), "duckdb://")

	statBefore, err := os.Stat(path)
	require.NoError(t, err)

	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
	require.NoError(t, tr.Exec("slq", "--src.schema=main",
		src.Handle+" | .actor | .first_name | .[0:3]"))

	statAfter, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, statBefore.ModTime(), statAfter.ModTime(),
		"DuckDB file mtime must not change after sq slq --src.schema")
}

// TestSLQ_DuckDB_RenderSQL_DoesNotModifyMtime verifies that --render-sql
// (which still opens sources to resolve dialect) does so under the
// read-only context. Without the RO hint, render-sql produces only SQL
// output but mutates the file mtime as a side effect.
func TestSLQ_DuckDB_RenderSQL_DoesNotModifyMtime(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.Duck)
	path := strings.TrimPrefix(src.Location.Reveal(), "duckdb://")

	statBefore, err := os.Stat(path)
	require.NoError(t, err)

	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
	require.NoError(t, tr.Exec("slq", "--render-sql", src.Handle+" | .actor"))

	statAfter, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, statBefore.ModTime(), statAfter.ModTime(),
		"DuckDB file mtime must not change after sq slq --render-sql")
}

// TestCmdSLQ_Print_ReadOnly guards that the plain `sq <slq>` print path opens
// sources read-only. The DuckDB file is made read-only on disk (0444), so a
// read-write open would fail; read-only succeeds. Mirrors TestDiff_Data_ReadOnly.
func TestCmdSLQ_Print_ReadOnly(t *testing.T) {
	tu.SkipReadOnlyFileUnenforceable(t)
	th := testh.New(t)
	src := th.Source(sakila.Duck)
	path := strings.TrimPrefix(src.Location.Reveal(), "duckdb://")

	require.NoError(t, os.Chmod(path, 0o444))
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) }) // let TempDir cleanup remove it

	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
	require.NoError(t, tr.Exec("slq", src.Handle+".actor"),
		"sq <slq> must open the source read-only (no write lock)")
}

// TestCmdSLQ_Insert_FromReadOnlySource guards that an --insert can READ from a
// source that is read-only on disk (0444). The destination opens read-write;
// the source, having a different handle, must open read-only (gh #779 per-source
// mode via QueryContext.WriteHandle). A regression here forces the source RW and
// fails with "permission denied" on the 0444 DuckDB file. The destination is a
// (writable) SQLite source; the point is the read-only DuckDB source.
func TestCmdSLQ_Insert_FromReadOnlySource(t *testing.T) {
	tu.SkipReadOnlyFileUnenforceable(t)
	th := testh.New(t)
	src := th.Source(sakila.Duck)
	dest := th.Source(sakila.SL3)

	srcPath := strings.TrimPrefix(src.Location.Reveal(), "duckdb://")
	require.NoError(t, os.Chmod(srcPath, 0o444))
	t.Cleanup(func() { _ = os.Chmod(srcPath, 0o644) })

	destTbl := "actor_ro_copy_" + stringz.Uniq8()
	tr := testrun.New(th.Context, t, nil).Hush().Add(*src, *dest)
	require.NoError(t, tr.Exec("slq", "--insert="+dest.Handle+"."+destTbl, src.Handle+".actor"),
		"insert from a read-only source must open the source read-only and succeed")
}

func TestCmdSLQ_FormatDecimal(t *testing.T) {
	t.Parallel()

	t.Run("default_string", func(t *testing.T) {
		t.Parallel()
		th := testh.New(t)
		src := th.Source(sakila.SL3)
		tr := testrun.New(th.Context, t, nil).Add(*src)
		require.NoError(t, tr.Exec("slq", "--format=json", "--compact", ".actor | sum(.actor_id)"))
		require.Contains(t, tr.Out.String(), `:"20100"}`)
	})

	t.Run("number", func(t *testing.T) {
		t.Parallel()
		th := testh.New(t)
		src := th.Source(sakila.SL3)
		tr := testrun.New(th.Context, t, nil).Add(*src)
		require.NoError(t, tr.Exec("slq", "--format=json", "--compact", "--format.decimal=number", ".actor | sum(.actor_id)"))
		out := tr.Out.String()
		require.Contains(t, out, ":20100}")
		require.NotContains(t, out, `"20100"`)
	})
}

// TestCmdSLQ_Insert_ClickHouseEscapedColumnNames verifies --insert into
// ClickHouse columns whose names contain a backslash, backtick or parenthesis.
// clickhouse-go reads the column names back out of the batch INSERT statement
// without decoding escapes. A name like col\q, whose backslash ClickHouse
// doesn't decode, can still be listed, so partial and reordered inserts work.
// A name like col\name or a`b can't be listed: the driver omits the column
// list when all of the table's columns are inserted in table order, and
// otherwise returns an error. See #1487. The same goes for a name whose
// parentheses clickhouse-go can't parse, such as col)q, while a name such as
// count(x) can be listed. See #1501. A SETTINGS assignment inside a name
// can also prevent clickhouse-go from reading the list. See #1533.
func TestCmdSLQ_Insert_ClickHouseEscapedColumnNames(t *testing.T) {
	tu.SkipShort(t, true)

	const actor1 = ".actor | where(.actor_id == 1) | "

	testCases := []struct {
		name string
		// destCols are the destination table's column names, in order.
		destCols []string
		// extraDDL is appended to the destination table's column definitions.
		extraDDL string
		// query selects the columns to insert from the origin source.
		query   string
		wantErr string
		// want is the destination's only row after the insert, in destCols
		// order.
		want []int64
	}{
		{
			name:     "settings_full",
			destCols: []string{"x SETTINGS max_threads=1", "plain"},
			extraDDL: ", m Int64 MATERIALIZED plain * 2",
			query:    actor1 + `.actor_id:"x SETTINGS max_threads=1", (.actor_id + 100):plain`,
			want:     []int64{1, 101},
		},
		{
			name:     "settings_partial",
			destCols: []string{"x settings k = 1", "plain"},
			extraDDL: " DEFAULT 99",
			query:    actor1 + `.actor_id:"x settings k = 1"`,
			wantErr:  `column name "x settings k = 1" can't be used in a partial or reordered column list`,
		},
		{
			name:     "settings_reordered",
			destCols: []string{"x SETTINGS k=1", "plain"},
			query:    actor1 + `(.actor_id + 100):plain, .actor_id:"x SETTINGS k=1"`,
			wantErr:  `column name "x SETTINGS k=1" can't be used in a partial or reordered column list`,
		},
		{
			// The first match starts right after a backtick, so clickhouse-go
			// leaves the entire list alone, including the second match.
			name:     "settings_at_start_partial",
			destCols: []string{"SETTINGS k=1", "x SETTINGS k=1", "plain"},
			extraDDL: " DEFAULT 99",
			query:    actor1 + `.actor_id:"SETTINGS k=1", (.actor_id + 1):"x SETTINGS k=1"`,
			want:     []int64{1, 2, 99},
		},
		{
			// The regexp accepts a long s but the driver's fixed-width
			// keyword check rejects it.
			name:     "settings_long_s_partial",
			destCols: []string{"x settingſ k=1", "plain"},
			extraDDL: " DEFAULT 99",
			query:    actor1 + `.actor_id:"x settingſ k=1"`,
			want:     []int64{1, 99},
		},
		{
			name:     "unknown_escape_full",
			destCols: []string{`col\q`},
			query:    actor1 + `.actor_id:"col\\q"`,
			want:     []int64{1},
		},
		{
			name:     "unknown_escape_partial",
			destCols: []string{`col\q`, "plain"},
			query:    actor1 + `.actor_id:"col\\q"`,
			want:     []int64{1, 0},
		},
		{
			name:     "unknown_escape_reordered",
			destCols: []string{`col\q`, "plain"},
			query:    actor1 + `(.actor_id + 100):plain, .actor_id:"col\\q"`,
			want:     []int64{1, 101},
		},
		{
			name:     "known_escape_and_backtick_full",
			destCols: []string{`col\name`, "a`b"},
			query:    actor1 + ".actor_id:\"col\\\\name\", (.actor_id + 100):\"a`b\"",
			want:     []int64{1, 101},
		},
		{
			// EPHEMERAL and MATERIALIZED columns aren't part of an INSERT
			// without a column list, so they don't count against "all of the
			// table's columns".
			name:     "known_escape_full_computed_cols",
			destCols: []string{`col\name`, "plain"},
			extraDDL: ", e Int64 EPHEMERAL, m Int64 MATERIALIZED plain * 2",
			query:    actor1 + `.actor_id:"col\\name", (.actor_id + 100):plain`,
			want:     []int64{1, 101},
		},
		{
			name:     "known_escape_partial",
			destCols: []string{`col\name`, "plain"},
			query:    actor1 + `.actor_id:"col\\name"`,
			wantErr:  "can't be used in a partial or reordered column list",
		},
		{
			name:     "parens_full",
			destCols: []string{"col)q", "f((x))", "f (x)", "plain"},
			query: actor1 + `.actor_id:"col)q", (.actor_id + 1):"f((x))", ` +
				`(.actor_id + 2):"f (x)", (.actor_id + 100):plain`,
			want: []int64{1, 2, 3, 101},
		},
		{
			name:     "paren_partial",
			destCols: []string{"col)q", "plain"},
			query:    actor1 + `.actor_id:"col)q"`,
			wantErr:  `column name "col)q" can't be used in a partial or reordered column list`,
		},
		{
			name:     "open_paren_partial",
			destCols: []string{"col(q", "plain"},
			query:    actor1 + `.actor_id:"col(q"`,
			wantErr:  `column name "col(q" can't be used in a partial or reordered column list`,
		},
		{
			name:     "nested_parens_partial",
			destCols: []string{"f((x))", "plain"},
			query:    actor1 + `.actor_id:"f((x))"`,
			wantErr:  `column name "f((x))" can't be used in a partial or reordered column list`,
		},
		{
			name:     "space_paren_partial",
			destCols: []string{"f (x)", "plain"},
			query:    actor1 + `.actor_id:"f (x)"`,
			wantErr:  `column name "f (x)" can't be used in a partial or reordered column list`,
		},
		{
			// A "(" in one name can pair with a ")" in the next, so the two
			// names can be listed, and plain gets its default.
			name:     "parens_paired_across_names_partial",
			destCols: []string{"open(", "close)", "plain"},
			extraDDL: " DEFAULT 99",
			query:    actor1 + `.actor_id:"open(", (.actor_id + 1):"close)"`,
			want:     []int64{1, 2, 99},
		},
		{
			// A name on the backslash path (see unknown_escape_full) has its
			// parentheses counted like any other name's.
			name:     "unknown_escape_balanced_parens_reordered",
			destCols: []string{`f\q(x)`, "plain"},
			query:    actor1 + `(.actor_id + 100):plain, .actor_id:"f\\q(x)"`,
			want:     []int64{1, 101},
		},
		{
			name:     "unknown_escape_paren_partial",
			destCols: []string{`col\q)`, "plain"},
			query:    actor1 + `.actor_id:"col\\q)"`,
			wantErr:  `column name "col\\q)" can't be used in a partial or reordered column list`,
		},
		{
			// clickhouse-go parses a name whose parentheses balance and nest
			// at most one level, so it can still be listed.
			name:     "balanced_parens_reordered",
			destCols: []string{"count(x)", "plain"},
			query:    actor1 + `(.actor_id + 100):plain, .actor_id:"count(x)"`,
			want:     []int64{1, 101},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th, dest, drvr, _, _ := testh.NewWith(t, sakila.CH)
			origin := th.Source(sakila.Duck)
			enquote := drvr.Dialect().Enquote

			tbl := stringz.UniqTableName(t.Name())
			colDefs := make([]string, len(tc.destCols))
			for i, col := range tc.destCols {
				colDefs[i] = enquote(col) + " Int64"
			}
			_ = th.ExecSQL(dest, "CREATE TABLE "+enquote(tbl)+" ("+strings.Join(colDefs, ", ")+
				tc.extraDDL+") ENGINE = MergeTree ORDER BY tuple()")
			t.Cleanup(func() { th.DropTable(dest, tablefq.New(tbl)) })

			tr := testrun.New(th.Context, t, nil).Hush().Add(*origin, *dest)
			err := tr.Exec("slq", "--insert="+dest.Handle+"."+tbl, origin.Handle+tc.query)
			if tc.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)

			sink, err := th.QuerySQL(dest, nil, "SELECT * FROM "+enquote(tbl))
			require.NoError(t, err)
			require.Len(t, sink.Recs, 1)
			require.Len(t, sink.RecMeta, len(tc.destCols))
			for i, want := range tc.want {
				require.Equal(t, tc.destCols[i], sink.RecMeta[i].Name())
				require.EqualValues(t, want, stringz.Val(sink.Recs[0][i]), tc.destCols[i])
			}
		})
	}
}

// TestCmdSLQ_HandleThenPipe verifies that a bare handle followed directly
// by '|', with no space, is read as a handle. See:
// https://github.com/neilotoole/sq/issues/1560
func TestCmdSLQ_HandleThenPipe(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
	err := tr.Exec("slq", "--header=false", "--csv", src.Handle+"|.actor")
	require.NoError(t, err)
	require.Equal(t, sakila.TblActorCount, len(tr.BindCSV()))

	tr = testrun.New(th.Context, t, nil).Add(*src).Hush()
	err = tr.Exec("slq", "--render-sql", src.Handle+"|.actor")
	require.NoError(t, err)
	require.Contains(t, tr.OutString(), `FROM "actor"`)
}

// slqHandleTestModes are the query modes of the handle tests below: each
// returns the args that precede the query, for src.
var slqHandleTestModes = map[string]func(src *source.Source) []string{
	"print":  func(*source.Source) []string { return []string{"slq"} },
	"render": func(*source.Source) []string { return []string{"slq", "--render-sql"} },
	"insert": func(src *source.Source) []string {
		return []string{"slq", "--insert=" + src.Handle + "." + stringz.UniqSuffix("copy")}
	},
}

// TestCmdSLQ_UnknownHandle verifies that an unknown handle is an error
// wherever it appears in the query, in every query mode.
func TestCmdSLQ_UnknownHandle(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	queries := []string{
		"@nope.actor",
		"@nope | .actor",
		"@nope",
		src.Handle + ".actor | join(@nope.film, .actor_id)",
	}

	for mode, argsFn := range slqHandleTestModes {
		for _, q := range queries {
			t.Run(mode+"/"+q, func(t *testing.T) {
				tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
				err := tr.Exec(append(argsFn(src), q)...)
				require.Error(t, err)
				msg := err.Error()
				require.Contains(t, msg, "unknown source @nope")
				if mode == "render" {
					require.Contains(t, msg, "render SQL: unknown source @nope")
					return
				}
				require.NotContains(t, msg, "render SQL")
				require.NotContains(t, msg, "failed:")
			})
		}
	}
}

// TestCmdSLQ_UnknownHandle_ReportsFirst verifies that, of several unknown
// handles, the first in the query is reported.
func TestCmdSLQ_UnknownHandle_ReportsFirst(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	for mode, argsFn := range slqHandleTestModes {
		t.Run(mode, func(t *testing.T) {
			tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
			err := tr.Exec(append(argsFn(src), "@missing_first.actor | join(@missing_later.film, .actor_id)")...)
			require.Error(t, err)
			require.Contains(t, err.Error(), "@missing_first")
			require.NotContains(t, err.Error(), "@missing_later")
		})
	}
}

// TestCmdSLQ_MalformedHandle verifies that a malformed handle at the start
// of a query is a syntax error, not an unknown source.
func TestCmdSLQ_MalformedHandle(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	queries := []string{"@1abc.actor", "@@x.actor", "@ | .actor", "@my-db.actor"}
	for _, mode := range []string{"print", "insert"} {
		for _, q := range queries {
			t.Run(mode+"/"+q, func(t *testing.T) {
				tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
				err := tr.Exec(append(slqHandleTestModes[mode](src), q)...)
				require.Error(t, err)
				require.Contains(t, err.Error(), "syntax error")
			})
		}
	}
}

// TestCmdSLQ_ActiveHandle verifies that @active in a query resolves to the
// active source, and is an error when there is none.
func TestCmdSLQ_ActiveHandle(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
	require.NoError(t, tr.Exec("slq", "--header=false", "--csv", "@active.actor"))
	require.Equal(t, sakila.TblActorCount, len(tr.BindCSV()))

	tr = testrun.New(th.Context, t, nil).Hush()
	err := tr.Exec("slq", "@active.actor")
	require.Error(t, err)
	require.Contains(t, err.Error(), "no active source")
}

// TestCmdSLQ_RepeatedHandle verifies that a handle mentioned more than once
// in a query is fine.
func TestCmdSLQ_RepeatedHandle(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	tr := testrun.New(th.Context, t, nil).Add(*src).Hush()
	err := tr.Exec("slq", "--header=false", "--csv", src.Handle+" | "+src.Handle+".actor")
	require.NoError(t, err)
	require.Equal(t, sakila.TblActorCount, len(tr.BindCSV()))
}

// TestCmdSLQ_Stdin verifies that a query can name the @stdin source
// explicitly, and that input with no query args is an error.
func TestCmdSLQ_Stdin(t *testing.T) {
	input := proj.Abs("drivers/sqlite3/testdata/sakila.db")

	tr := testrun.New(context.Background(), t, nil).Hush()
	err := tr.Exec("--input", input, "--csv", "--header=false", "@stdin.actor")
	require.NoError(t, err)
	require.Equal(t, sakila.TblActorCount, len(tr.BindCSV()))

	tr = testrun.New(context.Background(), t, nil).Hush()
	err = tr.Exec("--input", input)
	require.Error(t, err)
	require.Equal(t, "no query", err.Error())
}

// TestCmdSLQ_Insert_BadQueryLeavesDestUntouched verifies that a failed
// --insert doesn't create a missing SQLite destination file. A syntax error
// or an unknown handle is caught by the query check before the query runs
// (#1560). A query that fails when it runs fails before the destination is
// opened, and --src.schema with the destination as the active source opens
// it read-only, which doesn't create the file (#1599).
func TestCmdSLQ_Insert_BadQueryLeavesDestUntouched(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	testCases := []struct {
		name string
		// args returns the args that follow "slq --insert=@dest.out".
		args    func(destHandle string) []string
		wantErr string
	}{
		{
			name:    "unknown_handle_first",
			args:    func(string) []string { return []string{"@nope | .actor"} },
			wantErr: "unknown source @nope",
		},
		{
			name: "unknown_handle_in_join",
			args: func(string) []string {
				return []string{src.Handle + ".actor | join(@nope.film, .actor_id)"}
			},
			wantErr: "unknown source @nope",
		},
		{
			name:    "syntax_error",
			args:    func(string) []string { return []string{"@1abc.actor"} },
			wantErr: "syntax error",
		},
		{
			name:    "runtime_error",
			args:    func(string) []string { return []string{src.Handle + ".no_such_table"} },
			wantErr: "no such table",
		},
		{
			name: "src_schema_dest_active",
			args: func(destHandle string) []string {
				return []string{"--src", destHandle, "--src.schema", "main", "@nope.actor"}
			},
			wantErr: "database file does not exist",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(tu.TempDir(t), "dest.db")
			dest := source.Source{
				Handle:   "@dest_" + stringz.Uniq8(),
				Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(path)),
			}

			tr := testrun.New(th.Context, t, nil).Add(*src, dest).Hush()
			args := append([]string{"slq", "--insert=" + dest.Handle + ".out"}, tc.args(dest.Handle)...)
			err := tr.Exec(args...)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.wantErr)
			require.NoFileExists(t, path)
		})
	}
}

// TestCmdSLQ_Insert_SelfMissingFile pins the behavior of a self-insert from
// a SQLite source whose file doesn't exist. The source is the destination,
// so it's opened read-write before the query runs, and that creates the
// file. This is deliberate (#1599): a query that names no table can seed a
// new database this way.
func TestCmdSLQ_Insert_SelfMissingFile(t *testing.T) {
	th := testh.New(t)
	path := filepath.Join(tu.TempDir(t), "new.db")
	src := source.Source{
		Handle:   "@new_" + stringz.Uniq8(),
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+filepath.ToSlash(path)),
	}

	tr := testrun.New(th.Context, t, nil).Add(src).Hush()
	err := tr.Exec("slq", "--insert="+src.Handle+".out", src.Handle+" | 1+2")
	require.NoError(t, err)
	require.FileExists(t, path)

	sink, err := th.QuerySQL(&src, nil, "SELECT * FROM out")
	require.NoError(t, err)
	require.Len(t, sink.Recs, 1)
}

// TestCmdSLQ_Insert_Self verifies that inserting from a source into a table
// of the same source still works with the pre-insert query check. DuckDB
// rejects a read-only and a read-write connection to the same file, so the
// DuckDB case also fails if the check opens the source read-only and leaves
// that connection cached when the insert opens it read-write (#779). The same
// goes for a query that names the source as @active.
func TestCmdSLQ_Insert_Self(t *testing.T) {
	const (
		single = ".actor | .[0:1]"
		cross  = ".actor | join(" + sakila.CSVActor + ".data, .actor_id) | .actor.actor_id | .[0:1]"
	)

	for _, handle := range []string{sakila.SL3, sakila.Duck} {
		for _, queryHandle := range []string{handle, source.ActiveHandle} {
			for name, query := range map[string]string{"single": single, "cross": cross} {
				t.Run(tu.Name(handle, queryHandle, name), func(t *testing.T) {
					th := testh.New(t)
					src := th.Source(handle)
					destTbl := stringz.UniqSuffix("copy")

					tr := testrun.New(th.Context, t, nil).Add(*src, *th.Source(sakila.CSVActor)).Hush()
					require.NoError(t, tr.Exec("src", src.Handle))
					err := tr.Reset().Exec("slq", "--insert="+src.Handle+"."+destTbl, queryHandle+query)
					require.NoError(t, err)

					sink, err := th.QuerySQL(src, nil, "select * from "+destTbl)
					require.NoError(t, err)
					require.Len(t, sink.Recs, 1)
				})
			}
		}
	}
}

// TestCmdSQL_NullText verifies that --format.markdown.null and
// --format.html.null set the text printed for a NULL cell, and that the
// default output doesn't distinguish NULL from an empty string.
func TestCmdSQL_NullText(t *testing.T) {
	t.Parallel()

	const query = `SELECT 1 AS id, '' AS name UNION ALL SELECT 2, NULL`

	testCases := []struct {
		name string
		args []string
		want string
	}{
		{"markdown_default", []string{"--markdown"}, "| 2 |  |\n"},
		{"markdown_null", []string{"--markdown", "--format.markdown.null=(null)"}, "| 2 | (null) |\n"},
		{"markdown_null_escaped", []string{"--markdown", "--format.markdown.null=a|b"}, "| 2 | a&vert;b |\n"},
		{"html_default", []string{"--html"}, "      <td>2</td>\n      <td></td>\n"},
		{"html_null", []string{"--html", "--format.html.null=<null>"}, "      <td>2</td>\n      <td>&lt;null&gt;</td>\n"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(sakila.SL3)
			tr := testrun.New(th.Context, t, nil).Add(*src)
			require.NoError(t, tr.Exec(append([]string{"sql"}, append(tc.args, query)...)...))

			out := tr.OutString() + "\n" // OutString is trimmed.
			require.Contains(t, out, tc.want)
			if strings.HasPrefix(tc.name, "markdown") {
				// The empty-string row never changes.
				require.Contains(t, out, "| 1 |  |\n")
			} else {
				require.Contains(t, out, "      <td>1</td>\n      <td></td>\n")
			}
		})
	}
}
