package driver_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// nonSQLDriver is a driver.Driver that doesn't implement driver.SQLDriver,
// like the document drivers (CSV, JSON, Excel).
type nonSQLDriver struct {
	driver.Driver
}

type nonSQLProvider struct{}

func (nonSQLProvider) DriverFor(drivertype.Type) (driver.Driver, error) {
	return &nonSQLDriver{}, nil
}

// TestRegistry_SQLDriverFor_NotSQL verifies that the error for a driver that
// isn't a driver.SQLDriver names the driver type and the expected interface.
func TestRegistry_SQLDriverFor_NotSQL(t *testing.T) {
	const typ = drivertype.Type("doc")

	reg := driver.NewRegistry(lgt.New(t))
	reg.AddProvider(typ, nonSQLProvider{})

	got, err := reg.SQLDriverFor(typ)
	require.Nil(t, got)
	require.EqualError(t, err,
		"driver {doc} (*driver_test.nonSQLDriver) does not implement driver.SQLDriver")
}
