package jsonw_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/jsonw"
)

func TestTblWriter(t *testing.T) {
	t.Parallel()

	rows := func(n int64) *int64 { return &n }

	// The tests compare the exact text, to check the order of the fields too.
	testCases := []struct {
		name  string
		write func(w output.TblWriter) error
		want  string
	}{
		{
			name: "copied",
			write: func(w output.TblWriter) error {
				return w.Copied(output.TblCopyResult{
					Target: "@demo", FromTable: "t", ToTable: "t_copy", DataCopied: true, RowsAffected: rows(2),
				})
			},
			want: `{
  "target": "@demo",
  "from_table": "t",
  "to_table": "t_copy",
  "data_copied": true,
  "rows_affected": 2
}
`,
		},
		{
			name: "copied without data",
			write: func(w output.TblWriter) error {
				return w.Copied(output.TblCopyResult{Target: "@demo", FromTable: "t", ToTable: "t_copy"})
			},
			want: `{
  "target": "@demo",
  "from_table": "t",
  "to_table": "t_copy",
  "data_copied": false,
  "rows_affected": null
}
`,
		},
		{
			name: "copied unsupported count",
			write: func(w output.TblWriter) error {
				return w.Copied(output.TblCopyResult{
					Target: "@demo", FromTable: "t", ToTable: "t_copy", DataCopied: true,
				})
			},
			want: `{
  "target": "@demo",
  "from_table": "t",
  "to_table": "t_copy",
  "data_copied": true,
  "rows_affected": null
}
`,
		},
		{
			name: "truncated multiple is one document",
			write: func(w output.TblWriter) error {
				if err := w.Truncated(output.TblTruncateResult{
					Target: "@demo", Table: "t1", RowsAffected: rows(1),
				}); err != nil {
					return err
				}
				if err := w.Truncated(output.TblTruncateResult{Target: "@demo", Table: "t2"}); err != nil {
					return err
				}
				return w.TruncateDone()
			},
			want: `[
  {
    "target": "@demo",
    "table": "t1",
    "rows_affected": 1
  },
  {
    "target": "@demo",
    "table": "t2",
    "rows_affected": null
  }
]
`,
		},
		{
			name:  "truncated none",
			write: func(w output.TblWriter) error { return w.TruncateDone() },
			want:  "",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			buf := &bytes.Buffer{}
			pr := output.NewPrinting()
			pr.EnableColor(false)
			require.NoError(t, tc.write(jsonw.NewTblWriter(buf, pr)))
			require.Equal(t, tc.want, buf.String())
		})
	}
}
