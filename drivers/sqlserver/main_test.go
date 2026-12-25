package sqlserver_test

import (
	"flag"
	"os"
	"testing"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// TestMain runs the package's tests one at a time, even those that call
// t.Parallel. Most of them change tables in the same database, and SQL Server
// can deadlock a DROP TABLE in one test with a metadata query in another. The
// driver retries the query, but the retries can run out (gh1018).
func TestMain(m *testing.M) {
	flag.Parse()
	if err := flag.Set("test.parallel", "1"); err != nil {
		panic(errz.Err(err))
	}
	os.Exit(m.Run())
}
