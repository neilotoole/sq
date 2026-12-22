package databricks

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// newTestTables returns n Delta tables named t0, t1, and so on, with an
// unknown row count.
func newTestTables(n int) []*metadata.Table {
	tbls := make([]*metadata.Table, n)
	for i := range tbls {
		tbls[i] = &metadata.Table{Name: "t" + strconv.Itoa(i), TableType: sqlz.TableTypeTable, RowCount: -1}
	}
	return tbls
}

func TestCountableTables(t *testing.T) {
	rows := []tableRow{
		{tbl: &metadata.Table{Name: "delta_tbl", TableType: sqlz.TableTypeTable}, format: "DELTA"},
		{tbl: &metadata.Table{Name: "delta_lower", TableType: sqlz.TableTypeTable}, format: "delta"},
		{tbl: &metadata.Table{Name: "parquet_tbl", TableType: sqlz.TableTypeTable}, format: "PARQUET"},
		{tbl: &metadata.Table{Name: "no_format", TableType: sqlz.TableTypeTable}, format: ""},
		{tbl: &metadata.Table{Name: "view", TableType: sqlz.TableTypeView}, format: "UNKNOWN_DATA_SOURCE_FORMAT"},
		{tbl: &metadata.Table{Name: "mv", TableType: sqlz.TableTypeMaterializedView}, format: "DELTA"},
	}

	got := countableTables(rows)
	names := make([]string, len(got))
	for i, tbl := range got {
		names[i] = tbl.Name
	}
	require.Equal(t, []string{"delta_tbl", "delta_lower"}, names)
}

func TestCountRows(t *testing.T) {
	ctx := context.Background()
	errBatch := errors.New("batch failed")

	t.Run("batch", func(t *testing.T) {
		tbls := newTestTables(3)
		var ones int
		err := countRows(ctx, tbls,
			func(_ context.Context, got []*metadata.Table) (map[int]int64, error) {
				require.Equal(t, tbls, got)
				// Index 1 is missing from the result.
				return map[int]int64{0: 10, 2: 0}, nil
			},
			func(context.Context, *metadata.Table) (int64, error) {
				ones++
				return 0, nil
			})
		require.NoError(t, err)
		require.Zero(t, ones)
		require.Equal(t, int64(10), tbls[0].RowCount)
		require.Equal(t, int64(-1), tbls[1].RowCount)
		require.Equal(t, int64(0), tbls[2].RowCount)
	})

	t.Run("fallback", func(t *testing.T) {
		tbls := newTestTables(maxFallbackCounts + 5)
		var counted []string
		err := countRows(ctx, tbls,
			func(context.Context, []*metadata.Table) (map[int]int64, error) {
				return nil, errBatch
			},
			func(_ context.Context, tbl *metadata.Table) (int64, error) {
				counted = append(counted, tbl.Name)
				if tbl.Name == "t3" {
					return 0, errors.New("count failed")
				}
				return 7, nil
			})
		require.NoError(t, err)
		require.Len(t, counted, maxFallbackCounts)
		for i, tbl := range tbls {
			switch {
			case tbl.Name == "t3", i >= maxFallbackCounts:
				require.Equal(t, int64(-1), tbl.RowCount, tbl.Name)
			default:
				require.Equal(t, int64(7), tbl.RowCount, tbl.Name)
			}
		}
	})

	t.Run("fallback_single_table", func(t *testing.T) {
		tbls := newTestTables(1)
		var ones int
		err := countRows(ctx, tbls,
			func(context.Context, []*metadata.Table) (map[int]int64, error) {
				return nil, errBatch
			},
			func(context.Context, *metadata.Table) (int64, error) {
				ones++
				return 7, nil
			})
		require.NoError(t, err)
		require.Zero(t, ones, "the batch already counted the only table")
		require.Equal(t, int64(-1), tbls[0].RowCount)
	})

	t.Run("fallback_canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		tbls := newTestTables(5)
		var ones int
		err := countRows(ctx, tbls,
			func(context.Context, []*metadata.Table) (map[int]int64, error) {
				return nil, errBatch
			},
			func(context.Context, *metadata.Table) (int64, error) {
				ones++
				if ones == 2 {
					cancel()
				}
				return 7, nil
			})
		require.Error(t, err)
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, 2, ones, "counting stops once the context is done")
	})

	t.Run("batch_canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		tbls := newTestTables(5)
		var ones int
		err := countRows(ctx, tbls,
			func(context.Context, []*metadata.Table) (map[int]int64, error) {
				cancel()
				return nil, context.Canceled
			},
			func(context.Context, *metadata.Table) (int64, error) {
				ones++
				return 7, nil
			})
		require.ErrorIs(t, err, context.Canceled)
		require.Zero(t, ones)
	})

	t.Run("none", func(t *testing.T) {
		err := countRows(ctx, nil,
			func(context.Context, []*metadata.Table) (map[int]int64, error) {
				require.Fail(t, "batch called")
				return map[int]int64{}, nil
			},
			func(context.Context, *metadata.Table) (int64, error) {
				require.Fail(t, "one called")
				return 0, nil
			})
		require.NoError(t, err)
	})
}

func TestChecksFromTblProperties(t *testing.T) {
	props := [][2]string{
		{"delta.minReaderVersion", "3"},
		{"delta.constraints.positive_x", "x > 0"},
		{"delta.constraints.a_rule", "y IS NOT NULL"},
		{"delta.constraints.", "ignored: no name"},
		{"other.delta.constraints.z", "ignored: wrong prefix"},
	}

	got := checksFromTblProperties("tbl", props)
	require.Equal(t, []*metadata.CheckConstraint{
		{Name: "a_rule", Table: "tbl", Clause: "y IS NOT NULL"},
		{Name: "positive_x", Table: "tbl", Clause: "x > 0"},
	}, got)

	require.Nil(t, checksFromTblProperties("tbl", [][2]string{{"delta.minReaderVersion", "3"}}))
}

func TestFilterDBProperties(t *testing.T) {
	settings := [][2]string{
		{"ansi_mode", "true"},
		{"ENABLE_PHOTON", "true"},
		{"statement_timeout", "172800"},
		{"use_cached_result", "false"},
		{"timezone", "Etc/UTC"},
		{"query_tags", "team:x"},
		{"can_cloud_download", "true"},
		{"spark.sql.hive.version", "2.3.10"},
		{"some_param_from_dsn", "secret-ish"},
		{"version", "spoofed"},
	}

	got := filterDBProperties(settings)
	require.Equal(t, map[string]any{
		"ansi_mode":         "true",
		"enable_photon":     "true",
		"statement_timeout": "172800",
		"use_cached_result": "false",
		"timezone":          "Etc/UTC",
		"query_tags":        "team:x",
	}, got)
}

func TestMergeTableNames(t *testing.T) {
	testCases := []struct {
		name           string
		all, views     []string
		tables, wantVs bool
		want           []string
	}{
		{
			name: "views_not_in_tables", all: []string{"rental", "staff_list"},
			views: []string{"mv_a", "mv_b", "staff_list"}, tables: true, wantVs: true,
			want: []string{"mv_a", "mv_b", "rental", "staff_list"},
		},
		{
			name: "no_overlap", all: []string{"actor", "film"}, views: []string{"b_view", "z_view"},
			tables: true, wantVs: true, want: []string{"actor", "b_view", "film", "z_view"},
		},
		{
			name: "full_overlap", all: []string{"actor", "film_list", "staff_list"},
			views: []string{"film_list", "staff_list"}, tables: true, wantVs: true,
			want: []string{"actor", "film_list", "staff_list"},
		},
		{
			name: "tables_only", all: []string{"actor", "film_list", "rental", "staff_list"},
			views: []string{"film_list", "mv_a", "staff_list"}, tables: true,
			want: []string{"actor", "rental"},
		},
		{
			name: "views_only", all: []string{"actor", "film_list"},
			views: []string{"mv_a", "film_list"}, wantVs: true,
			want: []string{"film_list", "mv_a"},
		},
		{
			name: "duplicates_in_input", all: []string{"b", "a", "b"}, views: []string{"c", "a", "c"},
			tables: true, wantVs: true, want: []string{"a", "b", "c"},
		},
		{name: "none", all: []string{"actor"}, views: []string{"v"}, want: []string{}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := mergeTableNames(tc.all, tc.views, tc.tables, tc.wantVs)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestStatementKind(t *testing.T) {
	testCases := map[string]string{
		"SHOW TABLES IN `secret_schema`":     "SHOW TABLES",
		"SHOW TBLPROPERTIES `tbl`":           "SHOW TBLPROPERTIES",
		"SHOW SCHEMAS":                       "SHOW SCHEMAS",
		"SET -v":                             "SET",
		"  show views in x":                  "SHOW VIEWS",
		"SELECT * FROM t WHERE x = 'secret'": "SELECT",
		"":                                   "",
	}
	for query, want := range testCases {
		require.Equal(t, want, statementKind(query), query)
	}
}

// TestColumnBaseType checks the base type of an information_schema
// full_data_type, which carries a STRING column's collation.
func TestColumnBaseType(t *testing.T) {
	testCases := map[string]string{
		"string":                           "string",
		"string collate UTF8_LCASE":        "string",
		"STRING COLLATE UNICODE_CI":        "STRING",
		"varchar(45)":                      "varchar",
		"decimal(5,2)":                     "decimal",
		"array<string collate UTF8_LCASE>": "array",
		"interval day to second":           "interval day to second",
	}
	for in, want := range testCases {
		require.Equal(t, want, columnBaseType(in), in)
	}
}

// TestColumnTypeParams checks the type parameters read from an
// information_schema full_data_type: those of the outer scalar type only,
// with explicit zeros kept.
func TestColumnTypeParams(t *testing.T) {
	testCases := []struct {
		in   string
		want *sqlz.TypeParams
	}{
		{"varchar(128)", &sqlz.TypeParams{Length: new(int64(128))}},
		{"char(20)", &sqlz.TypeParams{Length: new(int64(20))}},
		{"VARCHAR(45)", &sqlz.TypeParams{Length: new(int64(45))}},
		{"decimal(4,2)", &sqlz.TypeParams{Precision: new(int64(4)), Scale: new(int64(2))}},
		{"decimal(10,0)", &sqlz.TypeParams{Precision: new(int64(10)), Scale: new(int64(0))}},
		{"decimal(10, 2)", &sqlz.TypeParams{Precision: new(int64(10)), Scale: new(int64(2))}},
		{"numeric(7)", &sqlz.TypeParams{Precision: new(int64(7))}},
		{"time(0)", &sqlz.TypeParams{DatetimePrecision: new(int64(0))}},
		{"time(3)", &sqlz.TypeParams{DatetimePrecision: new(int64(3))}},
		{"time(6)", &sqlz.TypeParams{DatetimePrecision: new(int64(6))}},
		{"int", nil},
		{"string", nil},
		{"string collate UTF8_LCASE", nil},
		{"timestamp", nil},
		{"timestamp_ntz", nil},
		{"interval day to second", nil},
		{"array<decimal(5,2)>", nil},
		{"map<string,varchar(10)>", nil},
		{"struct<a:decimal(5,2)>", nil},
		{"array<varchar(10) collate UTF8_LCASE>", nil},
		// A complex type returns before its collation clause is looked for.
		// Upper-casing each ɐ adds a byte, which once moved the clause's offset
		// past the end of the string, and panicked.
		{"struct<" + strings.Repeat("ɐ", 32) + ":string collate UTF8_LCASE>", nil},
		{"varchar(10) collate UTF8_LCASE", &sqlz.TypeParams{Length: new(int64(10))}},
		{"geometry(4326)", nil},
		{"geography(4326)", nil},
		{"varchar(x)", nil},
		{"decimal(1,2,3)", nil},
		{"", nil},
	}
	for _, tc := range testCases {
		require.Equal(t, tc.want, columnTypeParams(tc.in), tc.in)
	}
}

// TestStripCollation checks that the collation clause is cut at its own
// offset, including after non-ASCII text whose upper case is longer.
func TestStripCollation(t *testing.T) {
	testCases := map[string]string{
		"string":                    "string",
		"string collate UTF8_LCASE": "string",
		"STRING COLLATE UNICODE_CI": "STRING",
		"string Collate UTF8_LCASE": "string",
		// Upper-casing each ɐ adds a byte, which once moved the offset.
		"ɐɐɐɐ string collate UTF8_LCASE":       "ɐɐɐɐ string",
		strings.Repeat("ɐ", 32) + " collate X": strings.Repeat("ɐ", 32),
		"collate":                              "collate",
	}
	for in, want := range testCases {
		require.Equal(t, want, stripCollation(in), in)
	}
}

// TestVersionFields checks the version fields of source metadata, including
// an all-purpose cluster's empty dbsql_version, which leaves the version
// unknown rather than failing source inspect.
func TestVersionFields(t *testing.T) {
	testCases := []struct {
		ver, product, dbVersion, semver string
	}{
		{"2026.48", "Databricks 2026.48", "2026.48", "v2026.48.0"},
		{"2026.48.1", "Databricks 2026.48.1", "2026.48.1", "v2026.48.1"},
		{"", "Databricks", "", ""},
	}

	for _, tc := range testCases {
		t.Run(tc.ver, func(t *testing.T) {
			product, dbVersion, semver := versionFields(tc.ver)
			require.Equal(t, tc.product, product)
			require.Equal(t, tc.dbVersion, dbVersion)
			require.Equal(t, tc.semver, semver)
		})
	}
}
