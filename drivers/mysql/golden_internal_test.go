package mysql

import (
	"fmt"
	"testing"

	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/golden"
	"github.com/neilotoole/sq/testh/loccorpus"
)

// TestConnect_Golden records the DSN that go-sql-driver/mysql gets for each
// MySQL location of the corpus.
func TestConnect_Golden(t *testing.T) {
	got := loccorpus.Connect(t, drivertype.MySQL, driver.ResolveSourceSecrets, connectRecord)
	golden.Check(t, "testdata/location_golden.txt", got)
}

// connectRecord returns the golden entry of src, whose secrets are resolved.
func connectRecord(src *source.Source) string {
	dsn, err := dsnFromLocation(src, true)
	if err != nil {
		return golden.ErrText(err)
	}
	// doOpen reads this from the location too.
	tinyInt1IsBool, err := tinyInt1Bool(src.Location.Reveal(), nil)
	if err != nil {
		return "dsn: " + dsn + "\ntinyInt1IsBool: " + golden.ErrText(err)
	}
	return fmt.Sprintf("dsn: %s\ntinyInt1IsBool: %v", dsn, tinyInt1IsBool)
}
