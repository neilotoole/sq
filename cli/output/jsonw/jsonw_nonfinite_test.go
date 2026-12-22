package jsonw_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/testh"
)

// TestRecordWriter_NonFiniteFloat checks that NaN and ±Inf are written as
// null by --json, --jsonl and --jsona, with and without color, so that every
// result parses with a strict JSON parser. Finite floats and the literal
// strings "NaN" and "Infinity" are unchanged.
func TestRecordWriter_NonFiniteFloat(t *testing.T) {
	cols := []string{"nan", "pos", "neg", "finite", "s_nan", "s_inf"}
	kinds := []kind.Kind{kind.Float, kind.Float, kind.Float, kind.Float, kind.Text, kind.Text}
	recs := []record.Record{{math.NaN(), math.Inf(1), math.Inf(-1), 1.5, "NaN", "Infinity"}}
	want := []any{nil, nil, nil, 1.5, "NaN", "Infinity"}

	writers := []struct {
		name    string
		factory func(io.Writer, *output.Printing) output.RecordWriter
		lines   bool // each record on its own line, as a JSON value
	}{
		{name: "json", factory: jsonw.NewStdRecordWriter},
		{name: "jsonl", factory: jsonw.NewObjectRecordWriter, lines: true},
		{name: "jsona", factory: jsonw.NewArrayRecordWriter, lines: true},
	}

	for _, wr := range writers {
		for _, color := range []bool{false, true} {
			name := wr.name + "_mono"
			if color {
				name = wr.name + "_color"
			}
			t.Run(name, func(t *testing.T) {
				ctx := context.Background()
				recMeta := testh.NewRecordMeta(cols, kinds)

				buf := &bytes.Buffer{}
				pr := output.NewPrinting()
				pr.EnableColor(color)

				w := wr.factory(buf, pr)
				require.NoError(t, w.Open(ctx, recMeta))
				require.NoError(t, w.WriteRecords(ctx, recs))
				require.NoError(t, w.Close(ctx))

				out := buf.Bytes()
				if color {
					out = colorz.Strip(out)
				}

				var docs [][]byte
				if wr.lines {
					sc := bufio.NewScanner(bytes.NewReader(out))
					for sc.Scan() {
						docs = append(docs, append([]byte(nil), sc.Bytes()...))
					}
					require.NoError(t, sc.Err())
				} else {
					docs = [][]byte{out}
				}
				require.Len(t, docs, 1)

				for _, doc := range docs {
					require.True(t, json.Valid(doc), "invalid JSON: %s", doc)

					var got []any
					switch wr.name {
					case "json":
						var objs []map[string]any
						require.NoError(t, json.Unmarshal(doc, &objs))
						require.Len(t, objs, 1)
						for _, c := range cols {
							got = append(got, objs[0][c])
						}
					case "jsonl":
						var obj map[string]any
						require.NoError(t, json.Unmarshal(doc, &obj))
						for _, c := range cols {
							got = append(got, obj[c])
						}
					default:
						require.NoError(t, json.Unmarshal(doc, &got))
					}
					require.Equal(t, want, got)
				}
			})
		}
	}
}
