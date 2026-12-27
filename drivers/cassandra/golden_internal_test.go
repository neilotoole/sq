package cassandra

import (
	"fmt"
	"testing"

	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/golden"
	"github.com/neilotoole/sq/testh/loccorpus"
)

// TestConnect_Golden records the config that gocql gets for each
// Cassandra location of the corpus.
func TestConnect_Golden(t *testing.T) {
	got := loccorpus.Connect(t, drivertype.Cassandra, driver.ResolveSourceSecrets, connectRecord)
	golden.Check(t, "testdata/location_golden.txt", got)
}

// connectRecord returns the golden entry of src, whose secrets are resolved.
func connectRecord(src *source.Source) string {
	schemaSrc := src.Clone()
	schemaSrc.Schema = "sch"
	return "open: " + clusterRecord(src) + "\nschema: " + clusterRecord(schemaSrc)
}

func clusterRecord(src *source.Source) string {
	cfg, err := connInput(src)
	if err != nil {
		return golden.ErrText(err)
	}
	return fmt.Sprintf("hosts=%q port=%d keyspace=%q auth=%+v tls=%v",
		cfg.Hosts, cfg.Port, cfg.Keyspace, cfg.Authenticator, cfg.SslOpts != nil)
}
