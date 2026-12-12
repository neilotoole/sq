package yamlw_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/yamlw"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/testh"
)

// TestRecordWriter_ZeroTime verifies that a zero time.Time renders as its
// value, not as null. A driver that returns TIME as a time.Time on 0001-01-01,
// such as DuckDB, returns midnight as the zero time.Time. A NULL value arrives
// as nil and must still render as null. See #1825.
func TestRecordWriter_ZeroTime(t *testing.T) {
	const want = `- t: 00:00:00
  d: 0001-01-01
  ts: 0001-01-01T00:00:00Z
  "n": null
`

	ctx := context.Background()
	recMeta := testh.NewRecordMeta(
		[]string{"t", "d", "ts", "n"},
		[]kind.Kind{kind.Time, kind.Date, kind.Datetime, kind.Time},
	)
	recs := []record.Record{{time.Time{}, time.Time{}, time.Time{}, nil}}

	pr := output.NewPrinting()
	pr.EnableColor(false)
	buf := &bytes.Buffer{}
	w := yamlw.NewRecordWriter(buf, pr)
	require.NoError(t, w.Open(ctx, recMeta))
	require.NoError(t, w.WriteRecords(ctx, recs))
	require.NoError(t, w.Close(ctx))
	require.Equal(t, want, buf.String())
}
