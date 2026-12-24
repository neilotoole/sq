package sqlite3

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
)

// TestErrw_NotExistName verifies that errw records the name of the missing
// table in a driver.NotExistError, and leaves it empty for a qualified name,
// which SQLite reports for a table that a view refers to.
func TestErrw_NotExistName(t *testing.T) {
	testCases := []struct {
		msg      string
		wantName string
	}{
		{msg: "no such table: actor", wantName: "actor"},
		{msg: "no such table: main.gone", wantName: ""},
	}

	for _, tc := range testCases {
		t.Run(tc.msg, func(t *testing.T) {
			nfe, ok := errz.As[*driver.NotExistError](errw(errors.New(tc.msg)))
			require.True(t, ok)
			require.Equal(t, tc.wantName, nfe.Name)
		})
	}
}
