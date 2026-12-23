package output_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/csvw"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/cli/output/xmlw"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/testh"
)

// TestWriters_kindPrecedence checks that writers pick a value's style by the
// column's kind, and for a column of unknown kind, by the value's Go type.
func TestWriters_kindPrecedence(t *testing.T) {
	t.Parallel()

	const themeYAML = `styles:
  string.uuid: { fg: red }
  number.int: { fg: magenta }
`
	newPr := func() *output.Printing {
		pr := output.NewPrinting()
		pr.SetTheme(paletteFor(t, themeYAML))
		pr.ShowHeader = false
		return pr
	}
	const (
		red     = "\x1b[31m"
		magenta = "\x1b[35m"
	)

	meta := testh.NewRecordMeta([]string{"id", "n"}, []kind.Kind{kind.UUID, kind.Unknown})
	recs := []record.Record{{"0b9d0e9e-3d7d-4f5e-9d6b-2f6f1e0a1c2d", int64(7)}}

	testCases := []struct {
		name string
		newW func(*bytes.Buffer, *output.Printing) output.RecordWriter
	}{
		{"csv", func(b *bytes.Buffer, pr *output.Printing) output.RecordWriter {
			return csvw.NewCommaRecordWriter(b, pr)
		}},
		{"xml", func(b *bytes.Buffer, pr *output.Printing) output.RecordWriter {
			return xmlw.NewRecordWriter(b, pr)
		}},
		{"table", func(b *bytes.Buffer, pr *output.Printing) output.RecordWriter {
			return tablew.NewRecordWriter(b, pr)
		}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			buf := &bytes.Buffer{}
			w := tc.newW(buf, newPr())
			ctx := context.Background()
			require.NoError(t, w.Open(ctx, meta))
			require.NoError(t, w.WriteRecords(ctx, recs))
			require.NoError(t, w.Close(ctx))
			got := buf.String()
			require.Contains(t, got, red+"0b9d0e9e", "uuid kind takes string.uuid")
			require.Contains(t, got, magenta+"7", "int in an unknown-kind column takes number.int")
		})
	}
}
