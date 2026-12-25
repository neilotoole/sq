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
		indexes map[string]string
		want    string
		wantErr bool
	}{
		{
			name: "trigger_name_only",
			in: `CREATE TRIGGER trg_bi BEFORE INSERT ON "actor2" BEGIN ` +
				`INSERT INTO actor_log (msg) VALUES (NEW.first_name); END`,
			newTrg: `"trg_bi_actor2"`,
			want: `CREATE TRIGGER "trg_bi_actor2" BEFORE INSERT ON "actor2" BEGIN ` +
				`INSERT INTO actor_log (msg) VALUES (NEW.first_name); END`,
		},
		{
			// Table references are left alone: SQLite's own rename retargets
			// them before this rewrite runs.
			name: "table_refs_untouched",
			in: `CREATE TRIGGER trg AFTER INSERT ON actor BEGIN ` +
				`UPDATE actor SET n = 1 WHERE actor.id = NEW.id; END`,
			newTrg: `"trg2"`,
			want: `CREATE TRIGGER "trg2" AFTER INSERT ON actor BEGIN ` +
				`UPDATE actor SET n = 1 WHERE actor.id = NEW.id; END`,
		},
		{
			name: "schema_qualified_trigger_name",
			in: `CREATE TRIGGER main.trg BEFORE INSERT ON actor BEGIN ` +
				`INSERT INTO log (msg) VALUES ('x'); END`,
			newTrg: `"main"."trg2"`,
			want: `CREATE TRIGGER "main"."trg2" BEFORE INSERT ON actor BEGIN ` +
				`INSERT INTO log (msg) VALUES ('x'); END`,
		},
		{
			name: "trigger_name_same_as_table",
			in: `CREATE TRIGGER actor BEFORE INSERT ON actor BEGIN ` +
				`INSERT INTO log (msg) VALUES ('x'); END`,
			newTrg: `"actor_trg2"`,
			want: `CREATE TRIGGER "actor_trg2" BEFORE INSERT ON actor BEGIN ` +
				`INSERT INTO log (msg) VALUES ('x'); END`,
		},
		{
			name: "indexed_by_renamed",
			in: `CREATE TRIGGER trg AFTER INSERT ON "w2" BEGIN ` +
				`INSERT INTO audit SELECT id FROM "w2" INDEXED BY w_ix; END`,
			newTrg:  `"trg2"`,
			indexes: map[string]string{"w_ix": `"w_ix_w2"`},
			want: `CREATE TRIGGER "trg2" AFTER INSERT ON "w2" BEGIN ` +
				`INSERT INTO audit SELECT id FROM "w2" INDEXED BY "w_ix_w2"; END`,
		},
		{
			// Index names compare as SQLite compares identifiers: ASCII
			// case-insensitively, through quotes.
			name: "indexed_by_quoted_and_case_insensitive",
			in: `CREATE TRIGGER trg AFTER DELETE ON "w2" BEGIN ` +
				`DELETE FROM "w2" INDEXED BY "W_IX" WHERE id = OLD.id; ` +
				`UPDATE "w2" INDEXED BY [w_ix] SET n = 0; END`,
			newTrg:  `"trg2"`,
			indexes: map[string]string{"w_ix": `"w_ix_w2"`},
			want: `CREATE TRIGGER "trg2" AFTER DELETE ON "w2" BEGIN ` +
				`DELETE FROM "w2" INDEXED BY "w_ix_w2" WHERE id = OLD.id; ` +
				`UPDATE "w2" INDEXED BY "w_ix_w2" SET n = 0; END`,
		},
		{
			name: "indexed_by_other_index_untouched",
			in: `CREATE TRIGGER trg AFTER INSERT ON "w2" BEGIN ` +
				`INSERT INTO audit SELECT o.id FROM other AS o INDEXED BY other_ix; END`,
			newTrg:  `"trg2"`,
			indexes: map[string]string{"w_ix": `"w_ix_w2"`},
			want: `CREATE TRIGGER "trg2" AFTER INSERT ON "w2" BEGIN ` +
				`INSERT INTO audit SELECT o.id FROM other AS o INDEXED BY other_ix; END`,
		},
		{
			// SQLite folds only ASCII letters: "w_K" (with a Kelvin sign) isn't "w_k".
			name: "indexed_by_non_ascii_fold_untouched",
			in: "CREATE TRIGGER trg AFTER INSERT ON \"w2\" BEGIN " +
				"INSERT INTO audit SELECT id FROM \"w2\" INDEXED BY \"w_\u212a\"; END",
			newTrg:  `"trg2"`,
			indexes: map[string]string{"w_k": `"w_k_w2"`},
			want: "CREATE TRIGGER \"trg2\" AFTER INSERT ON \"w2\" BEGIN " +
				"INSERT INTO audit SELECT id FROM \"w2\" INDEXED BY \"w_\u212a\"; END",
		},
		{
			name: "join_keyword_after_indexed_by",
			in: `CREATE TRIGGER trg AFTER INSERT ON "w2" BEGIN ` +
				`INSERT INTO audit SELECT 1 FROM "w2" INDEXED BY w_ix LEFT JOIN other ON 1; END`,
			newTrg:  `"trg2"`,
			indexes: map[string]string{"w_ix": `"w_ix_w2"`},
			want: `CREATE TRIGGER "trg2" AFTER INSERT ON "w2" BEGIN ` +
				`INSERT INTO audit SELECT 1 FROM "w2" INDEXED BY "w_ix_w2" LEFT JOIN other ON 1; END`,
		},
		{
			name:    "not_a_trigger_stmt",
			in:      `CREATE INDEX idx ON actor (first_name)`,
			newTrg:  `"x"`,
			wantErr: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := sqlparser.RewriteCreateTriggerStmt(tc.in, tc.newTrg, tc.indexes)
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
