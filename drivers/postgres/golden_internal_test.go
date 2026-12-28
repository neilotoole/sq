package postgres

import (
	"fmt"
	"testing"

	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/golden"
	"github.com/neilotoole/sq/testh/loccorpus"
)

// TestConnect_Golden records the config that pgx gets for each
// Postgres location of the corpus.
func TestConnect_Golden(t *testing.T) {
	got := loccorpus.Connect(t, drivertype.Pg, driver.ResolveSourceSecrets, connectRecord)
	golden.Check(t, "testdata/location_golden.txt", got)
}

// connectRecord returns the golden entry of src, whose secrets are resolved.
func connectRecord(src *source.Source) string {
	catalogSrc := src.Clone()
	catalogSrc.Catalog = "cat"

	// doOpen passes false. With true, or with a catalog, parsePoolConfig
	// rewrites the location.
	return "open: " + poolConfigRecord(src, false) +
		"\ntimeout: " + poolConfigRecord(src, true) +
		"\ncatalog: " + poolConfigRecord(catalogSrc, false)
}

func poolConfigRecord(src *source.Source, includeConnTimeout bool) string {
	poolCfg, err := getPoolConfig(src, includeConnTimeout)
	if err != nil {
		return golden.ErrText(err)
	}

	cfg := poolCfg.ConnConfig
	fallbacks := make([]string, len(cfg.Fallbacks))
	for i, fb := range cfg.Fallbacks {
		fallbacks[i] = fmt.Sprintf("%q:%d", fb.Host, fb.Port)
	}
	// fmt prints a map in the order of its keys.
	return fmt.Sprintf("user=%q password=%q host=%q port=%d database=%q timeout=%v params=%q fallbacks=%v",
		cfg.User, cfg.Password, cfg.Host, cfg.Port, cfg.Database, cfg.ConnectTimeout,
		cfg.RuntimeParams, fallbacks)
}
