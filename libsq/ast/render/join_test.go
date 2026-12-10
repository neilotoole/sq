package render

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/jointype"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver/dialect"
)

// TestJoinUnaryPredicateUsesBareAlias verifies that the unary join
// predicate form, join(.tbl, .col), renders a bare alias for an aliased
// table instead of schema-qualifying the alias. An alias cannot be
// catalog- or schema-qualified in SQL, so rendering "sales"."a" is
// invalid. See issue #1708.
func TestJoinUnaryPredicateUsesBareAlias(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name  string
		slq   string
		left  tablefq.T
		right tablefq.T
		want  string
	}{
		{
			name:  "both_aliased_catalog_and_schema",
			slq:   `@q | .actor:a | join(.film_actor:f, .actor_id)`,
			left:  tablefq.T{Catalog: "cat", Schema: "sales", Table: "actor"},
			right: tablefq.T{Catalog: "cat", Schema: "sales", Table: "film_actor"},
			want:  `FROM "cat"."sales"."actor" AS "a" INNER JOIN "cat"."sales"."film_actor" AS "f" ON "a"."actor_id" = "f"."actor_id"`,
		},
		{
			name:  "both_aliased_schema_only",
			slq:   `@q | .actor:a | join(.film_actor:f, .actor_id)`,
			left:  tablefq.T{Schema: "sales", Table: "actor"},
			right: tablefq.T{Schema: "sales", Table: "film_actor"},
			want:  `FROM "sales"."actor" AS "a" INNER JOIN "sales"."film_actor" AS "f" ON "a"."actor_id" = "f"."actor_id"`,
		},
		{
			name:  "left_aliased_right_unaliased_schema",
			slq:   `@q | .actor:a | join(.film_actor, .actor_id)`,
			left:  tablefq.T{Schema: "sales", Table: "actor"},
			right: tablefq.T{Schema: "sales", Table: "film_actor"},
			want:  `FROM "sales"."actor" AS "a" INNER JOIN "sales"."film_actor" ON "a"."actor_id" = "sales"."film_actor"."actor_id"`,
		},
		{
			name:  "no_aliases_no_qualifiers",
			slq:   `@q | .actor | join(.film_actor, .actor_id)`,
			left:  tablefq.New("actor"),
			right: tablefq.New("film_actor"),
			want:  `FROM "actor" INNER JOIN "film_actor" ON "actor"."actor_id" = "film_actor"."actor_id"`,
		},
		{
			name:  "both_aliased_no_qualifiers",
			slq:   `@q | .actor:a | join(.film_actor:f, .actor_id)`,
			left:  tablefq.New("actor"),
			right: tablefq.New("film_actor"),
			want:  `FROM "actor" AS "a" INNER JOIN "film_actor" AS "f" ON "a"."actor_id" = "f"."actor_id"`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			log := lgt.New(t)
			parsed, err := ast.Parse(log, tc.slq)
			require.NoError(t, err)

			insp := ast.NewInspector(parsed)
			leftTbl := insp.FindFirstTableSelector()
			require.NotNil(t, leftTbl)

			joins, err := insp.FindJoins()
			require.NoError(t, err)
			require.Len(t, joins, 1)

			leftTbl.SetTable(tc.left)
			joins[0].Table().SetTable(tc.right)

			rc := &Context{
				Renderer: NewDefaultRenderer(),
				Dialect: dialect.Dialect{
					Enquote: stringz.DoubleQuote,
					Joins:   jointype.All(),
				},
			}
			got, err := rc.Renderer.Join(rc, leftTbl, joins)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
