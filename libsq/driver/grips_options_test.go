package driver_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

func TestSourceWithBaseOptions_nil(t *testing.T) {
	require.Nil(t, driver.SourceWithBaseOptions(nil, options.Options{driver.OptConnMaxOpen.Key(): 1}))
}

// TestGrips_Open_BaseOptions verifies that Grips.Open gives the driver a
// source whose options include the context's options, which hold the base
// config. The source's own options take precedence, and the caller's source
// isn't changed. See #2245.
func TestGrips_Open_BaseOptions(t *testing.T) {
	maxOpen, maxIdle := driver.OptConnMaxOpen.Key(), driver.OptConnMaxIdle.Key()
	ctx := options.NewContext(t.Context(), options.Options{maxOpen: 5, maxIdle: 3})

	testCases := []struct {
		name    string
		srcOpts options.Options
		want    options.Options
	}{
		{name: "no source options", want: options.Options{maxOpen: 5, maxIdle: 3}},
		{
			name:    "source option takes precedence",
			srcOpts: options.Options{maxOpen: 7},
			want:    options.Options{maxOpen: 7, maxIdle: 3},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gs, _ := newFakeGrips(nil)
			src := &source.Source{
				Handle: "@fake", Type: drivertype.Pg, Location: location.Parse(drivertype.Pg, ""), Options: tc.srcOpts.Clone(),
			}

			grip, err := gs.Open(ctx, src, driver.ModeReadOnly)
			require.NoError(t, err)
			require.Equal(t, tc.want, grip.Source().Options)
			require.Equal(t, tc.srcOpts, src.Options, "the caller's source must not change")
		})
	}
}
