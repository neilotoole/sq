package ast

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/testh/tu"
)

// buildInitialAST returns a new AST created by parseTreeVisitor. The AST has not
// yet been processed.
func buildInitialAST(t *testing.T, input string) (*AST, error) {
	t.Helper()
	log := lgt.New(t)

	q, err := parseSLQ(log, input, false)
	if err != nil {
		return nil, err
	}
	v := &parseTreeVisitor{log: log}
	if visitErr := q.Accept(v); visitErr != nil {
		return nil, visitErr.(error)
	}

	return v.ast, nil
}

// mustParse builds a full AST from the input SLQ, or fails on any error.
func mustParse(t *testing.T, input string) *AST {
	t.Helper()
	log := lgt.New(t)

	ast, err := Parse(log, input)
	require.NoError(t, err)
	return ast
}

func TestSimpleQuery(t *testing.T) {
	const q1 = `@mydb1 | .user | .uid, .username`
	log := lgt.New(t)

	ptree, err := parseSLQ(log, q1, false)
	require.Nil(t, err)
	require.NotNil(t, ptree)

	ast, err := buildAST(log, ptree)
	require.Nil(t, err)
	require.NotNil(t, ast)
}

// parseBuildTestCases seeds both TestParseBuild and FuzzParse.
var parseBuildTestCases = []struct {
	name string
	in   string
}{
	{"rr1", `@mydb1 | .user | .uid, .username | .[]`},
	{"rr2", `@mydb1 | .user | .uid, .username | .[2]`},
	{"rr3", `@mydb1 | .user | .uid, .username | .[1:3]`},
	{"rr4", `@mydb1 | .user | .uid, .username | .[0:3]`},
	{"rr5", `@mydb1 | .user | .uid, .username | .[:3]`},
	{"rr6", `@mydb1 | .user | .uid, .username | .[2:]`},
	{"join with row range", `@my1 |.user | join(.address, .uid) |  .[0:4] | .user.uid, .username, .country`},
	{"join1", `@mydb1 | .user | join(.address, .user.uid == .address.uid) | .uid, .username, .country`},
	{"select1", `@mydb1 | .user | .uid, .username`},
	{"tbl datasource", `@mydb1.user | .uid, .username`},
	{"count1", `@mydb1.user | count`},
	{"count_unique", `@mydb1.user | count_unique(.uid)`},
}

// TestParseBuild performs some basic testing of the parser.
// These tests are largely duplicates of other tests, and
// probably should be consolidated.
func TestParseBuild(t *testing.T) {
	for i, tc := range parseBuildTestCases {
		t.Run(tu.Name(i, tc.name), func(t *testing.T) {
			t.Log(tc.in)
			log := lgt.New(t)

			ptree, err := parseSLQ(log, tc.in, false)
			require.Nil(t, err)
			require.NotNil(t, ptree)

			ast, err := buildAST(log, ptree)
			require.Nil(t, err)
			require.NotNil(t, ast)
		})
	}
}

func TestInspector_FindWhereClauses(t *testing.T) {
	log := lgt.New(t)

	// Verify that "where(.uid > 4)" becomes a WHERE clause.
	const input = "@my1 | .actor | where(.uid > 4) | .uid, .username"

	ptree, err := parseSLQ(log, input, false)
	require.Nil(t, err)
	require.NotNil(t, ptree)

	nRoot, err := buildAST(log, ptree)
	require.Nil(t, err)

	insp := NewInspector(nRoot)
	whereNodes, err := insp.FindWhereClauses()
	require.NoError(t, err)
	require.Len(t, whereNodes, 1)
}

// slqFuzzSeeds is a selection of queries from the libsq query tests,
// chosen to cover the SLQ grammar: handles and groups, selectors and
// quoted names, aliases, every join type, where/order_by/group_by/
// having/unique, row ranges, function calls including proprietary
// ones, args, literals, and operators. It seeds FuzzParse along with
// parseBuildTestCases.
var slqFuzzSeeds = []string{
	`@sakila | .actor | .first_name, .last_name`,
	`@sakila.actor | .first_name, "xxx", .last_name`,
	`@prod/sakila/pg.actor | .actor_id`,
	`@sakila | ."film actor"`,
	`@sakila | .actor | .actor_id, ."first name", ."last name"`,
	`@sakila | .actor:"oy vey" | ."oy vey".first_name:"oy vey"`,
	`@sakila | .actor | .first_name:"Given Name", .last_name:family_name`,
	`@sakila | .actor | .first_name:$x`,
	`@sakila | .actor:a | join(.film_actor:fa, .a.actor_id == .fa.actor_id) | ` +
		`join(.film:f, .fa.film_id == .f.film_id) | .a.first_name, .f.title`,
	`@sakila | .store | join(.address, .address_id)`,
	`@sakila | .actor | left_outer_join(.film_actor, .actor_id)`,
	`@sakila | .actor | right_join(.film_actor, .actor_id)`,
	`@sakila | .actor | full_outer_join(.film_actor, .actor_id)`,
	`@sakila | .actor | cross_join(.film_actor) | .[0:10]`,
	`@sakila | .actor | where(.actor_id >= 100 || (.actor_id < 150 && .first_name == "TOM"))`,
	`@sakila | .actor | where(.first_name == $first && .last_name == $last)`,
	`@sakila | .actor | where(.actor_id == int($id))`,
	`@sakila | .address | where(.postal_code != null)`,
	`@sakila | .actor | where(.is_alive == false)`,
	`@sakila | .actor | where(contains(.last_name, "O'B"))`,
	`@sakila | .actor | where(contains(.first_name, "a\nb"))`,
	`@sakila | .actor | where(ilike(.first_name, "pen%"))`,
	`@sakila | .actor | where(like(.first_name, -42))`,
	`@sakila | .actor | order_by(.first_name+, .last_name-)`,
	`@sakila | .actor | ob(.first_name)`,
	`@sakila | .payment | .customer_id, sum(.amount) | group_by(.customer_id) | having(sum(.amount) > 100)`,
	`@sakila | .payment | .customer_id, sum(.amount) | gb(.customer_id)`,
	`@sakila | .actor | .first_name | unique`,
	`@sakila | .actor | count_unique(.first_name)`,
	`@sakila | .actor | count(*)`,
	`@sakila | .actor | count:quantity`,
	`@sakila | .actor | rownum():index1, .actor_id | order_by(.actor_id)`,
	`@sakila | .actor | (rownum()-1):zero_index`,
	`@sakila | .actor | ((2+2) *  3)`,
	`@sakila | .actor | where(.actor_id == 58) | (.actor_id / 8)`,
	`@sakila | .payment | _date("month", .payment_date):month, count(.payment_id):count | ` +
		`group_by(_date("month", .payment_date))`,
	`@sakila | .payment | _strftime("%m", .payment_date)`,
	`@sakila | catalog()`,
	`@sakila | schema()`,
	`@sakila | 1+1`,
	`.actor | .[2:]`,
	`1+2`,
	`"😀"`,
	`@sakila | .actor | .[]`,
}

// FuzzParse checks Parse on arbitrary input: it returns an AST or an
// error, never both and never neither, and it doesn't panic. When the
// input parses, the Inspector queries that libsq runs on every parsed
// query must not panic either.
func FuzzParse(f *testing.F) {
	for _, tc := range parseBuildTestCases {
		f.Add(tc.in)
	}
	for _, q := range slqFuzzSeeds {
		f.Add(q)
	}

	f.Fuzz(func(t *testing.T, input string) {
		a, err := Parse(lg.Discard(), input)
		require.Equal(t, err == nil, a != nil)
		if err != nil {
			return
		}

		_ = a.String()
		_ = a.Text()

		insp := NewInspector(a)
		_ = insp.FindHandles()
		_ = insp.FindFirstHandle()
		_ = insp.FindFirstTableSelector()
		_ = insp.FindTableSegments()
		_, _ = insp.FindWhereClauses()
		_, _ = insp.FindColExprSegment()
		_, _ = insp.FindOrderByNode()
		_, _ = insp.FindGroupByNode()
		_, _ = insp.FindHavingNode()
		_, _ = insp.FindFinalTableSegment()
		_, _ = insp.FindJoins()
		_, _ = insp.FindUniqueNode()
		_, _ = insp.FindRowRangeNode()
	})
}
