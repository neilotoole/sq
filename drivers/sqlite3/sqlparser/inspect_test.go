package sqlparser_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

func TestExtractTableDDLInfo_Checks(t *testing.T) {
	testCases := []struct {
		name string
		stmt string
		want []sqlparser.CheckClause
	}{
		{
			name: "none",
			stmt: `CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)`,
			want: nil,
		},
		{
			name: "column_level_unnamed",
			stmt: `CREATE TABLE t (id INTEGER PRIMARY KEY, price INTEGER CHECK (price > 0))`,
			want: []sqlparser.CheckClause{{Name: "", Clause: "price > 0"}},
		},
		{
			name: "table_level_unnamed",
			stmt: `CREATE TABLE t (price INTEGER, discount INTEGER, CHECK (price > discount))`,
			want: []sqlparser.CheckClause{{Name: "", Clause: "price > discount"}},
		},
		{
			name: "named_table_level",
			stmt: `CREATE TABLE t (price INTEGER, CONSTRAINT chk_pos CHECK (price > 0))`,
			want: []sqlparser.CheckClause{{Name: "chk_pos", Clause: "price > 0"}},
		},
		{
			name: "multiple",
			stmt: `CREATE TABLE t (a INTEGER CHECK (a > 0), b INTEGER, CHECK (b < 100))`,
			want: []sqlparser.CheckClause{
				{Name: "", Clause: "a > 0"},
				{Name: "", Clause: "b < 100"},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := sqlparser.ExtractTableDDLInfo(tc.stmt)
			require.NoError(t, err)
			require.Equal(t, tc.want, got.Checks)
		})
	}
}

func TestExtractTableDDLInfo_Malformed(t *testing.T) {
	for _, stmt := range []string{
		`CREATE TABLE this is not valid (((`,
		`NOT A CREATE TABLE`,
	} {
		_, err := sqlparser.ExtractTableDDLInfo(stmt)
		require.Error(t, err, stmt)
	}
}

func TestApplyTableDDLInfo_Defaults(t *testing.T) {
	ddl := `CREATE TABLE t (
		"" INTEGER DEFAULT (1 + 6),
		"á" TEXT DEFAULT ( lower('SEVEN') ),
		n INT DEFAULT (1 + 6 -- keep this comment
		),
		m INT DEFAULT (1) DEFAULT 2,
		fixed TEXT DEFAULT (datetime(2461363.82)),
		changed TEXT DEFAULT (lower('OLD'))
	)`
	table := &metadata.Table{Columns: []*metadata.Column{
		{Name: "", DefaultValue: "1 + 6"},
		{Name: "á", DefaultValue: "lower('SEVEN')"},
		{Name: "n", DefaultValue: "1 + 6 -- keep this comment"},
		{Name: "m", DefaultValue: "2"},
		{Name: "fixed", DefaultValue: "datetime(2461363.82)"},
		{Name: "changed", DefaultValue: "lower('NEW')"},
	}}
	require.NoError(t, sqlparser.ApplyTableDDLInfo(ddl, table))
	require.Equal(t, "(1 + 6)", table.Columns[0].DefaultValue)
	require.Equal(t, "( lower('SEVEN') )", table.Columns[1].DefaultValue)
	require.Equal(t, "(1 + 6 -- keep this comment\n\t\t)", table.Columns[2].DefaultValue)
	require.Equal(t, "2", table.Columns[3].DefaultValue)
	require.Equal(t, "(datetime(2461363.82))", table.Columns[4].DefaultValue)
	require.Equal(t, "(lower('NEW'))", table.Columns[5].DefaultValue)
}

func TestApplyTableDDLInfo_DefaultFallback(t *testing.T) {
	for _, tc := range []struct{ catalog, want string }{
		{"", ""},
		{"null", "null"},
		{"''", "''"},
		{"'it''s'", "'it''s'"},
		{"'a\rb'", "'a\rb'"},
		{"'a\fb'", "'a\fb'"},
		{"x'00Ff'", "x'00Ff'"},
		{"current_timestamp", "current_timestamp"},
		{"- /* sign */ 7", "- /* sign */ 7"},
		{"- /* sign */\f7", "- /* sign */\f7"},
		{"0x12_34", "0x12_34"},
		{"café", "café"},
		{"lower('SEVEN')", "(lower('SEVEN'))"},
		{"1 + 6 -- end", "(1 + 6 -- end\n)"},
		{"1 + 6 -- comment\rmore", "(1 + 6 -- comment\rmore\n)"},
		{"1 -- comment\rmore\n + 6", "(1 -- comment\rmore\n + 6)"},
		{"7 /* end */", "(7 /* end */)"},
		{"(7)", "((7))"},
	} {
		col := &metadata.Column{DefaultValue: tc.catalog}
		table := &metadata.Table{Columns: []*metadata.Column{col}}
		require.Error(t, sqlparser.ApplyTableDDLInfo("NOT A CREATE TABLE", table))
		require.Equal(t, tc.want, col.DefaultValue, "catalog default %q", tc.catalog)
	}
}

func TestApplyTableDDLInfo_UnparsedDefault(t *testing.T) {
	ddl := "CREATE TABLE t(a DEFAULT (7 -- comment\n))"
	col := &metadata.Column{Name: "a", DefaultValue: "7 -- comment"}
	md := &metadata.Table{Columns: []*metadata.Column{col}}
	require.NoError(t, sqlparser.ApplyTableDDLInfo(ddl, md))
	require.Equal(t, "(7 -- comment\n)", col.DefaultValue)
}

func TestApplyTableDDLInfo_ConcurrentDefaultChange(t *testing.T) {
	// The earlier pragma read saw DEFAULT (1 + 6). The later DDL read saw
	// a replacement table with a bare default.
	col := &metadata.Column{Name: "a", DefaultValue: "1 + 6"}
	md := &metadata.Table{Columns: []*metadata.Column{col}}
	require.NoError(t, sqlparser.ApplyTableDDLInfo("CREATE TABLE t(a INT DEFAULT 7)", md))
	require.Equal(t, "(1 + 6)", col.DefaultValue)
}

func TestApplyTableDDLInfo_MultilineQuotedParts(t *testing.T) {
	ddl := `CREATE TABLE t (
		"first
last" "type--name
part" DEFAULT (7) CONSTRAINT "check
name" CHECK (x <> 'a
b'),
		x TEXT AS ('a
b')
	)`
	col := &metadata.Column{
		Name: "first\nlast", ColumnType: "type--name\npart", BaseType: "type--name\npart", DefaultValue: "7",
	}
	generated := &metadata.Column{Name: "x", Generated: true}
	md := &metadata.Table{Columns: []*metadata.Column{col, generated}}
	require.NoError(t, sqlparser.ApplyTableDDLInfo(ddl, md))
	require.Equal(t, "(7)", col.DefaultValue)
	require.Equal(t, "type--name\npart", col.BaseType)
	require.Equal(t, "'a\nb'", generated.GeneratedExpr)
	require.Len(t, md.CheckConstraints, 1)
	require.Equal(t, "check\nname", md.CheckConstraints[0].Name)
	require.Equal(t, "x <> 'a\nb'", md.CheckConstraints[0].Clause)
}

func TestExtractTriggerTimingEvents(t *testing.T) {
	testCases := []struct {
		name       string
		stmt       string
		wantTiming string
		wantEvents []string
	}{
		{
			name:       "after_insert",
			stmt:       `CREATE TRIGGER trg AFTER INSERT ON t BEGIN UPDATE t SET n = n + 1; END`,
			wantTiming: "AFTER",
			wantEvents: []string{"INSERT"},
		},
		{
			name:       "before_update",
			stmt:       `CREATE TRIGGER trg BEFORE UPDATE ON t BEGIN SELECT 1; END`,
			wantTiming: "BEFORE",
			wantEvents: []string{"UPDATE"},
		},
		{
			name:       "before_delete",
			stmt:       `CREATE TRIGGER trg BEFORE DELETE ON t BEGIN SELECT 1; END`,
			wantTiming: "BEFORE",
			wantEvents: []string{"DELETE"},
		},
		{
			name:       "instead_of_insert_on_view",
			stmt:       `CREATE TRIGGER trg INSTEAD OF INSERT ON v BEGIN SELECT 1; END`,
			wantTiming: "INSTEAD OF",
			wantEvents: []string{"INSERT"},
		},
		{
			name:       "update_of_columns",
			stmt:       `CREATE TRIGGER trg AFTER UPDATE OF a, b ON t BEGIN SELECT 1; END`,
			wantTiming: "AFTER",
			wantEvents: []string{"UPDATE"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			timing, events, err := sqlparser.ExtractTriggerTimingEvents(tc.stmt)
			require.NoError(t, err)
			require.Equal(t, tc.wantTiming, timing)
			require.Equal(t, tc.wantEvents, events)
		})
	}
}

func TestExtractTriggerTimingEvents_Malformed(t *testing.T) {
	_, _, err := sqlparser.ExtractTriggerTimingEvents(`CREATE TRIGGER ((( not valid`)
	require.Error(t, err)
}

func TestExtractTableDDLInfo_Columns(t *testing.T) {
	// columns returns the Columns of stmt's TableDDLInfo.
	columns := func(t *testing.T, stmt string) map[string]sqlparser.ColumnDDLInfo {
		t.Helper()
		info, err := sqlparser.ExtractTableDDLInfo(stmt)
		require.NoError(t, err)
		return info.Columns
	}

	t.Run("autoincrement", func(t *testing.T) {
		got := columns(t,
			`CREATE TABLE t (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT)`,
		)
		require.True(t, got["id"].AutoIncrement)
		require.Empty(t, got["id"].GeneratedExpr)
		_, hasName := got["name"]
		require.False(t, hasName)
	})

	t.Run("generated_stored", func(t *testing.T) {
		got := columns(t,
			`CREATE TABLE t (a INTEGER, b INTEGER GENERATED ALWAYS AS (a * 2) STORED)`,
		)
		require.Equal(t, "a * 2", got["b"].GeneratedExpr)
		require.False(t, got["b"].AutoIncrement)
	})

	t.Run("generated_virtual_short_form", func(t *testing.T) {
		got := columns(t,
			`CREATE TABLE t (a INTEGER, b INTEGER AS (a + 1) VIRTUAL)`,
		)
		require.Equal(t, "a + 1", got["b"].GeneratedExpr)
	})

	t.Run("pk_no_autoincrement", func(t *testing.T) {
		// A bare INTEGER PRIMARY KEY is a rowid alias, NOT an explicit
		// AUTOINCREMENT column; it must not be flagged AutoIncrement.
		got := columns(t,
			`CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)`,
		)
		require.False(t, got["id"].AutoIncrement, "bare INTEGER PRIMARY KEY is not AUTOINCREMENT")
		_, hasID := got["id"]
		require.False(t, hasID, "a column with no DDL-only attributes is omitted from the map")
	})

	t.Run("none", func(t *testing.T) {
		got := columns(t, `CREATE TABLE t (a INTEGER, b TEXT)`)
		require.NotNil(t, got)
		require.Empty(t, got)
	})
}
