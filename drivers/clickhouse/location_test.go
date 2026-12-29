package clickhouse_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/clickhouse"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// TestConnParams_Classified checks that sq knows whether the value of each param
// that it suggests can be shown.
func TestConnParams_Classified(t *testing.T) {
	p := &clickhouse.Provider{Log: lgt.New(t)}
	drvr, err := p.DriverFor(drivertype.ClickHouse)
	require.NoError(t, err)
	for key := range drvr.(driver.SQLDriver).ConnParams() {
		require.NotEqual(t, location.ParamUnlisted, location.ClassifyParam(drivertype.ClickHouse, key), key)
	}
}

// TestLocationWithDefaultPort tests that the default port is correctly applied
// based on the connection URL's secure parameter.
func TestLocationWithDefaultPort(t *testing.T) {
	testCases := []struct {
		name      string
		input     string
		wantLoc   string
		wantAdded int
		wantErr   bool
	}{
		{
			name:      "no_port_non_secure",
			input:     "clickhouse://user:pass@localhost/mydb",
			wantLoc:   "clickhouse://user:pass@localhost:9000/mydb",
			wantAdded: 9000,
		},
		{
			name:      "no_port_secure",
			input:     "clickhouse://user:pass@localhost/mydb?secure=true",
			wantLoc:   "clickhouse://user:pass@localhost:9440/mydb?secure=true",
			wantAdded: 9440,
		},
		{
			name:      "explicit_port",
			input:     "clickhouse://user:pass@localhost:19000/mydb",
			wantLoc:   "clickhouse://user:pass@localhost:19000/mydb",
			wantAdded: 0,
		},
		{
			name:      "explicit_default_port",
			input:     "clickhouse://user:pass@localhost:9000/mydb",
			wantLoc:   "clickhouse://user:pass@localhost:9000/mydb",
			wantAdded: 0,
		},
		{
			name:      "no_port_with_database_param",
			input:     "clickhouse://user:pass@localhost?database=mydb",
			wantLoc:   "clickhouse://user:pass@localhost:9000?database=mydb",
			wantAdded: 9000,
		},
		{
			name:      "no_port_secure_false",
			input:     "clickhouse://user:pass@localhost/mydb?secure=false",
			wantLoc:   "clickhouse://user:pass@localhost:9000/mydb?secure=false",
			wantAdded: 9000,
		},
		{
			name:      "no_port_multiple_params",
			input:     "clickhouse://user:pass@localhost/mydb?compress=true&secure=true",
			wantLoc:   "clickhouse://user:pass@localhost:9440/mydb?compress=true&secure=true",
			wantAdded: 9440,
		},
		{
			name:    "invalid_url",
			input:   "://invalid",
			wantErr: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, added, err := clickhouse.LocationWithDefaultPort(tc.input)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantAdded, added)
			require.Equal(t, tc.wantLoc, got)
		})
	}
}
