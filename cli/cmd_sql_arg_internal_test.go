package cli

import (
	"io"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
	"github.com/neilotoole/sq/libsq/driver"
)

// scripts is a SQL driver that can run scripts.
type scripts struct {
	driver.SQLDriver
	support driver.ScriptSupport
}

// ScriptSupport implements driver.Scripter.
func (s scripts) ScriptSupport() driver.ScriptSupport { return s.support }

func TestSplitSQLArg(t *testing.T) {
	isPartial := func(stmt sqlsplit.Stmt) bool { return stmt.Text == "PARTIAL;" }
	for _, tc := range []struct {
		name  string
		rules *sqlsplit.Rules
		input string
		want  sqlArg // Without its stmt.
		text  string // That of stmt.
	}{
		{"one", sqlsplit.Postgres(), "SELECT 1;", sqlArg{}, "SELECT 1;"},
		{"several", sqlsplit.Postgres(), "SELECT 1; SELECT 2", sqlArg{several: true}, "SELECT 1;"},
		{"second_bad", sqlsplit.Postgres(), "SELECT 1; SELECT '", sqlArg{several: true}, "SELECT 1;"},
		{"none", sqlsplit.Postgres(), " -- a", sqlArg{unsplit: true}, ""},
		// With the SQL mode NO_BACKSLASH_ESCAPES, this is valid.
		{"backslash", sqlsplit.MySQL(), `SELECT 'a\'`, sqlArg{unsplit: true}, ""},
		{"partial", sqlsplit.MySQL(), "PARTIAL; END", sqlArg{unsplit: true}, ""},
		{"copy", sqlsplit.Postgres(), "COPY t FROM STDIN;\n1\n2\n\\.\n", sqlArg{}, "COPY t FROM STDIN;"},
		{
			"copy_several", sqlsplit.Postgres(), "COPY t FROM STDIN;\n1\n\\.\nSELECT 1",
			sqlArg{several: true},
			"COPY t FROM STDIN;",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := splitSQLArg(scripts{support: driver.ScriptSupport{Rules: tc.rules, IsPartial: isPartial}}, tc.input)
			require.NoError(t, err)
			require.Equal(t, tc.text, got.stmt.Text)
			require.Equal(t, tc.want.several, got.several)
			require.Equal(t, tc.want.unsplit, got.unsplit)
			if tc.name == "copy" {
				data, err := io.ReadAll(got.stmt.CopyData)
				require.NoError(t, err)
				require.Equal(t, "1\n2\n", string(data))
			}
		})
	}

	_, err := splitSQLArg(scripts{support: driver.ScriptSupport{Rules: sqlsplit.ClickHouse()}}, "INSERT INTO t VALUES")
	require.ErrorIs(t, err, sqlsplit.ErrInsertNoData)

	got, err := splitSQLArg(noScripts{}, "SELECT 1; SELECT 2")
	require.NoError(t, err)
	require.True(t, got.unsplit)
}
