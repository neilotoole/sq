package bigquery

import (
	"context"
	"fmt"
	"testing"

	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/golden"
	"github.com/neilotoole/sq/testh/loccorpus"
)

// TestConnect_Golden records the parts of the location that the client gets for each
// BigQuery location of the corpus.
func TestConnect_Golden(t *testing.T) {
	got := loccorpus.Connect(t, drivertype.BigQuery, driver.ResolveSourceSecrets, connectRecord)
	golden.Check(t, "testdata/location_golden.txt", got)
}

// connectRecord returns the golden entry of src, whose secrets are resolved.
func connectRecord(src *source.Source) string {
	catalogSrc := src.Clone()
	catalogSrc.Catalog, catalogSrc.Schema = "cat", "sch"
	return "open: " + configRecord(src) + "\ncatalog: " + configRecord(catalogSrc)
}

func configRecord(src *source.Source) string {
	cfg, err := (&driveri{}).configFor(context.Background(), src)
	if err != nil {
		return golden.ErrText(err)
	}
	return fmt.Sprintf("%+q", cfg.locInfo)
}
