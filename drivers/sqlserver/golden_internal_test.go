package sqlserver

import (
	"context"
	"testing"

	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/golden"
	"github.com/neilotoole/sq/testh/loccorpus"
)

// TestConnect_Golden records the string that go-mssqldb gets for each
// SQL Server location of the corpus.
func TestConnect_Golden(t *testing.T) {
	got := loccorpus.Connect(t, drivertype.MSSQL, driver.ResolveSourceSecrets, connectRecord)
	golden.Check(t, "testdata/location_golden.txt", got)
}

// connectRecord returns the golden entry of src, whose secrets are resolved.
func connectRecord(src *source.Source) string {
	catalogSrc := src.Clone()
	catalogSrc.Catalog = "cat"
	return "dsn: " + dsnRecord(src) + "\ncatalog: " + dsnRecord(catalogSrc)
}

func dsnRecord(src *source.Source) string {
	dsn, _, err := connInput(context.Background(), src)
	if err != nil {
		return golden.ErrText(err)
	}
	return dsn
}
