package raww_test

import (
	"bytes"
	"context"
	"errors"
	"image/gif"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/raww"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/fixt"
	"github.com/neilotoole/sq/testh/proj"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/testsrc"
)

func TestRecordWriter_TblActor(t *testing.T) {
	testCases := []struct {
		name    string
		numRecs int
		want    []byte
	}{
		{name: "actor_0", numRecs: 0, want: nil},
		{
			name: "actor_3", numRecs: 3,
			want: []byte("1PENELOPEGUINESS2006-02-15T04:34:33Z2NICKWAHLBERG2006-02-15T04:34:33Z3EDCHASE2006-02-15T04:34:33Z"),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()

			recMeta, recs := testh.RecordsFromTbl(t, sakila.SL3, sakila.TblActor)
			recs = recs[0:tc.numRecs]

			buf := &bytes.Buffer{}
			w := raww.NewRecordWriter(buf, output.NewPrinting())
			require.NoError(t, w.Open(ctx, recMeta))
			require.NoError(t, w.WriteRecords(ctx, recs))
			require.NoError(t, w.Close(ctx))
			require.Equal(t, tc.want, buf.Bytes())
		})
	}
}

func TestRecordWriter_TblBytes(t *testing.T) {
	th := testh.New(t, testh.OptNoLog())
	src := th.Source(testsrc.MiscDB)
	sink, err := th.QuerySQL(src, nil, "SELECT col_bytes FROM tbl_bytes WHERE col_name='gopher.gif'")
	require.NoError(t, err)
	require.Equal(t, 1, len(sink.Recs))

	fBytes := proj.ReadFile(fixt.GopherPath)

	buf := &bytes.Buffer{}
	w := raww.NewRecordWriter(buf, output.NewPrinting())
	require.NoError(t, w.Open(th.Context, sink.RecMeta))
	require.NoError(t, w.WriteRecords(th.Context, sink.Recs))
	require.NoError(t, w.Close(th.Context))

	require.Equal(t, fBytes, buf.Bytes())
	_, err = gif.Decode(bytes.NewReader(buf.Bytes()))
	require.NoError(t, err)
}

// countingFailWriter fails every write with err, counting the writes.
type countingFailWriter struct {
	err    error
	writes int
}

func (w *countingFailWriter) Write([]byte) (int, error) {
	w.writes++
	return 0, w.err
}

// TestRecordWriter_WriteError verifies that the writer returns the first write
// error, instead of writing every remaining value to a closed pipe.
func TestRecordWriter_WriteError(t *testing.T) {
	ctx := context.Background()
	recMeta, recs := testh.RecordsFromTbl(t, sakila.Duck, sakila.TblActor)

	wantErr := errors.New("broken pipe")
	dest := &countingFailWriter{err: wantErr}
	w := raww.NewRecordWriter(dest, output.NewPrinting())
	require.NoError(t, w.Open(ctx, recMeta))
	require.ErrorIs(t, w.WriteRecords(ctx, recs), wantErr)
	require.Equal(t, 1, dest.writes)
}
