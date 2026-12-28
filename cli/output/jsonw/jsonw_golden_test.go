package jsonw_test

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/fixt"
	"github.com/neilotoole/sq/testh/golden"
)

// goldenPath holds the exact bytes each jsonw writer produces, for every
// combination in the matrix built by goldenCases.
const goldenPath = "testdata/writers_golden.txt"

// TestWritersGolden asserts the exact output bytes of the JSON writers,
// colored and monochrome. The rest of the package's tests either run
// monochrome or assert only that some ANSI escape is present, which cannot
// catch a token changing color, a stray or missing reset, or a control
// character changing spelling. A jsoncolor upgrade did exactly that
// (see #1136) and the suite stayed green.
//
// To regenerate after an intentional change, run with -update and review the
// diff.
func TestWritersGolden(t *testing.T) {
	golden.Check(t, goldenPath, goldenCases(t))
}

// goldenCases renders every writer/color/pretty combination, keyed by case
// name. The record fixture deliberately includes a row of control characters,
// since that is the class of change that slipped through previously.
func goldenCases(t *testing.T) map[string]string {
	t.Helper()
	ctx := context.Background()
	out := map[string]string{}

	colNames, kinds := fixt.ColNamePerKind(false, false, false)
	recMeta := testh.NewRecordMeta(colNames, kinds)

	tm := time.Unix(0, 0).UTC()
	full := record.Record{
		int64(64), 64.64, "10000000000000000.99", true, "hello", tm, tm, tm, []byte("hello"),
	}
	nulls := record.Record{nil, nil, nil, nil, nil, nil, nil, nil, nil}
	ctrl := record.Record{
		int64(64), 64.64, "10000000000000000.99", true,
		"ctrl:\b\f\t\n\r\x01:end", tm, tm, tm, []byte("hello"),
	}
	recs := []record.Record{full, nulls, ctrl}

	writers := []struct {
		name string
		fn   func(w *bytes.Buffer, pr *output.Printing) output.RecordWriter
	}{
		{"std", func(w *bytes.Buffer, pr *output.Printing) output.RecordWriter {
			return jsonw.NewStdRecordWriter(w, pr)
		}},
		{"object", func(w *bytes.Buffer, pr *output.Printing) output.RecordWriter {
			return jsonw.NewObjectRecordWriter(w, pr)
		}},
		{"array", func(w *bytes.Buffer, pr *output.Printing) output.RecordWriter {
			return jsonw.NewArrayRecordWriter(w, pr)
		}},
	}

	for _, wr := range writers {
		for _, color := range []bool{true, false} {
			for _, pretty := range []bool{true, false} {
				buf := &bytes.Buffer{}
				pr := output.NewPrinting()
				pr.EnableColor(color)
				pr.Compact = !pretty

				w := wr.fn(buf, pr)
				require.NoError(t, w.Open(ctx, recMeta))
				require.NoError(t, w.WriteRecords(ctx, recs))
				require.NoError(t, w.Close(ctx))

				key := fmt.Sprintf("record/%s/color=%v/pretty=%v", wr.name, color, pretty)
				out[key] = buf.String()
			}
		}
	}

	// The error writer, non-verbose only. Verbose output embeds absolute
	// source paths and stdlib line numbers from the stack trace, so it cannot
	// be a stable fixture across machines or Go versions.
	for _, color := range []bool{true, false} {
		buf := &bytes.Buffer{}
		pr := output.NewPrinting()
		pr.EnableColor(color)

		err := errz.New("the error message")
		jsonw.NewErrorWriter(lgt.New(t), buf, pr).Error(err, err)
		out[fmt.Sprintf("error/color=%v", color)] = buf.String()
	}

	return out
}
