package jsonw_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
)

func TestStmtExecWriter_StmtExecuted(t *testing.T) {
	testCases := []struct {
		name     string
		affected int64
		want     string
	}{
		{"affected", 2, `{"target": "@s", "rows_affected": 2}`},
		{"zero", 0, `{"target": "@s", "rows_affected": 0}`},
		{"unsupported", dialect.RowsAffectedUnsupported, `{"target": "@s", "rows_affected": null}`},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			buf := &bytes.Buffer{}
			pr := output.NewPrinting()
			pr.EnableColor(false)
			w := jsonw.NewStmtExecWriter(buf, pr)
			err := w.StmtExecuted(t.Context(), &source.Source{Handle: "@s"}, tc.affected, time.Second)
			require.NoError(t, err)
			require.JSONEq(t, tc.want, buf.String())
		})
	}
}

func TestStmtExecWriter_ScriptExecuted(t *testing.T) {
	testCases := []struct {
		name     string
		affected int64
		want     string
	}{
		{"affected", 2, `{"target": "@s", "statements": 4, "rows_affected": 2}`},
		{"zero", 0, `{"target": "@s", "statements": 4, "rows_affected": 0}`},
		{"unsupported", dialect.RowsAffectedUnsupported, `{"target": "@s", "statements": 4, "rows_affected": null}`},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			buf := &bytes.Buffer{}
			pr := output.NewPrinting()
			pr.EnableColor(false)
			w := jsonw.NewStmtExecWriter(buf, pr)
			err := w.ScriptExecuted(t.Context(), &source.Source{Handle: "@s"}, 4, tc.affected, time.Second)
			require.NoError(t, err)
			require.JSONEq(t, tc.want, buf.String())
		})
	}
}
