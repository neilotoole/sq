package libsq_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/progress"
)

// TestExecScript_Progress verifies that the progress bar shows how much of the
// script has run, or the number of statements if its size isn't known.
func TestExecScript_Progress(t *testing.T) {
	// Each statement is 10 bytes.
	const script = "SELECT 01;SELECT 02;SELECT 03;SELECT 04;"

	testCases := []struct {
		name string
		size int64
		want []string // What the bar shows before each statement.
	}{
		{"size", int64(len(script)), []string{"0.0 b / 40.0 b", "25.0%", "50.0%", "75.0%"}},
		{"no_size", 0, []string{"0 stmts", "1 stmt", "2 stmts", "3 stmts"}},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			st := newScriptTest(t)
			out := &syncBuffer{}
			prog := progress.New(st.th.Context, out, progress.DefaultMaxBars, time.Millisecond, nil)
			defer prog.Stop()

			opts := st.opts()
			opts.Size = tc.size
			var n int
			opts.CheckStmt = func(string) error {
				want := tc.want[n]
				n++
				require.Eventually(t, func() bool { return strings.Contains(out.String(), want) },
					10*time.Second, 10*time.Millisecond, "%q", want)
				return nil
			}
			res, err := libsq.ExecScript(progress.NewContext(st.th.Context, prog), st.grip,
				strings.NewReader(script), opts)
			require.NoError(t, err)
			require.Equal(t, 4, res.Stmts)
			require.Equal(t, 4, n)
			if tc.size == 0 {
				require.NotContains(t, out.String(), "%")
			}
		})
	}
}
