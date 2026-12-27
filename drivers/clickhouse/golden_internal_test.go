package clickhouse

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

// TestConnect_Golden records, for each ClickHouse location of the corpus, the
// location that clickhouse-go gets, and the options of the native connection
// for batch inserts.
func TestConnect_Golden(t *testing.T) {
	got := loccorpus.Connect(t, drivertype.ClickHouse, driver.ResolveSourceSecrets, connectRecord)
	golden.Check(t, "testdata/location_golden.txt", got)
}

// connectRecord returns the golden entry of src, whose secrets are resolved.
func connectRecord(src *source.Source) string {
	loc, err := connInput(context.Background(), src)
	if err != nil {
		loc = golden.ErrText(err)
	}

	var batch string
	if opts, err := batchOptions(src); err != nil {
		batch = golden.ErrText(err)
	} else {
		batch = fmt.Sprintf("addr=%q database=%q user=%q password=%q",
			opts.Addr, opts.Auth.Database, opts.Auth.Username, opts.Auth.Password)
	}
	return "open: " + loc + "\nbatch: " + batch
}
