package oracle

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestQueryMayWrite(t *testing.T) {
	d := &driveri{}
	for query, want := range map[string]bool{
		"":                           false,
		"SELECT 1 FROM dual":         false,
		"(SELECT 1 FROM dual)":       false,
		"select a FROM t FOR UPDATE": false,
		"/* DELETE */ WITH x AS (SELECT 1 AS a FROM dual) SELECT a FROM x":                            false,
		"WITH FUNCTION f(a INT) RETURN INT IS BEGIN RETURN a; END; SELECT f(1) FROM dual":             false,
		"WITH FUNCTION f RETURN INT IS BEGIN DELETE FROM t; RETURN 1; END; SELECT f() AS a FROM dual": false,

		"BEGIN p; END;":                   true,
		"DECLARE a INT; BEGIN p(a); END;": true,
		"<<a>> BEGIN p; END;":             true,
		"INSERT INTO t VALUES (1)":        true,
	} {
		require.Equal(t, want, d.QueryMayWrite(query, true), query)
		require.False(t, d.QueryMayWrite(query, false), query)
	}
}
