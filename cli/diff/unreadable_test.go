package diff_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/testh"
)

// TestDiff_UnreadableVTab verifies that the default and schema diffs compare
// sources that have virtual tables that can't be opened, and that a data diff,
// which must read those tables, fails.
// See: https://github.com/neilotoole/sq/issues/1693
func TestDiff_UnreadableVTab(t *testing.T) {
	th := testh.New(t)
	src1 := th.Add(testh.UnreadableVTabSource(t, "@vtab1"))
	src2 := th.Add(testh.UnreadableVTabSource(t, "@vtab2"))

	run := func(args ...string) (*testrun.TestRun, error) {
		tr := testrun.New(th.Context, t, nil).Hush().Add(*src1, *src2)
		return tr, tr.Exec(append([]string{"diff"}, args...)...)
	}

	for _, args := range [][]string{
		{src1.Handle, src1.Handle},
		{"--schema", src1.Handle, src2.Handle},
		{"--schema", "--counts", src1.Handle, src2.Handle},
	} {
		tr, err := run(args...)
		require.NoError(t, err, args)
		require.Empty(t, tr.Out.String(), args)
	}

	_, err := run("--data", src1.Handle, src2.Handle)
	require.Error(t, err)
	require.Equal(t, 2, errz.ExitCode(err))
	// A source diff reads tables concurrently, so either unreadable table can
	// fail first. Check the message on a diff of one table.
	_, err = run("--data", src1.Handle+".no_module", src2.Handle+".no_module")
	require.Equal(t, 2, errz.ExitCode(err))
	require.ErrorContains(t, err, testh.VTabNoModuleErr)

	// A change to a readable table is still reported.
	th.ExecSQL(src2, "ALTER TABLE plain ADD COLUMN extra TEXT")
	for _, args := range [][]string{
		{src1.Handle, src2.Handle},
		{"--schema", src1.Handle, src2.Handle},
	} {
		tr, err := run(args...)
		require.Equal(t, 1, errz.ExitCode(err), args)
		require.Contains(t, tr.Out.String(), "extra", args)
		require.NotContains(t, tr.Out.String(), "no_module", args)
	}

	// Unreadable tables that are declared differently aren't equal.
	tr, err := run("--schema", src1.Handle+".no_module", src1.Handle+".no_tokenizer")
	require.Equal(t, 1, errz.ExitCode(err))
	require.Contains(t, tr.Out.String(), "-definition: "+testh.VTabNoModuleDDL)
	require.Contains(t, tr.Out.String(), "+definition: "+testh.VTabNoTokenizerDDL)
}
