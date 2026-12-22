package libsq_test

import (
	"os"
	"testing"

	"github.com/neilotoole/sq/testh"
)

// TestMain lets the query tests use testh.OptReadOnly.
func TestMain(m *testing.M) {
	os.Exit(testh.RunMain(m))
}
