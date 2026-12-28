package sqlsplit_test

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
)

// FuzzSplitter checks that the splitter always ends, and that it returns all
// of its input, in order, other than what can lie between statements.
func FuzzSplitter(f *testing.F) {
	for _, seed := range []string{
		"SELECT 1; SELECT 2",
		"-- a;\n/* b; */\nSELECT 1 -- c;\n;",
		"SELECT 'a;''b', \"c;d\", [e;f], `g;h`;SELECT 2;",
		"CREATE TRIGGER t AFTER INSERT ON a BEGIN SELECT CASE WHEN 1 THEN 2 END; END; SELECT 9;",
		"EXPLAIN QUERY PLAN CREATE TEMP TRIGGER t AFTER INSERT ON a BEGIN SELECT ';END;'; END;",
		bom + "SELECT 1;\r\n" + bom + ";SELECT 2",
		"SELECT 'abc", "/* abc", ".mode csv\n", "SELECT \x00",
	} {
		f.Add(seed)
	}

	fuzzSplitter(f, sqlsplit.SQLite(), skipGap)
}

// FuzzSplitter_DuckDB is like FuzzSplitter, for the rules of DuckDB.
func FuzzSplitter_DuckDB(f *testing.F) {
	for _, seed := range []string{
		"SELECT $$a;b$$; SELECT $x$a;$$b$x$, $1;",
		`SELECT E'a\';b', e'\\'; SELECT 'a\'; SELECT 2`,
		"/* a; /* b; */ c; */ SELECT 1; SELECT [1, 2][1];",
		"SELECT 1 -- a;\r;\u00a0SELECT\u00a0E'\\';'",
		"SELECT $x$abc", "SELECT E'abc\\", "/* /* */",
	} {
		f.Add(seed)
	}
	fuzzSplitter(f, sqlsplit.DuckDB(), skipDuckDBGap)
}

// FuzzSplitter_Postgres is like FuzzSplitter, for the rules of Postgres.
func FuzzSplitter_Postgres(f *testing.F) {
	for _, seed := range []string{
		"SELECT $$a;b$$; SELECT $x$a;$$b$x$, $1;",
		"SELECT E'a\\'' -- b;\n ';\\'c'; SELECT 'a\\'; SELECT 2",
		"/* a; /* b; */ c; */ SELECT 1 -- a;\r;\v SELECT 2;",
		"CREATE OR REPLACE FUNCTION f() RETURNS int BEGIN ATOMIC SELECT CASE WHEN true THEN 1 END; SELECT 2; END; SELECT 3;",
		"CREATE RULE r AS ON INSERT TO t DO (SELECT 1; SELECT 2); SELECT 3;",
		"\\restrict abc\nCOPY t FROM stdin;\na;b\n\\N\n\\.\n\nSELECT 1;\n\\unrestrict abc\n",
		"COPY t (a) FROM STDIN WITH (FORMAT csv); -- a\r\n1\r\n\\.\r\nSELECT 1", "COPY t FROM STDIN;\n\\.",
		"COPY t FROM STDIN;\na", "COPY t FROM STDIN; SELECT 1;", "\\connect a", "\\restrict a \\ SELECT 1;",
	} {
		f.Add(seed)
	}
	fuzzSplitter(f, sqlsplit.Postgres(), skipPostgresGap)
}

// FuzzSplitter_ClickHouse is like FuzzSplitter, for the rules of ClickHouse.
func FuzzSplitter_ClickHouse(f *testing.F) {
	for _, seed := range []string{
		`SELECT 'a\';b', "c\";d", ` + "`e\\`;f`; SELECT ‘a;’, “b;”;",
		"SELECT $1$a;b$1$; SELECT 5−$$a;$$;\u3000SELECT\u00a01;",
		"#! a;\n# b;\nSELECT 1 // c;\n; /* a; /* b; */ */ SELECT #x;",
		"INSERT INTO t FORMAT CSV 1,a;\n2,b\n\nSELECT 1; INSERT INTO t VALUES (1), (2);",
		"INSERT INTO t FORMAT JSONEachRow\r\n{\"a\": 1}\r\n", "INSERT INTO t FORMAT CSV;", "INSERT INTO t VALUES;",
		"INSERT INTO t RETURNING (SELECT 1) FORMAT Values (1); INSERT INTO t FROM INFILE 'a'", "SELECT ‘a", "SELECT $a$b",
	} {
		f.Add(seed)
	}
	fuzzSplitter(f, sqlsplit.ClickHouse(), skipClickHouseGap)
}

// FuzzSplitter_Cassandra is like FuzzSplitter, for the rules of Cassandra.
func FuzzSplitter_Cassandra(f *testing.F) {
	for _, seed := range []string{
		"SELECT $$a;'b$$, $$$c$$; CREATE FUNCTION f() RETURNS int LANGUAGE java AS$$return 1;$$; SELECT 2;",
		"BEGIN UNLOGGED BATCH INSERT INTO t (a) VALUES (1); DELETE FROM t WHERE a = 2; APPLY BATCH; SELECT 1;",
		"begin batch insert into t (a) values (1) apply batch", "BEGIN BATCH \"APPLY\" BATCH; APPLY BATCH;",
		"SELECT 'a\\'; SELECT 5--1;\r; // b;\n/* c; /* d; */ SELECT \"e;\"\"f\";",
		"BEGIN BATCH APPLY", "SELECT $a$b;$a$;", "SELECT $$a", "/* a",
	} {
		f.Add(seed)
	}
	fuzzSplitter(f, sqlsplit.Cassandra(), skipCassandraGap)
}

// FuzzSplitter_Oracle is like FuzzSplitter, for the rules of Oracle.
func FuzzSplitter_Oracle(f *testing.F) {
	for _, seed := range []string{
		"SELECT q'[a;'b]', nq'!c;'!', 'd\\' FROM t#;\nSELECT 4 / 2 FROM dual\n/\n",
		"BEGIN\n  x := 4\n/ 2;\nEND;\n/ \nSELECT 1 FROM dual;\n/", "/", "SELECT 1\n/",
		"CREATE OR REPLACE PACKAGE BODY p AS\n  -- a;\nEND;\n/\n\v\u3000SELECT 1 /* /* */ -- a;\r;\n;",
		"CREATE JAVA SOURCE NAMED a AS\nclass A { char c = '\"'; }\n/\nSELECT 2;",
		"WITH FUNCTION f RETURN NUMBER IS BEGIN RETURN 1; END; SELECT f FROM dual\r\n/\r\nSELECT 2;",
		"SET ROLE a; SET ECHO OFF\n", "REM a;\n", "@a", "SELECT q'[a", "SELECT q'", "<<a>> BEGIN NULL; END;",
	} {
		f.Add(seed)
	}
	fuzzSplitter(f, sqlsplit.Oracle(), skipOracleGap)
}

func fuzzSplitter(f *testing.F, rules *sqlsplit.Rules, skipGap func(string) string) {
	f.Helper()
	f.Fuzz(func(t *testing.T, input string) {
		sp := sqlsplit.New(strings.NewReader(input), rules)
		rest := input
		for i := 0; ; i++ {
			if i > len(input) {
				t.Fatal("splitter returned more statements than input bytes")
			}
			stmt, err := sp.Next()
			if errors.Is(err, io.EOF) {
				if gap := skipGap(rest); gap != "" {
					t.Fatalf("dropped at end of input: %q", gap)
				}
				return
			}
			if err != nil {
				return
			}
			if stmt.Text == "" {
				t.Fatal("empty statement")
			}
			var ok bool
			if rest, ok = strings.CutPrefix(skipGap(rest), stmt.Text); !ok {
				t.Fatalf("statement %q isn't what comes next in the input", stmt.Text)
			}
			if stmt.CopyData == nil {
				continue
			}

			_, rest, _ = strings.Cut(rest, "\n")
			data, err := io.ReadAll(stmt.CopyData)
			if err != nil {
				return
			}
			if rest, ok = strings.CutPrefix(rest, string(data)); !ok {
				t.Fatalf("data %q isn't what comes next in the input", data)
			}
			var end string
			end, rest, _ = strings.Cut(rest, "\n")
			if strings.TrimSuffix(end, "\r") != `\.` {
				t.Fatalf("data %q ends before %q", data, end)
			}
		}
	})
}

// skipGap returns s without the whitespace, comments, terminators and byte
// order marks that it starts with.
func skipGap(s string) string {
	for {
		before := len(s)
		s = strings.TrimLeft(s, " \t\r\n\f;")
		s = strings.TrimPrefix(s, bom)
		if strings.HasPrefix(s, "--") {
			_, s, _ = strings.Cut(s, "\n")
		}
		if strings.HasPrefix(s, "/*") {
			if _, after, ok := strings.Cut(s[2:], "*/"); ok {
				s = after
			}
		}
		if len(s) == before {
			return s
		}
	}
}

// FuzzSplitter_MySQL is like FuzzSplitter, for the rules of MySQL.
func FuzzSplitter_MySQL(f *testing.F) {
	for _, seed := range []string{
		`SELECT 'a\';b', "c\";d", ` + "`e\\`;SELECT 5--1;",
		"SELECT 1 -- a;\n; # b;\n/* c;\n */ SELECT 2;--",
		"/*!40101 SET a = 1; */;/*M!999999\\- x */ SELECT /*!80000 2 */;",
		"DELIMITER //\nSELECT 1; SELECT 2//SELECT 3\n//\ndelimiter ;\nSELECT 4;",
		"DELIMITER GO\r\nSELECT 1 AS xGO\nDELIMITER ';;'\nSELECT 2;;",
		"DELIMITER\n", "DELIMITER \\", "/*! SELECT 1", "SELECT 'a", "SELECT 1 /* a",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		// A DELIMITER command changes how the rest is read, so this checks only
		// the order of the statements, and not what lies between them.
		sp := sqlsplit.New(strings.NewReader(input), sqlsplit.MySQL())
		rest := input
		for {
			stmt, err := sp.Next()
			if err != nil {
				return
			}
			if stmt.Text == "" {
				t.Fatal("empty statement")
			}
			_, after, ok := strings.Cut(rest, stmt.Text)
			if !ok {
				t.Fatalf("statement %q isn't in the rest of the input", stmt.Text)
			}
			rest = after
			if got := int64(len(input) - len(rest)); got > sp.Offset() {
				t.Fatalf("statement %q ends at %d, but the offset is %d", stmt.Text, got, sp.Offset())
			}
		}
	})
}

// skipDuckDBGap is like skipGap, for DuckDB.
func skipDuckDBGap(s string) string {
	const spaces = " \t\r\n\f\v;\u00a0\u202f\u205f\u2060\u3000\ufeff" +
		"\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u200b"
	return skipNestedGap(s, func(s string) string { return strings.TrimLeft(s, spaces) })
}

// skipClickHouseGap is like skipGap, for ClickHouse.
func skipClickHouseGap(s string) string {
	const spaces = " \t\r\n\f\v;\u0085\u00a0\u180e\u2028\u2029\u202f\u205f\u2060\u3000\ufeff" +
		"\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u200b\u200c\u200d"
	return skipNestedGap(s, func(s string) string {
		s = strings.TrimLeft(s, spaces)
		for _, prefix := range []string{"--", "//", "# ", "#!"} {
			if strings.HasPrefix(s, prefix) {
				_, s, _ = strings.Cut(s, "\n")
				break
			}
		}
		return s
	})
}

// skipCassandraGap is like skipGap, for Cassandra.
func skipCassandraGap(s string) string {
	for {
		before := len(s)
		s = strings.TrimPrefix(strings.TrimLeft(s, " \t\r\n\f;"), bom)
		if strings.HasPrefix(s, "--") || strings.HasPrefix(s, "//") {
			s = s[strings.IndexAny(s+"\n", "\r\n"):]
		}
		if strings.HasPrefix(s, "/*") {
			if _, after, ok := strings.Cut(s[2:], "*/"); ok {
				s = after
			}
		}
		if len(s) == before {
			return s
		}
	}
}

// skipOracleGap is like skipGap, for Oracle.
func skipOracleGap(s string) string {
	for {
		before := len(s)
		s = strings.TrimLeft(skipGap(s), "\v\u3000")
		if strings.HasPrefix(s, "/") {
			// A line that has only "/" ends a statement.
			if line, rest, _ := strings.Cut(s[1:], "\n"); strings.Trim(line, " \t\r") == "" {
				s = rest
			}
		}
		if len(s) == before {
			return s
		}
	}
}

// skipPostgresGap is like skipGap, for Postgres.
func skipPostgresGap(s string) string {
	return skipNestedGap(s, func(s string) string {
		s = strings.TrimPrefix(strings.TrimLeft(s, " \t\r\n\f\v;"), bom)
		if strings.HasPrefix(s, `\restrict`) || strings.HasPrefix(s, `\unrestrict`) {
			_, s, _ = strings.Cut(s, "\n")
		}
		return s
	})
}

// skipNestedGap is like skipGap, for a database with nested comments, in which a
// carriage return ends a "--" comment. Arg trim removes the rest.
func skipNestedGap(s string, trim func(string) string) string {
	for {
		before := len(s)
		s = trim(s)
		if strings.HasPrefix(s, "--") {
			s = s[max(strings.IndexAny(s+"\n", "\r\n"), 0):]
		}
		if strings.HasPrefix(s, "/*") {
			depth := 1
			rest := s[2:]
			for depth > 0 && rest != "" {
				switch {
				case strings.HasPrefix(rest, "/*"):
					depth++
					rest = rest[2:]
				case strings.HasPrefix(rest, "*/"):
					depth--
					rest = rest[2:]
				default:
					rest = rest[1:]
				}
			}
			if depth == 0 {
				s = rest
			}
		}
		if len(s) == before {
			return s
		}
	}
}

// FuzzSplitter_SQLServer is like FuzzSplitter, for the rules of SQL Server.
func FuzzSplitter_SQLServer(f *testing.F) {
	for _, seed := range []string{
		"SELECT 1\nGO\nSELECT 2; SELECT 3\n go -- a\n", "SELECT 1\r\nGO 3\r\nSELECT 2\rGO\rSELECT 3", "SELECT 1\nGO;",
		"SELECT 'a\nGO\n', [b]]\nGO\n], \"c\nGO\n\" /* /* */\nGO\n*/\nGO\nSELECT 4",
		bom + "SELECT 1\nGO\n" + bom + ";SELECT 2",
		"-- a\nGO\n;\nGO\nSELECT 1", "/* a\n*/ GO\nSELECT 1\u00a0\n\u3000GO\u00a0", "SELECT 1\nGO 0\nSELECT GO\nGOTO a",
		"SELECT 1\nGO x", ":r a", "!!dir", ":!!dir",
		"SELECT 1\nQUIT", "SELECT 1 AS\nreset, 2\nGO\nED -- a", "SELECT 'a", "SELECT [a]]", "/* a",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		// A batch that's skipped, or that a count repeats, isn't in the input that
		// often. So this checks that the batches are in the input in this order, that
		// their lines are right, and that none has a GO line of its own.
		sp := sqlsplit.New(strings.NewReader(input), sqlsplit.SQLServer())
		// Byte order marks at the start of a batch are dropped.
		noMarks := strings.NewReplacer(bom, "")
		rest := noMarks.Replace(input)
		var prev sqlsplit.Stmt
		for range 1000 { // GO can have a large count.
			stmt, err := sp.Next()
			if err != nil {
				return
			}
			stmt.Ordinal = 0
			if stmt == prev {
				continue // The GO line has a count.
			}
			prev = stmt
			var ok bool
			if _, rest, ok = strings.Cut(rest, noMarks.Replace(stmt.Text)); !ok || stmt.Text == "" {
				t.Fatalf("batch %q isn't in the rest of the input", stmt.Text)
			}
			if stmt.Line < stmt.TextLine {
				t.Fatalf("batch %q starts on line %d, but its first token is on line %d", stmt.Text, stmt.TextLine, stmt.Line)
			}

			// It's a batch of its own too.
			again, err := sqlsplit.New(strings.NewReader(stmt.Text), sqlsplit.SQLServer()).Next()
			if err != nil || again.Text != stmt.Text || again.Verb != stmt.Verb {
				t.Fatalf("batch %q is split further: %q, %v", stmt.Text, again.Text, err)
			}
		}
	})
}

// FuzzSplitter_Databricks is like FuzzSplitter, for the rules of Databricks.
func FuzzSplitter_Databricks(f *testing.F) {
	for _, seed := range []string{
		`SELECT 'a\';b', "c\";""d", r'e\', R"f;\"; SELECT ` + "`g``;h`;",
		"CREATE FUNCTION f() RETURNS INT LANGUAGE PYTHON AS$$a;$$; SELECT $x$a;$$b$x$, $y1;",
		"/* a; /* b; */ c; */ SELECT 1 -- a;\r;\u00a0-- b \\\n;\nSELECT\u30002;",
		"BEGIN DECLARE x INT; IF x > 0 THEN SELECT CASE WHEN true THEN 1 END; END IF; " +
			"l: LOOP LEAVE l; END LOOP l; END; SELECT 1;",
		"BEGIN NOT ATOMIC DECLARE EXIT HANDLER FOR NOT FOUND BEGIN END; " +
			"REPEAT BEGIN END; UNTIL true END REPEAT; END; SELECT 1;",
		"CREATE OR REPLACE PROCEDURE p(begin INT) LANGUAGE SQL AS BEGIN SELECT 1 AS end; END; BEGIN TRANSACTION; COMMIT",
		"BEGIN; BEGIN WORK; END; BEGIN SELECT 1;", "SELECT r'a", "/* /* */",
	} {
		f.Add(seed)
	}
	fuzzSplitter(f, sqlsplit.Databricks(), skipDatabricksGap)
}

// skipDatabricksGap is like skipGap, for Databricks.
func skipDatabricksGap(s string) string {
	const spaces = " \t\r\n\f\v;\u00a0\u1680\u2028\u202f\u205f\u3000" +
		"\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a"
	return skipNestedGap(s, func(s string) string {
		s = strings.TrimPrefix(strings.TrimLeft(s, spaces), bom)
		for strings.HasPrefix(s, "--") {
			end := strings.IndexAny(s, "\r\n")
			if end < 0 || s[end] == '\r' || s[end-1] != '\\' {
				break
			}
			s = "--" + s[end+1:] // The comment goes on.
		}
		return s
	})
}

// FuzzSplitter_BigQuery is like FuzzSplitter, for the rules of BigQuery.
func FuzzSplitter_BigQuery(f *testing.F) {
	for _, seed := range []string{
		`SELECT 'a\';b', "c\";", r'e\';', R"""f;\""";""", ''';'\''''''; SELECT ` + "`g\\`;h`;",
		"# a;\n/* b; /* */ SELECT 1 -- a;\r;\u00a0# b;\n;\nSELECT\u30002;",
		"BEGIN DECLARE x INT64; IF x > 0 THEN SELECT CASE WHEN TRUE THEN 1 END; END IF; " +
			"l: LOOP LEAVE l; END LOOP l; END; SELECT 1;",
		"BEGIN SELECT 1; EXCEPTION WHEN ERROR THEN REPEAT BEGIN END; UNTIL TRUE END REPEAT; END; SELECT 1;",
		"WHILE do DO SELECT 1.; END WHILE; FOR r IN (SELECT 1) DO SELECT r; END FOR; CASE a WHEN 1. THEN END CASE;",
		"CREATE OR REPLACE PROCEDURE a.begin(begin INT64) BEGIN SELECT 1; END; BEGIN TRANSACTION; COMMIT",
		"BEGIN; transaction: BEGIN END; BEGIN SELECT 1;", "SELECT '''a''", "/* ", "END; UNTIL; ELSE; WHEN a THEN",
	} {
		f.Add(seed)
	}
	fuzzSplitter(f, sqlsplit.BigQuery(), skipBigQueryGap)
}

// skipBigQueryGap is like skipGap, for BigQuery.
func skipBigQueryGap(s string) string {
	const spaces = " \t\r\n\f\v\b;\u00a0\u1680\u180e\u202f\u205f\u3000" +
		"\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a"
	for {
		before := len(s)
		s = strings.TrimPrefix(strings.TrimLeft(s, spaces), bom)
		if strings.HasPrefix(s, "--") || strings.HasPrefix(s, "#") {
			if i := strings.IndexAny(s, "\r\n"); i >= 0 {
				s = s[i:]
			} else {
				s = ""
			}
		}
		if strings.HasPrefix(s, "/*") {
			if _, after, ok := strings.Cut(s[2:], "*/"); ok {
				s = after
			}
		}
		if len(s) == before {
			return s
		}
	}
}
