package cassandra

import (
	"fmt"
	"testing"

	gocql "github.com/apache/cassandra-gocql-driver/v2"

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
	auth := "none"
	switch a := cfg.Authenticator.(type) {
	case nil:
	case gocql.PasswordAuthenticator:
		auth = fmt.Sprintf("user=%q password=%q", a.Username, a.Password)
	default:
		auth = fmt.Sprintf("%T", a)
	}
	return fmt.Sprintf("hosts=%q port=%d keyspace=%q auth=(%s) tls=%v",
		cfg.Hosts, cfg.Port, cfg.Keyspace, auth, cfg.SslOpts != nil)
}
