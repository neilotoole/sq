package driver_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

func TestFeatureUnavailableError(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		reason driver.FeatureUnavailableReason
		want   string
	}{
		{driver.ReasonUnsupported, "unsupported on MariaDB 10.6.1"},
		{driver.ReasonVersion, "requires MariaDB 10.7.0 or later (running MariaDB 10.6.1)"},
		{driver.ReasonMissingExtension, "extension example is unavailable on MariaDB 10.6.1"},
		{driver.ReasonDisabled, "disabled on MariaDB 10.6.1"},
		{driver.ReasonEdition, "unavailable in this edition of MariaDB 10.6.1"},
		{driver.ReasonDriver, "unsupported by the sq mysql driver"},
	} {
		t.Run(string(tc.reason), func(t *testing.T) {
			t.Parallel()
			fe := &driver.FeatureUnavailableError{
				Driver: drivertype.MySQL, Handle: "@prod", Feature: "Example",
				DBMS: "MariaDB", DBSemver: "v10.6.1", Reason: tc.reason,
			}
			if tc.reason == driver.ReasonVersion {
				fe.MinDBSemver = "v10.7.0"
			}
			if tc.reason == driver.ReasonMissingExtension {
				fe.Extension = "example"
			}
			err := errz.Err(fe)
			require.NoError(t, fe.Unwrap())
			require.ErrorIs(t, err, errors.ErrUnsupported)
			require.EqualError(t, err, "@prod: Example: "+tc.want)
			require.Equal(t, err.Error(), errz.HumanMessage(err))
		})
	}
}

func TestFeatureUnavailableError_cause(t *testing.T) {
	t.Parallel()
	cause := errz.New("private details")
	fe := &driver.FeatureUnavailableError{
		Driver: drivertype.SQLite, Feature: "Full-text search",
		Reason: driver.ReasonMissingExtension, Extension: "fts5", Err: cause,
	}
	const want = "Full-text search: extension fts5 is unavailable on sqlite3"
	require.Equal(t, want, fe.HumanError())
	fe.Err = errz.WithHuman(cause, "safe details")
	err := errz.Wrap(errz.Err(fe), "query failed")
	var got *driver.FeatureUnavailableError
	require.ErrorAs(t, err, &got)
	require.Same(t, fe, got)
	require.ErrorIs(t, err, cause)
	require.ErrorIs(t, err, errors.ErrUnsupported)
	require.EqualError(t, err, "query failed: "+want+": private details")
	require.Equal(t, want+"\nsafe details", errz.HumanMessage(err))
}
