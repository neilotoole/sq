package erddot_test

import (
	"cmp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output/internal/erddot"
	"github.com/neilotoole/sq/cli/output/internal/mermaid"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// testTables builds the same deterministic two-table source (actor +
// film_actor, with film_actor.actor_id → actor.actor_id) used by the
// mermaid package tests, and links its foreign keys so FK.Incoming is
// populated.
func testTables() []*metadata.Table {
	actor := &metadata.Table{
		Name: "actor", TableType: "table", RowCount: 200,
		Columns: []*metadata.Column{
			{Name: "actor_id", Position: 1, PrimaryKey: true, ColumnType: "INTEGER", Kind: kind.Int},
			{Name: "first_name", Position: 2, ColumnType: "TEXT", Kind: kind.Text},
		},
	}
	filmActor := &metadata.Table{
		Name: "film_actor", TableType: "table", RowCount: 5462,
		Columns: []*metadata.Column{
			{Name: "actor_id", Position: 1, PrimaryKey: true, ColumnType: "INTEGER", Kind: kind.Int},
			{Name: "film_id", Position: 2, PrimaryKey: true, ColumnType: "INTEGER", Kind: kind.Int},
		},
		FK: &metadata.FKGroup{Outgoing: []*metadata.ForeignKey{{
			Name: "fk_film_actor_actor", Table: "film_actor", Columns: []string{"actor_id"},
			RefTable: "actor", RefColumns: []string{"actor_id"},
		}}},
	}
	src := &metadata.Source{Handle: "@test", Tables: []*metadata.Table{actor, filmActor}}
	metadata.LinkForeignKeys(nil, src)
	return src.Tables
}

const (
	// edgeLabel is the label of the foreign key in testTables.
	edgeLabel = `<table border="0" cellborder="0" cellspacing="0" cellpadding="2" bgcolor="white">` +
		`<tr><td><font color="#5f6f84">fk_film_actor_actor</font></td></tr></table>`

	// typePK and typePKFK are the types of the key columns in testTables.
	typePK   = `<font color="#5f6f84">INTEGER</font> <b><font color="#b45309">PK</font></b>`
	typePKFK = typePK + `<font color="#5f6f84">,</font><b><font color="#1d5fbf">FK</font></b>`

	// nameLabel is the label of the actor table when it's just a name.
	nameLabel = `<table border="0" cellborder="0" cellspacing="0" cellpadding="0">` +
		`<tr><td port="t">actor</td></tr></table>`
)

func TestSourceDiagram(t *testing.T) {
	got := erddot.SourceDiagram(testTables())
	require.Equal(t, `digraph erd {
    rankdir=LR;
    node [shape=plaintext, fontname="Helvetica", fontsize=14, fontcolor="black", margin="0.11,0.055"];
    edge [fontname="Helvetica", fontsize=10, color="#5f6f84", fontcolor="#5f6f84"];
    t1 [label=<
        <table color="#9aa7b8" border="0" cellborder="1" cellspacing="0" cellpadding="4">
            <tr><td port="t" bgcolor="#dbe8f8" colspan="2"><b><font color="black">actor</font></b></td></tr>
            <tr><td port="c1" align="left">actor_id</td><td align="left">`+typePK+`</td></tr>
            <tr><td port="c2" align="left">first_name</td><td align="left"><font color="#5f6f84">TEXT</font></td></tr>
        </table>
    >];
    t2 [label=<
        <table color="#9aa7b8" border="0" cellborder="1" cellspacing="0" cellpadding="4">
            <tr><td port="t" bgcolor="#dbe8f8" colspan="2"><b><font color="black">film_actor</font></b></td></tr>
            <tr><td port="c1" align="left">actor_id</td><td align="left">`+typePKFK+`</td></tr>
            <tr><td port="c2" align="left">film_id</td><td align="left">`+typePK+`</td></tr>
        </table>
    >];
    t1:c1 -> t2:c1 [dir=both, arrowtail=tee, arrowhead=crowodot, label=<`+edgeLabel+`>];
}
`, got)
}

func TestTableDiagram_focused(t *testing.T) {
	tables := testTables()
	got := erddot.TableDiagram(tables[1], erddot.Index(tables)) // film_actor
	require.Equal(t, `digraph erd {
    rankdir=LR;
    node [shape=plaintext, fontname="Helvetica", fontsize=14, fontcolor="black", margin="0.11,0.055"];
    edge [fontname="Helvetica", fontsize=10, color="#5f6f84", fontcolor="#5f6f84"];
    t1 [label=<
        <table color="#9aa7b8" border="0" cellborder="1" cellspacing="0" cellpadding="4">
            <tr><td port="t" bgcolor="#dbe8f8" colspan="2"><b><font color="black">film_actor</font></b></td></tr>
            <tr><td port="c1" align="left">actor_id</td><td align="left">`+typePKFK+`</td></tr>
            <tr><td port="c2" align="left">film_id</td><td align="left">`+typePK+`</td></tr>
        </table>
    >];
    t2 [label=<`+nameLabel+`>];
    t2:t -> t1:c1 [dir=both, arrowtail=tee, arrowhead=crowodot, label=<`+edgeLabel+`>];
}
`, got)
}

func TestSourceDiagram_empty(t *testing.T) {
	require.Equal(t, "", erddot.SourceDiagram(nil))

	// A column-less table has nothing to draw.
	src := []*metadata.Table{{Name: "t", TableType: "table"}}
	require.Equal(t, "", erddot.SourceDiagram(src))
}

// TestSourceDiagram_escaping verifies that table/column names with spaces or
// XML metacharacters are XML-escaped, and that a backslash, which isn't
// special in an HTML-like label, is left as it is.
func TestSourceDiagram_escaping(t *testing.T) {
	tables := []*metadata.Table{{
		Name: `weird"table\`, TableType: "table",
		Columns: []*metadata.Column{
			{Name: "zip code", Position: 1, PrimaryKey: true, ColumnType: "TEXT", Kind: kind.Text},
			{Name: `a<b>&c`, Position: 2, ColumnType: "TEXT", Kind: kind.Text},
		},
	}}
	got := erddot.SourceDiagram(tables)

	require.Contains(t, got, `<b><font color="black">weird&#34;table\</font></b>`)
	// Spaces in label text need no escaping.
	require.Contains(t, got, `<td port="c1" align="left">zip code</td>`)
	// XML metacharacters in label text are escaped.
	require.Contains(t, got, `<td port="c2" align="left">a&lt;b&gt;&amp;c</td>`)
	require.NotContains(t, got, "a<b>&c")
}

// TestSourceDiagram_neutralizesControlChars verifies that a control character
// in a name is replaced with a space, so the emitted DOT stays one statement per
// line, and its labels are valid XML.
func TestSourceDiagram_neutralizesControlChars(t *testing.T) {
	parent := &metadata.Table{
		Name: "parent", TableType: "table",
		Columns: []*metadata.Column{
			{Name: "i\x01d", Position: 1, PrimaryKey: true, ColumnType: "INTEGER", Kind: kind.Int},
		},
	}
	child := &metadata.Table{
		Name: "ch\nild", TableType: "table",
		Columns: []*metadata.Column{
			{Name: "id", Position: 1, PrimaryKey: true, ColumnType: "INTEGER", Kind: kind.Int},
			{Name: "parent_id", Position: 2, ColumnType: "INTEGER", Kind: kind.Int},
		},
		FK: &metadata.FKGroup{Outgoing: []*metadata.ForeignKey{{
			Name: "fk\tparent", Table: "ch\nild", Columns: []string{"parent_id"},
			RefTable: "parent", RefColumns: []string{"i\x01d"},
		}}},
	}
	src := &metadata.Source{Handle: "@q", Tables: []*metadata.Table{parent, child}}
	metadata.LinkForeignKeys(nil, src)
	got := erddot.SourceDiagram(src.Tables)

	require.Contains(t, got, `<b><font color="black">ch ild</font></b>`)
	require.Contains(t, got, `>fk parent</font>`)
	require.NotContains(t, got, "ch\nild", "raw newline must not leak into the diagram")
	require.NotContains(t, got, "fk\tparent", "raw tab must not leak into the diagram")
	require.Contains(t, got, `<td port="c1" align="left">i d</td>`)
}

// TestSourceDiagram_longText verifies that a very long name or type is cut
// short, and that the limit is in characters, not bytes.
func TestSourceDiagram_longText(t *testing.T) {
	const limit = 1000
	fits, tooLong := strings.Repeat("é", limit), strings.Repeat("é", limit+1)
	cut := strings.Repeat("é", limit-1) + "…"

	got := erddot.SourceDiagram([]*metadata.Table{{
		Name: tooLong, TableType: "table",
		Columns: []*metadata.Column{
			{Name: fits, Position: 1, PrimaryKey: true, ColumnType: tooLong, Kind: kind.Text},
		},
	}})
	require.Contains(t, got, ">"+cut+"</font>")
	require.Contains(t, got, ">"+fits+"</td>")
	require.Contains(t, got, ">"+cut+"</font> <b>")
	require.NotContains(t, got, tooLong)
}

// TestSourceDiagram_multipleFKsSamePair pins the real-schema case where one
// child references the same parent twice with differing nullability (like
// sakila's film.language_id NOT NULL and film.original_language_id nullable,
// both → language). The two edges must render with different parent-side
// arrowheads: "tee" (exactly one) for the NOT NULL FK and "teeodot"
// (zero-or-one) for the nullable one.
func TestSourceDiagram_multipleFKsSamePair(t *testing.T) {
	language := &metadata.Table{
		Name: "language", TableType: "table",
		Columns: []*metadata.Column{
			{Name: "language_id", Position: 1, PrimaryKey: true, ColumnType: "INTEGER", Kind: kind.Int},
		},
	}
	film := &metadata.Table{
		Name: "film", TableType: "table",
		Columns: []*metadata.Column{
			{Name: "film_id", Position: 1, PrimaryKey: true, ColumnType: "INTEGER", Kind: kind.Int},
			{Name: "language_id", Position: 2, ColumnType: "INTEGER", Kind: kind.Int},
			{Name: "original_language_id", Position: 3, Nullable: true, ColumnType: "INTEGER", Kind: kind.Int},
		},
		FK: &metadata.FKGroup{Outgoing: []*metadata.ForeignKey{
			{
				Name: "fk_film_language", Table: "film", Columns: []string{"language_id"},
				RefTable: "language", RefColumns: []string{"language_id"},
			},
			{
				Name: "fk_film_language_original", Table: "film", Columns: []string{"original_language_id"},
				RefTable: "language", RefColumns: []string{"language_id"},
			},
		}},
	}
	src := &metadata.Source{Handle: "@s", Tables: []*metadata.Table{language, film}}
	metadata.LinkForeignKeys(nil, src)
	got := erddot.SourceDiagram(src.Tables)

	require.Contains(t, got,
		`t1:c1_tee -> t2:c2 [dir=both, arrowtail=tee, arrowhead=crowodot, label=`)
	require.Contains(t, got, `>fk_film_language</font>`)
	require.Contains(t, got,
		`t1:c1_teeodot -> t2:c3 [dir=both, arrowtail=teeodot, arrowhead=crowodot, label=`)
	require.Contains(t, got, `>fk_film_language_original</font>`)
}

// TestCardinalityParity verifies that the DOT renderer and the Mermaid
// renderer agree on cardinality for a range of FK shapes: they share
// erdmodel.Resolve, so an optional/unique relationship that Mermaid draws
// as "|o" / "||" must come out as the corresponding "teeodot" / "tee"
// arrowhead in DOT, and a plain one-to-many ("||--o{") as "tee"/"crowodot".
func TestCardinalityParity(t *testing.T) {
	testCases := []struct {
		name        string
		childPK     bool // FK column is the child's primary key (=> unique => one-to-one)
		fkNullable  bool // FK column is nullable (=> parent optional)
		wantMermaid string
		wantTail    string // DOT arrowtail (parent side)
		wantHead    string // DOT arrowhead (child side)
	}{
		{
			name: "one_to_many", childPK: false, fkNullable: false,
			wantMermaid: "||--o{", wantTail: "tee", wantHead: "crowodot",
		},
		{
			name: "optional_one_to_many", childPK: false, fkNullable: true,
			wantMermaid: "|o--o{", wantTail: "teeodot", wantHead: "crowodot",
		},
		{
			name: "one_to_one", childPK: true, fkNullable: false,
			wantMermaid: "||--||", wantTail: "tee", wantHead: "tee",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			parent := &metadata.Table{
				Name: "parent", TableType: "table",
				Columns: []*metadata.Column{
					{Name: "id", Position: 1, PrimaryKey: true, ColumnType: "INTEGER", Kind: kind.Int},
				},
			}
			child := &metadata.Table{
				Name: "child", TableType: "table",
				Columns: []*metadata.Column{
					{
						Name: "parent_id", Position: 1, PrimaryKey: tc.childPK,
						Nullable: tc.fkNullable, ColumnType: "INTEGER", Kind: kind.Int,
					},
				},
				FK: &metadata.FKGroup{Outgoing: []*metadata.ForeignKey{{
					Name: "fk_child_parent", Table: "child", Columns: []string{"parent_id"},
					RefTable: "parent", RefColumns: []string{"id"},
				}}},
			}
			src := &metadata.Source{Handle: "@p", Tables: []*metadata.Table{parent, child}}
			metadata.LinkForeignKeys(nil, src)

			gotMermaid := mermaid.SourceDiagram(src.Tables)
			require.Contains(t, gotMermaid, "parent "+tc.wantMermaid+" child",
				"mermaid cardinality token")

			gotDOT := erddot.SourceDiagram(src.Tables)
			require.Contains(t, gotDOT,
				`t1:c1 -> t2:c1 [dir=both, arrowtail=`+tc.wantTail+`, arrowhead=`+tc.wantHead+`,`,
				"DOT arrowheads must match the Mermaid cardinality")
		})
	}
}

// TestSourceDiagram_edgeEnds verifies that each edge joins key columns of its
// tables, and that every end has a port. Without a port, the edge can cut
// through another table. A self-reference has no ports.
func TestSourceDiagram_edgeEnds(t *testing.T) {
	column := func(name string) *metadata.Column {
		return &metadata.Column{Name: name, ColumnType: "INTEGER", Kind: kind.Int}
	}

	testCases := []struct {
		name string
		fks  []*metadata.ForeignKey
		want []string
	}{
		{
			name: "single_column",
			fks:  []*metadata.ForeignKey{{Columns: []string{"b"}, RefColumns: []string{"y"}}},
			want: []string{"t1:c2 -> t2:c2"},
		},
		{
			name: "composite",
			fks:  []*metadata.ForeignKey{{Columns: []string{"c", "b"}, RefColumns: []string{"y", "x"}}},
			want: []string{"t1:c2 -> t2:c3"},
		},
		{
			// These two differ only in their second columns.
			name: "composite_shared_column",
			fks: []*metadata.ForeignKey{
				{Columns: []string{"a", "b"}, RefColumns: []string{"y", "x"}},
				{Columns: []string{"a", "c"}, RefColumns: []string{"y", "x"}},
			},
			want: []string{"t1:c1 -> t2:c2", "t1:c1 -> t2:c3"},
		},
		{
			name: "composite_all_columns_shared",
			fks: []*metadata.ForeignKey{
				{Columns: []string{"a", "b"}, RefColumns: []string{"x", "y"}},
				{Columns: []string{"b", "a"}, RefColumns: []string{"x", "y"}},
			},
			want: []string{"t1:c1 -> t2:c1", "t1:c1 -> t2:c2"},
		},
		{
			// The parent end of an optional key is drawn differently. At the same
			// place, it would hide the other.
			name: "mixed_arrowheads",
			fks: []*metadata.ForeignKey{
				{Columns: []string{"b"}, RefColumns: []string{"x"}},
				{Columns: []string{"nullable"}, RefColumns: []string{"x"}},
			},
			want: []string{"t1:c1_tee -> t2:c2", "t1:c1_teeodot -> t2:c4"},
		},
		{
			name: "self_reference",
			fks:  []*metadata.ForeignKey{{RefTable: "child", Columns: []string{"b"}, RefColumns: []string{"a"}}},
			want: []string{"t2:p1:n -> t2:q1:n"},
		},
		{
			name: "self_references",
			fks: []*metadata.ForeignKey{
				{Name: "z", RefTable: "child", Columns: []string{"b"}, RefColumns: []string{"a"}},
				{Name: "z", RefTable: "child", Columns: []string{"c"}, RefColumns: []string{"a"}},
				{Name: "z", RefTable: "child", Columns: []string{"nullable"}, RefColumns: []string{"a"}},
			},
			want: []string{"t2:p1:n -> t2:q1:n", "t2:p2:n -> t2:q2:n", "t2:p3:n -> t2:q3:n"},
		},
		{
			name: "other_case",
			fks:  []*metadata.ForeignKey{{Columns: []string{"B"}, RefColumns: []string{"Y"}}},
			want: []string{"t1:c2 -> t2:c2"},
		},
		{
			name: "other_case_ambiguous",
			fks:  []*metadata.ForeignKey{{Columns: []string{"b"}, RefColumns: []string{"dUP"}}},
			want: []string{"t1:t -> t2:c2"},
		},
		{
			// Without the columns, these two would be the same edge.
			name: "unnamed_keys_to_same_table",
			fks: []*metadata.ForeignKey{
				{Columns: []string{"c"}, RefColumns: []string{"x"}},
				{Columns: []string{"b"}, RefColumns: []string{"x"}},
			},
			want: []string{"t1:c1 -> t2:c2", "t1:c1 -> t2:c3"},
		},
		{
			name: "duplicate_key",
			fks: []*metadata.ForeignKey{
				{Columns: []string{"b"}, RefColumns: []string{"x"}},
				{Columns: []string{"b"}, RefColumns: []string{"x"}},
			},
			want: []string{"t1:c1 -> t2:c2"},
		},
		{
			name: "no_columns",
			fks:  []*metadata.ForeignKey{{}},
			want: []string{"t1:t -> t2:t"},
		},
		{
			// SQLite reports this if the parent has no primary key.
			name: "empty_ref_column",
			fks:  []*metadata.ForeignKey{{Columns: []string{"b"}, RefColumns: []string{""}}},
			want: []string{"t1:t -> t2:c2"},
		},
		{
			name: "unknown_columns",
			fks:  []*metadata.ForeignKey{{Columns: []string{"nope"}, RefColumns: []string{"nope"}}},
			want: []string{"t1:t -> t2:t"},
		},
		{
			name: "unknown_columns_mixed_arrowheads",
			fks: []*metadata.ForeignKey{
				{Columns: []string{"b"}, RefColumns: []string{"nope"}},
				{Columns: []string{"nullable"}, RefColumns: []string{"nope"}},
			},
			want: []string{"t1:t_tee -> t2:c2", "t1:t_teeodot -> t2:c4"},
		},
		{
			// The last column isn't shared, but it's not paired with a parent column.
			name: "composite_missing_ref_column",
			fks: []*metadata.ForeignKey{
				{Columns: []string{"a", "b"}, RefColumns: []string{"y"}},
				{Columns: []string{"a", "c"}, RefColumns: []string{"y"}},
			},
			want: []string{"t1:c2 -> t2:c1", "t1:c2 -> t2:c1"},
		},
		{
			name: "composite_shared_column_other_case",
			fks: []*metadata.ForeignKey{
				{Columns: []string{"a", "b"}, RefColumns: []string{"y", "x"}},
				{Columns: []string{"A", "c"}, RefColumns: []string{"y", "x"}},
			},
			want: []string{"t1:c1 -> t2:c3", "t1:c1 -> t2:c2"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			for _, fk := range tc.fks {
				fk.Table, fk.RefTable = "child", cmp.Or(fk.RefTable, "parent")
			}
			nullable := column("nullable")
			nullable.Nullable = true
			got := erddot.SourceDiagram([]*metadata.Table{
				{Name: "parent", Columns: []*metadata.Column{column("x"), column("y"), column("dup"), column("DUP"), column("")}},
				{
					Name:    "child",
					Columns: []*metadata.Column{column("a"), column("b"), column("c"), nullable},
					FK:      &metadata.FKGroup{Outgoing: tc.fks},
				},
			})

			var ends []string
			for line := range strings.Lines(got) {
				if strings.Contains(line, " -> ") {
					before, _, _ := strings.Cut(strings.TrimSpace(line), " [")
					ends = append(ends, before)
				}
			}
			require.Equal(t, tc.want, ends)
		})
	}
}

// TestSourceDiagram_sameName verifies that each table has its own node, even if
// two have the same name.
func TestSourceDiagram_sameName(t *testing.T) {
	var tables []*metadata.Table
	for _, name := range []string{"a", "a", "b"} {
		tables = append(tables, &metadata.Table{
			Name: name, Columns: []*metadata.Column{{Name: "id", ColumnType: "INTEGER", Kind: kind.Int}},
		})
	}
	got := erddot.SourceDiagram(tables)
	for _, id := range []string{"t1", "t2", "t3"} {
		require.Equal(t, 1, strings.Count(got, "    "+id+" [label="), id)
	}
}
