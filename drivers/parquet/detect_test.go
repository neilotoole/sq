package parquet_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/parquet"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

func newRdrFnFromBytes(b []byte) files.NewReaderFunc {
	return func(_ context.Context) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(b)), nil
	}
}

func TestDetectParquet(t *testing.T) {
	const par1 = "PAR1"
	body := bytes.Repeat([]byte{0xAB}, 64)

	testCases := []struct {
		name      string
		payload   []byte
		wantTyp   drivertype.Type
		wantScore float32
	}{
		{
			name:      "head_and_tail",
			payload:   append(append([]byte(par1), body...), []byte(par1)...),
			wantTyp:   drivertype.Parquet,
			wantScore: 1.0,
		},
		{
			name:      "head_only_truncated",
			payload:   append([]byte(par1), body...),
			wantTyp:   drivertype.Parquet,
			wantScore: 0.7,
		},
		{
			name:      "not_parquet_csv_like",
			payload:   []byte("a,b,c\n1,2,3\n"),
			wantTyp:   drivertype.None,
			wantScore: 0,
		},
		{
			name:      "empty",
			payload:   []byte{},
			wantTyp:   drivertype.None,
			wantScore: 0,
		},
		{
			name:      "shorter_than_four_bytes",
			payload:   []byte("PA"),
			wantTyp:   drivertype.None,
			wantScore: 0,
		},
		{
			name:      "xlsx_zip_prefix",
			payload:   append([]byte{'P', 'K', 0x03, 0x04}, body...),
			wantTyp:   drivertype.None,
			wantScore: 0,
		},
		{
			// A 4-byte "PAR1" payload satisfies both head and tail checks: seeking
			// to -4 from end lands at byte 0, reading back the same four bytes.
			name:      "exactly_four_bytes_par1",
			payload:   []byte("PAR1"),
			wantTyp:   drivertype.Parquet,
			wantScore: 1.0,
		},
		{
			// Non-seekable reader carrying a payload larger than the
			// readLastFour drain cap: detector returns head-only (0.7) rather
			// than draining the full body to confirm the tail. This is the
			// hot path for huge remote Parquet over a streaming HTTP body.
			name:      "head_only_when_payload_exceeds_drain_cap",
			payload:   append(append([]byte("PAR1"), bytes.Repeat([]byte{0xAB}, 1<<20+1024)...), []byte("PAR1")...),
			wantTyp:   drivertype.Parquet,
			wantScore: 0.7,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, score, err := parquet.DetectParquet(context.Background(), newRdrFnFromBytes(tc.payload))
			require.NoError(t, err)
			require.Equal(t, tc.wantTyp, got)
			require.Equal(t, tc.wantScore, score)
		})
	}
}

// errAfterReader returns its data, then a non-EOF error.
type errAfterReader struct {
	err  error
	data []byte
	pos  int
}

func (r *errAfterReader) Read(p []byte) (int, error) {
	if r.pos < len(r.data) {
		n := copy(p, r.data[r.pos:])
		r.pos += n
		return n, nil
	}
	return 0, r.err
}

// TestDetectParquet_TailReadErrorPropagates verifies that a genuine I/O
// error during the tail read is propagated, per the files.TypeDetectFunc
// contract ("an error is returned only if an IO problem occurred"), rather
// than being silently downgraded to a head-only 0.7 score. A transient
// network error during detection must be distinguishable from a truncated
// file.
func TestDetectParquet_TailReadErrorPropagates(t *testing.T) {
	wantErr := errors.New("synthetic read failure")
	calls := 0
	newRdrFn := func(_ context.Context) (io.ReadCloser, error) {
		calls++
		if calls == 1 {
			// First reader: the head check, which must succeed.
			return io.NopCloser(bytes.NewReader([]byte("PAR1xxxx"))), nil
		}
		// Second reader: the tail check, which errors mid-drain.
		return io.NopCloser(&errAfterReader{data: []byte("PAR1xx"), err: wantErr}), nil
	}

	typ, score, err := parquet.DetectParquet(context.Background(), newRdrFn)
	require.Error(t, err)
	require.ErrorIs(t, err, wantErr)
	require.Equal(t, drivertype.None, typ)
	require.Zero(t, score)
}

// seekErrReader is a seekable io.ReadCloser whose seeks succeed, whose first
// read fails with err, and whose later reads return io.EOF. It's returned as
// is, not via io.NopCloser, which would hide Seek. Failing only once means
// that code which drops the error and reads on sees an empty stream, rather
// than hitting err again.
type seekErrReader struct {
	err    error
	seeked bool
	failed bool
}

func (r *seekErrReader) Read([]byte) (int, error) {
	if r.failed {
		return 0, io.EOF
	}
	r.failed = true
	return 0, r.err
}

func (r *seekErrReader) Seek(int64, int) (int64, error) {
	r.seeked = true
	return 0, nil
}

func (r *seekErrReader) Close() error { return nil }

// TestDetectParquet_SeekableTailReadErrorPropagates is like
// TestDetectParquet_TailReadErrorPropagates, but for a seekable reader: an
// I/O error reading the footer after a successful seek must be returned, not
// downgraded to a head-only score.
func TestDetectParquet_SeekableTailReadErrorPropagates(t *testing.T) {
	wantErr := errors.New("synthetic read failure")
	tailRdr := &seekErrReader{err: wantErr}
	calls := 0
	newRdrFn := func(_ context.Context) (io.ReadCloser, error) {
		calls++
		if calls == 1 {
			return io.NopCloser(bytes.NewReader([]byte("PAR1xxxx"))), nil
		}
		return tailRdr, nil
	}

	typ, score, err := parquet.DetectParquet(context.Background(), newRdrFn)
	require.True(t, tailRdr.seeked, "the seek path should be taken")
	require.ErrorIs(t, err, wantErr)
	require.Equal(t, drivertype.None, typ)
	require.Zero(t, score)
}
