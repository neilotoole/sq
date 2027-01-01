package tablew_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/tablew"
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
		err := w.Truncated([]output.TblTruncateResult{
			{Target: "@demo", Table: "t1", RowsAffected: &one},
			{Target: "@demo", Table: "t2", RowsAffected: &seven},
			{Target: "@demo", Table: "t3"},
		})
		require.NoError(t, err)
		require.Equal(t,
			"Truncated 1 row from @demo.t1\n"+
				"Truncated 7 rows from @demo.t2\n"+
				"Truncated @demo.t3\n",
			buf.String())
	})
}
