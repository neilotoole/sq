package sqlparser_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser"
)

func TestRewriteCreateIndexStmt(t *testing.T) {
	testCases := []struct {
		name    string
		in      string
		newIdx  string
		newTbl  string
		want    string
		wantErr bool
	}{
		{
			name:   "basic",
			in:     `CREATE INDEX idx_actor_name ON actor (first_name)`,
			newIdx: `"idx_actor_name_actor2"`,
			newTbl: `"actor2"`,
			want:   `CREATE INDEX "idx_actor_name_actor2" ON "actor2" (first_name)`,
		},
		{
			name:   "unique_quoted",
			in:     `CREATE UNIQUE INDEX "idx_actor_name" ON "actor" ("first_name", "last_name")`,
			newIdx: `"idx2"`,
			newTbl: `"actor2"`,
			want:   `CREATE UNIQUE INDEX "idx2" ON "actor2" ("first_name", "last_name")`,
		},
		{
			name:   "schema_qualified_index_name",
			in:     `CREATE INDEX main.idx_actor_name ON actor (first_name)`,
			newIdx: `"idx2"`,
			newTbl: `"actor2"`,
			want:   `CREATE INDEX "idx2" ON "actor2" (first_name)`,
		},
		{
			name:   "dest_schema_qualifier",
			in:     `CREATE INDEX idx_actor_name ON actor (first_name)`,
			newIdx: `"aux"."idx2"`,
			newTbl: `"actor2"`,
			want:   `CREATE INDEX "aux"."idx2" ON "actor2" (first_name)`,
		},
		{
			name:   "partial_index_where_untouched",
			in:     `CREATE INDEX idx_p ON actor (first_name) WHERE first_name IS NOT NULL`,
			newIdx: `"idx_p2"`,
			newTbl: `"actor2"`,
			want:   `CREATE INDEX "idx_p2" ON "actor2" (first_name) WHERE first_name IS NOT NULL`,
		},
		{
			name:   "expression_index",
			in:     "CREATE INDEX idx_e ON actor (lower(first_name))",
			newIdx: `"idx_e2"`,
			newTbl: `"actor2"`,
			want:   `CREATE INDEX "idx_e2" ON "actor2" (lower(first_name))`,
		},
		{
			name:   "if_not_exists",
			in:     "CREATE INDEX IF NOT EXISTS idx_n ON actor (first_name)",
			newIdx: `"idx_n2"`,
			newTbl: `"actor2"`,
			want:   `CREATE INDEX IF NOT EXISTS "idx_n2" ON "actor2" (first_name)`,
		},
		{
			name:   "bracket_quoted",
			in:     "CREATE INDEX [idx one] ON [my table] ([first name])",
			newIdx: `"idx two"`,
			newTbl: `"other table"`,
			want:   `CREATE INDEX "idx two" ON "other table" ([first name])`,
		},
		{
			name:    "not_an_index_stmt",
			in:      `CREATE TABLE actor (id INTEGER)`,
			newIdx:  `"x"`,
			newTbl:  `"y"`,
			wantErr: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := sqlparser.RewriteCreateIndexStmt(tc.in, tc.newIdx, tc.newTbl)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestRewriteCreateTriggerStmt(t *testing.T) {
	testCases := []struct {
		name    string
		in      string
		newTrg  string
		newTbl  string
		want    string
		wantErr bool
	}{
		{
			name: "before_insert_cross_table_body",
			in: `CREATE TRIGGER trg_bi BEFORE INSERT ON actor BEGIN ` +
				`INSERT INTO actor_log (msg) VALUES (NEW.first_name); END`,
			newTrg: `"trg_bi_actor2"`,
			newTbl: `"actor2"`,
			// The body's actor_log reference is a different table: untouched.
			want: `CREATE TRIGGER "trg_bi_actor2" BEFORE INSERT ON "actor2" BEGIN ` +
				`INSERT INTO actor_log (msg) VALUES (NEW.first_name); END`,
		},
		{
			name: "body_self_reference_rewritten",
			in: `CREATE TRIGGER trg_ai AFTER INSERT ON actor BEGIN ` +
				`UPDATE actor SET first_name = upper(NEW.first_name) WHERE id = NEW.id; END`,
			newTrg: `"trg_ai_actor2"`,
			newTbl: `"actor2"`,
			want: `CREATE TRIGGER "trg_ai_actor2" AFTER INSERT ON "actor2" BEGIN ` +
				`UPDATE "actor2" SET first_name = upper(NEW.first_name) WHERE id = NEW.id; END`,
		},
		{
			name: "body_self_reference_case_insensitive",
			in: `CREATE TRIGGER trg AFTER DELETE ON "Actor" BEGIN ` +
				`DELETE FROM ACTOR WHERE id = OLD.id; END`,
			newTrg: `"trg2"`,
			newTbl: `"actor2"`,
			want: `CREATE TRIGGER "trg2" AFTER DELETE ON "actor2" BEGIN ` +
				`DELETE FROM "actor2" WHERE id = OLD.id; END`,
		},
		{
			// SQLite folds only ASCII case in identifiers, so "widget_K"
			// with a Kelvin sign (U+212A) is a different table from
			// widget_k. Unicode case folding would treat them as equal and
			// retarget the body's UPDATE at the copy (gh1311).
			name: "body_non_ascii_fold_untouched",
			in: `CREATE TRIGGER trg AFTER INSERT ON WIDGET_K BEGIN ` +
				`UPDATE "widget_` + "K" + `" SET id = id + 1; END`,
			newTrg: `"trg2"`,
			newTbl: `"dst"`,
			want: `CREATE TRIGGER "trg2" AFTER INSERT ON "dst" BEGIN ` +
				`UPDATE "widget_` + "K" + `" SET id = id + 1; END`,
		},
		{
			name: "qualified_column_ref_in_body_rewritten",
			in: `CREATE TRIGGER trg AFTER INSERT ON actor BEGIN ` +
				`INSERT INTO log (n) SELECT count(*) FROM actor WHERE actor.id > 0; END`,
			newTrg: `"trg2"`,
			newTbl: `"actor2"`,
			want: `CREATE TRIGGER "trg2" AFTER INSERT ON "actor2" BEGIN ` +
				`INSERT INTO log (n) SELECT count(*) FROM "actor2" WHERE "actor2".id > 0; END`,
		},
		{
			// An alias that shares the table's name refers to the aliased
			// table, so neither it nor a qualifier bound to it is the
			// trigger's table.
			name: "alias_named_like_table_untouched",
			in: `CREATE TRIGGER trg AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO audit SELECT widget.id FROM other AS widget; END`,
			newTrg: `"trg2"`,
			newTbl: `"widget2"`,
			want: `CREATE TRIGGER "trg2" AFTER INSERT ON "widget2" BEGIN ` +
				`INSERT INTO audit SELECT widget.id FROM other AS widget; END`,
		},
		{
			name: "alias_named_like_table_implicit_as_untouched",
			in: `CREATE TRIGGER trg AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO audit SELECT WIDGET.id FROM other widget; END`,
			newTrg: `"trg2"`,
			newTbl: `"widget2"`,
			want: `CREATE TRIGGER "trg2" AFTER INSERT ON "widget2" BEGIN ` +
				`INSERT INTO audit SELECT WIDGET.id FROM other widget; END`,
		},
		{
			name: "aliased_table_ref_rewritten_alias_kept",
			in: `CREATE TRIGGER trg AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO audit SELECT w.id FROM widget AS w WHERE w.id = NEW.id; END`,
			newTrg: `"trg2"`,
			newTbl: `"widget2"`,
			want: `CREATE TRIGGER "trg2" AFTER INSERT ON "widget2" BEGIN ` +
				`INSERT INTO audit SELECT w.id FROM "widget2" AS w WHERE w.id = NEW.id; END`,
		},
		{
			// A CTE shadows the table of the same name.
			name: "cte_named_like_table_untouched",
			in: `CREATE TRIGGER trg AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO audit WITH widget AS (SELECT 42 AS id) SELECT widget.id FROM widget; END`,
			newTrg: `"trg2"`,
			newTbl: `"widget2"`,
			want: `CREATE TRIGGER "trg2" AFTER INSERT ON "widget2" BEGIN ` +
				`INSERT INTO audit WITH widget AS (SELECT 42 AS id) SELECT widget.id FROM widget; END`,
		},
		{
			name: "cte_body_refers_to_table",
			in: `CREATE TRIGGER trg AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO audit WITH c AS (SELECT widget.id FROM widget) SELECT c.id FROM c; END`,
			newTrg: `"trg2"`,
			newTbl: `"widget2"`,
			want: `CREATE TRIGGER "trg2" AFTER INSERT ON "widget2" BEGIN ` +
				`INSERT INTO audit WITH c AS (SELECT "widget2".id FROM "widget2") SELECT c.id FROM c; END`,
		},
		{
			// A subquery's qualifier can bind to the enclosing UPDATE target.
			name: "correlated_subquery_outer_qualifier_rewritten",
			in: `CREATE TRIGGER trg AFTER INSERT ON widget BEGIN ` +
				`UPDATE widget SET n = (SELECT count(*) FROM other WHERE other.wid = widget.id) ` +
				`WHERE widget.id = NEW.id; END`,
			newTrg: `"trg2"`,
			newTbl: `"widget2"`,
			want: `CREATE TRIGGER "trg2" AFTER INSERT ON "widget2" BEGIN ` +
				`UPDATE "widget2" SET n = (SELECT count(*) FROM other WHERE other.wid = "widget2".id) ` +
				`WHERE "widget2".id = NEW.id; END`,
		},
		{
			// An alias in a subquery shadows the outer UPDATE target only
			// within that subquery.
			name: "subquery_alias_shadows_outer_target",
			in: `CREATE TRIGGER trg AFTER INSERT ON widget BEGIN ` +
				`UPDATE widget SET n = (SELECT max(widget.n) FROM other AS widget) ` +
				`WHERE widget.id = NEW.id; END`,
			newTrg: `"trg2"`,
			newTbl: `"widget2"`,
			want: `CREATE TRIGGER "trg2" AFTER INSERT ON "widget2" BEGIN ` +
				`UPDATE "widget2" SET n = (SELECT max(widget.n) FROM other AS widget) ` +
				`WHERE "widget2".id = NEW.id; END`,
		},
		{
			name: "join_and_order_by_qualifiers",
			in: `CREATE TRIGGER trg AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO audit SELECT widget.* FROM other JOIN widget ON other.wid = widget.id ` +
				`ORDER BY widget.id; END`,
			newTrg: `"trg2"`,
			newTbl: `"widget2"`,
			want: `CREATE TRIGGER "trg2" AFTER INSERT ON "widget2" BEGIN ` +
				`INSERT INTO audit SELECT "widget2".* FROM other JOIN "widget2" ON other.wid = "widget2".id ` +
				`ORDER BY "widget2".id; END`,
		},
		{
			name: "star_qualifier_bound_to_alias_untouched",
			in: `CREATE TRIGGER trg AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO audit SELECT widget.* FROM other AS widget; END`,
			newTrg: `"trg2"`,
			newTbl: `"widget2"`,
			want: `CREATE TRIGGER "trg2" AFTER INSERT ON "widget2" BEGIN ` +
				`INSERT INTO audit SELECT widget.* FROM other AS widget; END`,
		},
		{
			name: "in_table_rewritten",
			in: `CREATE TRIGGER trg AFTER DELETE ON widget BEGIN ` +
				`DELETE FROM other WHERE wid NOT IN widget; END`,
			newTrg: `"trg2"`,
			newTbl: `"widget2"`,
			want: `CREATE TRIGGER "trg2" AFTER DELETE ON "widget2" BEGIN ` +
				`DELETE FROM other WHERE wid NOT IN "widget2"; END`,
		},
		{
			name: "upsert_target_qualifier_rewritten",
			in: `CREATE TRIGGER trg AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO widget (id, n) SELECT NEW.id + 1000, 1 WHERE true ` +
				`ON CONFLICT (id) DO UPDATE SET n = widget.n + 1; END`,
			newTrg: `"trg2"`,
			newTbl: `"widget2"`,
			want: `CREATE TRIGGER "trg2" AFTER INSERT ON "widget2" BEGIN ` +
				`INSERT INTO "widget2" (id, n) SELECT NEW.id + 1000, 1 WHERE true ` +
				`ON CONFLICT (id) DO UPDATE SET n = "widget2".n + 1; END`,
		},
		{
			name: "delete_target_qualifier_rewritten",
			in: `CREATE TRIGGER trg AFTER UPDATE ON widget BEGIN ` +
				`DELETE FROM widget WHERE widget.id = OLD.id; END`,
			newTrg: `"trg2"`,
			newTbl: `"widget2"`,
			want: `CREATE TRIGGER "trg2" AFTER UPDATE ON "widget2" BEGIN ` +
				`DELETE FROM "widget2" WHERE "widget2".id = OLD.id; END`,
		},
		{
			// "widget LEFT JOIN" is a join, not widget aliased as LEFT.
			name: "join_keywords_not_aliases",
			in: `CREATE TRIGGER trg AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO audit SELECT widget.id FROM widget LEFT JOIN other ON 1; ` +
				`INSERT INTO audit SELECT widget.id FROM widget NATURAL LEFT OUTER JOIN other; ` +
				`INSERT INTO audit SELECT widget.id FROM widget RIGHT JOIN other ON 1; ` +
				`INSERT INTO audit SELECT widget.id FROM widget FULL OUTER JOIN other ON 1; ` +
				`INSERT INTO audit SELECT widget.id FROM widget CROSS JOIN other; END`,
			newTrg: `"trg2"`,
			newTbl: `"widget2"`,
			want: `CREATE TRIGGER "trg2" AFTER INSERT ON "widget2" BEGIN ` +
				`INSERT INTO audit SELECT "widget2".id FROM "widget2" LEFT JOIN other ON 1; ` +
				`INSERT INTO audit SELECT "widget2".id FROM "widget2" NATURAL LEFT OUTER JOIN other; ` +
				`INSERT INTO audit SELECT "widget2".id FROM "widget2" RIGHT JOIN other ON 1; ` +
				`INSERT INTO audit SELECT "widget2".id FROM "widget2" FULL OUTER JOIN other ON 1; ` +
				`INSERT INTO audit SELECT "widget2".id FROM "widget2" CROSS JOIN other; END`,
		},
		{
			// With AS, an alias can be a join keyword.
			name: "join_keyword_alias_with_as",
			in: `CREATE TRIGGER trg AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO audit SELECT left.id FROM widget AS left JOIN other ON 1; END`,
			newTrg: `"trg2"`,
			newTbl: `"widget2"`,
			want: `CREATE TRIGGER "trg2" AFTER INSERT ON "widget2" BEGIN ` +
				`INSERT INTO audit SELECT left.id FROM "widget2" AS left JOIN other ON 1; END`,
		},
		{
			// A compound SELECT's ORDER BY term matches an arm's result
			// column, so its qualifier binds as it does in that arm.
			name: "compound_order_by_qualifier_rewritten",
			in: `CREATE TRIGGER trg AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO audit SELECT id FROM other UNION ALL SELECT widget.id FROM widget ` +
				`ORDER BY widget.id; END`,
			newTrg: `"trg2"`,
			newTbl: `"widget2"`,
			want: `CREATE TRIGGER "trg2" AFTER INSERT ON "widget2" BEGIN ` +
				`INSERT INTO audit SELECT id FROM other UNION ALL SELECT "widget2".id FROM "widget2" ` +
				`ORDER BY "widget2".id; END`,
		},
		{
			name: "compound_order_by_qualifier_bound_to_alias_untouched",
			in: `CREATE TRIGGER trg AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO audit SELECT w.id FROM widget AS w UNION ALL SELECT widget.id FROM other AS widget ` +
				`ORDER BY widget.id; END`,
			newTrg: `"trg2"`,
			newTbl: `"widget2"`,
			want: `CREATE TRIGGER "trg2" AFTER INSERT ON "widget2" BEGIN ` +
				`INSERT INTO audit SELECT w.id FROM "widget2" AS w UNION ALL SELECT widget.id FROM other AS widget ` +
				`ORDER BY widget.id; END`,
		},
		{
			// An aliased parenthesized join keeps its tables in scope.
			name: "parenthesized_join_alias",
			in: `CREATE TRIGGER trg AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO audit SELECT grp.id, widget.id FROM (widget JOIN other ON widget.id = other.wid) AS grp; END`,
			newTrg: `"trg2"`,
			newTbl: `"widget2"`,
			want: `CREATE TRIGGER "trg2" AFTER INSERT ON "widget2" BEGIN ` +
				`INSERT INTO audit SELECT grp.id, "widget2".id FROM ("widget2" JOIN other ON "widget2".id = other.wid) AS grp; END`,
		},
		{
			// The renamed reference would read the CTE named like the copy.
			name: "dest_name_cte_capture_errors",
			in: `CREATE TRIGGER trg AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO audit SELECT id FROM (WITH widget2 AS (SELECT 99 AS id) SELECT id FROM widget); END`,
			newTrg:  `"trg2"`,
			newTbl:  `"widget2"`,
			wantErr: true,
		},
		{
			// The renamed qualifier would bind to the inner alias named like
			// the copy.
			name: "dest_name_inner_alias_capture_errors",
			in: `CREATE TRIGGER trg AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO audit SELECT widget.id FROM widget ` +
				`WHERE EXISTS (SELECT 1 FROM other AS widget2 WHERE widget2.wid = widget.id); END`,
			newTrg:  `"trg2"`,
			newTbl:  `"widget2"`,
			wantErr: true,
		},
		{
			// The qualifier bound to the outer alias would bind to the
			// renamed inner table.
			name: "dest_name_outer_alias_capture_errors",
			in: `CREATE TRIGGER trg AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO audit SELECT widget2.id FROM other AS widget2 ` +
				`WHERE EXISTS (SELECT 1 FROM widget WHERE widget.id = widget2.wid); END`,
			newTrg:  `"trg2"`,
			newTbl:  `"widget2"`,
			wantErr: true,
		},
		{
			// An alias named like the copy that no renamed name can reach
			// is fine.
			name: "dest_name_alias_elsewhere_ok",
			in: `CREATE TRIGGER trg AFTER INSERT ON widget BEGIN ` +
				`INSERT INTO audit SELECT widget2.id FROM other AS widget2; ` +
				`DELETE FROM widget WHERE widget.id = 0; END`,
			newTrg: `"trg2"`,
			newTbl: `"widget2"`,
			want: `CREATE TRIGGER "trg2" AFTER INSERT ON "widget2" BEGIN ` +
				`INSERT INTO audit SELECT widget2.id FROM other AS widget2; ` +
				`DELETE FROM "widget2" WHERE "widget2".id = 0; END`,
		},
		{
			name: "update_of_columns",
			in: `CREATE TRIGGER trg AFTER UPDATE OF first_name, last_name ON actor BEGIN ` +
				`INSERT INTO log (msg) VALUES ('x'); END`,
			newTrg: `"trg2"`,
			newTbl: `"actor2"`,
			want: `CREATE TRIGGER "trg2" AFTER UPDATE OF first_name, last_name ON "actor2" BEGIN ` +
				`INSERT INTO log (msg) VALUES ('x'); END`,
		},
		{
			name: "when_clause_and_for_each_row",
			in: `CREATE TRIGGER trg BEFORE INSERT ON actor FOR EACH ROW WHEN NEW.id > 0 BEGIN ` +
				`SELECT RAISE(ABORT, 'no'); END`,
			newTrg: `"trg2"`,
			newTbl: `"actor2"`,
			want: `CREATE TRIGGER "trg2" BEFORE INSERT ON "actor2" FOR EACH ROW WHEN NEW.id > 0 BEGIN ` +
				`SELECT RAISE(ABORT, 'no'); END`,
		},
		{
			name: "schema_qualified_trigger_name",
			in: `CREATE TRIGGER main.trg BEFORE INSERT ON actor BEGIN ` +
				`INSERT INTO log (msg) VALUES ('x'); END`,
			newTrg: `"trg2"`,
			newTbl: `"actor2"`,
			want: `CREATE TRIGGER "trg2" BEFORE INSERT ON "actor2" BEGIN ` +
				`INSERT INTO log (msg) VALUES ('x'); END`,
		},
		{
			name: "trigger_name_same_as_table_untouched",
			in: `CREATE TRIGGER actor BEFORE INSERT ON actor BEGIN ` +
				`INSERT INTO log (msg) VALUES ('x'); END`,
			newTrg: `"actor_trg2"`,
			newTbl: `"actor2"`,
			want: `CREATE TRIGGER "actor_trg2" BEFORE INSERT ON "actor2" BEGIN ` +
				`INSERT INTO log (msg) VALUES ('x'); END`,
		},
		{
			name:    "not_a_trigger_stmt",
			in:      `CREATE INDEX idx ON actor (first_name)`,
			newTrg:  `"x"`,
			newTbl:  `"y"`,
			wantErr: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := sqlparser.RewriteCreateTriggerStmt(tc.in, tc.newTrg, tc.newTbl)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestEqualIdent(t *testing.T) {
	testCases := []struct {
		a, b string
		want bool
	}{
		{a: "actor", b: "actor", want: true},
		{a: "actor", b: "ACTOR", want: true},
		{a: "Actor", b: "aCTOR", want: true},
		{a: "actor", b: "actors", want: false},
		{a: "", b: "", want: true},
		// SQLite folds only ASCII case: a Kelvin sign (U+212A) is not k,
		// and É is not é (gh1311).
		{a: "widget_k", b: "widget_K", want: false},
		{a: "École", b: "école", want: false},
		{a: "école", b: "éCOLE", want: true},
	}

	for _, tc := range testCases {
		t.Run(tc.a+"_"+tc.b, func(t *testing.T) {
			require.Equal(t, tc.want, sqlparser.EqualIdent(tc.a, tc.b))
			require.Equal(t, tc.want, sqlparser.EqualIdent(tc.b, tc.a))
		})
	}
}
