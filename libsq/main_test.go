package libsq_test

import (
	"os"
	"testing"

	"github.com/neilotoole/sq/testh"
)

// TestMain removes the shared fixture copies that the query tests use (see
// testh.OptSharedFixtures).
func TestMain(m *testing.M) {
	os.Exit(testh.RunWithSharedFixtures(m))
}
