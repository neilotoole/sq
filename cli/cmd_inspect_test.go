package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/require"
	gokeyring "github.com/zalando/go-keyring"

	"github.com/neilotoole/sq/cli"
	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

func TestCmdInspect_DBPropertiesParity(t *testing.T) {
	for _, handle := range append(sakila.SQLAll(), sakila.CSVActor) {
		t.Run(handle, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(handle)
			for _, fm := range []format.Format{format.JSON, format.YAML} {
				t.Run(fm.String(), func(t *testing.T) {
					checkInspectPropertiesParity(t, th.Context, src, fm)
				})
			}
		})
	}
}

func checkInspectPropertiesParity(t *testing.T, ctx context.Context, src *source.Source, fm format.Format) {
	t.Helper()
	base := testrun.New(ctx, t, nil).Hush().Add(*src)
	inspect := func(flags ...string) map[string]any {
		t.Helper()
		tr := testrun.New(ctx, t, base)
		args := append([]string{"inspect", src.Handle, "--" + fm.String(), "-M"}, flags...)
		require.NoError(t, tr.Exec(args...))
		var result map[string]any
		if fm == format.JSON {
			dec := json.NewDecoder(bytes.NewReader(tr.Out.Bytes()))
			dec.UseNumber()
			require.NoError(t, dec.Decode(&result))
		} else {
			require.NoError(t, ioz.UnmarshallYAML(tr.Out.Bytes(), &result))
		}
		return result
	}
	// Start each comparison with the same existing ingest cache.
	if src.Handle == sakila.CSVActor {
		inspect("--overview")
	}
	props := inspect("--dbprops")
	if src.Handle == sakila.BQ {
		require.Equal(t, map[string]any{}, props)
	} else {
		require.NotEmpty(t, props)
	}
	for _, mode := range [][]string{nil, {"--overview"}} {
		require.NotContains(t, inspect(mode...), "db_properties")
		md := inspect(append(mode, "-v")...)
		if src.Handle == sakila.BQ {
			require.NotContains(t, md, "db_properties")
			continue
		}
		require.IsType(t, map[string]any{}, md["db_properties"])
		requireMatchingProperties(t, src.Handle, props, md["db_properties"].(map[string]any))
		if src.Handle == sakila.Cass {
			require.Equal(t, props["cluster_name"], md["catalog"])
		}
	}
}

func requireMatchingProperties(t *testing.T, handle string, want, got map[string]any) {
	t.Helper()
	require.Len(t, got, len(want))
	for name, value := range want {
		require.Contains(t, got, name)
		// SHOW VARIABLES includes the current time, connection and
		// statement IDs, and random seeds. These vary between sessions.
		if (handle == sakila.My || handle == sakila.Maria) &&
			slices.Contains([]string{"timestamp", "pseudo_thread_id", "statement_id", "rand_seed1", "rand_seed2"}, name) {
			continue
		}
		if handle == sakila.RQ {
			// Other packages create and drop tables in the shared rqlite
			// database between requests. Check the counters' types and
			// compare the entry for a permanent Sakila table.
			switch name {
			case "data_version", "schema_version", "page_count", "freelist_count":
				require.NotNil(t, value, name)
				require.IsType(t, value, got[name], name)
				continue
			case "table_list":
				require.Equal(t, actorTableEntry(t, value), actorTableEntry(t, got[name]))
				continue
			case "module_list":
				require.Equal(t, nativeModules(t, value), nativeModules(t, got[name]))
				continue
			}
		}
		require.True(t, reflect.DeepEqual(value, got[name]), "different setting: %s", name)
	}
}

func actorTableEntry(t *testing.T, value any) map[string]any {
	t.Helper()
	require.IsType(t, []any{}, value)
	for _, entry := range value.([]any) {
		require.IsType(t, map[string]any{}, entry)
		row := entry.(map[string]any)
		if row["schema"] == "main" && row["name"] == sakila.TblActor {
			return row
		}
	}
	t.Fatal("main.actor missing from table_list")
	return nil
}

func nativeModules(t *testing.T, value any) []string {
	t.Helper()
	// rqlite's SQLite engine registers pragma modules on demand. Other
	// requests can register them between the two settings snapshots.
	require.IsType(t, []any{}, value)
	var names []string
	for _, entry := range value.([]any) {
		require.IsType(t, "", entry)
		if module := entry.(string); !strings.HasPrefix(module, "pragma_") {
			names = append(names, module)
		}
	}
	return names
}

func TestCmdInspect_DuckDBRepository(t *testing.T) {
	path := filepath.Join(tu.TempDir(t), "repo.duckdb")
	require.NoError(t, ioz.CopyFile(path, proj.Abs("drivers/duckdb/testdata/empty.duckdb"), true))
	src := testh.MakeDuckDBSource("@repo", path)
	src.Location = src.Location.WithText(src.Location.Reveal() +
		"?custom_extension_repository=https%3A%2F%2Fsample%3Asynthetic%40example.invalid%2Frepo")
	tr := testrun.New(t.Context(), t, nil).Hush().Add(*src)
	require.NoError(t, tr.Exec("inspect", src.Handle, "--overview", "-v", "--json", "-M"))
	require.NotContains(t, tr.OutString(), "synthetic")
	var md metadata.Source
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), &md))
	require.Equal(t, stringz.Redacted, md.DBProperties["custom_extension_repository"])
}

func TestCmdInspect_DBPropertiesOnlyWhenRequested(t *testing.T) {
	th := testh.New(t)
	src := source.Source{
		Handle:   "@badprops",
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+tu.TempFile(t, "props.db")),
	}
	db := th.OpenDB(&src)
	_, err := db.ExecContext(th.Context, "CREATE TABLE pragma_pragma_list(name)")
	require.NoError(t, err)
	for _, tc := range []struct {
		flags   []string
		wantErr bool
	}{
		{[]string{"--json", "--overview"}, false},
		{[]string{"-v", "--overview"}, false},
		{[]string{"-v", "--markdown", "--overview"}, false},
		{[]string{"-v", "--json", "--overview"}, true},
		{[]string{"-v", "--yaml", "--overview"}, true},
		{[]string{"--dbprops"}, true},
	} {
		tr := testrun.New(th.Context, t, nil).Hush().Add(src)
		err = tr.Exec(append([]string{"inspect", src.Handle, "-M"}, tc.flags...)...)
		if tc.wantErr {
			require.ErrorContains(t, err, "'pragma_pragma_list' is not a function", "%v", tc.flags)
		} else {
			require.NoError(t, err, "%v", tc.flags)
		}
	}
}

// TestCmdInspect_EnrichmentMetadata_JSON confirms that sq inspect surfaces the
// full enrichment pipeline through the CLI JSON path. It creates a fresh temp
// SQLite DB (no fixture, no network), populates it with:
//   - a table with an AUTOINCREMENT PK, a REAL column with a CHECK constraint,
//     and a GENERATED (virtual) column
//   - an AFTER INSERT trigger on that table
//   - a view over the table
//
// then runs sq inspect --json and asserts that the unmarshalled
// *metadata.Source carries the expected enrichment fields:
//   - PK column AutoIncrement == true
//   - generated column Generated == true with non-empty GeneratedExpr
//   - table CheckConstraints is non-empty and references the constrained column
//   - table Triggers is non-empty with Timing == "AFTER" and Events containing "INSERT"
//   - view ViewDefinition is non-empty
func TestCmdInspect_EnrichmentMetadata_JSON(t *testing.T) {
	t.Parallel()

	// Create a fresh SQLite DB file; SQLite creates the file on first open.
	dbPath := tu.TempFile(t, "enrichment_test.db")
	const handle = "@enrich_test"
	src := source.Source{
		Handle:   handle,
		Location: location.Parse(drivertype.SQLite, "sqlite3://"+dbPath),
	}

	th := testh.New(t)
	db := th.OpenDB(&src)

	// Table: AUTOINCREMENT PK, constrained REAL, and a virtual generated column.
	_, err := db.ExecContext(th.Context, `
		CREATE TABLE enrich_tbl (
			id      INTEGER PRIMARY KEY AUTOINCREMENT,
			amount  REAL    NOT NULL CHECK(amount > 0),
			doubled REAL    GENERATED ALWAYS AS (amount * 2) VIRTUAL
		)`)
	require.NoError(t, err)

	// Trigger: fires AFTER INSERT.
	_, err = db.ExecContext(th.Context, `
		CREATE TRIGGER enrich_trig
		AFTER INSERT ON enrich_tbl
		BEGIN
			SELECT 1;
		END`)
	require.NoError(t, err)

	// View over the table.
	_, err = db.ExecContext(th.Context, `
		CREATE VIEW enrich_view AS SELECT id, doubled FROM enrich_tbl`)
	require.NoError(t, err)

	// Build a testrun sharing the same source.
	tr := testrun.New(th.Context, t, nil).Hush().Add(src)
	require.NoError(t, tr.Exec("inspect", handle, "--json"))

	srcMeta := &metadata.Source{}
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), srcMeta))

	// Locate the table and view in the metadata.
	var tblMeta, viewMeta *metadata.Table
	for _, tbl := range srcMeta.Tables {
		switch strings.ToLower(tbl.Name) {
		case "enrich_tbl":
			tblMeta = tbl
		case "enrich_view":
			viewMeta = tbl
		}
	}
	require.NotNil(t, tblMeta, "enrich_tbl must appear in inspect JSON")
	require.NotNil(t, viewMeta, "enrich_view must appear in inspect JSON")

	// Column assertions.
	var idCol, doubledCol *metadata.Column
	for _, col := range tblMeta.Columns {
		switch strings.ToLower(col.Name) {
		case "id":
			idCol = col
		case "doubled":
			doubledCol = col
		}
	}
	require.NotNil(t, idCol, "id column must appear in enrich_tbl columns")
	require.NotNil(t, doubledCol, "doubled column must appear in enrich_tbl columns")
	require.True(t, idCol.AutoIncrement, "id column must have AutoIncrement == true")
	require.True(t, doubledCol.Generated, "doubled column must have Generated == true")
	require.Contains(t, doubledCol.GeneratedExpr, "amount",
		"GeneratedExpr must reference the source column")

	// CHECK constraint: the clause must reference the constrained column.
	require.NotEmpty(t, tblMeta.CheckConstraints,
		"enrich_tbl must have at least one check constraint")
	var foundCheck bool
	for _, cc := range tblMeta.CheckConstraints {
		if strings.Contains(cc.Clause, "amount") {
			foundCheck = true
			break
		}
	}
	require.True(t, foundCheck,
		"a check constraint referencing 'amount' must be present in enrich_tbl")

	// Trigger: AFTER INSERT.
	require.NotEmpty(t, tblMeta.Triggers,
		"enrich_tbl must have at least one trigger")
	trig := tblMeta.Triggers[0]
	require.Equal(t, "AFTER", strings.ToUpper(trig.Timing),
		"trigger timing must be AFTER")
	require.Contains(t, trig.Events, "INSERT",
		"trigger must fire on INSERT")

	// View definition: must name the base table.
	require.Contains(t, viewMeta.ViewDefinition, "enrich_tbl",
		"ViewDefinition must name the base table")
}

// TestCmdInspect_FKMetadata_JSON pins the end-to-end JSON shape of the
// FK / unique-constraint / index metadata added by #498. It runs against
// every SQL driver that supports foreign keys (i.e. everything except
// ClickHouse) and asserts the canonical sakila edge
// film.language_id → language.language_id round-trips through the CLI
// JSON output, with the matching incoming back-reference on the
// language side. A driver regression that stopped populating
// Table.FK.Outgoing would surface here even if every driver-level test
// still passes.
func TestCmdInspect_FKMetadata_JSON(t *testing.T) {
	testCases := []string{
		sakila.SL3,
		sakila.Duck,
		sakila.Pg,
		sakila.My,
		sakila.Maria,
		sakila.MS,
		sakila.Ora,
	}

	for _, handle := range testCases {
		t.Run(handle, func(t *testing.T) {
			if handle != sakila.SL3 && handle != sakila.Duck {
				tu.SkipShort(t, true)
			}
			t.Parallel()

			th := testh.New(t)
			src := th.Source(handle)
			tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
			require.NoError(t, tr.Exec("inspect", "--json"))

			srcMeta := &metadata.Source{}
			require.NoError(t, json.Unmarshal(tr.Out.Bytes(), srcMeta))

			var film, language *metadata.Table
			for _, tbl := range srcMeta.Tables {
				switch strings.ToLower(tbl.Name) {
				case sakila.TblFilm:
					film = tbl
				case "language":
					language = tbl
				}
			}
			require.NotNil(t, film, "film table missing from %s JSON", handle)
			require.NotNil(t, language, "language table missing from %s JSON", handle)

			require.NotNil(t, film.FK, "film.fk wrapper must be present on %s", handle)
			require.NotEmpty(t, film.FK.Outgoing,
				"film.fk.outgoing must be non-empty on %s", handle)

			var langFK *metadata.ForeignKey
			for _, fk := range film.FK.Outgoing {
				if len(fk.Columns) == 1 && strings.EqualFold(fk.Columns[0], "language_id") {
					langFK = fk
					break
				}
			}
			require.NotNil(t, langFK,
				"film.fk.outgoing should include a single-column FK on language_id (%s)", handle)
			require.Equal(t, "language", strings.ToLower(langFK.RefTable))
			require.Equal(t, []string{"language_id"},
				[]string{strings.ToLower(langFK.RefColumns[0])})

			require.NotNil(t, language.FK,
				"language.fk wrapper must be present (has incoming FKs) on %s", handle)
			require.NotEmpty(t, language.FK.Incoming,
				"language.fk.incoming should include the film FK on %s", handle)
		})
	}
}

// TestCmdInspect_json_yaml tests "sq inspect" for
// the JSON and YAML formats.
func TestCmdInspect_json_yaml(t *testing.T) { //nolint:tparallel
	tu.SkipShort(t, true)

	possibleTbls := append(sakila.AllTbls(), source.MonotableName)
	testCases := []struct {
		handle   string
		wantTbls []string
	}{
		{sakila.CSVActor, []string{source.MonotableName}},
		{sakila.TSVActor, []string{source.MonotableName}},
		{sakila.XLSX, sakila.AllTbls()},
		{sakila.SL3, sakila.AllTbls()},
		{sakila.Duck, sakila.AllTbls()},
		{sakila.RQ, sakila.AllTbls()},
		{sakila.Pg, sakila.AllTbls()},
		{sakila.My, sakila.AllTbls()},
		{sakila.Maria, sakila.AllTbls()},
		{sakila.MS, sakila.AllTbls()},
	}

	testFormats := []struct {
		format      format.Format
		unmarshalFn func(data []byte, v any) error
	}{
		{format.JSON, json.Unmarshal},
		{format.YAML, ioz.UnmarshallYAML},
	}

	for _, tf := range testFormats {
		t.Run(tf.format.String(), func(t *testing.T) {
			t.Parallel()

			for _, tc := range testCases {
				t.Run(tc.handle, func(t *testing.T) {
					t.Parallel()

					th := testh.New(t)
					src := th.Source(tc.handle)

					tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
					err := tr.Exec("inspect", fmt.Sprintf("--%s", tf.format))
					require.NoError(t, err)

					srcMeta := &metadata.Source{}
					require.NoError(t, tf.unmarshalFn(tr.Out.Bytes(), srcMeta))
					require.Equal(t, src.Type(), srcMeta.Driver)
					require.Equal(t, src.Handle, srcMeta.Handle)
					require.Equal(t, src.Location.Display(), srcMeta.Location.Reveal())

					gotTableNames := srcMeta.TableNames()
					gotTableNames = lo.Intersect(gotTableNames, possibleTbls)

					for _, wantTblName := range tc.wantTbls {
						require.Contains(t, gotTableNames, wantTblName)
					}

					t.Run("inspect_table", func(t *testing.T) {
						for _, tblName := range gotTableNames {
							t.Run(tblName, func(t *testing.T) {
								tu.SkipShort(t, true)
								tr2 := testrun.New(lg.NewContext(th.Context, lgt.New(t)), t, tr)
								err := tr2.Exec("inspect", "."+tblName, fmt.Sprintf("--%s", tf.format))
								require.NoError(t, err)
								tblMeta := &metadata.Table{}
								require.NoError(t, tf.unmarshalFn(tr2.Out.Bytes(), tblMeta))
								require.Equal(t, tblName, tblMeta.Name)
								require.True(t, len(tblMeta.Columns) > 0)
							})
						}
					})

					t.Run("inspect_overview", func(t *testing.T) {
						t.Logf("Test: sq inspect @src --overview")
						tr2 := testrun.New(lg.NewContext(th.Context, lgt.New(t)), t, tr)
						err := tr2.Exec(
							"inspect",
							tc.handle,
							"--"+flag.InspectOverview,
							fmt.Sprintf("--%s", tf.format),
						)
						require.NoError(t, err)

						srcMeta := &metadata.Source{}
						require.NoError(t, tf.unmarshalFn(tr2.Out.Bytes(), srcMeta))
						require.Equal(t, src.Type(), srcMeta.Driver)
						require.Equal(t, src.Handle, srcMeta.Handle)
						require.Nil(t, srcMeta.Tables)
						require.Zero(t, srcMeta.TableCount)
						require.Zero(t, srcMeta.ViewCount)
						require.NotEmpty(t, srcMeta.Name)
						require.NotEmpty(t, srcMeta.Schema)
						require.NotEmpty(t, srcMeta.FQName)
						require.NotEmpty(t, srcMeta.DBDriver)
						require.NotEmpty(t, srcMeta.DBProduct)
						require.NotEmpty(t, srcMeta.DBVersion)
						if tc.handle == sakila.RQ {
							require.Nil(t, srcMeta.Size, "rqlite shouldn't report a source size")
						} else {
							require.NotNil(t, srcMeta.Size)
							require.NotZero(t, *srcMeta.Size)
						}
					})

					t.Run("inspect_dbprops", func(t *testing.T) {
						t.Logf("Test: sq inspect @src --dbprops")
						tr2 := testrun.New(lg.NewContext(th.Context, lgt.New(t)), t, tr)
						err := tr2.Exec(
							"inspect",
							tc.handle,
							"--"+flag.InspectDBProps,
							"--"+tf.format.String(),
						)
						require.NoError(t, err)

						props := map[string]any{}
						require.NoError(t, tf.unmarshalFn(tr2.Out.Bytes(), &props))
						require.NotEmpty(t, props)
					})
				})
			}
		})
	}
}

// TestCmdInspect_text tests "sq inspect" for
// the text format.
func TestCmdInspect_text(t *testing.T) { //nolint:tparallel
	testCases := []struct {
		handle   string
		wantTbls []string
	}{
		{sakila.CSVActor, []string{source.MonotableName}},
		{sakila.TSVActor, []string{source.MonotableName}},
		{sakila.XLSX, sakila.AllTbls()},
		{sakila.SL3, sakila.AllTbls()},
		{sakila.Duck, sakila.AllTbls()},
		{sakila.Pg, sakila.AllTbls()},
		{sakila.My, sakila.AllTbls()},
		{sakila.Maria, sakila.AllTbls()},
		{sakila.MS, sakila.AllTbls()},
	}

	for _, tc := range testCases {
		t.Run(tc.handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(tc.handle)

			tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
			err := tr.Exec("inspect", fmt.Sprintf("--%s", format.Text))
			require.NoError(t, err)

			output := tr.Out.String()
			require.Contains(t, output, src.Type())
			require.Contains(t, output, src.Handle)
			require.Contains(t, output, src.Location.Display())

			for _, wantTblName := range tc.wantTbls {
				require.Contains(t, output, wantTblName)
			}

			t.Run("inspect_table", func(t *testing.T) {
				for _, tblName := range tc.wantTbls {
					t.Run(tblName, func(t *testing.T) {
						tu.SkipShort(t, true)
						t.Logf("Test: sq inspect .tbl")
						tr2 := testrun.New(th.Context, t, tr)
						err := tr2.Exec("inspect", "."+tblName, fmt.Sprintf("--%s", format.Text))
						require.NoError(t, err)

						output := tr2.Out.String()
						require.Contains(t, output, tblName)
					})
				}
			})

			t.Run("inspect_overview", func(t *testing.T) {
				t.Logf("Test: sq inspect @src --overview")
				tr2 := testrun.New(th.Context, t, tr)
				err := tr2.Exec(
					"inspect",
					tc.handle,
					"--"+flag.InspectOverview,
					"--"+format.Text.String(),
				)
				require.NoError(t, err)
				output := tr2.Out.String()
				require.Contains(t, output, src.Type())
				require.Contains(t, output, src.Handle)
				require.Contains(t, output, src.Location.Display())
			})

			t.Run("inspect_dbprops", func(t *testing.T) {
				t.Logf("Test: sq inspect @src --dbprops")
				tr2 := testrun.New(th.Context, t, tr)
				err := tr2.Exec(
					"inspect",
					tc.handle,
					"--"+flag.InspectDBProps,
					"--"+format.Text.String(),
				)
				require.NoError(t, err)
				output := tr2.Out.String()
				require.NotEmpty(t, output)
			})
		})
	}
}

// TestCmdInspect_markdown exercises the Markdown output format end to
// end against the sakila SQLite source (no Docker required), covering
// whole-source output (with a Mermaid ER diagram), single-table output
// (with a focused diagram), and overview mode (which omits the diagram).
func TestCmdInspect_markdown(t *testing.T) { //nolint:tparallel
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.SL3)
	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
	require.NoError(t, tr.Exec("inspect", "--"+format.Markdown.String()))

	out := tr.Out.String()
	require.Contains(t, out, "# `"+src.Handle+"`\n")
	// A "`sq inspect` @ `<timestamp>`" provenance line is rendered under the
	// title (the CLI stamps Printing with a timestamp; see run.go).
	require.Contains(t, out, "[`sq inspect`](https://sq.io/docs/inspect) @ `")
	require.Contains(t, out, "```mermaid")
	require.Contains(t, out, "erDiagram")
	// Canonical sakila edge: film references language.
	require.Contains(t, out, "language ||--o{ film")
	require.Contains(t, out, "## Tables")
	// Table names are backtick-quoted in their headings.
	require.Contains(t, out, "### `film`")
	// Whole-source diagram is level 2; each table also gets its own
	// focused level-4 diagram.
	require.Contains(t, out, "## Entity Relationship Diagram")
	require.Contains(t, out, "#### Entity Relationship Diagram")

	t.Run("table", func(t *testing.T) {
		tr2 := testrun.New(th.Context, t, tr)
		require.NoError(t, tr2.Exec("inspect", src.Handle+".film_actor", "--"+format.Markdown.String()))
		out := tr2.Out.String()
		require.Contains(t, out, "# `film_actor`")
		require.Contains(t, out, "```mermaid")
		require.Contains(t, out, "| Column | Type | Nullable | PK | FK |")
		// Foreign keys render as a single anchored "Relationship" column
		// (this table's column → referenced, or ← referencing).
		require.Contains(t, out, "**Foreign keys:**")
		require.Contains(t, out, "| Relationship (→ references · ← referenced by) | Constraint | On update | On delete |")
		require.Contains(t, out, "`actor_id` → ")
		// Indexes render as a table too (film_actor has a primary index).
		require.Contains(t, out, "**Indexes:**")
		require.Contains(t, out, "| Index | Columns | Unique | Primary | Type |")
	})

	t.Run("overview", func(t *testing.T) {
		tr2 := testrun.New(th.Context, t, tr)
		require.NoError(t, tr2.Exec(
			"inspect", sakila.SL3, "--"+flag.InspectOverview, "--"+format.Markdown.String(),
		))
		out := tr2.Out.String()
		require.Contains(t, out, "# `"+src.Handle+"`\n")
		require.NotContains(t, out, "```mermaid")
		require.NotContains(t, out, "## Tables")
	})
}

// TestCmdInspect_html exercises the HTML output format for "sq inspect"
// against the sakila SQLite source (no Docker required), via both the
// --html boolean flag and the generic --format=html flag. The default
// (non-embedded) document loads Mermaid.js from a CDN.
func TestCmdInspect_html(t *testing.T) { //nolint:tparallel
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.SL3)

	for name, args := range map[string][]string{
		"bool_flag":   {"inspect", "--" + flag.HTML},
		"format_flag": {"inspect", "--format=html"},
	} {
		t.Run(name, func(t *testing.T) {
			tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
			require.NoError(t, tr.Exec(args...))
			out := tr.Out.String()
			require.Contains(t, out, "<!doctype html>")
			require.Contains(t, out, "<h1>"+src.Handle+"</h1>")
			require.Contains(t, out, `<h2 id="tables" class="sq-tables">`)
			require.Contains(t, out, `<pre class="mermaid">`)
			// Canonical sakila edge: film references language.
			require.Contains(t, out, "language ||--o{ film")
			// Default output (embed=false) loads Mermaid from a CDN.
			require.Contains(t, out, "cdn.jsdelivr.net/npm/mermaid@11")
		})
	}
}

// TestCmdInspect_mermaidERD exercises the "mermaid-erd" output format
// against the sakila SQLite source (no Docker required). It emits bare
// Mermaid erDiagram source — no Markdown fence, no HTML wrapper — for
// whole-source and single-table inspection, and errors for operations
// (such as overview) that have no diagram representation.
func TestCmdInspect_mermaidERD(t *testing.T) { //nolint:tparallel
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.SL3)
	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
	require.NoError(t, tr.Exec("inspect", "--format="+format.MermaidERD.String()))

	out := tr.Out.String()
	require.True(t, strings.HasPrefix(out, "erDiagram"),
		"output should be bare Mermaid source starting with erDiagram")
	// Canonical sakila edge: film references language.
	require.Contains(t, out, "language ||--o{ film")
	// No Markdown fence and no HTML wrapper — just the diagram.
	require.NotContains(t, out, "```mermaid")
	require.NotContains(t, out, "<!doctype html>")

	t.Run("table", func(t *testing.T) {
		tr2 := testrun.New(th.Context, t, tr)
		require.NoError(t, tr2.Exec(
			"inspect", src.Handle+".film_actor", "-f", format.MermaidERD.String(),
		))
		out := tr2.Out.String()
		require.True(t, strings.HasPrefix(out, "erDiagram"))
		require.Contains(t, out, "film_actor {")
		require.NotContains(t, out, "```mermaid")
	})

	t.Run("overview", func(t *testing.T) {
		tr2 := testrun.New(th.Context, t, tr)
		err := tr2.Exec(
			"inspect", sakila.SL3, "--"+flag.InspectOverview, "-f", format.MermaidERD.String(),
		)
		require.Error(t, err)
		require.Contains(t, err.Error(), "mermaid-erd")
	})
}

// TestCmdInspect_svgERD exercises the "svg-erd" output format against the
// sakila SQLite source (no Docker required). It renders the schema ERD to an
// SVG image — valid SVG markup carrying the table names — for whole-source
// and single-table inspection.
func TestCmdInspect_svgERD(t *testing.T) { //nolint:tparallel
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.SL3)
	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
	require.NoError(t, tr.Exec("inspect", "--format="+format.SVGERD.String()))

	out := tr.Out.String()
	require.Contains(t, out, "<svg", "output should be SVG markup")
	require.Contains(t, out, "film")
	require.Contains(t, out, "language")
	// Not the Mermaid source, Markdown, or HTML wrapper.
	require.NotContains(t, out, "erDiagram")
	require.NotContains(t, out, "```mermaid")

	t.Run("table", func(t *testing.T) {
		tr2 := testrun.New(th.Context, t, tr)
		require.NoError(t, tr2.Exec(
			"inspect", src.Handle+".film_actor", "-f", format.SVGERD.String(),
		))
		out := tr2.Out.String()
		require.Contains(t, out, "<svg")
		require.Contains(t, out, "film_actor")
	})
}

// TestCmdInspect_pngERD exercises the "png-erd" output format. PNG is binary,
// so it requires a file target (-o/--output); the rendered file must decode
// as a non-empty PNG image.
func TestCmdInspect_pngERD(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.SL3)
	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)

	outputFile := filepath.Join(tu.TempDir(t), "out")

	require.NoError(t, tr.Exec(
		"inspect", "--format="+format.PNGERD.String(), "-o", outputFile,
	))

	// Nothing should have been written to stdout.
	require.Empty(t, tr.Out.String())

	got, err := os.ReadFile(outputFile)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(string(got), "\x89PNG\r\n\x1a\n"),
		"output file should start with the PNG magic bytes")
	img, err := png.Decode(bytes.NewReader(got))
	require.NoError(t, err)
	require.Positive(t, img.Bounds().Dx())
	require.Positive(t, img.Bounds().Dy())
}

// TestErrBinaryFormatToTerminal pins the guard that refuses to write the
// binary png-erd format to a terminal: it errors only for png-erd, only when
// no file target is set, and only when stdout is a terminal. svg-erd (text)
// and any non-terminal destination are always allowed.
func TestErrBinaryFormatToTerminal(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name             string
		fm               format.Format
		fileOutputSet    bool
		stdoutIsTerminal bool
		wantErr          bool
	}{
		{"png_to_terminal", format.PNGERD, false, true, true},
		{"png_to_terminal_with_output", format.PNGERD, true, true, false},
		{"png_to_pipe", format.PNGERD, false, false, false},
		{"svg_to_terminal", format.SVGERD, false, true, false},
		{"text_to_terminal", format.Text, false, true, false},
		{"json_to_terminal", format.JSON, false, true, false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := cli.ErrBinaryFormatToTerminal(tc.fm, tc.fileOutputSet, tc.stdoutIsTerminal)
			if tc.wantErr {
				require.Error(t, err)
				require.Contains(t, err.Error(), format.PNGERD.String())
				return
			}
			require.NoError(t, err)
		})
	}
}

// TestCmdInspect_formatFlag verifies that the generic --format / -f flag
// selects the inspect output format, matching the query command's
// behavior — not just the per-format boolean flags such as --markdown.
func TestCmdInspect_formatFlag(t *testing.T) { //nolint:tparallel
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.SL3)

	// Each spelling of the flag should yield the Markdown document.
	for name, args := range map[string][]string{
		"long":        {"inspect", "--format", "markdown"},
		"long_equals": {"inspect", "--format=markdown"},
		"short":       {"inspect", "-f", "markdown"},
	} {
		t.Run(name, func(t *testing.T) {
			tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
			require.NoError(t, tr.Exec(args...))
			out := tr.Out.String()
			require.Contains(t, out, "# `"+src.Handle+"`\n")
			require.Contains(t, out, "```mermaid")
			require.Contains(t, out, "## Tables")
		})
	}

	// A non-default format selected via -f routes correctly too.
	t.Run("json", func(t *testing.T) {
		tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
		require.NoError(t, tr.Exec("inspect", "-f", "json"))
		md := &metadata.Source{}
		require.NoError(t, json.Unmarshal(tr.Out.Bytes(), md))
		require.Equal(t, src.Handle, md.Handle)
	})

	// An explicit boolean format flag still wins over --format.
	t.Run("bool_flag_precedence", func(t *testing.T) {
		tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
		require.NoError(t, tr.Exec("inspect", "--format", "markdown", "--"+flag.JSON))
		md := &metadata.Source{}
		require.NoError(t, json.Unmarshal(tr.Out.Bytes(), md))
		require.Equal(t, src.Handle, md.Handle)
	})
}

// TestCmdInspect_OutputFlag verifies that "sq inspect --output=<file>"
// writes the metadata document to the file instead of stdout.
func TestCmdInspect_OutputFlag(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.SL3)
	tr := testrun.New(th.Context, t, nil).Add(*src)

	outputFile := filepath.Join(tu.TempDir(t), "out")

	require.NoError(t, tr.Exec(
		"inspect", "--"+format.Markdown.String(), "-o", outputFile,
	))

	// Nothing should have been written to stdout.
	require.Empty(t, tr.Out.String())

	got, err := os.ReadFile(outputFile)
	require.NoError(t, err)
	out := string(got)
	require.Contains(t, out, "# `"+src.Handle+"`\n")
	require.Contains(t, out, "```mermaid")
	require.Contains(t, out, "## Tables")
}

func TestCmdInspect_smoke(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)

	tr := testrun.New(th.Context, t, nil)
	err := tr.Exec("inspect")
	require.Error(t, err, "should fail because no active src")

	tr = testrun.New(th.Context, t, nil)
	tr.Add(*src) // now have an active src

	err = tr.Exec("inspect", "--json")
	require.NoError(t, err, "should pass because there is an active src")

	md := &metadata.Source{}
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), md))
	require.Equal(t, drivertype.SQLite, md.Driver)
	require.Equal(t, sakila.SL3, md.Handle)
	require.Equal(t, src.Location.Display(), md.Location.Reveal())
	require.Equal(t, sakila.AllTblsViews(), md.TableNames())

	// Try one more source for good measure
	tr = testrun.New(th.Context, t, nil)
	src = th.Source(sakila.CSVActor)
	tr.Add(*src)

	err = tr.Exec("inspect", "--json", src.Handle)
	require.NoError(t, err)

	md = &metadata.Source{}
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), md))
	require.Equal(t, drivertype.CSV, md.Driver)
	require.Equal(t, sakila.CSVActor, md.Handle)
	require.Equal(t, src.Location.Reveal(), md.Location.Reveal())
	require.Equal(t, []string{source.MonotableName}, md.TableNames())
}

func TestCmdInspect_stdin(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		fpath    string
		wantType drivertype.Type
		// wantLocPrefix is the expected prefix of md.Location. For
		// document drivers (CSV/TSV) it's the entire @stdin handle. For
		// file-backed SQL drivers (SQLite/DuckDB), the stdin handler in
		// cli/source.go copies the stdin bytes to a temp file and
		// rewrites the location to e.g. "duckdb:///tmp/stdin_*.db" —
		// in that case wantLocPrefix is just the scheme.
		wantLocPrefix string
		// wantTblContains is a table name that md.TableNames() must
		// contain. For document drivers this is source.MonotableName;
		// for sakila fixtures it's a representative table.
		wantTblContains string
		wantErr         bool
	}{
		{
			fpath:           proj.Abs(sakila.PathCSVActor),
			wantType:        drivertype.CSV,
			wantTblContains: source.MonotableName,
			wantLocPrefix:   source.StdinHandle,
		},
		{
			fpath:           proj.Abs(sakila.PathTSVActor),
			wantType:        drivertype.TSV,
			wantTblContains: source.MonotableName,
			wantLocPrefix:   source.StdinHandle,
		},
		{
			fpath:           proj.Abs(sakila.PathDuck),
			wantType:        drivertype.DuckDB,
			wantTblContains: "actor",
			wantLocPrefix:   "duckdb://",
		},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.fpath), func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			f, err := os.Open(tc.fpath) // Files.AddStdin takes ownership; Files.Close closes f
			require.NoError(t, err)

			tr := testrun.New(ctx, t, nil)
			tr.Run.Stdin = f

			err = tr.Exec("inspect", "--json")
			if tc.wantErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err, "should read from stdin")

			md := &metadata.Source{}
			require.NoError(t, json.Unmarshal(tr.Out.Bytes(), md))
			require.Equal(t, tc.wantType, md.Driver)
			require.Equal(t, source.StdinHandle, md.Handle)
			require.True(t, strings.HasPrefix(md.Location.Reveal(), tc.wantLocPrefix),
				"expected Location to start with %q, got %q", tc.wantLocPrefix, md.Location.Reveal())
			require.Contains(t, md.TableNames(), tc.wantTblContains)
		})
	}
}

// TestCmdInspect_stdin_ingestDriver verifies that --ingest.driver sets the
// driver inspect uses for piped data. A CSV with only one column isn't
// detected, and the flag makes it readable. A two-column CSV with three rows
// is detected. Comma-separated values in a single TSV column are detected as
// CSV, and the flag overrides that. Automatic detection samples more rows
// when CSV and TSV tie.
func TestCmdInspect_stdin_ingestDriver(t *testing.T) {
	t.Parallel()

	const (
		twoColCSV    = "name,score\nalice,90\nbob,85\n"
		singleColCSV = "name\nalice\nbob\n"
		commaTSV     = "street,city,state\n1 Main St,Springfield,IL\n2 Oak Ave,Portland,OR\n"
	)

	testCases := []struct {
		name     string
		data     string
		args     []string
		wantErr  string
		wantType drivertype.Type
		wantCols int
	}{
		{
			name:    "undetected",
			data:    singleColCSV,
			args:    []string{"inspect", "--json"},
			wantErr: "unable to detect type of stdin",
		},
		{
			name:     "undetected-flag",
			data:     singleColCSV,
			args:     []string{"inspect", "--json", "--ingest.driver", "csv"},
			wantType: drivertype.CSV,
			wantCols: 1,
		},
		{
			name:     "two-column",
			data:     twoColCSV,
			args:     []string{"inspect", "--json"},
			wantType: drivertype.CSV,
			wantCols: 2,
		},
		{
			name:     "misdetected",
			data:     commaTSV,
			args:     []string{"inspect", "--json"},
			wantType: drivertype.CSV,
			wantCols: 3,
		},
		{
			name:     "misdetected-flag",
			data:     commaTSV,
			args:     []string{"inspect", "--json", "--ingest.driver", "tsv"},
			wantType: drivertype.TSV,
			wantCols: 1,
		},
		{
			name: "delimiters-tie-in-initial-sample",
			data: strings.Repeat("1\tPerson 1\tMain St, Apt 2, Springfield\n", 100) +
				"2\tPerson 2\tOak Ave, Portland\n",
			args:     []string{"inspect", "--json"},
			wantType: drivertype.TSV,
			wantCols: 3,
		},
		{
			name: "delimiters-still-tie",
			data: "1\tPerson 1\tMain St, Apt 2, Springfield\n" +
				"2\tPerson 2\tOak Ave, Unit 3, Portland\n",
			args:     []string{"inspect", "--json"},
			wantType: drivertype.CSV,
			wantCols: 3,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fpath := filepath.Join(tu.TempDir(t), "stdin.txt")
			require.NoError(t, os.WriteFile(fpath, []byte(tc.data), 0o600))

			ctx := context.Background()
			f, err := os.Open(fpath) // Files.AddStdin takes ownership; Files.Close closes f
			require.NoError(t, err)

			tr := testrun.New(ctx, t, nil)
			tr.Run.Stdin = f

			err = tr.Exec(tc.args...)
			if tc.wantErr != "" {
				require.Error(t, err)
				require.ErrorContains(t, err, tc.wantErr)
				require.NotContains(t, err.Error(), "--driver")
				return
			}

			require.NoError(t, err)
			md := &metadata.Source{}
			require.NoError(t, json.Unmarshal(tr.Out.Bytes(), md))
			require.Equal(t, tc.wantType, md.Driver)
			require.Equal(t, source.StdinHandle, md.Handle)
			require.Equal(t, []string{source.MonotableName}, md.TableNames())
			require.Len(t, md.Tables[0].Columns, tc.wantCols)
		})
	}
}

// TestCmdInspect_stdin_ingestFlags verifies that inspect takes the ingest
// flags the query commands take, so that piped data that needs one is read
// as a query reads it. Previously each was an unknown flag. See #1709.
func TestCmdInspect_stdin_ingestFlags(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		data     string
		args     []string
		wantCols []string
	}{
		{
			name:     "delim",
			data:     "a;b\n1;2\n3;4\n",
			args:     []string{"--driver.csv.delim", "semi"},
			wantCols: []string{"a", "b"},
		},
		{
			name:     "no_header",
			data:     "x,y\n1,2\n3,4\n",
			args:     []string{"--ingest.header=false"},
			wantCols: []string{"A", "B"},
		},
		{
			name:     "header",
			data:     "x,y\n1,2\n3,4\n",
			args:     []string{"--ingest.header"},
			wantCols: []string{"x", "y"},
		},
		{
			name:     "empty_as_null",
			data:     "x,y\n1,\n3,4\n",
			args:     []string{"--driver.csv.empty-as-null"},
			wantCols: []string{"x", "y"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fpath := filepath.Join(tu.TempDir(t), "stdin.txt")
			require.NoError(t, os.WriteFile(fpath, []byte(tc.data), 0o600))
			f, err := os.Open(fpath) // Files.AddStdin takes ownership; Files.Close closes f
			require.NoError(t, err)

			tr := testrun.New(context.Background(), t, nil)
			tr.Run.Stdin = f

			args := append([]string{"inspect", "--json", "--ingest.driver", "csv"}, tc.args...)
			require.NoError(t, tr.Exec(args...))

			md := &metadata.Source{}
			require.NoError(t, json.Unmarshal(tr.Out.Bytes(), md))
			require.Equal(t, []string{source.MonotableName}, md.TableNames())
			var gotCols []string
			for _, col := range md.Tables[0].Columns {
				gotCols = append(gotCols, col.Name)
			}
			require.Equal(t, tc.wantCols, gotCols)
		})
	}
}

// TestCmdInspect_stdin_withArg verifies that piped data is the @stdin
// source, and the active source, when inspect is given an argument, as for
// the query command. Previously inspect read stdin only without an argument:
// @stdin couldn't be named, and --ingest.driver was silently ignored. See
// #1709.
func TestCmdInspect_stdin_withArg(t *testing.T) {
	t.Parallel()

	// sq detects this two-column CSV, so --ingest.driver is exercised with
	// data it can't detect (a single column), and shows that the flag reaches
	// the piped data.
	const (
		twoColCSV    = "name,score\nalice,90\nbob,85\n"
		singleColCSV = "name\nalice\nbob\n"
	)

	testCases := []struct {
		name    string
		data    string // Defaults to twoColCSV.
		args    []string
		wantErr string
		// wantTable is the table the output must describe, else the source.
		wantTable string
	}{
		{name: "handle", args: []string{"inspect", "--json", "@stdin", "--ingest.driver", "csv"}},
		{
			name:      "handle_table",
			args:      []string{"inspect", "--json", "@stdin.data", "--ingest.driver", "csv"},
			wantTable: source.MonotableName,
		},
		{
			name:      "active_table",
			args:      []string{"inspect", "--json", ".data", "--ingest.driver", "csv"},
			wantTable: source.MonotableName,
		},
		{
			// The flag is no longer ignored: without it, the data isn't
			// detected, as with no argument.
			name:    "handle_table_undetected",
			data:    singleColCSV,
			args:    []string{"inspect", "--json", "@stdin.data"},
			wantErr: "unable to detect type of stdin",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			data := tc.data
			if data == "" {
				data = twoColCSV
			}
			fpath := filepath.Join(tu.TempDir(t), "stdin.txt")
			require.NoError(t, os.WriteFile(fpath, []byte(data), 0o600))
			f, err := os.Open(fpath) // Files.AddStdin takes ownership; Files.Close closes f
			require.NoError(t, err)

			tr := testrun.New(context.Background(), t, nil)
			tr.Run.Stdin = f

			err = tr.Exec(tc.args...)
			if tc.wantErr != "" {
				require.Error(t, err)
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)

			if tc.wantTable != "" {
				tbl := &metadata.Table{}
				require.NoError(t, json.Unmarshal(tr.Out.Bytes(), tbl))
				require.Equal(t, tc.wantTable, tbl.Name)
				require.Len(t, tbl.Columns, 2)
				return
			}
			md := &metadata.Source{}
			require.NoError(t, json.Unmarshal(tr.Out.Bytes(), md))
			require.Equal(t, drivertype.CSV, md.Driver)
			require.Equal(t, source.StdinHandle, md.Handle)
		})
	}
}

// TestCmdInspect_stdin_otherSource verifies that a target naming another
// source inspects that source without reading stdin, whatever stdin holds:
// detectable data, an empty pipe, or text no driver detects. A shell loop such
// as `sq ls -H | while read h; do sq inspect "$h"; done` relies on it.
func TestCmdInspect_stdin_otherSource(t *testing.T) {
	t.Parallel()

	csvData, err := os.ReadFile(proj.Abs(sakila.PathCSVActor))
	require.NoError(t, err)

	testCases := []struct {
		name  string
		input []byte
	}{
		{"csv", csvData},
		{"empty", nil},
		{"undetectable", []byte("not csv\n")},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			src := th.Source(sakila.SL3)

			r, w, err := os.Pipe()
			require.NoError(t, err)
			go func() {
				_, _ = w.Write(tc.input)
				_ = w.Close()
			}()
			t.Cleanup(func() { _ = r.Close() })

			tr := testrun.New(th.Context, t, nil).Add(*src)
			tr.Run.Stdin = r
			require.NoError(t, tr.Exec("inspect", "--json", src.Handle+"."+sakila.TblActor))

			tbl := &metadata.Table{}
			require.NoError(t, json.Unmarshal(tr.Out.Bytes(), tbl))
			require.Equal(t, sakila.TblActor, tbl.Name)
			require.Len(t, tbl.Columns, len(sakila.TblActorCols()))
		})
	}
}

// TestCmdInspect_mode_schemata_override verifies that, with a schema override,
// the active schema of --schemata is the one that source inspect reports. On
// SQL Server, Oracle and ClickHouse, the override doesn't change the
// connection's current schema.
func TestCmdInspect_mode_schemata_override(t *testing.T) {
	for _, tc := range []struct{ handle, override, want string }{
		{sakila.Pg, "information_schema", "information_schema"},
		{sakila.My, "information_schema", "information_schema"},
		{sakila.MS, "Information_Schema", "INFORMATION_SCHEMA"},
		{sakila.Ora, "audsys", "AUDSYS"},
		{sakila.CH, "information_schema", "information_schema"},
	} {
		t.Run(tc.handle, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(tc.handle).Clone()
			src.Schema = tc.override

			tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
			require.NoError(t, tr.Exec("inspect", "--schemata", "--json"))
			var active []string
			for _, schma := range tr.BindSliceMap() {
				if isActive, _ := schma["active"].(bool); isActive {
					active = append(active, schma["schema"].(string))
				}
			}
			require.Equal(t, []string{tc.want}, active)

			tr = testrun.New(th.Context, t, nil).Hush().Add(*src)
			require.NoError(t, tr.Exec("inspect", "--overview", "--json"))
			require.Equal(t, tc.want, tr.BindMap()["schema"])
		})
	}
}

func TestCmdInspect_mode_schemata(t *testing.T) {
	active := new(true)

	type schema struct {
		Name    string `json:"schema" yaml:"schema"`
		Catalog string `json:"catalog" yaml:"catalog"`
		Owner   string `json:"owner,omitempty" yaml:"owner,omitempty"`
		Active  *bool  `json:"active" yaml:"active"`
	}

	// withoutSchema returns schemas with any entry named name removed. It's
	// used to drop the "sys" schema expectation on MySQL < 5.7, where it
	// doesn't exist.
	withoutSchema := func(schemas []schema, name string) []schema {
		out := make([]schema, 0, len(schemas))
		for _, s := range schemas {
			if s.Name != name {
				out = append(out, s)
			}
		}
		return out
	}

	testCases := []struct {
		handle       string
		wantSchemata []schema
	}{
		{
			handle: sakila.SL3,
			wantSchemata: []schema{
				{Name: "main", Catalog: "default", Active: active},
			},
		},
		{
			handle: sakila.Duck,
			wantSchemata: []schema{
				{Name: "main", Catalog: "sakila", Owner: "duckdb", Active: active},
			},
		},
		{
			handle: sakila.Pg,
			wantSchemata: []schema{
				{Name: "information_schema", Catalog: "sakila", Owner: "sakila"},
				{Name: "pg_catalog", Catalog: "sakila", Owner: "sakila"},
				{Name: "public", Catalog: "sakila", Owner: "sakila", Active: active},
			},
		},
		{
			handle: sakila.MS,
			wantSchemata: []schema{
				{Name: "INFORMATION_SCHEMA", Catalog: "sakila", Owner: "INFORMATION_SCHEMA"},
				{Name: "dbo", Catalog: "sakila", Owner: "dbo", Active: active},
				{Name: "sys", Catalog: "sakila", Owner: "sys"},
			},
		},
		{
			handle: sakila.My,
			wantSchemata: []schema{
				{Name: "information_schema", Catalog: "def", Owner: ""},
				{Name: "mysql", Catalog: "def", Owner: ""},
				{Name: "sakila", Catalog: "def", Owner: "", Active: active},
				{Name: "sys", Catalog: "def", Owner: ""},
			},
		},
		{
			handle: sakila.Maria,
			wantSchemata: []schema{
				{Name: "information_schema", Catalog: "def", Owner: ""},
				{Name: "mysql", Catalog: "def", Owner: ""},
				{Name: "sakila", Catalog: "def", Owner: "", Active: active},
				{Name: "sys", Catalog: "def", Owner: ""},
			},
		},
		{
			handle: sakila.Ora,
			wantSchemata: []schema{
				{Name: "SAKILA", Catalog: "SAKILA", Active: active},
			},
		},
	}

	for _, fm := range []format.Format{format.JSON, format.YAML, format.Text} {
		t.Run(fm.String(), func(t *testing.T) {
			for _, tc := range testCases {
				t.Run(tc.handle, func(t *testing.T) {
					th := testh.New(t)
					src := th.Source(tc.handle)

					tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
					err := tr.Exec("inspect", "--"+flag.InspectSchemata, "--"+fm.String())
					require.NoError(t, err)
					var gotSchemata []schema

					switch fm { //nolint:exhaustive
					case format.JSON:
						tr.Bind(&gotSchemata)
					case format.YAML:
						tr.BindYAML(&gotSchemata)
					case format.Text:
						t.Logf("\n%s", tr.OutString())
						// Return early because we can't be bothered to parse text output
						return
					}

					want := tc.wantSchemata
					if tc.handle == sakila.My && !th.DBSemverAtLeast(sakila.My, "v5.7.0") {
						// The "sys" schema was introduced in MySQL 5.7.
						want = withoutSchema(want, "sys")
					}
					for i, s := range want {
						require.Contains(t, gotSchemata, s, "wantSchemata[%d]", i)
					}
				})
			}
		})
	}
}

func TestCmdInspect_mode_catalogs(t *testing.T) {
	active := new(true)
	type catalog struct {
		Catalog string `json:"catalog" yaml:"catalog"`
		Active  *bool  `json:"active,omitempty" yaml:"active,omitempty"`
	}

	testCases := []struct {
		handle       string
		wantCatalogs []catalog
	}{
		// SQLite has no catalogs; sq reports the "default" placeholder.
		{
			handle: sakila.SL3,
			wantCatalogs: []catalog{
				{Catalog: "default", Active: active},
			},
		},
		{
			handle: sakila.RQ,
			wantCatalogs: []catalog{
				{Catalog: "default", Active: active},
			},
		},
		{
			handle: sakila.Pg,
			wantCatalogs: []catalog{
				{Catalog: "postgres"},
				{Catalog: "sakila", Active: active},
			},
		},
		{
			handle: sakila.MS,
			wantCatalogs: []catalog{
				{Catalog: "master"},
				{Catalog: "model"},
				{Catalog: "msdb"},
				{Catalog: "sakila", Active: active},
				{Catalog: "tempdb"},
			},
		},
		{
			handle: sakila.My,
			wantCatalogs: []catalog{
				{Catalog: "def", Active: active},
			},
		},
		{
			handle: sakila.Maria,
			wantCatalogs: []catalog{
				{Catalog: "def", Active: active},
			},
		},
		{
			handle: sakila.Ora,
			wantCatalogs: []catalog{
				{Catalog: "SAKILA", Active: active},
			},
		},
	}

	for _, fm := range []format.Format{format.JSON, format.YAML, format.Text} {
		t.Run(fm.String(), func(t *testing.T) {
			for _, tc := range testCases {
				t.Run(tc.handle, func(t *testing.T) {
					th := testh.New(t)
					src := th.Source(tc.handle)

					tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
					err := tr.Exec("inspect", "--"+flag.InspectCatalogs, "--"+fm.String())
					require.NoError(t, err)
					var gotCatalogs []catalog

					switch fm { //nolint:exhaustive
					case format.JSON:
						tr.Bind(&gotCatalogs)
					case format.YAML:
						tr.BindYAML(&gotCatalogs)
					case format.Text:
						t.Logf("\n%s", tr.OutString())
						// Return early because we can't be bothered to parse text output
						return
					}

					for i, c := range tc.wantCatalogs {
						require.Contains(t, gotCatalogs, c, "wantCatalogs[%d]", i)
					}
				})
			}
		})
	}
}

// TestCmdInspect_FlagActiveSchema_Placeholder verifies that --src.schema
// validation works for a source whose location is a ${scheme:path}
// placeholder. verifySourceCatalogSchema opens the source directly,
// deliberately bypassing the grip cache, and thereby also bypassing the
// secret resolution that Grips.doOpen performs; it must resolve at the
// call site.
//
// See: https://github.com/neilotoole/sq/issues/783.
func TestCmdInspect_FlagActiveSchema_Placeholder(t *testing.T) {
	const handle = "@sl3_ph"

	th := testh.New(t)
	src := th.Source(sakila.SL3)
	t.Setenv("SQ_TEST_SL3_LOC", src.Location.Reveal())

	tr := testrun.New(th.Context, t, nil)
	tr.Add(source.Source{
		Handle:   handle,
		Location: location.Parse(drivertype.SQLite, "${env:SQ_TEST_SL3_LOC}"),
	})

	err := tr.Exec("inspect", handle, "--src.schema", "main", "--json")
	require.NoError(t, err,
		"--src.schema validation should resolve the placeholder location")

	srcMeta := &metadata.Source{}
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), srcMeta))
	require.Contains(t, srcMeta.TableNames(), sakila.TblActor)
}

// TestCmdInspect_NumericSchema tests "sq inspect --src.schema" with numeric
// and numeric-prefixed schema names. This validates the grammar fix for issue #470.
// See: https://github.com/neilotoole/sq/issues/470
func TestCmdInspect_NumericSchema(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	testCases := []struct {
		name   string
		schema string
	}{
		{"pure_numeric", "98765"},
		{"numeric_prefixed", "123test"},
		{"numeric_with_underscore", "456_inspect"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			ctx := th.Context
			src := th.Source(sakila.Pg)

			// Create a unique schema name for this test.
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
			tblName := "inspect_test_tbl"
			_, err = db.ExecContext(ctx, fmt.Sprintf(`CREATE TABLE %q.%q (id serial PRIMARY KEY, name text)`,
				schemaName, tblName))
			require.NoError(t, err)

			// Insert some test data.
			_, err = db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %q.%q (name) VALUES ('row1'), ('row2')`,
				schemaName, tblName))
			require.NoError(t, err)

			// Run sq inspect with --src.schema pointing to the numeric schema.
			tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
			err = tr.Exec(
				"inspect",
				"--src.schema", schemaName,
				"--json",
			)
			require.NoError(t, err, "sq inspect --src.schema %q should succeed", schemaName)

			// Parse the output.
			srcMeta := &metadata.Source{}
			require.NoError(t, json.Unmarshal(tr.Out.Bytes(), srcMeta))

			// Verify the schema matches our numeric schema.
			require.Equal(t, schemaName, srcMeta.Schema,
				"inspect output should show the numeric schema")

			// Verify our test table appears in the output.
			tblNames := srcMeta.TableNames()
			require.Contains(t, tblNames, tblName,
				"inspect output should contain our test table")

			// Also test inspect of the specific table in the numeric schema.
			tr2 := testrun.New(th.Context, t, nil).Hush().Add(*src)
			err = tr2.Exec(
				"inspect",
				"."+tblName,
				"--src.schema", schemaName,
				"--json",
			)
			require.NoError(t, err, "sq inspect .%s --src.schema %q should succeed", tblName, schemaName)

			tblMeta := &metadata.Table{}
			require.NoError(t, json.Unmarshal(tr2.Out.Bytes(), tblMeta))
			require.Equal(t, tblName, tblMeta.Name,
				"table inspect should return correct table name")
			require.Equal(t, int64(2), tblMeta.RowCount,
				"table inspect should show correct row count")
		})
	}
}

// TestCmdInspect_NumericCatalogSchema tests "sq inspect --src.schema CATALOG.SCHEMA"
// with numeric and numeric-prefixed identifiers in both catalog and schema positions.
// This validates the full CATALOG.SCHEMA parsing flow for issue #470.
// See: https://github.com/neilotoole/sq/issues/470
func TestCmdInspect_NumericCatalogSchema(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	// Test cases with numeric catalog.schema combinations.
	// Note: For PostgreSQL, "catalog" is the database name. Creating databases
	// with numeric names requires special permissions, so we use the existing
	// sakila database as the catalog and test numeric schemas within it.
	testCases := []struct {
		name   string
		schema string
	}{
		{"pure_numeric", "77777"},
		{"numeric_prefixed", "888xyz"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			ctx := th.Context
			src := th.Source(sakila.Pg)

			// Create a unique schema name for this test.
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
			tblName := "catschema_test_tbl"
			_, err = db.ExecContext(ctx, fmt.Sprintf(`CREATE TABLE %q.%q (id serial PRIMARY KEY, val text)`,
				schemaName, tblName))
			require.NoError(t, err)

			// Insert some test data.
			_, err = db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO %q.%q (val) VALUES ('a'), ('b'), ('c')`,
				schemaName, tblName))
			require.NoError(t, err)

			// The catalog for PostgreSQL is the database name.
			// For the sakila test database, this is "sakila".
			catalogSchema := "sakila." + schemaName

			// Run sq inspect with --src.schema in CATALOG.SCHEMA format.
			tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
			err = tr.Exec(
				"inspect",
				"--src.schema", catalogSchema,
				"--json",
			)
			require.NoError(t, err, "sq inspect --src.schema %q should succeed", catalogSchema)

			// Parse the output.
			srcMeta := &metadata.Source{}
			require.NoError(t, json.Unmarshal(tr.Out.Bytes(), srcMeta))

			// Verify the schema matches our numeric schema.
			require.Equal(t, schemaName, srcMeta.Schema,
				"inspect output should show the numeric schema")

			// Verify our test table appears in the output.
			tblNames := srcMeta.TableNames()
			require.Contains(t, tblNames, tblName,
				"inspect output should contain our test table")

			// Also test with --src.schema using just the schema name (no catalog prefix)
			// to confirm both formats work.
			tr2 := testrun.New(th.Context, t, nil).Hush().Add(*src)
			err = tr2.Exec(
				"inspect",
				"."+tblName,
				"--src.schema", schemaName, // schema only, no catalog
				"--json",
			)
			require.NoError(t, err, "sq inspect .%s --src.schema %q should succeed", tblName, schemaName)

			tblMeta := &metadata.Table{}
			require.NoError(t, json.Unmarshal(tr2.Out.Bytes(), tblMeta))
			require.Equal(t, tblName, tblMeta.Name,
				"table inspect should return correct table name")
			require.Equal(t, int64(3), tblMeta.RowCount,
				"table inspect should show correct row count")
		})
	}
}

// TestInspect_LocationOverride_NoLeak is the regression guard for the
// srcMeta.Location override in cli/cmd_inspect.go. Drivers populate
// srcMeta.Location from the grip's internally stored src (which doOpen
// always replaces with the resolver-expanded clone). Without the
// override at the end of execInspect, sq inspect would always show the
// resolved value, leaking placeholder targets even when the user did not
// opt in via --expand. The override ensures the display value reflects
// the caller's view of src.Location: the placeholder by default, the
// resolved value only with --expand.
//
// A SQLite source is used so the test does not require a network database.
// The keyring value is a sqlite3 URL pointing to a temp file. The test
// creates that file empty, which SQLite opens as an empty database:
// "sq inspect" opens the source read-only, which doesn't create a missing
// file. The distinct path string "/sq_inspect_leak_" in the
// resolved URL is deliberately chosen to be unlikely to appear in any
// other output, making the NotContains assertion reliable.
func TestInspect_LocationOverride_NoLeak(t *testing.T) {
	// Not parallel: gokeyring.MockInit() mutates a process-global
	// keyring backend, and parallelizing this with another
	// MockInit-using test in the future would race.

	// Build a unique temp path for the SQLite file, and create it empty.
	// tu.TempFile does not create the file itself.
	dbPath := tu.TempFile(t, "sq_inspect_leak.db")
	require.NoError(t, os.WriteFile(dbPath, nil, 0o600))
	resolvedLoc := "sqlite3://" + dbPath

	const keyringID = "inspect_leak_id"
	placeholder := "${keyring:" + keyringID + "}"

	gokeyring.MockInit()
	require.NoError(t, gokeyring.Set("sq", keyringID, resolvedLoc))

	// Without --expand: location in the output must be the placeholder,
	// not the resolved sqlite3 path. The driver still resolves the
	// location internally (so the connection succeeds), but the
	// srcMeta.Location override in execInspect puts the placeholder back
	// for display. This is the regression case: without that override the
	// resolved path would appear here.
	tr := testrun.New(t.Context(), t, nil)
	require.NoError(t, tr.Run.Config.Collection.Add(&source.Source{
		Handle:   "@leak",
		Location: location.Parse(drivertype.SQLite, placeholder),
	}))
	require.NoError(t, tr.Exec("inspect", "@leak", "--overview", "--yaml"),
		"inspect without --expand must succeed (driver resolves internally)")
	out := tr.OutString()
	require.Contains(t, out, placeholder,
		"default inspect must show the verbatim placeholder, not the resolved path")
	require.NotContains(t, out, dbPath,
		"default inspect must NOT leak the resolved path "+
			"(regression guard for the srcMeta.Location override in execInspect)")

	// With --expand: the writer layer's expand decorator (see
	// expand_writer.go) resolves the placeholder in srcMeta.Location
	// before the metadata writer renders it. The output must therefore
	// show the resolved path.
	tr = testrun.New(t.Context(), t, nil)
	require.NoError(t, tr.Run.Config.Collection.Add(&source.Source{
		Handle:   "@leak",
		Location: location.Parse(drivertype.SQLite, placeholder),
	}))
	require.NoError(t, tr.Exec("inspect", "@leak", "--overview", "--yaml", "--expand"),
		"inspect with --expand must succeed")
	out = tr.OutString()
	require.Contains(t, out, yamlScalarPath(dbPath),
		"--expand must cause the resolved path to appear in inspect output")
}

// TestInspect_LocationOverride_NoLeak_MissingFile is the failure-path
// counterpart of TestInspect_LocationOverride_NoLeak: when the placeholder
// resolves to a SQLite file that doesn't exist, the error from the
// read-only open must not show the resolved path (#1599).
func TestInspect_LocationOverride_NoLeak_MissingFile(t *testing.T) {
	// Not parallel: gokeyring.MockInit() mutates a process-global keyring
	// backend. See TestInspect_LocationOverride_NoLeak.

	// tu.TempFile does not create the file, so the path doesn't exist.
	dbPath := tu.TempFile(t, "sq_inspect_leak_missing.db")
	const keyringID = "inspect_leak_missing_id"

	gokeyring.MockInit()
	require.NoError(t, gokeyring.Set("sq", keyringID, "sqlite3://"+dbPath))

	tr := testrun.New(t.Context(), t, nil).Hush()
	require.NoError(t, tr.Run.Config.Collection.Add(&source.Source{
		Handle:   "@leak",
		Location: location.Parse(drivertype.SQLite, "${keyring:"+keyringID+"}"),
	}))
	err := tr.Exec("inspect", "@leak", "--overview", "--yaml")
	require.Error(t, err)
	require.Contains(t, err.Error(), "@leak: database file does not exist")
	require.NotContains(t, err.Error(), dbPath)
	require.NotContains(t, err.Error(), filepath.Base(dbPath))
	require.NoFileExists(t, dbPath)
}

// TestInspect_Expand_EscapedLocation verifies that `sq inspect --expand`
// resolves the location template exactly once: the connection must use
// the original stored source (Grips.doOpen resolves internally), with
// the expanded clone used only for display. Feeding the expanded source
// into Grips.Open would unescape '$$' a second time, corrupting literal
// locations the v0.54.0 upgrade escaped.
func TestInspect_Expand_EscapedLocation(t *testing.T) {
	tr, fpath := newEscapedDollarCSVRun(t, "@csv_dollar")
	require.NoError(t, tr.Exec("inspect", "@csv_dollar", "--overview", "--yaml", "--expand"),
		"inspect --expand must resolve the location exactly once (double-unescape breaks the path)")
	require.Contains(t, tr.OutString(), yamlScalarPath(fpath),
		"--expand must show the literal (expanded) path")
}

// yamlScalarPath returns p as it appears inside a double-quoted YAML scalar:
// a Windows path's backslashes are doubled (e.g. `C:\x` -> `C:\\x`). On Unix,
// paths carry no backslashes, so it is a no-op. Use it when asserting that a
// filesystem path appears in YAML output, which is OS-portable this way.
func yamlScalarPath(p string) string {
	return strings.ReplaceAll(p, `\`, `\\`)
}

// TestInspect_DuckDB_DoesNotModifyMtime verifies that running `sq inspect`
// against a DuckDB source does not touch the file's mtime. This is the
// primary acceptance criterion from gh610.
func TestInspect_DuckDB_DoesNotModifyMtime(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.Duck)
	path := strings.TrimPrefix(src.Location.Reveal(), "duckdb://")

	statBefore, err := os.Stat(path)
	require.NoError(t, err)

	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
	require.NoError(t, tr.Exec("inspect", src.Handle))

	statAfter, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, statBefore.ModTime(), statAfter.ModTime(),
		"DuckDB file mtime must not change after sq inspect")
}

// TestCmdInspect_DocumentSource_ReadOnlyCache verifies that sq inspect reads
// a document source's metadata from its ingest cache, which is opened
// read-only (gh2037), both when the source has just been ingested and when
// it was cached.
func TestCmdInspect_DocumentSource_ReadOnlyCache(t *testing.T) {
	t.Parallel()

	th := testh.New(t)
	src := th.Source(sakila.CSVActor)
	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
	for range 2 {
		require.NoError(t, tr.Exec("inspect", "--json", src.Handle))
		md := &metadata.Source{}
		require.NoError(t, json.Unmarshal(tr.Out.Bytes(), md))
		require.Equal(t, []string{source.MonotableName}, md.TableNames())
		require.Equal(t, int64(sakila.TblActorCount), md.Tables[0].RowCount)
		tr = tr.Reset()
	}
}

// TestCmdInspect_UnreadableVTab_Source verifies that sq inspect succeeds for a
// source that has virtual tables that can't be opened, and prints a warning to
// stderr for each of them.
// See: https://github.com/neilotoole/sq/issues/1693
func TestCmdInspect_UnreadableVTab_Source(t *testing.T) {
	const wantWarnings = "sq: warning: failed to read @vtab.no_module: " + testh.VTabNoModuleErr + "\n" +
		"sq: warning: failed to read @vtab.no_tokenizer: " + testh.VTabNoTokenizerErr + "\n"

	src := testh.UnreadableVTabSource(t, "@vtab")

	t.Run("json", func(t *testing.T) {
		tr := testrun.New(t.Context(), t, nil).Hush().Add(*src)
		require.NoError(t, tr.Exec("inspect", "@vtab", "--json"))
		require.Equal(t, wantWarnings, tr.ErrOut.String())

		md := &metadata.Source{}
		require.NoError(t, json.Unmarshal(tr.Out.Bytes(), md))
		require.Equal(t, []string{"no_module", "no_tokenizer", "plain"}, md.TableNames())
		require.Equal(t, testh.VTabNoModuleErr, md.Table("no_module").Error)
		require.Equal(t, testh.VTabNoModuleDDL, md.Table("no_module").Definition)
		require.Equal(t, int64(2), md.Table("plain").RowCount)
		require.Equal(t, 2, strings.Count(tr.Out.String(), `"error":`))
		require.Equal(t, 2, strings.Count(tr.Out.String(), `"definition":`))
	})

	t.Run("text", func(t *testing.T) {
		tr := testrun.New(t.Context(), t, nil).Hush().Add(*src)
		require.NoError(t, tr.Exec("inspect", "@vtab", "--text"))
		require.Equal(t, wantWarnings, tr.ErrOut.String())
		require.Contains(t, tr.Out.String(), testh.VTabNoModuleErr)
		require.NotContains(t, tr.Out.String(), testh.VTabNoModuleDDL)
	})

	t.Run("text_verbose", func(t *testing.T) {
		tr := testrun.New(t.Context(), t, nil).Hush().Add(*src)
		require.NoError(t, tr.Exec("inspect", "@vtab", "--text", "--verbose"))
		require.Contains(t, tr.Out.String(), "\nno_module: "+testh.VTabNoModuleDDL+"\n")
		require.Contains(t, tr.Out.String(), "\nno_tokenizer: "+testh.VTabNoTokenizerDDL+"\n")
	})

	t.Run("overview", func(t *testing.T) {
		// An overview doesn't read the tables.
		tr := testrun.New(t.Context(), t, nil).Hush().Add(*src)
		require.NoError(t, tr.Exec("inspect", "@vtab", "--overview"))
		require.Empty(t, tr.ErrOut.String())
	})
}

// TestCmdInspect_UnreadableVTab_Table verifies that sq inspect prints what's
// known about a virtual table that can't be opened, and fails.
func TestCmdInspect_UnreadableVTab_Table(t *testing.T) {
	src := testh.UnreadableVTabSource(t, "@vtab")

	tr := testrun.New(t.Context(), t, nil).Hush().Add(*src)
	err := tr.Exec("inspect", "@vtab.no_module", "--json")
	require.EqualError(t, err, "failed to read @vtab.no_module: "+testh.VTabNoModuleErr)

	md := &metadata.Table{}
	require.NoError(t, json.Unmarshal(tr.Out.Bytes(), md))
	require.Equal(t, "no_module", md.Name)
	require.Equal(t, testh.VTabNoModuleErr, md.Error)
	require.Equal(t, testh.VTabNoModuleDDL, md.Definition)

	tr = testrun.New(t.Context(), t, nil).Hush().Add(*src)
	require.NoError(t, tr.Exec("inspect", "@vtab.plain", "--json"))
	require.Empty(t, tr.ErrOut.String())
	require.NotContains(t, tr.Out.String(), `"error"`)
}

// TestCmdInspect_UnreadableVTab_NothingToRender verifies that the reason that a
// table couldn't be read is still reported if the output format fails because
// the table has no columns to draw.
func TestCmdInspect_UnreadableVTab_NothingToRender(t *testing.T) {
	th := testh.New(t)
	src := testh.UnreadableVTabSource(t, "@vtab")
	th.ExecSQL(th.Add(src), "DROP TABLE plain")

	for _, fm := range []string{"mermaid-erd", "svg-erd"} {
		t.Run(fm, func(t *testing.T) {
			tr := testrun.New(t.Context(), t, nil).Hush().Add(*src)
			err := tr.Exec("inspect", "@vtab.no_module", "--format", fm)
			require.EqualError(t, err, "failed to read @vtab.no_module: "+testh.VTabNoModuleErr)

			tr = testrun.New(t.Context(), t, nil).Hush().Add(*src)
			err = tr.Exec("inspect", "@vtab", "--format", fm)
			require.ErrorContains(t, err, "nothing to render")
			require.Contains(t, tr.ErrOut.String(),
				"sq: warning: failed to read @vtab.no_module: "+testh.VTabNoModuleErr+"\n")
			require.Contains(t, tr.ErrOut.String(),
				"sq: warning: failed to read @vtab.no_tokenizer: "+testh.VTabNoTokenizerErr+"\n")
		})
	}
}
