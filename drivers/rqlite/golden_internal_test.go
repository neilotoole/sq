package rqlite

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

// TestConnect_Golden records what gorqlite and the connector get for each
// rqlite location of the corpus.
func TestConnect_Golden(t *testing.T) {
	got := loccorpus.Connect(t, drivertype.Rqlite, driver.ResolveSourceSecrets, connectRecord)
	golden.Check(t, "testdata/location_golden.txt", got)
}

// connectRecord returns the golden entry of src, whose secrets are resolved.
func connectRecord(src *source.Source) string {
	dsn, opts, err := connInput(context.Background(), src)
	if err != nil {
		return golden.ErrText(err)
	}
	return fmt.Sprintf("dsn: %s\ntls=%v insecure=%v", dsn, opts.tls, opts.insecure)
}
