package tablew_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
)

func TestStmtExecWriter_ScriptExecuted(t *testing.T) {
	testCases := []struct {
		stmts    int
		affected int64
		verbose  bool
		want     string
	}{
		{46291, 46273, false, "46291 statements executed, 46273 rows affected\n"},
		{1, 1, false, "1 statement executed, 1 row affected\n"},
		{2, 0, false, "2 statements executed, 0 rows affected\n"},
		{3, dialect.RowsAffectedUnsupported, false, "3 statements executed\n"},
		{3, 2, true, "3 statements executed, 2 rows affected in 1.235s\n"},
	}

	for _, tc := range testCases {
		t.Run(tc.want, func(t *testing.T) {
			buf := &bytes.Buffer{}
			pr := output.NewPrinting()
			pr.EnableColor(false)
			pr.Verbose = tc.verbose
			w := tablew.NewStmtExecWriter(buf, pr)
			err := w.ScriptExecuted(t.Context(), &source.Source{Handle: "@s"}, tc.stmts, tc.affected,
				1234567*time.Microsecond)
			require.NoError(t, err)
			require.Equal(t, tc.want, buf.String())
		})
	}
}
