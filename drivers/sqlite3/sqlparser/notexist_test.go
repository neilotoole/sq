package sqlparser_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser"
)

func TestNoSuchTableName(t *testing.T) {
	testCases := []struct {
		msg      string
		wantName string
		wantOK   bool
	}{
		{msg: "no such table: nope_tbl", wantName: "nope_tbl", wantOK: true},
		{msg: "no such table: main.gone_tbl", wantName: "", wantOK: true},
		{msg: "no such table: a.b", wantName: "", wantOK: true},
		{msg: "no such table: my table", wantName: "my table", wantOK: true},
		{msg: "there were 1 statement errors: no such table: t", wantName: "t", wantOK: true},
		{msg: "no such table: t\nsecond line", wantName: "t", wantOK: true},
		{msg: "no such table: ", wantName: "", wantOK: true},
		{msg: "no such column: x", wantName: "", wantOK: false},
		{msg: "", wantName: "", wantOK: false},
	}

	for _, tc := range testCases {
		t.Run(tc.msg, func(t *testing.T) {
			gotName, gotOK := sqlparser.NoSuchTableName(tc.msg)
			require.Equal(t, tc.wantOK, gotOK)
			require.Equal(t, tc.wantName, gotName)
		})
	}
}
