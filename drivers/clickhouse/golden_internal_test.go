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
// for batch inserts, without and with a schema override.
func TestConnect_Golden(t *testing.T) {
	got := loccorpus.Connect(t, drivertype.ClickHouse, driver.ResolveSourceSecrets, connectRecord)
	golden.Check(t, "testdata/location_golden.txt", got)
}

// connectRecord returns the golden entry of src, whose secrets are resolved.
func connectRecord(src *source.Source) string {
	schemaSrc := src.Clone()
	schemaSrc.Schema = "sch"
	return "open: " + openRecord(src) +
		"\nbatch: " + batchRecord(src) +
		"\nschema open: " + openRecord(schemaSrc) +
		"\nschema batch: " + batchRecord(schemaSrc)
}

func openRecord(src *source.Source) string {
	loc, _, err := connInput(context.Background(), src)
	if err != nil {
		return golden.ErrText(err)
	}
	return loc
}

func batchRecord(src *source.Source) string {
	opts, err := batchOptions(src)
	if err != nil {
		return golden.ErrText(err)
	}
	return fmt.Sprintf("addr=%q database=%q user=%q password=%q",
		opts.Addr, opts.Auth.Database, opts.Auth.Username, opts.Auth.Password)
}
