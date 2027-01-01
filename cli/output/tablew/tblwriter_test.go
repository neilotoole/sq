package tablew_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/libsq/core/errz"
)

func TestTblWriter(t *testing.T) {
	t.Parallel()

	t.Run("copied", func(t *testing.T) {
		t.Parallel()

		rows := int64(2)
		buf := &bytes.Buffer{}
		w := tablew.NewTblWriter(buf, output.NewPrinting())
		err := w.Copied(output.TblCopyResult{
			Target:       "@demo",
			FromTable:    "t",
			ToTable:      "t_copy",
			DataCopied:   true,
			RowsAffected: &rows,
		})
		require.NoError(t, err)
		require.Equal(t, "Copied table: @demo.t --> @demo.t_copy (2 rows copied)\n", buf.String())
	})

	t.Run("copied without data", func(t *testing.T) {
		t.Parallel()

		buf := &bytes.Buffer{}
		w := tablew.NewTblWriter(buf, output.NewPrinting())
		err := w.Copied(output.TblCopyResult{
			Target:     "@demo",
			FromTable:  "t",
			ToTable:    "t_copy",
			DataCopied: false,
		})
		require.NoError(t, err)
		require.Equal(t, "Copied table: @demo.t --> @demo.t_copy\n", buf.String())
	})

	t.Run("copied unsupported count", func(t *testing.T) {
		t.Parallel()

		buf := &bytes.Buffer{}
		w := tablew.NewTblWriter(buf, output.NewPrinting())
		err := w.Copied(output.TblCopyResult{
			Target:     "@demo",
			FromTable:  "t",
			ToTable:    "t_copy",
			DataCopied: true,
		})
		require.NoError(t, err)
		require.Equal(t, "Copied table: @demo.t --> @demo.t_copy (rows copied: unsupported)\n", buf.String())
	})

	t.Run("truncated multiple", func(t *testing.T) {
		t.Parallel()

		one := int64(1)
		seven := int64(7)
		buf := &bytes.Buffer{}
		w := tablew.NewTblWriter(buf, output.NewPrinting())

		// Each result is written at once, before TruncateDone.
		require.NoError(t, w.Truncated(output.TblTruncateResult{Target: "@demo", Table: "t1", RowsAffected: &one}))
		require.Equal(t, "Truncated 1 row from @demo.t1\n", buf.String())
		buf.Reset()
		require.NoError(t, w.Truncated(output.TblTruncateResult{Target: "@demo", Table: "t2", RowsAffected: &seven}))
		require.Equal(t, "Truncated 7 rows from @demo.t2\n", buf.String())
		buf.Reset()
		require.NoError(t, w.Truncated(output.TblTruncateResult{Target: "@demo", Table: "t3"}))
		require.Equal(t, "Truncated @demo.t3\n", buf.String())
		buf.Reset()
		require.NoError(t, w.TruncateDone())
		require.Empty(t, buf.String())
	})

	t.Run("write error", func(t *testing.T) {
		t.Parallel()

		wantErr := errors.New("disk full")
		w := tablew.NewTblWriter(errWriter{wantErr}, output.NewPrinting())
		for _, err := range []error{
			w.Copied(output.TblCopyResult{Target: "@demo", FromTable: "t", ToTable: "t_copy"}),
			w.Truncated(output.TblTruncateResult{Target: "@demo", Table: "t"}),
		} {
			require.ErrorIs(t, err, wantErr)
			require.EqualError(t, err, "write output: disk full")
			require.NotEmpty(t, errz.Stacks(err))
		}
	})
}

// errWriter is an io.Writer that always fails with err.
type errWriter struct{ err error }

func (w errWriter) Write([]byte) (int, error) { return 0, w.err }
