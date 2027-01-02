package mysql

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
)

func TestIsPartial(t *testing.T) {
	for input, want := range map[string]bool{
		"CREATE PROCEDURE p() BEGIN SELECT 1; SELECT 2; END":                                     true,
		"create definer=`event`@`%` procedure if not exists p() begin select 1; end":             true,
		"CREATE FUNCTION f() RETURNS INT BEGIN DECLARE a INT; RETURN 1; END":                     true,
		"CREATE PROCEDURE p() BEGIN SET @a = CASE WHEN 1 THEN 2 END; SELECT 1; END":              true,
		"CREATE PROCEDURE p() IF (1) THEN SELECT 1; END IF":                                      true,
		"CREATE PROCEDURE p() CASE 1 WHEN 1 THEN SELECT 1; END CASE":                             true,
		"CREATE PROCEDURE p() a: LOOP SELECT 1; LEAVE a; END LOOP":                               true,
		"CREATE PROCEDURE p() WHILE (0) DO SELECT 1; END WHILE":                                  true,
		"CREATE PROCEDURE p() REPEAT SELECT 1; UNTIL 1 END REPEAT":                               true,
		"CREATE TRIGGER r AFTER INSERT ON t FOR EACH ROW BEGIN SET @a = 1; END":                  true,
		"/*!50003 CREATE*/ /*!50003 TRIGGER r AFTER INSERT ON t FOR EACH ROW BEGIN SET @a=1; */": true,
		"CREATE EVENT e ON SCHEDULE EVERY 1 DAY DO BEGIN DELETE FROM t; END":                     true,
		"ALTER EVENT e DO BEGIN DELETE FROM t; END":                                              true,
		"BEGIN NOT ATOMIC SELECT 1; SELECT 2; END":                                               true,
		"FOR i IN 1..2 DO SELECT i; END FOR":                                                     true,

		// These are names, and not keywords.
		"BEGIN NOT ATOMIC SET @end = 1; SELECT @end; END":             true,
		"BEGIN NOT ATOMIC SELECT t.end FROM t; END":                   true,
		"CREATE PROCEDURE p() SELECT @begin, t.case FROM t; CALL p()": false,

		"CREATE DEFINER=CURRENT_USER() PROCEDURE p() BEGIN SELECT 1; END":                 true,
		"CREATE DEFINER = user@localhost FUNCTION f() RETURNS INT BEGIN RETURN 1; END":    true,
		"CREATE DEFINER=a@b TRIGGER r AFTER INSERT ON t FOR EACH ROW BEGIN SELECT 1; END": true,
		"SET STATEMENT max_statement_time=1 FOR BEGIN NOT ATOMIC SELECT 1; END":           true,

		"CREATE DEFINER=CURRENT_USER() VIEW v AS SELECT 1 AS event; SELECT 2": false,
		"CREATE DEFINER=CURRENT_USER() PROCEDURE p() SELECT 1; CALL p()":      false,
		"SET STATEMENT max_statement_time=1 FOR SELECT 1; SELECT 2":           false,
		"/*!40101 */":                             false,
		"SET @a = 1; SELECT 2":                    false,
		"BEGIN; SELECT 1":                         false,
		"BEGIN WORK; SELECT 1":                    false,
		"SELECT 1; SELECT 2":                      false,
		"SELECT begin FROM t; SELECT 2":           false,
		"CREATE TABLE event(begin INT); SELECT 1": false,
		"CREATE PROCEDURE p() SELECT 1; CALL p()": false,
		"CREATE FUNCTION f() RETURNS INT RETURN IF(1, 2, 3); SELECT f()":                        false,
		"CREATE FUNCTION f() RETURNS INT RETURN CASE WHEN 1 THEN 2 END; SELECT f()":             false,
		"CREATE TRIGGER r BEFORE INSERT ON t FOR EACH ROW SET NEW.a = REPEAT('x', 2); SELECT 1": false,
		"CREATE EVENT e ON SCHEDULE EVERY 1 DAY DO DELETE FROM t; SELECT 1":                     false,
		"DROP PROCEDURE p; SELECT 1":                                false,
		"DELIMITER //\nCREATE PROCEDURE p() BEGIN SELECT 1; END//":  false,
		"DELIMITER //\nCREATE PROCEDURE p() BEGIN SELECT 1; END;//": false,
		"CREATE PROCEDURE p() BEGIN END":                            false,
	} {
		t.Run(input, func(t *testing.T) {
			stmt, err := sqlsplit.New(strings.NewReader(input), sqlsplit.MySQL()).Next()
			require.NoError(t, err)
			require.Equal(t, want, isPartial(stmt), stmt.Text)
		})
	}
}
