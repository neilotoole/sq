package cli

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/options"
)

// TestGetLogLevel_Envar verifies that a valid SQ_LOG_LEVEL sets the log
// level, overriding config, and that an invalid one is reported and
// falls back to config.
func TestGetLogLevel_Envar(t *testing.T) {
	cfg := &config.Config{Options: options.Options{OptLogLevel.Key(): "warn"}}

	testCases := []struct {
		name      string
		envar     string
		set       bool
		osArgs    []string
		want      slog.Level
		wantError bool
	}{
		{name: "unset", want: slog.LevelWarn},
		{name: "debug", envar: "debug", set: true, want: slog.LevelDebug},
		{name: "upper", envar: "ERROR", set: true, want: slog.LevelError},
		{name: "invalid", envar: "bogus", set: true, want: slog.LevelWarn, wantError: true},
		{name: "empty", envar: "", set: true, want: slog.LevelWarn, wantError: true},
		{
			name: "flag_wins", envar: "debug", set: true,
			osArgs: []string{"--" + OptLogLevel.Flag().Name + "=error"}, want: slog.LevelError,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// t.Setenv restores any value the envar had before the test.
			t.Setenv(config.EnvarLogLevel, tc.envar)
			if !tc.set {
				require.NoError(t, os.Unsetenv(config.EnvarLogLevel))
			}
			buf := &bytes.Buffer{}
			ctx := lg.NewContext(context.Background(),
				slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))

			require.Equal(t, tc.want, getLogLevel(ctx, tc.osArgs, cfg))
			if tc.wantError {
				require.Contains(t, buf.String(), "Invalid log level specified by envar")
			} else {
				require.NotContains(t, buf.String(), "Invalid log level")
			}
		})
	}
}
