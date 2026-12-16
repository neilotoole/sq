package cli

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
	excelize "github.com/xuri/excelize/v2"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/output/xlsxw"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/testh/tu"
)

// TestRecordWriters_KindUUID verifies that every record writer handles
// a kind.UUID field, in both monochrome and color printing.
func TestRecordWriters_KindUUID(t *testing.T) {
	const uuid = "01234567-89ab-cdef-0123-456789abcdef"

	for _, f := range format.All() {
		newFn := getRecordWriterFunc(f, options.Options{})
		if newFn == nil {
			continue
		}

		for _, colorOn := range []bool{false, true} {
			t.Run(tu.Name(f, colorOn), func(t *testing.T) {
				ctx := t.Context()
				pr := output.NewPrinting()
				pr.EnableColor(colorOn)

				meta := record.Meta{record.NewFieldMeta(&record.ColumnTypeData{
					Name:     "id",
					Kind:     kind.UUID,
					ScanType: sqlz.RTypeString,
				}, "")}

				buf := &bytes.Buffer{}
				w := newFn(buf, pr)
				require.NoError(t, w.Open(ctx, meta))
				require.NoError(t, w.WriteRecords(ctx, []record.Record{{uuid}}))
				require.NoError(t, w.Flush(ctx))
				require.NoError(t, w.Close(ctx))

				if f == format.XLSX {
					xf, err := excelize.OpenReader(bytes.NewReader(buf.Bytes()))
					require.NoError(t, err)
					defer func() { _ = xf.Close() }()
					got, err := xf.GetCellValue(xlsxw.SheetName, "A2")
					require.NoError(t, err)
					require.Equal(t, uuid, got)
					return
				}

				require.Contains(t, buf.String(), uuid)
			})
		}
	}
}
