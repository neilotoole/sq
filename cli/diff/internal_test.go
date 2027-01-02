package diff

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh/tu"
)

func Test_renderTableMeta2YAML(t *testing.T) {
	t.Run("with_check_trigger_viewdef", func(t *testing.T) {
		tm := &metadata.Table{
			Name:           "my_view",
			TableType:      "view",
			ViewDefinition: "SELECT id, name FROM actor WHERE active = 1",
			CheckConstraints: []*metadata.CheckConstraint{
				{Name: "chk_name_len", Table: "my_view", Clause: "length(name) > 0"},
			},
			Triggers: []*metadata.Trigger{
				{Name: "trg_after_insert", Table: "my_view", Timing: "AFTER"},
			},
		}

		got, err := renderTableMeta2YAML(false, tm)
		require.NoError(t, err)

		// The three new fields must appear in the output.
		require.Contains(t, got, "length(name) > 0", "check constraint clause must appear")
		require.Contains(t, got, "trg_after_insert", "trigger name must appear")
		require.Contains(t, got, "AFTER", "trigger timing must appear")
		require.Contains(t, got, "SELECT id, name FROM actor", "view definition must appear")
	})

	// A diff compares the YAML line by line, so the SQL of a view must not be
	// written as one long quoted string.
	t.Run("multiline_viewdef", func(t *testing.T) {
		got, err := renderTableMeta2YAML(false, &metadata.Table{
			Name:           "my_view",
			ViewDefinition: "SELECT\n\tid,\n\tname\nFROM actor",
			Triggers:       []*metadata.Trigger{{Name: "trg", Definition: "CREATE TRIGGER trg\r\nAS SELECT 1"}},
		})
		require.NoError(t, err)
		lines := strings.Split(strings.ReplaceAll(got, "\r", ""), "\n")
		for _, want := range []string{"  \tid,", "  FROM actor", "AS SELECT 1"} {
			require.True(t, slices.ContainsFunc(lines, func(line string) bool {
				return strings.HasSuffix(line, want)
			}), "want a line that ends with %q in:\n%s", want, got)
		}
	})

	t.Run("without_check_trigger_viewdef", func(t *testing.T) {
		tm := &metadata.Table{
			Name:      "actor",
			TableType: "table",
			Columns: []*metadata.Column{
				{Name: "actor_id"},
			},
		}

		got, err := renderTableMeta2YAML(false, tm)
		require.NoError(t, err)

		// The three new keys must NOT appear when the fields are empty (omitempty).
		require.NotContains(t, got, "check_constraints", "check_constraints key must be absent")
		require.NotContains(t, got, "triggers", "triggers key must be absent")
		require.NotContains(t, got, "view_definition", "view_definition key must be absent")
	})
}

func Test_adjustHunkOffset(t *testing.T) {
	testCases := []struct {
		in      string
		offset  int
		want    string
		wantErr bool
	}{
		{in: "@@ -44,7 +44,7 @@", offset: 10, want: "@@ -54,7 +54,7 @@", wantErr: false},
		{in: "@@ -1 +0,7 @@", offset: 10, want: "@@ -11 +10,7 @@", wantErr: false},
		{in: "@@ -1,2 +1 @@", offset: 10, want: "@@ -11,2 +11 @@", wantErr: false},
		{in: "@@ -44 +44 @@", offset: 10, want: "@@ -54 +54 @@", wantErr: false},
	}

	for _, tc := range testCases {
		t.Run(tc.in, func(t *testing.T) {
			got, err := adjustHunkOffset(tc.in, tc.offset)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.want, got)
			}
		})
	}
}

func TestEqualFoldASCII(t *testing.T) {
	testCases := []struct {
		a, b string
		want bool
	}{
		{"", "", true},
		{"actor", "actor", true},
		{"actor", "ACTOR", true},
		{"Broken", "bROKEN", true},
		{"a_b-1", "A_B-1", true},
		{"actor", "actors", false},
		{"actor", "act0r", false},
		{"K", "K", false}, // KELVIN SIGN vs K
		{"K", "k", false}, // KELVIN SIGN vs k
		{"ſ", "s", false}, // LATIN SMALL LETTER LONG S vs s
		{"é", "É", false}, // é vs É: non-ASCII, matched exactly
		{"é", "é", true},
		{"[", "{", false}, // differ by 0x20 but aren't letters
		{"@", "`", false},
	}

	for _, tc := range testCases {
		t.Run(tc.a+"_"+tc.b, func(t *testing.T) {
			require.Equal(t, tc.want, equalFoldASCII(tc.a, tc.b))
			require.Equal(t, tc.want, equalFoldASCII(tc.b, tc.a))
		})
	}
}

func TestSourceTableListings(t *testing.T) {
	tblNames, listings := sourceTableListings(
		[]string{"b", "a", "Both", "left"},
		[]string{"right", "Both", "a", "B"},
	)
	require.Equal(t, []string{"B", "Both", "a", "b", "left", "right"}, tblNames)

	got := make([][2]listing, len(listings))
	for i, tl := range listings {
		left, leftErr := tl.left.get(context.Background())
		right, rightErr := tl.right.get(context.Background())
		require.NoError(t, leftErr)
		require.NoError(t, rightErr)
		got[i] = [2]listing{left, right}
	}
	require.Equal(t, [][2]listing{
		{listingAbsent, listingPresent},  // B
		{listingPresent, listingPresent}, // Both
		{listingPresent, listingPresent}, // a
		{listingPresent, listingAbsent},  // b
		{listingPresent, listingAbsent},  // left
		{listingAbsent, listingPresent},  // right
	}, got)

	tblNames, listings = sourceTableListings(nil, nil)
	require.Empty(t, tblNames)
	require.Empty(t, listings)
}

// TestTableNameListed verifies that a table diff matches the name the user
// gave against a source's table names as a query against the source resolves
// it. sq's Oracle driver uppercases a table name in a query, so "actor"
// queries ACTOR.
func TestTableNameListed(t *testing.T) {
	testCases := []struct {
		typ   drivertype.Type
		names []string
		table string
		want  bool
	}{
		{drivertype.Pg, []string{"actor"}, "actor", true},
		{drivertype.Pg, []string{"actor"}, "ACTOR", false},
		{drivertype.DuckDB, []string{"Broken"}, "broken", true},
		{drivertype.SQLite, []string{"actor"}, "ACTOR", true},
		{drivertype.Oracle, []string{"ACTOR"}, "actor", true},
		{drivertype.Oracle, []string{"ACTOR"}, "Actor", true},
		{drivertype.Oracle, []string{"ACTOR"}, "ACTOR", true},
		{drivertype.Oracle, []string{"actor"}, "actor", false},
		{drivertype.Oracle, []string{"ACTOR"}, "film", false},
		{drivertype.MSSQL, []string{"actor"}, "ACTOR", false},
	}
	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.typ, tc.table), func(t *testing.T) {
			require.Equal(t, tc.want, tableNameListed(tc.typ, tc.names, tc.table))
		})
	}
}

func TestFoldsTableNameCase(t *testing.T) {
	for _, typ := range []drivertype.Type{
		drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Databricks,
	} {
		require.True(t, foldsTableNameCase(typ), typ)
	}
	for _, typ := range []drivertype.Type{
		drivertype.Pg, drivertype.MSSQL, drivertype.MySQL, drivertype.Oracle, drivertype.ClickHouse, drivertype.CSV,
		drivertype.BigQuery,
	} {
		require.False(t, foldsTableNameCase(typ), typ)
	}
}
