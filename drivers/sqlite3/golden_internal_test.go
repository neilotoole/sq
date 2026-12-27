package sqlite3

import (
	"fmt"
	"strings"
	"testing"

	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/golden"
	"github.com/neilotoole/sq/testh/loccorpus"
)

// TestConnect_Golden records the DSN that go-sqlite3 gets, for each access mode, for each
// SQLite location of the corpus.
func TestConnect_Golden(t *testing.T) {
	got := loccorpus.Connect(t, drivertype.SQLite, driver.ResolveSourceSecrets, connectRecord)
	golden.Check(t, "testdata/location_golden.txt", got)
}

// connectRecord returns the golden entry of src, whose secrets are resolved.
func connectRecord(src *source.Source) string {
	modes := []struct {
		name string
		mode driver.AccessMode
	}{
		{"rw", driver.ModeReadWrite},
		{"ro", driver.ModeReadOnly},
		{"ro_explicit", driver.ModeReadOnlyExplicit},
	}

	var sb strings.Builder
	for _, m := range modes {
		dsn, err := connInput(src, m.mode)
		if err != nil {
			dsn = golden.ErrText(err)
		}
		fmt.Fprintf(&sb, "%s: %s\n", m.name, dsn)
	}
	return sb.String()
}
