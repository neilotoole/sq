package files

import (
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/require"
)

// TestStdinReader_Canceled checks that only the error from closing stdin is
// reported as the cancellation. The result of a read that the cancellation
// didn't interrupt is unchanged.
func TestStdinReader_Canceled(t *testing.T) {
	readErr := errors.New("read failed")
	closedErr := &os.PathError{Op: "read", Path: "stdin", Err: os.ErrClosed}

	testCases := []struct {
		name     string
		canceled bool
		err      error
		want     error
	}{
		{"closed", true, closedErr, context.Canceled},
		{"closed_not_canceled", false, closedErr, os.ErrClosed},
		{"eof", true, io.EOF, io.EOF},
		{"read_error", true, readErr, readErr},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.canceled {
				cancel()
			}
			r := &stdinReader{ctx: ctx, in: iotest.ErrReader(tc.err)}
			_, err := r.Read(make([]byte, 1))
			require.ErrorIs(t, err, tc.want)
		})
	}
}
