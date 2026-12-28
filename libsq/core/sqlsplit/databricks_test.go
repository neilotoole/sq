package sqlsplit_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
)

// See also TestSplitter_MatchesDatabricks in package databricks.
func TestSplitter_Databricks(t *testing.T) {
	const last = "SELECT 9;" // Follows each statement in the test cases.

	for _, stmt := range []string{
		`SELECT 'a;''b', "c;""d", ` + "`e;``f`;",
		`SELECT 'it\'s;', "a\";", '\\';`,
		"SELECT `a\\`;", // Not an escape.
		`SELECT r'a\', R"b;\", r'c''d\';';`,
		`SELECT bar'a\';';`, // Only a word that's "r" makes a string raw.
		"SELECT x.r;",
		"CREATE FUNCTION f() RETURNS INT LANGUAGE PYTHON AS$$a = 'it;'; return a$$;",
		"CREATE FUNCTION f() RETURNS INT LANGUAGE PYTHON AS $py$a = '$$;'; return a$py$;",
		"SELECT 1 -- it's;\r;",
		"SELECT 1 -- it's;\n;",
		"SELECT 1 -- it's; \\\n it's;\n;",
		"SELECT 1 -- it's; \\\\\n it's;\n;",
		"SELECT 1 -- it's; \\\r\n;",
		"SELECT 1 --\n;",
		"SELECT 1 /* a; /* b; */ c; */;",
		"SELECT 1 # 2;",
		"SELECT 4 / 2;",
		"BEGIN TRANSACTION;",
		"begin /* a */ work;",
		"BEGIN;", // Not valid, but not the start of a block.
		"COMMIT;",
		"SELECT begin, end FROM t;",
		"CREATE TABLE procedure (begin INT);",
		"CREATE VIEW v AS SELECT CASE WHEN a THEN begin END FROM t;",

		"BEGIN END;",
		"BEGIN SELECT 1; END;",
		"BEGIN ATOMIC SELECT 1; END;",
		"begin not atomic select 1; end;",
		"BEGIN SELECT 1 AS end; SELECT 1 end; SELECT t.end, t.begin FROM t; END;",
		"BEGIN SELECT 1 AS begin; SELECT begin, end FROM t; SELECT 1 AS case; SELECT t.case FROM t; END;",
		"BEGIN BEGIN SELECT 1; END; BEGIN SELECT 2; END; END;",
		"BEGIN l: BEGIN SELECT 1; END l; `m;`: BEGIN SELECT 2; END `m;`; END;",
		"BEGIN SELECT a:begin; SELECT a:end FROM t; END;",
		"BEGIN SELECT CASE WHEN a THEN begin ELSE end END; END;",
		"BEGIN SET x = CASE a WHEN 1 THEN CASE WHEN b THEN 1 END ELSE 2 END; END;",
		"BEGIN IF a THEN SELECT 1; ELSEIF b THEN SELECT 2; ELSE SELECT 3; END IF; END;",
		"BEGIN IF a THEN BEGIN SELECT 1; END; ELSE BEGIN END; END IF; END;",
		"BEGIN IF a THEN SELECT 1; ELSE BEGIN SELECT 2; END; END IF; END;",
		"BEGIN CASE WHEN a THEN SELECT 1; ELSE l: BEGIN SELECT 2; END l; END CASE; END;",
		"BEGIN else: BEGIN SELECT 1; END else; END;",
		"BEGIN IF CASE WHEN a THEN b END THEN BEGIN SELECT 1; END; END IF; END;",
		"BEGIN CASE a WHEN 1 THEN BEGIN END; ELSE SELECT 2; END CASE; END;",
		"BEGIN CASE WHEN a THEN SELECT CASE WHEN b THEN 1 END; END CASE; END;",
		"BEGIN l: WHILE a DO BEGIN LEAVE l; END; END WHILE l; END;",
		"BEGIN loop: LOOP BEGIN LEAVE loop; END; END LOOP loop; END;",
		"BEGIN REPEAT BEGIN SELECT 1; END; UNTIL CASE WHEN a THEN b END END REPEAT; END;",
		"BEGIN FOR r AS SELECT 1 AS a DO BEGIN SELECT r.a; END; END FOR; END;",
		"BEGIN DECLARE EXIT HANDLER FOR SQLEXCEPTION, SQLSTATE '45000' BEGIN SELECT 1; END; SELECT 2; END;",
		"BEGIN DECLARE CONTINUE HANDLER FOR NOT FOUND SET a = 1; SELECT 2; END;",
		"BEGIN MERGE INTO t USING u ON t.a = u.a WHEN MATCHED THEN UPDATE SET * WHEN NOT MATCHED THEN INSERT *; END;",
		"CREATE PROCEDURE p() LANGUAGE SQL AS BEGIN SELECT 1; END;",
		"CREATE OR REPLACE PROCEDURE begin(begin INT, OUT end INT) COMMENT 'begin;' BEGIN SET end = begin; END;",
		"CREATE PROCEDURE IF NOT EXISTS a.begin() AS BEGIN BEGIN END; END;",
		"CREATE PROCEDURE p();",
	} {
		t.Run(stmt, func(t *testing.T) {
			stmts, _, err := splitBothRules(t, stmt+"\u3000\v"+last, sqlsplit.Databricks())
			require.NoError(t, err)
			require.Len(t, stmts, 2)
			require.Equal(t, stmt, stmts[0].Text)
			require.Equal(t, last, stmts[1].Text)

			stmts, _, err = splitBothRules(t, stmt[:len(stmt)-1], sqlsplit.Databricks())
			require.NoError(t, err)
			require.Len(t, stmts, 1)
		})
	}

	for input, want := range map[string]string{
		`SELECT 'a\';`:                                "unterminated quote",
		"SELECT r'a;":                                 "unterminated quote",
		"SELECT $x$a$$;":                              "unterminated quote",
		"SELECT 1 /* /* */;":                          "unterminated comment",
		"BEGIN SELECT 1;":                             "unterminated BEGIN",
		"BEGIN IF a THEN SELECT 1; END IF;":           "unterminated BEGIN",
		"BEGIN SELECT 1 END;":                         "unterminated BEGIN",
		"CREATE PROCEDURE p() AS BEGIN BEGIN END;":    "unterminated CREATE PROCEDURE",
		"CREATE PROCEDURE p() AS BEGIN SELECT 1;":     "unterminated CREATE PROCEDURE",
		"BEGIN DECLARE EXIT HANDLER FOR a BEGIN END;": "unterminated BEGIN",
	} {
		t.Run(input, func(t *testing.T) {
			stmts, _, err := splitBothRules(t, input, sqlsplit.Databricks())
			require.EqualError(t, err, want)
			require.Empty(t, stmts)
		})
	}
}
