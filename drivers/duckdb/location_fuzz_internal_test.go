package duckdb

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/loccorpus"
)

func TestConnParams_Classified(t *testing.T) {
	for key := range (&driveri{}).ConnParams() {
		require.NotEqual(t, location.ParamUnlisted, location.ClassifyParam(drivertype.DuckDB, key), key)
	}
}

// FuzzLocation_DuckDB checks that location.Loc reads a location as the driver does, and that it
// doesn't show the value of a param, unless it's safe. It doesn't open anything.
func FuzzLocation_DuckDB(f *testing.F) {
	for _, seed := range []string{
		"duckdb:///x.duckdb",
		"duckdb://:memory:?threads=2",
		"duckdb://C:\\x.duckdb?threads=2",
		"duckdb:///x.duckdb?threads=4&motherduck_token=hunter2&foo=hunter3",
		"duckdb:///a#b.duckdb?threads=2#hunter2&x=1?y",
		"duckdb:///x.duckdb?Motherduck%5FToken=hunter2&access_mode=read_only;foo=hunter3&%zz=hunter4",
		"duckdb:///x.duckdb?hunter2&&memory_limit=1GB%3Bpassword%3Dhunter3",
		"duckdb:///x.duckdb?temp_directory=/t/a=b&secret_directory=C%3A%5Ca@b",
		"duckdb://https://h/x.duckdb",
		"duckdb://https://h/me@1.2/x.duckdb?s3_region=eu&s3_access_key_id=hunter2",
		"duckdb://alice:hun/ter2@h/d",
		"duckdb://alice:hun/ter2%40h/d",
		"duckdb:///data/host=db password=hunter2",
		"duckdb:///x.duckdb?extension_directories=['/a=b']&error_on_division_by_zero=true",
		"duckdb:///data/10:30@home.duckdb?=1",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, text string) {
		parts, ok := parseLocation(text)
		if !ok || strings.Contains(text, "\x00") {
			return // The path of a file can't have a NUL.
		}
		loccorpus.CheckFile(t, drivertype.DuckDB, text, Prefix+parts.path, parts.query)
	})
}
