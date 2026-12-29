package loccorpus

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/golden"
	"github.com/neilotoole/sq/testh/tu"
)

// ErrorCase is a location that a driver's library can't parse.
type ErrorCase struct {
	// Location can have "hunter2" in it, which must not be in the error or the log.
	Location string

	// Want is the text of the error. If it ends with a space, it's only how the error starts.
	Want string
}

// CheckErrors checks the error from open for each location, whose source is "@h". It also checks
// that the error doesn't wrap one from a library, and that open doesn't log one.
func CheckErrors(t *testing.T, typ drivertype.Type, testCases []ErrorCase,
	open func(t *testing.T, ctx context.Context, src *source.Source) error,
) {
	t.Helper()
	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.Location), func(t *testing.T) {
			var buf bytes.Buffer
			ctx := lg.NewContext(context.Background(), slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{
				Level: slog.LevelDebug,
				ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
					if a.Key == lga.Loc {
						return slog.Attr{} // It's what "sq ls -v" shows, which can have a bad param.
					}
					return a
				},
			})))

			src := &source.Source{Handle: "@h", Location: location.ParseLiteral(typ, tc.Location)}
			err := open(t, ctx, src)
			require.Error(t, err)
			if strings.HasSuffix(tc.Want, " ") {
				require.True(t, strings.HasPrefix(err.Error(), tc.Want), err.Error())
			} else {
				require.Equal(t, tc.Want, err.Error())
			}
			require.NotContains(t, golden.ErrText(err), "<cause>", "it wraps a library's error")
			for _, text := range []string{fmt.Sprintf("%+v", err), buf.String()} {
				require.NotContains(t, text, "hunter2")
				require.NotContains(t, text, "ter2")
			}
		})
	}
}
