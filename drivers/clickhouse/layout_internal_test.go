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
	// Each key is split both ways: as a list (the form of sorting_key), and
	// as written in DDL (the form of partition_key, and of the ORDER BY
	// clause in engine_full).
	testCases := []struct {
		key     string
		list    []string // The result of splitKey(key, false).
		wrapped []string // The result of splitKey(key, true).
	}{
		{key: "", list: nil, wrapped: nil},
		{key: "a", list: []string{"a"}, wrapped: []string{"a"}},
		{key: "(a)", list: []string{"a"}, wrapped: []string{"a"}},
		{key: "((a))", list: []string{"a"}, wrapped: []string{"a"}},
		{key: "a, b, c", list: []string{"a", "b", "c"}, wrapped: []string{"a", "b", "c"}},
		{key: "(a + b)", list: []string{"a + b"}, wrapped: []string{"a + b"}},
		{key: "(a + b), c", list: []string{"a + b", "c"}, wrapped: []string{"a + b", "c"}},
		{key: "(a) + (b)", list: []string{"(a) + (b)"}, wrapped: []string{"(a) + (b)"}},
		{key: "tuple(a, b).1", list: []string{"tuple(a, b).1"}, wrapped: []string{"tuple(a, b).1"}},
		{key: "tuple(a) + tuple(b)", list: []string{"tuple(a) + tuple(b)"}, wrapped: []string{"tuple(a) + tuple(b)"}},
		{key: "a % 4", list: []string{"a % 4"}, wrapped: []string{"a % 4"}},
		{key: "-a, b", list: []string{"-a", "b"}, wrapped: []string{"-a", "b"}},
		{key: "a DESC", list: []string{"a DESC"}, wrapped: []string{"a DESC"}},
		{
			key:     "user_id, toDate(ts), `my col`, `we\\`ird`",
			list:    []string{"user_id", "toDate(ts)", "`my col`", "`we\\`ird`"},
			wrapped: []string{"user_id", "toDate(ts)", "`my col`", "`we\\`ird`"},
		},
		{
			key:     "a, concat(s, ', x'), tuple(a, s)",
			list:    []string{"a", "concat(s, ', x')", "tuple(a, s)"},
			wrapped: []string{"a", "concat(s, ', x')", "tuple(a, s)"},
		},
		{
			key:     "a, concat(s, ', x'), (a, s)",
			list:    []string{"a", "concat(s, ', x')", "(a, s)"},
			wrapped: []string{"a", "concat(s, ', x')", "(a, s)"},
		},
		{key: "(a, b), c", list: []string{"(a, b)", "c"}, wrapped: []string{"(a, b)", "c"}},
		{key: "`a,b`, `c)`", list: []string{"`a,b`", "`c)`"}, wrapped: []string{"`a,b`", "`c)`"}},
		{
			key:     "a, arrayMap(x -> x + 1, [1, 2])[1]",
			list:    []string{"a", "arrayMap(x -> x + 1, [1, 2])[1]"},
			wrapped: []string{"a", "arrayMap(x -> x + 1, [1, 2])[1]"},
		},
		{key: "tuplex(a, b)", list: []string{"tuplex(a, b)"}, wrapped: []string{"tuplex(a, b)"}},
		{key: "data.a", list: []string{"data.a"}, wrapped: []string{"data.a"}},

		// A tuple is a single position in a list, but its elements are the
		// positions in a key as written in DDL.
		{key: "tuple()", list: []string{"tuple()"}, wrapped: nil},
		{key: "()", list: []string{"()"}, wrapped: nil},
		{key: "tuple(a, b)", list: []string{"tuple(a, b)"}, wrapped: []string{"a", "b"}},
		{key: "(a, b)", list: []string{"(a, b)"}, wrapped: []string{"a", "b"}},
		{key: "(toYear(d), s)", list: []string{"(toYear(d), s)"}, wrapped: []string{"toYear(d)", "s"}},
		{key: "tuple(tuple(a, b))", list: []string{"tuple(tuple(a, b))"}, wrapped: []string{"tuple(a, b)"}},
		// ClickHouse 26.11 keeps redundant parentheses around a DDL key.
		{key: "((a, b))", list: []string{"(a, b)"}, wrapped: []string{"a", "b"}},
		{key: "(((a, b)))", list: []string{"(a, b)"}, wrapped: []string{"a", "b"}},
		{key: "(tuple(a, b))", list: []string{"tuple(a, b)"}, wrapped: []string{"a", "b"}},
		{key: "(tuple())", list: []string{"tuple()"}, wrapped: nil},
		{key: "tuple((a, b))", list: []string{"tuple((a, b))"}, wrapped: []string{"(a, b)"}},
		{key: "tuple(a, b DESC, c)", list: []string{"tuple(a, b DESC, c)"}, wrapped: []string{"a", "b DESC", "c"}},
		{
			key:     "tuple((a, b) DESC, c)",
			list:    []string{"tuple((a, b) DESC, c)"},
			wrapped: []string{"(a, b) DESC", "c"},
		},

		// Malformed.
		{key: "a, b)", list: nil, wrapped: nil},
		{key: "a, , b", list: nil, wrapped: nil},
		{key: "a,", list: nil, wrapped: nil},
		{key: "(a, , b)", list: []string{"(a, , b)"}, wrapped: nil},
	}

	for _, tc := range testCases {
		t.Run(tc.key, func(t *testing.T) {
			require.Equal(t, tc.list, splitKey(tc.key, false), "list")
			require.Equal(t, tc.wrapped, splitKey(tc.key, true), "wrapped")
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
		{s: "`line\\nbreak`", want: "line\nbreak", wantOK: true},
		{s: "`\\a\\b\\f\\r\\v\\0`", want: "\a\b\f\r\v\x00", wantOK: true},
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

// TestOrderByClause verifies the shortest possible ORDER BY clause that
// orderByClauses finds, which is the clause unless the key has a column named
// like a keyword.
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
			engineFull: "MergeTree ORDER BY tuple(a, b DESC) UNIQUE KEY a" + settingsRevKey,
			want:       "tuple(a, b DESC)",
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
			// A keyword straight after ORDER BY is the key: here, columns
			// named TTL and SETTINGS, which ClickHouse writes unquoted.
			engineFull: "MergeTree PARTITION BY TTL ORDER BY TTL DESC" + settingsRevKey,
			want:       "TTL DESC",
		},
		{engineFull: "MergeTree ORDER BY TTL" + settings, want: "TTL"},
		{engineFull: "MergeTree ORDER BY SETTINGS DESC" + settingsRevKey, want: "SETTINGS DESC"},
		{
			// A keyword inside the key's brackets, here a column named TTL,
			// doesn't end the clause.
			engineFull: "MergeTree ORDER BY (a, TTL % 2)" + settings,
			want:       "(a, TTL % 2)",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.engineFull, func(t *testing.T) {
			clauses := orderByClauses(tc.engineFull)
			if tc.want == "" {
				require.Empty(t, clauses)
				return
			}
			require.NotEmpty(t, clauses)
			require.Equal(t, tc.want, clauses[0])
		})
	}
}

func TestOrderByClauses(t *testing.T) {
	testCases := []struct {
		engineFull string
		want       []string
	}{
		{engineFull: "Memory", want: nil},
		{engineFull: "MergeTree ORDER BY a", want: []string{"a"}},
		{
			engineFull: "MergeTree ORDER BY a" + settings,
			want:       []string{"a", "a" + settings},
		},
		{
			engineFull: "MergeTree ORDER BY a + TTL DESC TTL toDateTime(a) + toIntervalDay(1)" + settingsRevKey,
			want: []string{
				"a +",
				"a + TTL DESC",
				"a + TTL DESC TTL toDateTime(a) + toIntervalDay(1)",
				"a + TTL DESC TTL toDateTime(a) + toIntervalDay(1)" + settingsRevKey,
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.engineFull, func(t *testing.T) {
			require.Equal(t, tc.want, orderByClauses(tc.engineFull))
		})
	}
}

func TestClauseDirections(t *testing.T) {
	testCases := []struct {
		name      string
		clause    string
		sortElems []string
		versioned bool
		want      []string
	}{
		{
			name:      "empty_tuple",
			clause:    "tuple()",
			sortElems: []string{"ver"},
			versioned: true,
			want:      []string{metadata.SortAsc},
		},
		{
			// ClickHouse 26.11, for ORDER BY ((tuple())).
			name:      "empty_tuple_parens",
			clause:    "(tuple())",
			sortElems: []string{"ver"},
			versioned: true,
			want:      []string{metadata.SortAsc},
		},
		{
			name:      "empty_parens",
			clause:    "()",
			sortElems: []string{"ver"},
			versioned: true,
			want:      []string{metadata.SortAsc},
		},
		{
			// A malformed candidate has no positions to match, not zero
			// positions. This one is from ClickHouse 26.11: a
			// VersionedCollapsingMergeTree with ORDER BY tuple(), and a
			// second TTL rule that starts with a column named COMMENT.
			name:      "malformed",
			clause:    "tuple() TTL d + toIntervalDay(1) WHERE sign = -1,",
			sortElems: []string{"ver"},
			versioned: true,
			want:      nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := clauseDirections(tc.clause, tc.sortElems, tc.versioned)
			require.Equal(t, tc.want, got)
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
			// ClickHouse 26.11, with enable_unique_key.
			name:       "unique_key",
			engineFull: "MergeTree ORDER BY tuple(a, b DESC) UNIQUE KEY a" + settingsRevKey,
			sortingKey: "a, b",
			want:       []string{asc, desc},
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
			engineFull: "MergeTree ORDER BY (a + b) DESC" + settingsRevKey,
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
			// A tuple-valued sorting key is a single position.
			name:       "tuple_key",
			engineFull: "MergeTree ORDER BY tuple(tuple(a, b))" + settings,
			sortingKey: "tuple(a, b)",
			want:       []string{asc},
		},
		{
			name:       "tuple_key_desc",
			engineFull: "MergeTree ORDER BY tuple(tuple(a, b) DESC)" + settingsRevKey,
			sortingKey: "tuple(a, b)",
			want:       []string{desc},
		},
		{
			name:       "tuple_position_desc",
			engineFull: "MergeTree ORDER BY tuple((a, b) DESC, c)" + settingsRevKey,
			sortingKey: "(a, b), c",
			want:       []string{desc, asc},
		},
		{
			// ClickHouse 25.8 writes tuple(tuple(a, b)) as tuple((a, b)).
			name:       "tuple_key_25_8",
			engineFull: "MergeTree ORDER BY tuple((a, b))" + settings,
			sortingKey: "(a, b)",
			want:       []string{asc},
		},
		{
			// ClickHouse 25.8 writes tuple((a, b) DESC, c) as ((a, b) DESC, c).
			name:       "tuple_position_desc_25_8",
			engineFull: "MergeTree ORDER BY ((a, b) DESC, c)" + settingsRevKey,
			sortingKey: "(a, b), c",
			want:       []string{desc, asc},
		},
		{
			// A column named TTL inside the key: the first TTL isn't the
			// start of the TTL clause.
			name:       "keyword_in_key_desc",
			engineFull: "MergeTree ORDER BY a + TTL DESC TTL toDateTime(a) + toIntervalDay(1)" + settingsRevKey,
			sortingKey: "a + TTL",
			want:       []string{desc},
		},
		{
			name:       "keyword_in_key",
			engineFull: "MergeTree ORDER BY a + TTL" + settings,
			sortingKey: "a + TTL",
			want:       []string{asc},
		},
		{
			name:       "settings_in_key_desc",
			engineFull: "MergeTree ORDER BY a * SETTINGS DESC" + settingsRevKey,
			sortingKey: "a * SETTINGS",
			want:       []string{desc},
		},
		{
			// A column named DESC or ASC can end an expression.
			name:       "column_named_desc_in_expr",
			engineFull: "MergeTree ORDER BY a + DESC" + settings,
			sortingKey: "a + DESC",
			want:       []string{asc},
		},
		{
			name:       "column_named_desc_in_expr_desc",
			engineFull: "MergeTree ORDER BY a + DESC DESC" + settingsRevKey,
			sortingKey: "a + DESC",
			want:       []string{desc},
		},
		{
			name:       "column_named_asc_in_expr",
			engineFull: "MergeTree ORDER BY tuple(b DESC, a + ASC)" + settingsRevKey,
			sortingKey: "b, a + ASC",
			want:       []string{desc, asc},
		},
		{
			name:       "leading_keyword_desc",
			engineFull: "MergeTree PARTITION BY TTL ORDER BY TTL DESC" + settingsRevKey,
			sortingKey: "TTL",
			want:       []string{desc},
		},
		{
			// ClickHouse 26.11 keeps the redundant parentheses of ORDER BY
			// ((a, b)), whose sorting key is "a, b".
			name:       "double_parens",
			engineFull: "MergeTree ORDER BY ((a, b))" + settings,
			sortingKey: "a, b",
			want:       []string{asc, asc},
		},
		{
			// ClickHouse 26.11, for ORDER BY ((tuple())), with a version
			// column named DESC.
			name:       "versioned_no_key_parens",
			engineFull: "VersionedCollapsingMergeTree(sign, DESC) ORDER BY (tuple())" + settings,
			sortingKey: "DESC",
			want:       []string{asc},
		},
		{
			// ClickHouse 26.11, for ORDER BY ((tuple())), with a TTL on a
			// column named DESC.
			name:       "versioned_no_key_parens_ttl",
			engineFull: "VersionedCollapsingMergeTree(sign, ver) ORDER BY (tuple()) TTL DESC + toIntervalDay(1)" + settings,
			sortingKey: "ver",
			want:       []string{asc},
		},
		{
			// VersionedCollapsingMergeTree appends its version column, ver,
			// to the sorting key.
			name:       "versioned_appended",
			engineFull: "VersionedCollapsingMergeTree(sign, ver) ORDER BY (a, b)" + settings,
			sortingKey: "a, b, ver",
			want:       []string{asc, asc, asc},
		},
		{
			name:       "versioned_appended_desc",
			engineFull: "VersionedCollapsingMergeTree(sign, ver) ORDER BY tuple(a, b DESC)" + settingsRevKey,
			sortingKey: "a, b, ver",
			want:       []string{asc, desc, asc},
		},
		{
			name:       "versioned_appended_single_desc",
			engineFull: "VersionedCollapsingMergeTree(sign, ver) ORDER BY a DESC" + settingsRevKey,
			sortingKey: "a, ver",
			want:       []string{desc, asc},
		},
		{
			// The version column is already in the clause, so ClickHouse 26.11
			// doesn't append it.
			name:       "versioned_in_clause",
			engineFull: "VersionedCollapsingMergeTree(sign, ver) ORDER BY tuple(a, ver DESC)" + settingsRevKey,
			sortingKey: "a, ver",
			want:       []string{asc, desc},
		},
		{
			// ClickHouse 25.8 appends the version column even when the clause
			// has it.
			name:       "versioned_in_clause_25_8",
			engineFull: "VersionedCollapsingMergeTree(sign, ver) ORDER BY (a, ver DESC)" + settingsRevKey,
			sortingKey: "a, ver, ver",
			want:       []string{asc, desc, asc},
		},
		{
			name:       "versioned_only_version_25_8",
			engineFull: "VersionedCollapsingMergeTree(sign, ver) ORDER BY ver" + settings,
			sortingKey: "ver, ver",
			want:       []string{asc, asc},
		},
		{
			// ORDER BY tuple() has no positions, so the sorting key is the
			// appended version column alone.
			name:       "versioned_no_key",
			engineFull: "VersionedCollapsingMergeTree(sign, ver) ORDER BY tuple()" + settings,
			sortingKey: "ver",
			want:       []string{asc},
		},
		{
			// From ClickHouse 26.11: a TTL rule that starts with a column
			// named COMMENT gives a later, malformed candidate clause.
			name: "versioned_no_key_comment_column",
			engineFull: "VersionedCollapsingMergeTree(sign, ver) ORDER BY tuple() TTL d + toIntervalDay(1) " +
				"WHERE sign = -1, COMMENT + toIntervalDay(1) WHERE sign = 1" + settings,
			sortingKey: "ver",
			want:       []string{asc},
		},
		{
			name:       "replicated_versioned_appended",
			engineFull: "ReplicatedVersionedCollapsingMergeTree('/t', 'r', sign, ver) ORDER BY tuple(a DESC)" + settingsRevKey,
			sortingKey: "a, ver",
			want:       []string{desc, asc},
		},
		{
			// Only VersionedCollapsingMergeTree appends a position.
			name:       "other_engine_extra_position",
			engineFull: "CollapsingMergeTree(sign) ORDER BY tuple(a DESC)" + settingsRevKey,
			sortingKey: "a, ver",
			want:       nil,
		},
		{
			name:       "versioned_two_extra_positions",
			engineFull: "VersionedCollapsingMergeTree(sign, ver) ORDER BY a DESC" + settingsRevKey,
			sortingKey: "a, b, ver",
			want:       nil,
		},
		{
			name:       "versioned_prefix_mismatch",
			engineFull: "VersionedCollapsingMergeTree(sign, ver) ORDER BY tuple(c, b DESC)" + settingsRevKey,
			sortingKey: "a, b, ver",
			want:       nil,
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
			require.Equal(t, tc.want, sortDirections(tc.engineFull, splitKey(tc.sortingKey, false)))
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
			// A Nested column's field is a column of its own, data.a.
			name:         "nested_field",
			sortingKey:   "data.a",
			partitionKey: "data.a",
			engineFull:   "MergeTree PARTITION BY data.a ORDER BY data.a" + settings,
			cols:         cols("data.a", "data.b"),
			want: &metadata.Layout{
				SortOrder: []*metadata.SortKeyPart{sortCol("data.a", metadata.SortAsc)},
				Partitioning: &metadata.Partitioning{
					Method: metadata.PartitionValue,
					Keys:   []*metadata.KeyPart{{Column: "data.a"}},
				},
			},
		},
		{
			// A Tuple column's field isn't a column of its own.
			name:       "tuple_field",
			sortingKey: "a.b",
			engineFull: "MergeTree ORDER BY a.b" + settings,
			cols:       cols("a"),
			want: &metadata.Layout{SortOrder: []*metadata.SortKeyPart{
				sortExpr("a.b", metadata.SortAsc),
			}},
		},
		{
			// An expression whose text is also a column's name is still an
			// expression: the column would be written quoted.
			name:         "expr_named_like_column",
			sortingKey:   "a + b",
			partitionKey: "a + b",
			engineFull:   "MergeTree PARTITION BY a + b ORDER BY a + b" + settings,
			cols:         cols("a", "b", "a + b"),
			want: &metadata.Layout{
				SortOrder: []*metadata.SortKeyPart{sortExpr("a + b", metadata.SortAsc)},
				Partitioning: &metadata.Partitioning{
					Method: metadata.PartitionValue,
					Keys:   []*metadata.KeyPart{{Expr: "a + b"}},
				},
			},
		},
		{
			// The same column, quoted, is the column.
			name:         "quoted_column_like_expr",
			sortingKey:   "`a + b`",
			partitionKey: "`a + b`",
			engineFull:   "MergeTree PARTITION BY `a + b` ORDER BY `a + b`" + settings,
			cols:         cols("a", "b", "a + b"),
			want: &metadata.Layout{
				SortOrder: []*metadata.SortKeyPart{sortCol("a + b", metadata.SortAsc)},
				Partitioning: &metadata.Partitioning{
					Method: metadata.PartitionValue,
					Keys:   []*metadata.KeyPart{{Column: "a + b"}},
				},
			},
		},
		{
			name:       "tuple_key",
			sortingKey: "tuple(a, b)",
			engineFull: "MergeTree ORDER BY tuple(tuple(a, b))" + settings,
			cols:       cols("a", "b"),
			want: &metadata.Layout{SortOrder: []*metadata.SortKeyPart{
				sortExpr("tuple(a, b)", metadata.SortAsc),
			}},
		},
		{
			name:       "tuple_key_desc",
			sortingKey: "tuple(a, b)",
			engineFull: "MergeTree ORDER BY tuple(tuple(a, b) DESC)" + settingsRevKey,
			cols:       cols("a", "b"),
			want: &metadata.Layout{SortOrder: []*metadata.SortKeyPart{
				sortExpr("tuple(a, b)", metadata.SortDesc),
			}},
		},
		{
			// ClickHouse 26.11 keeps redundant parentheses around a DDL key.
			name:         "double_parens",
			sortingKey:   "a, b",
			partitionKey: "((a, b))",
			engineFull:   "MergeTree PARTITION BY ((a, b)) ORDER BY ((a, b))" + settings,
			cols:         cols("a", "b"),
			want: &metadata.Layout{
				SortOrder: []*metadata.SortKeyPart{
					sortCol("a", metadata.SortAsc),
					sortCol("b", metadata.SortAsc),
				},
				Partitioning: &metadata.Partitioning{
					Method: metadata.PartitionValue,
					Keys:   []*metadata.KeyPart{{Column: "a"}, {Column: "b"}},
				},
			},
		},
		{
			// PARTITION BY (tuple()) in ClickHouse 26.11: not partitioned.
			name:         "empty_partition_parens",
			sortingKey:   "a",
			partitionKey: "(tuple())",
			engineFull:   "MergeTree PARTITION BY (tuple()) ORDER BY a" + settings,
			cols:         cols("a"),
			want: &metadata.Layout{SortOrder: []*metadata.SortKeyPart{
				sortCol("a", metadata.SortAsc),
			}},
		},
		{
			// A single tuple-valued partition position.
			name:         "tuple_valued_partition",
			sortingKey:   "a",
			partitionKey: "tuple((a, b))",
			engineFull:   "MergeTree PARTITION BY tuple((a, b)) ORDER BY a" + settings,
			cols:         cols("a", "b"),
			want: &metadata.Layout{
				SortOrder: []*metadata.SortKeyPart{sortCol("a", metadata.SortAsc)},
				Partitioning: &metadata.Partitioning{
					Method: metadata.PartitionValue,
					Keys:   []*metadata.KeyPart{{Expr: "(a, b)"}},
				},
			},
		},
		{
			name:         "partition_tuple_of_tuple",
			sortingKey:   "a",
			partitionKey: "tuple(tuple(a, b))",
			engineFull:   "MergeTree PARTITION BY tuple(tuple(a, b)) ORDER BY a" + settings,
			cols:         cols("a", "b"),
			want: &metadata.Layout{
				SortOrder: []*metadata.SortKeyPart{sortCol("a", metadata.SortAsc)},
				Partitioning: &metadata.Partitioning{
					Method: metadata.PartitionValue,
					Keys:   []*metadata.KeyPart{{Expr: "tuple(a, b)"}},
				},
			},
		},
		{
			name:         "column_named_ttl",
			sortingKey:   "TTL",
			partitionKey: "TTL",
			engineFull:   "MergeTree PARTITION BY TTL ORDER BY TTL DESC" + settingsRevKey,
			cols:         cols("TTL"),
			want: &metadata.Layout{
				SortOrder: []*metadata.SortKeyPart{sortCol("TTL", metadata.SortDesc)},
				Partitioning: &metadata.Partitioning{
					Method: metadata.PartitionValue,
					Keys:   []*metadata.KeyPart{{Column: "TTL"}},
				},
			},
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

	t.Run("empty_engine_full", func(t *testing.T) {
		// Without engine_full, the directions are unknown.
		buf := &bytes.Buffer{}
		got := buildLayout(slog.New(slog.NewTextHandler(buf, nil)), "tbl", "a, b", "", "", cols)
		require.Nil(t, got)
		require.Contains(t, buf.String(), "omitting its sort order")
	})

	t.Run("desc_no_partitioning", func(t *testing.T) {
		got := buildLayout(lg.Discard(), "tbl", "a, b", "",
			"MergeTree ORDER BY tuple(a, c DESC)"+settingsRevKey, cols)
		require.Nil(t, got)
	})
}
