package clickhouse

import (
	"context"
	"testing"

	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/golden"
	"github.com/neilotoole/sq/testh/loccorpus"
)

// TestConnect_Golden records the location that clickhouse-go gets for each
// ClickHouse location of the corpus.
func TestConnect_Golden(t *testing.T) {
	got := loccorpus.Connect(t, drivertype.ClickHouse, driver.ResolveSourceSecrets, connectRecord)
	golden.Check(t, "testdata/location_golden.txt", got)
}

// connectRecord returns the golden entry of src, whose secrets are resolved.
func connectRecord(src *source.Source) string {
	loc, err := connInput(context.Background(), src)
	if err != nil {
		return golden.ErrText(err)
	}
	return loc
}
