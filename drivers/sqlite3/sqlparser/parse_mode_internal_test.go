package sqlparser

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	antlr "github.com/antlr4-go/antlr/v4"
	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser/sqlite"
	"github.com/neilotoole/sq/testh/tu"
)

// The tests in this file check the two-stage parse in parseRule (SLL, with an
// LL retry on error) against a plain LL parse. Where the grammar is
// ambiguous, SLL can pick a different alternative than LL without reporting
// an error, so the two parse trees can differ even when both parses succeed.
// See #1520.

// ddlStmt is a CREATE statement, and the kind of object it creates: "table",
// "index" or "trigger", as in sqlite_master.type.
type ddlStmt struct {
	name string
	kind string
	stmt string
}

// ruleForKind returns the parser rule that parses a CREATE statement for the
// given kind of object.
func ruleForKind(tb testing.TB, kind string) ruleFunc {
	tb.Helper()
	switch kind {
	case "table":
		return func(p *sqlite.SQLiteParser) antlr.ParserRuleContext { return p.Create_table_stmt() }
	case "index":
		return func(p *sqlite.SQLiteParser) antlr.ParserRuleContext { return p.Create_index_stmt() }
	case "trigger":
		return func(p *sqlite.SQLiteParser) antlr.ParserRuleContext { return p.Create_trigger_stmt() }
	default:
		tb.Fatalf("unknown DDL kind %q", kind)
		return nil
	}
}

// treeString renders tree as a LISP-style string of rule names and tokens.
// The rule names are populated by the first call to sqlite.NewSQLiteParser.
func treeString(tree antlr.ParserRuleContext) string {
	return antlr.TreesStringTree(tree, sqlite.SQLiteParserParserStaticData.RuleNames, nil)
}

// fixtureDDL returns every table, index and trigger CREATE statement in the
// repo's SQLite fixture databases. Virtual tables are skipped: sq doesn't
// parse their DDL.
func fixtureDDL(tb testing.TB) []ddlStmt {
	tb.Helper()

	var paths []string
	for _, pattern := range []string{
		filepath.Join("..", "testdata", "*.db"),
		filepath.Join("..", "..", "..", "cli", "diff", "testdata", "*.db"),
	} {
		matches, err := filepath.Glob(pattern)
		require.NoError(tb, err)
		paths = append(paths, matches...)
	}
	require.NotEmpty(tb, paths)

	var stmts []ddlStmt
	for _, path := range paths {
		// Open read-only and immutable, so that the fixture isn't locked or
		// written to.
		db, err := sql.Open("sqlite3", "file:"+filepath.ToSlash(path)+"?mode=ro&immutable=1")
		require.NoError(tb, err)

		rows, err := db.Query(`SELECT type, name, sql FROM sqlite_master
WHERE type IN ('table', 'index', 'trigger') AND sql IS NOT NULL ORDER BY rowid`)
		require.NoError(tb, err)

		for rows.Next() {
			var s ddlStmt
			require.NoError(tb, rows.Scan(&s.kind, &s.name, &s.stmt))
			if s.kind == "table" && strings.HasPrefix(strings.ToUpper(s.stmt), "CREATE VIRTUAL") {
				continue
			}
			s.name = filepath.Base(path) + "/" + s.name
			stmts = append(stmts, s)
		}
		require.NoError(tb, rows.Err())
		require.NoError(tb, rows.Close())
		require.NoError(tb, db.Close())
	}

	return stmts
}

// stressDDL returns CREATE statements that exercise the grammar's
// expression rules (CHECK, DEFAULT, generated columns, index expressions,
// trigger bodies) and table options, where SLL and LL are most likely to
// disagree.
func stressDDL() []ddlStmt {
	tables := []string{
		`CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)`,
		`CREATE TEMP TABLE IF NOT EXISTS "main"."t" (a INTEGER NOT NULL ON CONFLICT FAIL)`,
		`CREATE TABLE [t] ([a] INT, ` + "`b`" + ` TEXT, "c" BLOB, 'd' REAL)`,
		`CREATE TABLE t ("order" INTEGER, "group" TEXT, key TEXT, value TEXT, "replace" INT)`,
		`CREATE TABLE t (a, b, c)`,
		`CREATE TABLE t (a VARCHAR(255), b DECIMAL(10, 2), c DOUBLE PRECISION,
			d UNSIGNED BIG INT, e NATIVE CHARACTER(70), f INT(-1, +2))`,
		`CREATE TABLE t ( -- line comment
			a INTEGER /* block comment */ PRIMARY KEY DESC ON CONFLICT REPLACE,
			b TEXT UNIQUE ON CONFLICT IGNORE COLLATE NOCASE
		)`,

		// CHECK expressions.
		`CREATE TABLE t (a INTEGER CHECK (a > 0), b INTEGER, CHECK (b < 100))`,
		`CREATE TABLE t (a INT, b TEXT, c INT,
			CHECK (a BETWEEN 1 AND 10 AND b IN ('x', 'y') OR c IS NOT NULL))`,
		`CREATE TABLE t (name TEXT CHECK (length(name) > 0 AND name NOT LIKE '%x\%%' ESCAPE '\'))`,
		`CREATE TABLE t (a INT CHECK (CASE WHEN a > 0 THEN 1 WHEN a < 0 THEN -1 ELSE 0 END <> 0))`,
		`CREATE TABLE t (a TEXT CHECK (a GLOB '[0-9]*' AND a NOT REGEXP 'x' AND a NOT MATCH 'y'))`,
		`CREATE TABLE t (a ANY CHECK (typeof(a) = 'integer' AND CAST(a AS INTEGER) = a))`,
		`CREATE TABLE t (a TEXT, b TEXT, CONSTRAINT chk CHECK (a = b COLLATE NOCASE AND a IS NOT b))`,
		`CREATE TABLE t (a INT, b INT, CHECK (-a < +b AND ~a <> b AND NOT (a = b)))`,
		`CREATE TABLE t (a TEXT, b TEXT, CHECK (a || b <> '' AND (a, b) IS NOT (NULL, NULL)))`,
		`CREATE TABLE t (doc TEXT CHECK (json_valid(doc) AND json_extract(doc, '$.x') IS NOT NULL))`,
		`CREATE TABLE t (a INT CHECK (a IN (SELECT 1 UNION SELECT 2)), b INT CHECK (EXISTS (SELECT 1)))`,
		`CREATE TABLE t (a INT CHECK (a ISNULL OR a NOTNULL OR a NOT NULL), b INT CHECK (b & 1 | 2 << 3 >> 1))`,
		`CREATE TABLE t (a INT CHECK (a = ?), b INT CHECK (b = :b OR b = @b OR b = $b OR b = ?1))`,

		// DEFAULT expressions.
		`CREATE TABLE t (a INT DEFAULT -1, b REAL DEFAULT +1.5, c TEXT DEFAULT 'it''s',
			d BLOB DEFAULT X'00ff', e INT DEFAULT NULL, f INT DEFAULT TRUE, g DEFAULT 1e10)`,
		`CREATE TABLE t (a TEXT DEFAULT CURRENT_TIMESTAMP, b TEXT DEFAULT CURRENT_DATE,
			c TEXT DEFAULT CURRENT_TIME)`,
		`CREATE TABLE t (a TEXT DEFAULT (datetime('now', 'localtime')), b INT DEFAULT (1 + 2 * 3),
			c INT DEFAULT (abs(random()) % 100))`,
		`CREATE TABLE t (a TEXT DEFAULT (lower(hex(randomblob(16)))) NOT NULL UNIQUE)`,

		// Generated columns.
		`CREATE TABLE t (a INT, b INT GENERATED ALWAYS AS (a * 2) STORED,
			c INT AS (a + 1) VIRTUAL, d INT AS (a - 1))`,
		`CREATE TABLE t (name TEXT, s TEXT GENERATED ALWAYS AS (substr(name, 1, 3)) VIRTUAL)`,
		`CREATE TABLE t (a INT, b INT, c TEXT AS (CASE a WHEN 1 THEN 'one' WHEN 2 THEN 'two' END),
			d INT AS (coalesce(a, b, 0)), e INT AS (iif(a > 0, a, NULL)))`,

		// Table options and keys.
		`CREATE TABLE t (a INTEGER PRIMARY KEY, b TEXT) WITHOUT ROWID`,
		`CREATE TABLE t (a INTEGER PRIMARY KEY, b TEXT) STRICT`,
		`CREATE TABLE t (a INTEGER PRIMARY KEY, b TEXT) STRICT, WITHOUT ROWID`,
		`CREATE TABLE t (a INTEGER, b INTEGER, PRIMARY KEY (a, b DESC), UNIQUE (b COLLATE NOCASE))`,
		`CREATE TABLE t (id INTEGER PRIMARY KEY AUTOINCREMENT, p INTEGER
			REFERENCES parent (id) ON UPDATE SET NULL ON DELETE SET DEFAULT MATCH SIMPLE
			DEFERRABLE INITIALLY DEFERRED)`,
		`CREATE TABLE t (a INT, b INT, CONSTRAINT fk FOREIGN KEY (a, b) REFERENCES p (x, y)
			ON DELETE CASCADE ON UPDATE RESTRICT NOT DEFERRABLE INITIALLY IMMEDIATE)`,

		// CREATE TABLE ... AS SELECT.
		`CREATE TABLE t2 AS SELECT a, count(*) AS n FROM t1 WHERE a > 0
			GROUP BY a HAVING n > 1 ORDER BY a DESC LIMIT 10 OFFSET 5`,
		`CREATE TABLE t2 AS SELECT a, row_number() OVER (PARTITION BY b ORDER BY c) AS rn,
			sum(d) FILTER (WHERE d > 0) OVER w FROM t1 WINDOW w AS (ORDER BY a ROWS BETWEEN
			UNBOUNDED PRECEDING AND CURRENT ROW)`,
		`CREATE TABLE t2 AS WITH c (x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 5)
			SELECT x FROM c`,
		`CREATE TABLE t2 AS SELECT * FROM a LEFT JOIN b USING (id) JOIN c ON c.id = a.id
			WHERE a.x IN (1, 2, 3) AND b.y NOT IN (SELECT y FROM d)`,
	}

	indexes := []string{
		`CREATE INDEX i ON t (a)`,
		`CREATE INDEX i ON t (lower(name))`,
		`CREATE INDEX i ON t (a COLLATE NOCASE DESC, b ASC)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS "main"."i" ON "t" ("a") WHERE a IS NOT NULL AND b > 0`,
		`CREATE INDEX i ON t (a + b, json_extract(doc, '$.x'), CASE WHEN c THEN 1 END)`,
		`CREATE INDEX i ON t (a) WHERE b IN ('x', 'y') OR c BETWEEN 1 AND 2`,
	}
	indexes = append(indexes, sllStopsEarlyIndexDDL()...)

	triggers := []string{
		`CREATE TRIGGER tr BEFORE INSERT ON t BEGIN SELECT 1; END`,
		`CREATE TRIGGER tr AFTER INSERT ON t WHEN new.a > 0 BEGIN
			UPDATE t SET b = new.a * 2 WHERE rowid = new.rowid;
		END`,
		`CREATE TRIGGER tr INSTEAD OF DELETE ON v FOR EACH ROW BEGIN
			DELETE FROM t WHERE id = old.id;
			INSERT INTO log (msg) VALUES ('deleted ' || old.id);
		END`,
		`CREATE TEMP TRIGGER IF NOT EXISTS tr BEFORE UPDATE OF a, b ON t BEGIN
			SELECT RAISE(ABORT, 'nope') WHERE new.a < 0;
			SELECT RAISE(IGNORE);
		END`,
		`CREATE TRIGGER tr AFTER UPDATE ON t BEGIN
			INSERT INTO u (a, b) VALUES (new.a, new.b) ON CONFLICT (a) DO UPDATE SET b = excluded.b;
			INSERT OR REPLACE INTO u SELECT * FROM w WHERE x IN (SELECT y FROM z);
			UPDATE OR IGNORE u SET (a, b) = (1, 2) WHERE a = old.a;
		END`,
		`CREATE TRIGGER tr DELETE ON t BEGIN
			DELETE FROM u WHERE a = old.a AND b IN (SELECT b FROM w WHERE c = old.c);
		END`,
		`CREATE TRIGGER tr AFTER INSERT ON t BEGIN
			INSERT INTO u (a) WITH c (x) AS (SELECT new.a) SELECT x FROM c;
		END`,
		`CREATE TRIGGER tr AFTER INSERT ON t BEGIN
			INSERT INTO u (a, b) SELECT a, row_number() OVER (PARTITION BY b, c ORDER BY d) FROM w;
		END`,
		`CREATE TRIGGER tr AFTER INSERT ON t BEGIN
			INSERT INTO u (a, b) SELECT w.a, z.b FROM w LEFT JOIN z ON z.id = w.id WHERE w.t_id = new.id;
		END`,
	}
	triggers = append(triggers, sllTriggerDDL()...)
	triggers = append(triggers, llRetryTriggerDDL()...)

	var stmts []ddlStmt
	for i, s := range tables {
		stmts = append(stmts, ddlStmt{name: tu.Name("stress_table", i), kind: "table", stmt: s})
	}
	for i, s := range indexes {
		stmts = append(stmts, ddlStmt{name: tu.Name("stress_index", i), kind: "index", stmt: s})
	}
	for i, s := range triggers {
		stmts = append(stmts, ddlStmt{name: tu.Name("stress_trigger", i), kind: "trigger", stmt: s})
	}
	return stmts
}

// sllStopsEarlyIndexDDL returns valid CREATE INDEX statements that the SLL
// stage parses without error, but only in part, and with the wrong tree. For
// example, it parses "a IS NOT 'x'" as "a IS NOT", with NOT as a column name.
func sllStopsEarlyIndexDDL() []string {
	return []string{
		`CREATE INDEX i ON t (a) WHERE a IS NOT 'x'`,
		`CREATE INDEX i ON t (a) WHERE CASE WHEN a THEN b END`,
		`CREATE INDEX i ON t (a) WHERE a LIKE 'x' ESCAPE 'y'`,
	}
}

// sllTriggerDDL returns CREATE TRIGGER statements in common forms that the SLL
// stage parses in full. All of them except the IS NOT statement failed the SLL
// stage when the grammar let one expr directly follow another: see
// partition_by in SQLiteParser.g4.
func sllTriggerDDL() []string {
	return []string{
		`CREATE TRIGGER tr AFTER INSERT ON t BEGIN
			UPDATE t SET a = DATETIME('NOW') WHERE id = new.id;
		END`,
		`CREATE TRIGGER tr AFTER UPDATE ON t WHEN old.a IS NOT new.a BEGIN SELECT 1; END`,
		`CREATE TRIGGER tr BEFORE INSERT ON t BEGIN
			SELECT RAISE(ABORT, 'no parent') WHERE NOT EXISTS (SELECT 1 FROM p WHERE p.id = new.p_id);
		END`,
	}
}

// llRetryTriggerDDL returns valid CREATE TRIGGER statements that fail the SLL
// stage, and take the LL retry.
func llRetryTriggerDDL() []string {
	return []string{
		`CREATE TRIGGER tr AFTER INSERT ON t BEGIN
			UPDATE t SET s = CASE WHEN new.a > 0 THEN 1 ELSE 0 END WHERE id = new.id;
		END`,
		`CREATE TRIGGER tr BEFORE INSERT ON t BEGIN
			SELECT CASE WHEN (SELECT id FROM p WHERE id = new.p_id) IS NULL
				THEN RAISE(ABORT, 'no parent') END;
		END`,
		`CREATE TRIGGER tr BEFORE INSERT ON t WHEN new.a BETWEEN 1 AND 10 BEGIN SELECT 1; END`,
		`CREATE TRIGGER tr AFTER INSERT ON t WHEN new.a LIKE '%x' ESCAPE '\' BEGIN SELECT 1; END`,
		`CREATE TRIGGER tr AFTER UPDATE ON t WHEN new.a IS NOT 'x' BEGIN SELECT 1; END`,
		`CREATE TRIGGER tr AFTER INSERT ON t BEGIN UPDATE u SET a = 1 WHERE NOT enabled; END`,
	}
}

// parseSLL parses input with rule in SLL mode only, and reports whether
// parseRule would accept the result without the LL retry: the parse has no
// lexer or parser errors, and consumed all of input.
func parseSLL(input string, rule ruleFunc) bool {
	parseMu.Lock()
	defer parseMu.Unlock()
	_, atEOF, err := parseOnce(input, rule, antlr.PredictionModeSLL)
	return err == nil && atEOF
}

// TestParseRule_TwoStageMatchesLL checks that, for every valid statement in
// the corpus, the two-stage parse produces the same parse tree as a plain LL
// parse.
//
// Some valid statements fail the SLL stage and take the LL retry: SLL can't
// resolve some of the grammar's expr alternatives, e.g. BETWEEN ... AND, or
// CASE WHEN. It either reports an error, or stops early without one: see
// TestParseRule_SLLStopsEarly. Those statements still produce the right tree,
// via the retry.
func TestParseRule_TwoStageMatchesLL(t *testing.T) {
	stmts := append(fixtureDDL(t), stressDDL()...)

	var retries int
	for _, s := range stmts {
		t.Run(s.name, func(t *testing.T) {
			rule := ruleForKind(t, s.kind)

			llTree, err := parseRule(s.stmt, rule, false)
			require.NoError(t, err)

			if !parseSLL(s.stmt, rule) {
				retries++
			}

			twoStageTree, err := parseRule(s.stmt, rule, true)
			require.NoError(t, err)
			require.Equal(t, treeString(llTree), treeString(twoStageTree))
		})
	}
	t.Logf("Corpus: %d statements, of which %d took the LL retry", len(stmts), retries)
}

// TestParseRule_SakilaTablesSLL checks that the SLL stage alone parses every
// CREATE TABLE statement in the Sakila fixture. Parsing table DDL is most of
// the cost of inspecting a SQLite database, and a statement that fails the
// SLL stage is parsed as slowly as before #1520.
//
// The check is limited to this fixed sample, rather than to every fixture
// table, because some valid tables take the LL retry, and that's not a bug.
// For example, the grammar doesn't support STRICT: LL stops before it
// without error, but the SLL stage fails because it didn't consume all of
// input.
func TestParseRule_SakilaTablesSLL(t *testing.T) {
	rule := ruleForKind(t, "table")
	var count int
	for _, s := range fixtureDDL(t) {
		if s.kind != "table" || !strings.HasPrefix(s.name, "sakila.db/") {
			continue
		}
		count++
		require.True(t, parseSLL(s.stmt, rule), "SLL stage failed on %s:\n%s", s.name, s.stmt)
	}
	require.NotZero(t, count)
}

// TestParseRule_TriggersSLL checks that the SLL stage alone parses the CREATE
// TRIGGER statements in the Sakila fixture, and those from sllTriggerDDL. A
// trigger that takes the LL retry is several times slower to parse.
//
// As in TestParseRule_SakilaTablesSLL, the check is limited to a fixed sample,
// because some valid triggers take the LL retry, and that's not a bug.
func TestParseRule_TriggersSLL(t *testing.T) {
	var stmts []ddlStmt
	for _, s := range fixtureDDL(t) {
		if s.kind == "trigger" && strings.HasPrefix(s.name, "sakila.db/") {
			stmts = append(stmts, s)
		}
	}
	require.NotEmpty(t, stmts)
	for i, stmt := range sllTriggerDDL() {
		stmts = append(stmts, ddlStmt{name: tu.Name("trigger", i), kind: "trigger", stmt: stmt})
	}

	rule := ruleForKind(t, "trigger")
	for _, s := range stmts {
		t.Run(s.name, func(t *testing.T) {
			require.True(t, parseSLL(s.stmt, rule), "SLL stage failed on:\n%s", s.stmt)
		})
	}
}

// TestParseRule_TriggersLLRetry checks that each statement from
// llRetryTriggerDDL fails the SLL stage. TestParseRule_TwoStageMatchesLL relies
// on those statements to test the LL retry for triggers. If a grammar change
// makes the SLL stage parse one of them, that's an improvement: move it to
// sllTriggerDDL.
func TestParseRule_TriggersLLRetry(t *testing.T) {
	rule := ruleForKind(t, "trigger")
	for i, stmt := range llRetryTriggerDDL() {
		t.Run(tu.Name(i), func(t *testing.T) {
			require.False(t, parseSLL(stmt, rule), "SLL stage parsed:\n%s", stmt)
		})
	}
}

// TestParseRule_SLLStopsEarly checks that the SLL stage parses each statement
// from sllStopsEarlyIndexDDL without error, but doesn't consume all of it.
// TestParseRule_TwoStageMatchesLL relies on those statements to test that
// parseRule rejects such a parse. If a grammar change makes one of them parse
// in full, replace it with another that stops early.
func TestParseRule_SLLStopsEarly(t *testing.T) {
	rule := ruleForKind(t, "index")
	for i, stmt := range sllStopsEarlyIndexDDL() {
		t.Run(tu.Name(i), func(t *testing.T) {
			parseMu.Lock()
			defer parseMu.Unlock()
			_, atEOF, err := parseOnce(stmt, rule, antlr.PredictionModeSLL)
			require.NoError(t, err)
			require.False(t, atEOF)
		})
	}
}

// TestParseRule_TwoStageErrors checks that, for invalid input, the two-stage
// parse returns the same error as a plain LL parse.
func TestParseRule_TwoStageErrors(t *testing.T) {
	stmts := []ddlStmt{
		{kind: "table", stmt: `CREATE TABLE this is not valid (((`},
		{kind: "table", stmt: `NOT A CREATE TABLE`},
		{kind: "table", stmt: `CREATE TABLE t (a INT,)`},
		{kind: "table", stmt: `CREATE TABLE (a INT)`},
		{kind: "table", stmt: `CREATE TABLE t (a INT CHECK ())`},
		{kind: "table", stmt: `CREATE TABLE t (a INT DEFAULT 'unterminated)`},
		{kind: "table", stmt: `CREATE TABLE t (a INT, b INT AS ())`},
		{kind: "table", stmt: `CREATE TABLE t (a INT) WITHOUT`},
		{kind: "index", stmt: `CREATE INDEX ON t (a)`},
		{kind: "index", stmt: `CREATE INDEX i ON t ()`},
		{kind: "trigger", stmt: `CREATE TRIGGER ((( not valid`},
		{kind: "trigger", stmt: `CREATE TRIGGER tr BEFORE INSERT ON t BEGIN END`},
	}

	for i, s := range stmts {
		t.Run(tu.Name(i, s.kind), func(t *testing.T) {
			rule := ruleForKind(t, s.kind)

			_, llErr := parseRule(s.stmt, rule, false)
			require.Error(t, llErr)

			_, twoStageErr := parseRule(s.stmt, rule, true)
			require.Error(t, twoStageErr)
			require.Equal(t, llErr.Error(), twoStageErr.Error())
		})
	}
}

// BenchmarkParseRule compares a plain LL parse with the two-stage parse, over
// the table and trigger CREATE statements of the Sakila fixture.
func BenchmarkParseRule(b *testing.B) {
	stmts := map[string][]string{}
	for _, s := range fixtureDDL(b) {
		if strings.HasPrefix(s.name, "sakila.db/") {
			stmts[s.kind] = append(stmts[s.kind], s.stmt)
		}
	}

	for _, kind := range []string{"table", "trigger"} {
		require.NotEmpty(b, stmts[kind])
		rule := ruleForKind(b, kind)
		for _, bm := range []struct {
			name     string
			twoStage bool
		}{
			{name: "ll", twoStage: false},
			{name: "two_stage", twoStage: true},
		} {
			b.Run(kind+"/"+bm.name, func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					stmt := stmts[kind][i%len(stmts[kind])]
					if _, err := parseRule(stmt, rule, bm.twoStage); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
