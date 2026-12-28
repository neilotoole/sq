package sqlsplit_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
)

// See also TestSplitter_MatchesBigQuery in package bigquery.
func TestSplitter_BigQuery(t *testing.T) {
	const last = "SELECT 9;" // Follows each statement in the test cases.

	for _, stmt := range []string{
		`SELECT 'a;"', "b;'", '';`,
		`SELECT 'it\'s;', "a\";", '\\';`,
		"SELECT `a;b`, `c\\`;`;",
		`SELECT r'a\';', R"b\";", rb'\\', bR'\';';`,
		`SELECT '''it's;''', """a "" ; b""", '''''', '''\''';''', """\\""";`,
		`SELECT r'''a\''';''', RB"""\""";""", b''';''';`,
		"SELECT '''\n;\n''';",
		"SELECT''';''';",
		`SELECT "'''";`,
		"SELECT 1 -- it's;\r;",
		"SELECT 1 # it's; \\\n;",
		"SELECT 1 --\n;",
		"SELECT 5--1;\n;",
		"SELECT 1 /* a; /* b; */;",
		"SELECT 4 / 2;",
		"WITH a AS (SELECT 1 AS b) SELECT b FROM a;",
		"FROM t |> WHERE a > 1 |> SELECT a;",
		"SELECT CASE WHEN a THEN 1 END, IF(a, 1, 2), t.end, t.if FROM t;",
		"CREATE FUNCTION d.f(a INT64) RETURNS INT64 LANGUAGE js AS r\"\"\"\n if (a > 1) { return \"b\"; }\n\"\"\";",
		"CREATE PROCEDURE d.p() WITH CONNECTION begin.begin OPTIONS (engine = 'SPARK') LANGUAGE PYTHON AS '''a;''';",
		"CREATE TABLE d.procedure (begin INT64);",
		"BEGIN TRANSACTION;",
		"BEGIN;",
		"begin /* a */ transaction;",
		"COMMIT TRANSACTION;",
		"END;", // Not valid.
		"DECLARE begin INT64 DEFAULT 1;",
		"MERGE t USING u ON FALSE WHEN NOT MATCHED THEN INSERT ROW WHEN MATCHED THEN DELETE;",

		"BEGIN END;",
		"BEGIN SELECT 1; END;",
		"BEGIN SELECT 1 begin; SELECT 1 AS begin; SELECT t.end, begin FROM t; END;",
		"BEGIN BEGIN SELECT 1; END; BEGIN END; END;",
		"BEGIN BEGIN; SELECT 1; COMMIT; END;",
		"BEGIN BEGIN TRANSACTION; SELECT 1; ROLLBACK TRANSACTION; END;",
		"BEGIN SELECT 1; EXCEPTION WHEN ERROR THEN SELECT @@error.message; SELECT 2; END;",
		"BEGIN EXCEPTION WHEN ERROR THEN END;",
		"IF a THEN SELECT 1; ELSEIF b THEN SELECT 2; ELSE SELECT 3; END IF;",
		"IF a THEN ELSE END IF;",
		"IF a THEN IF b THEN END IF; ELSE BEGIN END; END IF;",
		"IF IF(a, b, c) THEN SELECT 1; END IF;",
		"IF CASE WHEN a THEN b ELSE CASE c WHEN 1. THEN 2. END END THEN SELECT 1; END IF;",
		"IF t.case AND t.then AND (SELECT TRUE FROM t WHERE CASE WHEN a THEN b END) THEN SELECT 1; END IF;",
		"CASE WHEN a THEN SELECT 1; WHEN b THEN SELECT 2; ELSE SELECT 3; END CASE;",
		"CASE a WHEN 1 THEN SELECT CASE WHEN b THEN 1 END; SELECT 2; END CASE;",
		"CASE CASE WHEN a THEN 1 END WHEN 1 THEN SELECT 1; END CASE;",
		"CASE t.case WHEN 1 THEN SELECT 1; END CASE;",
		"LOOP IF a THEN BREAK; END IF; END LOOP;",
		"WHILE a DO SELECT 1; END WHILE;",
		"WHILE a DO END WHILE;",
		"WHILE do DO SELECT 1; END WHILE;",
		"WHILE NOT do AND 1 < do OR do DO SELECT 1; END WHILE;",
		"WHILE while AND a = while DO SELECT 1; END WHILE;",
		"WHILE t.do DO SELECT 1; END WHILE;",
		"WHILE do.a DO SELECT 1; END WHILE;",
		"WHILE a < 1. DO SELECT 1; END WHILE;",
		"WHILE a IS NOT NULL DO SELECT 1; END WHILE;",
		"WHILE a[OFFSET(0)] DO SELECT 1; END WHILE;",
		"WHILE a = 'b' DO SELECT 1; END WHILE;",
		"WHILE CASE WHEN a THEN b END DO SELECT 1; END WHILE;",
		"REPEAT SELECT 1; UNTIL a END REPEAT;",
		"REPEAT UNTIL until END REPEAT;",
		"REPEAT REPEAT UNTIL a END REPEAT; UNTIL CASE WHEN a THEN b END END REPEAT;",
		"FOR r IN (SELECT 1 AS do) DO SELECT r.do; SELECT 2; END FOR;",
		"FOR do IN (SELECT 1 AS a) DO SELECT do.a; END FOR;",

		// Labels.
		"a: BEGIN SELECT 1; END a;",
		"`a;b`: LOOP LEAVE `a;b`; END LOOP `a;b`;",
		"begin: BEGIN SELECT 1; END begin;",
		"loop: LOOP BREAK loop; END LOOP loop;",
		"transaction: BEGIN SELECT 1; END transaction;",
		"BEGIN transaction: BEGIN SELECT 1; END transaction; SELECT 2; END;",
		"BEGIN exception : WHILE a DO SELECT 1; END WHILE exception; SELECT 2; END;",
		"REPEAT until: BEGIN SELECT 1; END until; UNTIL a END REPEAT;",

		"CREATE PROCEDURE d.p() BEGIN SELECT 1; SELECT 2; END;",
		"CREATE OR REPLACE PROCEDURE d.begin(begin INT64, OUT a STRUCT<begin INT64>) OPTIONS (strict_mode = FALSE)\n" +
			"BEGIN IF a THEN SELECT 1; END IF; END;",
		"CREATE PROCEDURE IF NOT EXISTS begin.p() BEGIN END;",
		"CREATE PROCEDURE a-begin.d.p() BEGIN SELECT 1; END;",
		"BEGIN CREATE OR REPLACE PROCEDURE d.p() BEGIN SELECT 1; END; SELECT 2; END;",
	} {
		t.Run(stmt, func(t *testing.T) {
			stmts, _, err := splitBothRules(t, stmt+"\u3000\v"+last, sqlsplit.BigQuery())
			require.NoError(t, err)
			require.Len(t, stmts, 2)
			require.Equal(t, stmt, stmts[0].Text)
			require.Equal(t, last, stmts[1].Text)

			stmts, _, err = splitBothRules(t, stmt[:len(stmt)-1], sqlsplit.BigQuery())
			require.NoError(t, err)
			require.Len(t, stmts, 1)
		})
	}

	for input, want := range map[string]string{
		`SELECT 'a\';`:                         "unterminated quote",
		`SELECT r'a\';`:                        "unterminated quote",
		`SELECT '''a'';`:                       "unterminated quote",
		`SELECT """a\""";`:                     "unterminated quote",
		"SELECT 1 /* a;":                       "unterminated comment",
		"BEGIN SELECT 1;":                      "unterminated BEGIN",
		"BEGIN SELECT 1 END;":                  "unterminated BEGIN",
		"BEGIN BEGIN TRANSACTION; COMMIT;":     "unterminated BEGIN",
		"IF a THEN SELECT 1;":                  "unterminated IF",
		"a: LOOP SELECT 1;":                    "unterminated LOOP",
		"WHILE a DO BEGIN END;":                "unterminated WHILE",
		"CREATE PROCEDURE d.p() BEGIN BEGIN;":  "unterminated CREATE PROCEDURE",
		"BEGIN SELECT 1; EXCEPTION WHEN ERROR": "unterminated BEGIN",
	} {
		t.Run(input, func(t *testing.T) {
			stmts, _, err := splitBothRules(t, input, sqlsplit.BigQuery())
			require.EqualError(t, err, want)
			require.Empty(t, stmts)
		})
	}
}
