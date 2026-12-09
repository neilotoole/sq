package clickhouse

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// The sorting_key, partition_key and engine_full values in these tests are
// as ClickHouse 25.8 and 26.11 report them in system.tables.

// The SETTINGS clauses that end engine_full values: settingsRevKey for a
// table with a descending key position, and settings otherwise.
const (
	settings       = " SETTINGS index_granularity = 8192"
	settingsRevKey = " SETTINGS allow_experimental_reverse_key = 1, index_granularity = 8192"
)

func TestSplitKey(t *testing.T) {
	testCases := []struct {
		key  string
		want []string
	}{
		{key: "", want: nil},
		{key: "tuple()", want: nil},
		{key: "()", want: nil},
		{key: "a", want: []string{"a"}},
		{key: "(a)", want: []string{"a"}},
		{key: "((a))", want: []string{"a"}},
		{key: "a, b, c", want: []string{"a", "b", "c"}},
		{key: "(a, b)", want: []string{"a", "b"}},
		{key: "tuple(a, s)", want: []string{"a", "s"}},
		{key: "(toYear(d), s)", want: []string{"toYear(d)", "s"}},
		{key: "(a + b)", want: []string{"a + b"}},
		{key: "(a + b), c", want: []string{"a + b", "c"}},
		{key: "(a) + (b)", want: []string{"(a) + (b)"}},
		{key: "a % 4", want: []string{"a % 4"}},
		{key: "-a, b", want: []string{"-a", "b"}},
		{key: "tuple(a, b DESC, c)", want: []string{"a", "b DESC", "c"}},
		{key: "a DESC", want: []string{"a DESC"}},
		{key: "user_id, toDate(ts), `my col`, `we\\`ird`", want: []string{"user_id", "toDate(ts)", "`my col`", "`we\\`ird`"}},
		{key: "a, concat(s, ', x'), tuple(a, s)", want: []string{"a", "concat(s, ', x')", "tuple(a, s)"}},
		{key: "a, concat(s, ', x'), (a, s)", want: []string{"a", "concat(s, ', x')", "(a, s)"}},
		{key: "`a,b`, `c)`", want: []string{"`a,b`", "`c)`"}},
		{key: "a, arrayMap(x -> x + 1, [1, 2])[1]", want: []string{"a", "arrayMap(x -> x + 1, [1, 2])[1]"}},
		{key: "tuplex(a, b)", want: []string{"tuplex(a, b)"}},

		// Malformed.
		{key: "a, b)", want: nil},
		{key: "a, , b", want: nil},
		{key: "a,", want: nil},
	}

	for _, tc := range testCases {
		t.Run(tc.key, func(t *testing.T) {
			require.Equal(t, tc.want, splitKey(tc.key))
		})
	}
}

func TestParseIdent(t *testing.T) {
	testCases := []struct {
		s      string
		want   string
		wantOK bool
	}{
		{s: "a", want: "a", wantOK: true},
		{s: "user_id", want: "user_id", wantOK: true},
		{s: "_x9", want: "_x9", wantOK: true},
		{s: "Foo", want: "Foo", wantOK: true},
		{s: "desc", want: "desc", wantOK: true},
		{s: "`select`", want: "select", wantOK: true},
		{s: "`my col`", want: "my col", wantOK: true},
		{s: "`naïve`", want: "naïve", wantOK: true},
		{s: "`a.b`", want: "a.b", wantOK: true},
		{s: "`we\\`ird`", want: "we`ird", wantOK: true},
		{s: "`we``ird`", want: "we`ird", wantOK: true},
		{s: "`back\\\\slash`", want: `back\slash`, wantOK: true},
		{s: "`tab\\there`", want: "tab\there", wantOK: true},
		{s: "`quo'te`", want: "quo'te", wantOK: true},
		{s: "`\"q\"`", want: `"q"`, wantOK: true},
		{s: `"my col"`, want: "my col", wantOK: true},

		{s: "", wantOK: false},
		{s: "9a", wantOK: false},
		{s: "a.b", wantOK: false},
		{s: "-a", wantOK: false},
		{s: "toDate(ts)", wantOK: false},
		{s: "a b", wantOK: false},
		{s: "`a` + `b`", wantOK: false},
		{s: "`open", wantOK: false},
		{s: "`", wantOK: false},
		{s: "'a'", wantOK: false},
	}

	for _, tc := range testCases {
		t.Run(tc.s, func(t *testing.T) {
			got, ok := parseIdent(tc.s)
			require.Equal(t, tc.wantOK, ok)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestOrderByClause(t *testing.T) {
	testCases := []struct {
		engineFull string
		want       string
	}{
		{engineFull: "", want: ""},
		{engineFull: "Memory", want: ""},
		{engineFull: "Distributed('default', 'lp', 'plain', rand())", want: ""},
		{engineFull: "MergeTree ORDER BY a" + settings, want: "a"},
		{engineFull: "MergeTree ORDER BY a", want: "a"},
		{engineFull: "MergeTree ORDER BY tuple()" + settings, want: "tuple()"},
		{
			engineFull: "MergeTree PARTITION BY toYYYYMM(ts) ORDER BY (user_id, toDate(ts))" + settings,
			want:       "(user_id, toDate(ts))",
		},
		{
			engineFull: "MergeTree PRIMARY KEY (a) ORDER BY (a, b, c)" + settings,
			want:       "(a, b, c)",
		},
		{
			engineFull: "MergeTree ORDER BY tuple(a, b DESC, c)" + settingsRevKey,
			want:       "tuple(a, b DESC, c)",
		},
		{
			engineFull: "MergeTree ORDER BY a DESC" + settingsRevKey,
			want:       "a DESC",
		},
		{
			engineFull: "MergeTree ORDER BY (a, intHash32(a)) SAMPLE BY intHash32(a)" + settings,
			want:       "(a, intHash32(a))",
		},
		{
			engineFull: "MergeTree PARTITION BY toYYYYMM(ts) ORDER BY a TTL ts + toIntervalYear(1)" + settings,
			want:       "a",
		},
		{engineFull: "ReplacingMergeTree(v) ORDER BY a" + settings, want: "a"},
		{
			// The keywords inside quotes, or inside the key's brackets, don't count.
			engineFull: "MergeTree ORDER BY (`x ORDER BY`, ` TTL y`) SETTINGS storage_policy = ' ORDER BY z'",
			want:       "(`x ORDER BY`, ` TTL y`)",
		},
		{engineFull: "MergeTree PARTITION BY `ORDER BY` ORDER BY b", want: "b"},
		{
			// A keyword inside the key's brackets, here a column named TTL,
			// doesn't end the clause.
			engineFull: "MergeTree ORDER BY (a, TTL % 2)" + settings,
			want:       "(a, TTL % 2)",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.engineFull, func(t *testing.T) {
			require.Equal(t, tc.want, orderByClause(tc.engineFull))
		})
	}
}

func TestSortDirections(t *testing.T) {
	const (
		asc  = metadata.SortAsc
		desc = metadata.SortDesc
	)

	testCases := []struct {
		name       string
		engineFull string
		sortingKey string
		want       []string
	}{
		{
			name:       "single",
			engineFull: "MergeTree ORDER BY a" + settings,
			sortingKey: "a",
			want:       []string{asc},
		},
		{
			name:       "single_desc",
			engineFull: "MergeTree ORDER BY a DESC" + settingsRevKey,
			sortingKey: "a",
			want:       []string{desc},
		},
		{
			name:       "tuple_desc",
			engineFull: "MergeTree ORDER BY tuple(a, b DESC, c)" + settingsRevKey,
			sortingKey: "a, b, c",
			want:       []string{asc, desc, asc},
		},
		{
			name:       "expr_desc",
			engineFull: "MergeTree ORDER BY tuple(toDate(ts) DESC, a)" + settingsRevKey,
			sortingKey: "toDate(ts), a",
			want:       []string{desc, asc},
		},
		{
			name:       "column_named_desc",
			engineFull: "MergeTree ORDER BY tuple(desc DESC, a, desc)" + settingsRevKey,
			sortingKey: "desc, a, desc",
			want:       []string{desc, asc, asc},
		},
		{
			name:       "parens",
			engineFull: "MergeTree ORDER BY (a + b)" + settings,
			sortingKey: "(a + b)",
			want:       []string{asc},
		},
		{
			name:       "parens_desc",
			engineFull: "MergeTree ORDER BY (a + b) DESC" + settings,
			sortingKey: "(a + b)",
			want:       []string{desc},
		},
		{
			name:       "explicit_asc",
			engineFull: "MergeTree ORDER BY tuple(a ASC, b DESC)",
			sortingKey: "a, b",
			want:       []string{asc, desc},
		},
		{
			name:       "quoted",
			engineFull: "MergeTree PARTITION BY toYYYYMM(ts) ORDER BY (user_id, toDate(ts), `my col`, `we\\`ird`)" + settings,
			sortingKey: "user_id, toDate(ts), `my col`, `we\\`ird`",
			want:       []string{asc, asc, asc, asc},
		},
		{
			name:       "count_mismatch",
			engineFull: "MergeTree ORDER BY (a, b)" + settings,
			sortingKey: "a",
			want:       nil,
		},
		{
			name:       "text_mismatch",
			engineFull: "MergeTree ORDER BY (a, c)" + settings,
			sortingKey: "a, b",
			want:       nil,
		},
		{
			name:       "no_clause",
			engineFull: "Memory",
			sortingKey: "a",
			want:       nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, sortDirections(tc.engineFull, splitKey(tc.sortingKey)))
		})
	}
}

func TestBuildLayout(t *testing.T) {
	cols := func(names ...string) []*metadata.Column {
		cols := make([]*metadata.Column, len(names))
		for i, name := range names {
			cols[i] = &metadata.Column{Name: name}
		}
		return cols
	}
	sortCol := func(name, dir string) *metadata.SortKeyPart {
		return &metadata.SortKeyPart{Column: name, Direction: dir}
	}
	sortExpr := func(expr, dir string) *metadata.SortKeyPart {
		return &metadata.SortKeyPart{Expr: expr, Direction: dir}
	}

	testCases := []struct {
		name         string
		sortingKey   string
		partitionKey string
		engineFull   string
		cols         []*metadata.Column
		want         *metadata.Layout
	}{
		{
			name:       "view",
			engineFull: "",
			cols:       cols("a"),
			want:       nil,
		},
		{
			name:       "memory",
			engineFull: "Memory",
			cols:       cols("a"),
			want:       nil,
		},
		{
			name:       "no_sorting_key",
			engineFull: "MergeTree ORDER BY tuple()" + settings,
			cols:       cols("a"),
			want:       nil,
		},
		{
			name:       "columns",
			sortingKey: "a, b",
			engineFull: "MergeTree ORDER BY (a, b)" + settings,
			cols:       cols("a", "b"),
			want: &metadata.Layout{SortOrder: []*metadata.SortKeyPart{
				sortCol("a", metadata.SortAsc),
				sortCol("b", metadata.SortAsc),
			}},
		},
		{
			name:         "exprs_and_partitioning",
			sortingKey:   "user_id, toDate(ts), `my col`, `we\\`ird`",
			partitionKey: "toYYYYMM(ts)",
			engineFull:   "MergeTree PARTITION BY toYYYYMM(ts) ORDER BY (user_id, toDate(ts), `my col`, `we\\`ird`)" + settings,
			cols:         cols("ts", "user_id", "my col", "we`ird"),
			want: &metadata.Layout{
				SortOrder: []*metadata.SortKeyPart{
					sortCol("user_id", metadata.SortAsc),
					sortExpr("toDate(ts)", metadata.SortAsc),
					sortCol("my col", metadata.SortAsc),
					sortCol("we`ird", metadata.SortAsc),
				},
				Partitioning: &metadata.Partitioning{
					Method: metadata.PartitionValue,
					Keys:   []*metadata.KeyPart{{Expr: "toYYYYMM(ts)"}},
				},
			},
		},
		{
			name:       "desc",
			sortingKey: "toDate(ts), a",
			engineFull: "MergeTree ORDER BY tuple(toDate(ts) DESC, a)" + settingsRevKey,
			cols:       cols("ts", "a"),
			want: &metadata.Layout{SortOrder: []*metadata.SortKeyPart{
				sortExpr("toDate(ts)", metadata.SortDesc),
				sortCol("a", metadata.SortAsc),
			}},
		},
		{
			name:         "partitioning_only",
			partitionKey: "(toYear(d), s)",
			engineFull:   "MergeTree PARTITION BY (toYear(d), s) ORDER BY tuple()" + settings,
			cols:         cols("d", "s"),
			want: &metadata.Layout{Partitioning: &metadata.Partitioning{
				Method: metadata.PartitionValue,
				Keys:   []*metadata.KeyPart{{Expr: "toYear(d)"}, {Column: "s"}},
			}},
		},
		{
			name:         "partition_tuple",
			sortingKey:   "a",
			partitionKey: "tuple(a, s)",
			engineFull:   "MergeTree PARTITION BY tuple(a, s) ORDER BY a" + settings,
			cols:         cols("a", "s"),
			want: &metadata.Layout{
				SortOrder: []*metadata.SortKeyPart{sortCol("a", metadata.SortAsc)},
				Partitioning: &metadata.Partitioning{
					Method: metadata.PartitionValue,
					Keys:   []*metadata.KeyPart{{Column: "a"}, {Column: "s"}},
				},
			},
		},
		{
			// An identifier that isn't one of the table's columns is
			// reported as an expression.
			name:       "unknown_ident",
			sortingKey: "a, b",
			engineFull: "MergeTree ORDER BY (a, b)" + settings,
			cols:       cols("a"),
			want: &metadata.Layout{SortOrder: []*metadata.SortKeyPart{
				sortCol("a", metadata.SortAsc),
				sortExpr("b", metadata.SortAsc),
			}},
		},
		{
			// A compound identifier, such as a tuple's element, isn't a
			// column of the table, even when a column has the same name.
			name:       "compound_ident",
			sortingKey: "a, t.x",
			engineFull: "MergeTree ORDER BY (a, t.x)" + settings,
			cols:       cols("a", "t.x"),
			want: &metadata.Layout{SortOrder: []*metadata.SortKeyPart{
				sortCol("a", metadata.SortAsc),
				sortExpr("t.x", metadata.SortAsc),
			}},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := buildLayout(lg.Discard(), "tbl", tc.sortingKey, tc.partitionKey, tc.engineFull, tc.cols)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestHasDescKeyword(t *testing.T) {
	testCases := []struct {
		engineFull string
		want       bool
	}{
		{engineFull: "", want: false},
		{engineFull: "MergeTree ORDER BY (a, b)" + settings, want: false},
		{engineFull: "MergeTree ORDER BY a DESC" + settingsRevKey, want: true},
		{engineFull: "MergeTree ORDER BY tuple(a, b DESC, c)" + settingsRevKey, want: true},
		{engineFull: "MergeTree ORDER BY tuple(toDate(ts) DESC)", want: true},
		{engineFull: "MergeTree ORDER BY (DESC, a)", want: true},
		{engineFull: "MergeTree ORDER BY (desc, a)" + settings, want: false},
		{engineFull: "MergeTree ORDER BY (`x DESC`, a)" + settings, want: false},
		{engineFull: "MergeTree ORDER BY (DESCR, a_DESC, a)" + settings, want: false},
		{engineFull: "MergeTree ORDER BY (a, b) COMMENT 'sorted DESC'", want: false},
		{engineFull: "MergeTree ORDER BY (`DESC`, b DESC)", want: true},
	}

	for _, tc := range testCases {
		t.Run(tc.engineFull, func(t *testing.T) {
			require.Equal(t, tc.want, hasDescKeyword(tc.engineFull))
		})
	}
}

// TestBuildLayout_DirectionMismatch verifies what's reported when the ORDER BY
// clause in engine_full can't be matched to the sorting key.
func TestBuildLayout_DirectionMismatch(t *testing.T) {
	cols := []*metadata.Column{{Name: "a"}, {Name: "b"}}

	t.Run("no_desc", func(t *testing.T) {
		// Without a DESC keyword, every position is ascending, so the sort
		// order is reported, and no warning is logged.
		buf := &bytes.Buffer{}
		got := buildLayout(slog.New(slog.NewTextHandler(buf, nil)), "tbl", "a, b", "",
			"MergeTree ORDER BY (a, c)"+settings, cols)
		require.Equal(t, &metadata.Layout{SortOrder: []*metadata.SortKeyPart{
			{Column: "a", Direction: metadata.SortAsc},
			{Column: "b", Direction: metadata.SortAsc},
		}}, got)
		require.Empty(t, buf.String())
	})

	t.Run("desc", func(t *testing.T) {
		// With a DESC keyword, the directions are unknown: the sort order is
		// left out, the partitioning is still reported, and a warning is
		// logged.
		buf := &bytes.Buffer{}
		got := buildLayout(slog.New(slog.NewTextHandler(buf, nil)), "tbl", "a, b", "a",
			"MergeTree PARTITION BY a ORDER BY tuple(a, c DESC)"+settingsRevKey, cols)
		require.Equal(t, &metadata.Layout{Partitioning: &metadata.Partitioning{
			Method: metadata.PartitionValue,
			Keys:   []*metadata.KeyPart{{Column: "a"}},
		}}, got)
		require.Contains(t, buf.String(), "level=WARN")
		require.Contains(t, buf.String(), "omitting its sort order")
	})

	t.Run("desc_no_partitioning", func(t *testing.T) {
		got := buildLayout(lg.Discard(), "tbl", "a, b", "",
			"MergeTree ORDER BY tuple(a, c DESC)"+settingsRevKey, cols)
		require.Nil(t, got)
	})
}
