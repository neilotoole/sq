package duckdb_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/duckdb"
	"github.com/neilotoole/sq/libsq/core/lg/lgt"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

func TestApplyReadOnlyToLocation(t *testing.T) {
	testCases := []struct {
		name        string
		in          string
		explicit    bool
		wantOut     string
		wantChanged bool
	}{
		{
			name:        "no_query_implicit",
			in:          "duckdb:///path/to/f.duckdb",
			wantOut:     "duckdb:///path/to/f.duckdb?access_mode=READ_ONLY",
			wantChanged: true,
		},
		{
			name:        "no_query_explicit",
			in:          "duckdb:///path/to/f.duckdb",
			explicit:    true,
			wantOut:     "duckdb:///path/to/f.duckdb?access_mode=READ_ONLY",
			wantChanged: true,
		},
		{
			name:        "other_param_implicit",
			in:          "duckdb:///path/to/f.duckdb?threads=4",
			wantOut:     "duckdb:///path/to/f.duckdb?threads=4&access_mode=READ_ONLY",
			wantChanged: true,
		},
		{
			name:        "other_param_explicit",
			in:          "duckdb:///path/to/f.duckdb?threads=4",
			explicit:    true,
			wantOut:     "duckdb:///path/to/f.duckdb?threads=4&access_mode=READ_ONLY",
			wantChanged: true,
		},
		{
			name:        "automatic_implicit_unchanged",
			in:          "duckdb:///path/to/f.duckdb?access_mode=AUTOMATIC",
			wantOut:     "duckdb:///path/to/f.duckdb?access_mode=AUTOMATIC",
			wantChanged: false,
		},
		{
			name:        "automatic_explicit_overridden",
			in:          "duckdb:///path/to/f.duckdb?access_mode=AUTOMATIC",
			explicit:    true,
			wantOut:     "duckdb:///path/to/f.duckdb?access_mode=READ_ONLY",
			wantChanged: true,
		},
		{
			name:        "automatic_lowercase_explicit_overridden",
			in:          "duckdb:///path/to/f.duckdb?access_mode=automatic",
			explicit:    true,
			wantOut:     "duckdb:///path/to/f.duckdb?access_mode=READ_ONLY",
			wantChanged: true,
		},
		{
			name:        "automatic_explicit_other_params_preserved",
			in:          "duckdb:///path/to/f.duckdb?threads=4&access_mode=AUTOMATIC",
			explicit:    true,
			wantOut:     "duckdb:///path/to/f.duckdb?access_mode=READ_ONLY&threads=4",
			wantChanged: true,
		},
		{
			name:        "user_read_write_wins_implicit",
			in:          "duckdb:///path/to/f.duckdb?access_mode=READ_WRITE",
			wantOut:     "duckdb:///path/to/f.duckdb?access_mode=READ_WRITE",
			wantChanged: false,
		},
		{
			name:        "user_read_write_wins_explicit",
			in:          "duckdb:///path/to/f.duckdb?access_mode=READ_WRITE",
			explicit:    true,
			wantOut:     "duckdb:///path/to/f.duckdb?access_mode=READ_WRITE",
			wantChanged: false,
		},
		{
			name:        "user_read_only_already_set",
			in:          "duckdb:///path/to/f.duckdb?access_mode=READ_ONLY",
			wantOut:     "duckdb:///path/to/f.duckdb?access_mode=READ_ONLY",
			wantChanged: false,
		},
		{
			name:        "user_read_only_lowercase_already_set_explicit",
			in:          "duckdb:///path/to/f.duckdb?access_mode=read_only",
			explicit:    true,
			wantOut:     "duckdb:///path/to/f.duckdb?access_mode=read_only",
			wantChanged: false,
		},
		{
			name:        "memory_skipped",
			in:          "duckdb://:memory:",
			wantOut:     "duckdb://:memory:",
			wantChanged: false,
		},
		{
			name:        "memory_skipped_explicit",
			in:          "duckdb://:memory:",
			explicit:    true,
			wantOut:     "duckdb://:memory:",
			wantChanged: false,
		},
		{
			name:        "memory_with_query_skipped",
			in:          "duckdb://:memory:?threads=4",
			wantOut:     "duckdb://:memory:?threads=4",
			wantChanged: false,
		},
		{
			name:        "empty_path_memory_skipped",
			in:          "duckdb://",
			wantOut:     "duckdb://",
			wantChanged: false,
		},
		{
			name:        "empty_path_memory_skipped_explicit",
			in:          "duckdb://",
			explicit:    true,
			wantOut:     "duckdb://",
			wantChanged: false,
		},
		{
			name:        "empty_path_memory_with_query_skipped",
			in:          "duckdb://?threads=4",
			wantOut:     "duckdb://?threads=4",
			wantChanged: false,
		},
		{
			// duckdb-go ignores the fragment, and anything appended to it.
			name:        "fragment_dropped",
			in:          "duckdb:///path/to/f.duckdb?threads=4#frag",
			wantOut:     "duckdb:///path/to/f.duckdb?threads=4&access_mode=READ_ONLY",
			wantChanged: true,
		},
		{
			name:        "automatic_fragment_explicit_overridden",
			in:          "duckdb:///path/to/f.duckdb?access_mode=AUTOMATIC#frag",
			explicit:    true,
			wantOut:     "duckdb:///path/to/f.duckdb?access_mode=READ_ONLY",
			wantChanged: true,
		},
		{
			// duckdb-go skips a malformed param, but uses the others.
			name:        "malformed_param",
			in:          "duckdb:///path/to/f.duckdb?bad=%zz&threads=4",
			wantOut:     "duckdb:///path/to/f.duckdb?bad=%zz&threads=4&access_mode=READ_ONLY",
			wantChanged: true,
		},
		{
			name:        "automatic_uppercase_key_explicit_overridden",
			in:          "duckdb:///path/to/f.duckdb?ACCESS_MODE=AUTOMATIC",
			explicit:    true,
			wantOut:     "duckdb:///path/to/f.duckdb?access_mode=READ_ONLY",
			wantChanged: true,
		},
		{
			// DuckDB opens the file READ_WRITE.
			name:        "undefined_explicit_overridden",
			in:          "duckdb:///path/to/f.duckdb?access_mode=undefined&threads=4",
			explicit:    true,
			wantOut:     "duckdb:///path/to/f.duckdb?access_mode=READ_ONLY&threads=4",
			wantChanged: true,
		},
		{
			name:        "undefined_implicit_unchanged",
			in:          "duckdb:///path/to/f.duckdb?access_mode=UNDEFINED",
			wantOut:     "duckdb:///path/to/f.duckdb?access_mode=UNDEFINED",
			wantChanged: false,
		},
		{
			name:        "read_write_uppercase_key_wins_implicit",
			in:          "duckdb:///path/to/f.duckdb?ACCESS_MODE=READ_WRITE",
			wantOut:     "duckdb:///path/to/f.duckdb?ACCESS_MODE=READ_WRITE",
			wantChanged: false,
		},
		{
			// duckdb-go would ignore the param.
			name:        "hash_in_path_unchanged",
			in:          "duckdb:///path/a#b/f.duckdb",
			explicit:    true,
			wantOut:     "duckdb:///path/a#b/f.duckdb",
			wantChanged: false,
		},
		{
			name:        "non_duckdb_scheme_passthrough",
			in:          "sqlite3:///foo.db",
			wantOut:     "sqlite3:///foo.db",
			wantChanged: false,
		},
		{
			name:        "empty",
			in:          "",
			wantOut:     "",
			wantChanged: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gotOut, gotChanged := duckdb.ApplyReadOnlyToLocation(tc.in, tc.explicit)
			require.Equal(t, tc.wantOut, gotOut)
			require.Equal(t, tc.wantChanged, gotChanged)
		})
	}
}

func TestExplicitAccessMode(t *testing.T) {
	testCases := []struct {
		name     string
		in       string
		wantMode string
		wantOK   bool
	}{
		{name: "no_query", in: "duckdb:///f.duckdb", wantOK: false},
		{name: "other_param", in: "duckdb:///f.duckdb?threads=4", wantOK: false},
		{name: "read_only", in: "duckdb:///f.duckdb?access_mode=READ_ONLY", wantMode: "READ_ONLY", wantOK: true},
		{name: "read_write", in: "duckdb:///f.duckdb?access_mode=READ_WRITE", wantMode: "READ_WRITE", wantOK: true},
		{name: "mixed_case", in: "duckdb:///f.duckdb?access_mode=read_write", wantMode: "read_write", wantOK: true},
		{name: "uppercase_key", in: "duckdb:///f.duckdb?ACCESS_MODE=READ_ONLY", wantMode: "READ_ONLY", wantOK: true},
		{name: "fragment", in: "duckdb:///f.duckdb?access_mode=READ_ONLY#x", wantMode: "READ_ONLY", wantOK: true},
		{name: "in_fragment", in: "duckdb:///f.duckdb?threads=4#x&access_mode=READ_ONLY", wantOK: false},
		{
			name: "malformed_param", in: "duckdb:///f.duckdb?bad=%zz&access_mode=READ_ONLY",
			wantMode: "READ_ONLY", wantOK: true,
		},
		{
			// DuckDB could apply either.
			name: "two_keys", in: "duckdb:///f.duckdb?access_mode=READ_ONLY&Access_Mode=READ_WRITE",
			wantMode: "READ_WRITE", wantOK: true,
		},
		{
			name: "two_keys_automatic", in: "duckdb:///f.duckdb?access_mode=READ_ONLY&Access_Mode=AUTOMATIC",
			wantMode: "AUTOMATIC", wantOK: true,
		},
		{name: "empty", in: "", wantOK: false},
		{name: "non_duckdb", in: "sqlite3:///f.db?access_mode=READ_ONLY", wantOK: false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gotMode, gotOK := duckdb.ExplicitAccessMode(tc.in)
			require.Equal(t, tc.wantOK, gotOK)
			require.Equal(t, tc.wantMode, gotMode)
		})
	}
}

// TestDoOpen_HonorsReadOnlyContext is a smoke check that doOpen consults
// the ctx hint and that the DuckDB engine accepts the rewritten DSN.
// It opens a nonexistent path READ_ONLY; the rewritten DSN should error
// cleanly because DuckDB READ_ONLY requires an existing file. We assert
// the file was NOT created (which would happen under READ_WRITE).
func TestDoOpen_HonorsReadOnlyContext(t *testing.T) {
	tmp := filepath.Join(tu.TempDir(t), "doesnotexist.duckdb")
	src := &source.Source{
		Handle:   "@test_ro",
		Location: location.Parse(drivertype.DuckDB, "duckdb://"+tmp),
	}

	ctx := context.Background()

	prov := &duckdb.Provider{}
	drvr, err := prov.DriverFor(drivertype.DuckDB)
	require.NoError(t, err)

	_, openErr := drvr.Open(ctx, src, driver.ModeReadOnly)
	require.Error(t, openErr, "READ_ONLY open of nonexistent file must fail")
	require.NoFileExists(t, tmp,
		"DuckDB must not have created the file when opened READ_ONLY")
}

// TestPing_ReadOnly_MissingFile pins that a read-only ping of a non-existent
// DuckDB file fails and does not create the file. This guards the Ping mode
// wiring: "sq ping" passes ModeReadOnly precisely so a ping never creates or
// write-locks the file (whereas "sq add" pings ModeReadWrite and does create).
func TestPing_ReadOnly_MissingFile(t *testing.T) {
	tmp := filepath.Join(tu.TempDir(t), "doesnotexist.duckdb")
	src := &source.Source{
		Handle:   "@test_ping_ro",
		Location: location.Parse(drivertype.DuckDB, "duckdb://"+tmp),
	}

	prov := &duckdb.Provider{}
	drvr, err := prov.DriverFor(drivertype.DuckDB)
	require.NoError(t, err)

	require.Error(t, drvr.Ping(context.Background(), src, driver.ModeReadOnly),
		"read-only ping of a missing file must fail")
	require.NoFileExists(t, tmp, "ping must not create the file when read-only")
}

// TestDetectReadOnlyConflict verifies the driver.ReadOnlyConflictDetector
// implementation: only an explicit access_mode=READ_WRITE in the location
// is a conflict with a read-only request.
func TestDetectReadOnlyConflict(t *testing.T) {
	p := &duckdb.Provider{Log: lgt.New(t)}
	drvr, err := p.DriverFor(drivertype.DuckDB)
	require.NoError(t, err)

	detector, ok := drvr.(driver.ReadOnlyConflictDetector)
	require.True(t, ok,
		"duckdb driver must implement driver.ReadOnlyConflictDetector")

	testCases := []struct {
		name         string
		in           string
		wantConflict string
		wantOK       bool
	}{
		{name: "no_query", in: "duckdb:///f.duckdb", wantOK: false},
		{name: "other_param", in: "duckdb:///f.duckdb?threads=4", wantOK: false},
		{name: "read_only", in: "duckdb:///f.duckdb?access_mode=READ_ONLY", wantOK: false},
		{name: "automatic", in: "duckdb:///f.duckdb?access_mode=AUTOMATIC", wantOK: false},
		{
			name:         "read_write",
			in:           "duckdb:///f.duckdb?access_mode=READ_WRITE",
			wantConflict: "access_mode=READ_WRITE",
			wantOK:       true,
		},
		{
			name:         "read_write_lowercase_echoes_user_input",
			in:           "duckdb:///f.duckdb?access_mode=read_write",
			wantConflict: "access_mode=read_write",
			wantOK:       true,
		},
		{
			name:         "read_write_uppercase_key",
			in:           "duckdb:///f.duckdb?ACCESS_MODE=READ_WRITE",
			wantConflict: "ACCESS_MODE=READ_WRITE",
			wantOK:       true,
		},
		{
			name:         "read_write_fragment",
			in:           "duckdb:///f.duckdb?access_mode=READ_WRITE#x",
			wantConflict: "access_mode=READ_WRITE",
			wantOK:       true,
		},
		{name: "empty", in: "", wantOK: false},
		{name: "non_duckdb", in: "sqlite3:///f.db?access_mode=READ_WRITE", wantOK: false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gotConflict, gotOK := detector.DetectReadOnlyConflict(location.Parse(drivertype.DuckDB, tc.in))
			require.Equal(t, tc.wantOK, gotOK)
			require.Equal(t, tc.wantConflict, gotConflict)
		})
	}
}

// TestCanReopenReadOnly verifies the driver.ReadOnlyReopener implementation:
// closing an in-memory database discards its data, and a location that sets
// access_mode=READ_WRITE can't be opened read-only.
func TestCanReopenReadOnly(t *testing.T) {
	drvr, err := (&duckdb.Provider{Log: lgt.New(t)}).DriverFor(drivertype.DuckDB)
	require.NoError(t, err)
	reopener, ok := drvr.(driver.ReadOnlyReopener)
	require.True(t, ok)

	testCases := []struct {
		loc  string
		want bool
	}{
		{loc: "duckdb:///d/x.db", want: true},
		{loc: "duckdb:///d/x.db?threads=2", want: true},
		{loc: "duckdb:///d/x.db?access_mode=AUTOMATIC", want: true},
		{loc: "duckdb:///d/x.db?access_mode=READ_ONLY", want: true},
		{loc: "duckdb:///d/x.db?access_mode=READ_WRITE", want: false},
		{loc: "duckdb:///d/x.db?access_mode=read_write", want: false},
		{loc: "duckdb:///d/x.db?ACCESS_MODE=READ_WRITE", want: false},
		{loc: "duckdb:///d/x.db?access_mode=READ_WRITE#f", want: false},
		{loc: "duckdb:///d/x.db?threads=2#f", want: true},
		{loc: "duckdb:///d/x.db?access_mode=%zz", want: false},
		{loc: "duckdb:///d/x.db?access_mode=READ_ONLY;threads=2", want: false},
		{loc: "duckdb:///d/x.db?access_mode=READ_WRITE;threads=2", want: true},
		{loc: "duckdb:///d/x.db?access_mode=READ_ONLY&access_mode=AUTOMATIC", want: false},
		{loc: "duckdb:///d/x.db?threads=%zz", want: true},
		{loc: "duckdb:///d/a#b.db", want: false},
		{loc: "duckdb:///d/a#b.db?threads=2", want: false},
		{loc: "duckdb://", want: false},
		{loc: "duckdb://?threads=2", want: false},
		{loc: "duckdb://:memory:", want: false},
		{loc: "duckdb://:memory:?threads=2", want: false},
		{loc: "/d/x.db", want: false},
	}
	for _, tc := range testCases {
		t.Run(tc.loc, func(t *testing.T) {
			require.Equal(t, tc.want, reopener.CanReopenReadOnly(location.Parse(drivertype.DuckDB, tc.loc)))
		})
	}
}
