package cli

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestConfigKeyringMigrate_RequiresConfigLock guards that migrate is marked to
// take the config lock, since it mutates sq.yml. Dropping the marker would
// silently make migrate non-atomic against a concurrent sq process.
func TestConfigKeyringMigrate_RequiresConfigLock(t *testing.T) {
	require.True(t, cmdRequiresConfigLock(newConfigKeyringMigrateCmd()))
}

// TestPromptYesNo covers the strict y/n prompt: only y/yes and n/no (plus the
// empty-line [y/N] default) are accepted; any other input is an error, as is
// EOF with no answer. The prompt does not retry.
func TestPromptYesNo(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    bool
		wantErr bool
	}{
		{name: "y", input: "y\n", want: true},
		{name: "yes", input: "yes\n", want: true},
		{name: "uppercase Y", input: "Y\n", want: true},
		{name: "uppercase YES", input: "YES\n", want: true},
		{name: "whitespace trimmed", input: "  yes  \n", want: true},
		{name: "y no newline (data+EOF)", input: "y", want: true},
		{name: "n", input: "n\n", want: false},
		{name: "no", input: "no\n", want: false},
		{name: "empty line is the [y/N] default no", input: "\n", want: false},
		{name: "unrecognized word errors", input: "what?\n", wantErr: true},
		{name: "partial 'ye' errors", input: "ye\n", wantErr: true},
		{name: "yep errors", input: "yep\n", wantErr: true},
		{name: "numeric errors", input: "1\n", wantErr: true},
		{name: "empty input (EOF) errors", input: "", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			got, err := promptYesNo(t.Context(), strings.NewReader(tc.input), &out, "Proceed?")
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// TestPromptYesNo_DoesNotRetry verifies the prompt is issued exactly once: an
// unrecognized answer errors immediately rather than re-prompting.
func TestPromptYesNo_DoesNotRetry(t *testing.T) {
	var out bytes.Buffer
	// A valid "y" follows the garbage, but it must never be read.
	_, err := promptYesNo(t.Context(), strings.NewReader("maybe\ny\n"), &out, "Proceed?")
	require.Error(t, err)
	require.Equal(t, 1, strings.Count(out.String(), "Proceed?"), "prompt must be issued once")
}

// TestPromptYesNo_Canceled verifies that a cancellation ends the prompt, and
// its line, while it waits for an answer.
func TestPromptYesNo_Canceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	pr, w := io.Pipe() // Never written to.
	// Cancel only once the prompt is waiting for the answer.
	in := readerFunc(func(p []byte) (int, error) {
		cancel()
		return pr.Read(p)
	})
	timer := time.AfterFunc(5*time.Second, func() { _ = w.Close() })
	var out bytes.Buffer
	ok, err := promptYesNo(ctx, in, &out, "Proceed?")
	require.True(t, timer.Stop(), "prompt waited for EOF")
	require.NoError(t, w.Close())
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, ok)
	require.Equal(t, "Proceed? [y/N] \n", out.String())

	// The context is already canceled this time, so there's no prompt.
	out.Reset()
	ok, err = promptYesNo(ctx, strings.NewReader("y\n"), &out, "Proceed?")
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, ok)
	require.Empty(t, out.String())
}

// readerFunc is a function that implements io.Reader.
type readerFunc func(p []byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// TestAwaitInput_Canceled verifies that awaitInput doesn't read if its context
// is already canceled, and never returns input that arrives with, or after,
// the cancellation.
func TestAwaitInput_Canceled(t *testing.T) {
	t.Run("before", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		var called atomic.Bool
		_, err := awaitInput(ctx, func() (string, error) {
			called.Store(true)
			return "y", nil
		})
		require.ErrorIs(t, err, context.Canceled)
		time.Sleep(10 * time.Millisecond)
		require.False(t, called.Load())
	})

	t.Run("with_input", func(t *testing.T) {
		ctx := &lateDoneCtx{Context: t.Context()}
		got, err := awaitInput(ctx, func() (string, error) {
			ctx.canceled.Store(true)
			return "y", nil
		})
		require.ErrorIs(t, err, context.Canceled)
		require.Empty(t, got)
	})
}

// lateDoneCtx is a context whose Done channel doesn't close when it's canceled.
// Thus awaitInput always sees the input before the cancellation.
type lateDoneCtx struct {
	context.Context
	canceled atomic.Bool
}

func (c *lateDoneCtx) Err() error {
	if c.canceled.Load() {
		return context.Canceled
	}
	return nil
}
