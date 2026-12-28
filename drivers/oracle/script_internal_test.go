package oracle

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
)

func TestScript_Classify(t *testing.T) {
	query, changes := driver.StmtClass{Query: true}, driver.StmtClass{ChangesRows: true}
	for text, want := range map[string]driver.StmtClass{
		"select 1 FROM dual":                               query,
		"(SELECT 1 FROM dual)":                             query,
		"WITH q AS (SELECT 1 FROM dual) SELECT * FROM q":   query,
		"with\nq AS (SELECT 1 FROM dual) SELECT * FROM q":  query,
		"BEGIN NULL; END;":                                 query,
		"declare a NUMBER; BEGIN NULL; END;":               query,
		"<<a>> BEGIN NULL; END;":                           query,
		"INSERT INTO t SELECT 1 FROM dual":                 changes,
		"INSERT INTO t VALUES (1) RETURNING a INTO b":      changes,
		"merge INTO t USING u ON (t.a = u.a) WHEN MATCHED": changes,
		"UPDATE t SET a = 1":                               changes,
		"DELETE FROM t":                                    changes,
		"TRUNCATE TABLE t":                                 {},
		"CREATE TABLE t AS SELECT 1 AS a FROM dual":        {},
		"CALL p()":                            {},
		"EXPLAIN PLAN FOR SELECT 1 FROM dual": {},
		"COMMIT":                              {},
		"WITH FUNCTION f RETURN INT IS BEGIN DELETE t; END; ": query,
	} {
		got, err := (&script{}).classify(split(t, text+"\n/\n")[0])
		require.NoError(t, err)
		require.Equal(t, want, got, text)
	}
}

func TestScript_Compiled(t *testing.T) {
	obj := func(schema, typ, name string) plsqlObject { return plsqlObject{schema: schema, typ: typ, name: name} }
	for text, want := range map[string][]plsqlObject{
		"CREATE PROCEDURE p AS": {obj("", "PROCEDURE", "P")},
		"create or replace editionable function \"a.b\".\"F f\" AS;": {obj("a.b", "FUNCTION", "F f")},
		"CREATE NONEDITIONABLE PACKAGE hr . p$1# AS":                 {obj("HR", "PACKAGE", "P$1#")},
		"CREATE /* a */ PACKAGE BODY hr.p AS":                        {obj("HR", "PACKAGE BODY", "P")},
		"CREATE TYPE IF NOT EXISTS t AS OBJECT (a INT)":              {obj("", "TYPE", "T")},
		"CREATE TYPE BODY t AS":                                      {obj("", "TYPE BODY", "T")},
		"CREATE TRIGGER tr BEFORE INSERT ON t":                       {obj("", "TRIGGER", "TR")},
		"ALTER PROCEDURE hr.p COMPILE":                               {obj("HR", "PROCEDURE", "P")},
		"ALTER PACKAGE IF EXISTS p COMPILE BODY":                     {obj("", "PACKAGE BODY", "P")},
		"ALTER TYPE t COMPILE DEBUG BODY":                            {obj("", "TYPE BODY", "T")},
		"ALTER PACKAGE p COMPILE":                                    {obj("", "PACKAGE", "P"), obj("", "PACKAGE BODY", "P")},
		"ALTER PACKAGE p COMPILE SPECIFICATION":                      {obj("", "PACKAGE", "P")},
		"ALTER TYPE t COMPILE DEBUG specification REUSE SETTINGS":    {obj("", "TYPE", "T")},

		"ALTER SESSION SET CURRENT_SCHEMA = hr;\nCREATE PROCEDURE p AS": {obj("HR", "PROCEDURE", "P")},
		"ALTER SESSION SET nls_language = 'a' current_schema=\"Hr\";\nCREATE PROCEDURE b.p AS;\n/\n" +
			"CREATE PROCEDURE p AS": {obj("B", "PROCEDURE", "P"), obj("Hr", "PROCEDURE", "P")},

		"ALTER TRIGGER tr DISABLE":               nil,
		"ALTER TABLE t ADD (a INT)":              nil,
		"ALTER SESSION SET nls_language = 'a'":   nil,
		"CREATE FORCE VIEW v AS SELECT 1 FROM t": nil,
		"CREATE TABLE procedure (a INT)":         nil,
		"CREATE":                                 nil,
		"CREATE PROCEDURE":                       {obj("", "PROCEDURE", "")},
		"CREATE JAVA SOURCE NAMED a AS // it's":  nil,
		"CREATE FUNCTION f RETURN VARCHAR2 AS MLE LANGUAGE JAVASCRIPT {{ // it's\n}}": {obj("", "FUNCTION", "F")},
	} {
		s := &script{}
		for _, stmt := range split(t, text) {
			_, err := s.classify(stmt)
			require.NoError(t, err)
		}
		require.Equal(t, want, s.compiled, text)
	}
}

func TestScript_StartSchemaArgs(t *testing.T) {
	for _, tc := range []struct {
		startSchema, schema   string
		wantName, wantUserenv string
	}{
		{"", "", "", "CURRENT_SCHEMA"},
		{"HR", "", "", "CURRENT_SCHEMA"},
		{"", "OE", "", "SESSION_USER"},
		{"HR", "OE", "HR", "SESSION_USER"},
	} {
		name, userenv := (&script{startSchema: tc.startSchema, schema: tc.schema}).startSchemaArgs()
		require.Equal(t, tc.wantName, name)
		require.Equal(t, tc.wantUserenv, userenv)
	}
}

func split(t *testing.T, text string) (stmts []sqlsplit.Stmt) {
	t.Helper()
	sp := sqlsplit.New(strings.NewReader(text), sqlsplit.Oracle())
	for {
		stmt, err := sp.Next()
		if errors.Is(err, io.EOF) {
			return stmts
		}
		require.NoError(t, err)
		stmts = append(stmts, stmt)
	}
}
