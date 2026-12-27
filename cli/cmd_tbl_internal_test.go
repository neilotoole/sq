package cli

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/core/secret/env"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// fakeTruncDriver is an SQL driver whose Truncate records the source it
// receives. Its other methods panic via the embedded nil interface if ever
// reached.
type fakeTruncDriver struct {
	driver.SQLDriver
	gotSrc *source.Source
}

func (d *fakeTruncDriver) Truncate(_ context.Context, src *source.Source, _ string, _ bool) (int64, error) {
	d.gotSrc = src
	return 7, nil
}

// TestCmdTblTruncate_ResolvesSecrets checks that "sq tbl truncate" resolves
// the source's secret placeholders before it calls the driver's Truncate,
// which, unlike the other table commands, gets the source rather than a
// grip opened from the resolved source.
func TestCmdTblTruncate_ResolvesSecrets(t *testing.T) {
	const envar = "SQ_TEST_TBL_TRUNCATE_LOC"
	const resolvedLoc = "postgres://user:pass@host/db"
	t.Setenv(envar, resolvedLoc)

	reg := secret.NewRegistry()
	reg.Register("env", env.NewResolver())
	src := &source.Source{
		Handle: "@trunc", Type: drivertype.Pg, Location: location.Parse(drivertype.Pg, "${env:"+envar+"}"),
	}

	drvr := &fakeTruncDriver{}
	affected, err := truncateTable(context.Background(), reg, drvr, src, "actor")
	require.NoError(t, err)
	require.Equal(t, int64(7), affected)
	require.NotNil(t, drvr.gotSrc)
	require.Equal(t, resolvedLoc, drvr.gotSrc.Location.Reveal())
	require.True(t, drvr.gotSrc.Location.Resolved())
	require.Equal(t, "${env:"+envar+"}", src.Location.Reveal(), "the stored source is unchanged")
}

func TestTruncatedMsg(t *testing.T) {
	require.Equal(t, "Truncated 1 row from @s.actor", truncatedMsg("@s", "actor", 1))
	require.Equal(t, "Truncated 7 rows from @s.actor", truncatedMsg("@s", "actor", 7))
	require.Equal(t, "Truncated @s.actor", truncatedMsg("@s", "actor", dialect.RowsAffectedUnsupported))
}
