package cli

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// openOptsDriver records the options of the source passed to Open, which then
// fails. Other methods panic via the embedded nil interface if ever reached.
type openOptsDriver struct {
	driver.SQLDriver
	gotOpts options.Options
}

func (d *openOptsDriver) Open(_ context.Context, src *source.Source, _ driver.AccessMode) (driver.Grip, error) {
	d.gotOpts = src.Options
	return nil, errz.New("open failed")
}

// TestVerifySourceCatalogSchema_BaseOptions verifies that the check of
// --src.schema opens the source with the base config options, under the
// source's own, and doesn't change the source. See #2245.
func TestVerifySourceCatalogSchema_BaseOptions(t *testing.T) {
	maxOpen, maxIdle := driver.OptConnMaxOpen.Key(), driver.OptConnMaxIdle.Key()
	drvr := &openOptsDriver{}
	cfg := config.New()
	cfg.Options = options.Options{maxOpen: 5, maxIdle: 3}
	ru := &run.Run{
		Config: cfg,
		Grips:  driver.NewGrips(fakePingProvider{drvr: drvr}, nil, nil, nil),
	}
	src := &source.Source{
		Handle:   "@fake",
		Type:     drivertype.Pg,
		Location: location.Parse(drivertype.Pg, ""),
		Schema:   "public",
		Options:  options.Options{maxOpen: 7},
	}

	err := verifySourceCatalogSchema(t.Context(), ru, src, driver.ModeReadOnly)
	require.ErrorContains(t, err, "open failed")
	require.Equal(t, options.Options{maxOpen: 7, maxIdle: 3}, drvr.gotOpts)
	require.Equal(t, options.Options{maxOpen: 7}, src.Options)
}
