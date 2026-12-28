package sqlite3

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/testh/golden"
	"github.com/neilotoole/sq/testh/loccorpus"
	"github.com/neilotoole/sq/testh/tu"
)

// TestConnect_Golden records the DSN that go-sqlite3 gets, for each access mode, for each
// SQLite location of the corpus.
//
// For a read-only mode, sq checks that the database file exists, so the test
// creates each location's file in a temporary directory: a relative path is
// relative to that directory, and an absolute path is moved into it.
func TestConnect_Golden(t *testing.T) {
	goldenPath, err := filepath.Abs("testdata/location_golden.txt")
	require.NoError(t, err)
	// Resolving symlinks, as in macOS's temp dir, gives the path that sq
	// gets from the working directory when it makes a relative path absolute.
	dir, err := filepath.EvalSymlinks(tu.TempDir(t))
	require.NoError(t, err)
	t.Chdir(dir)

	got := loccorpus.Connect(t, drivertype.SQLite, driver.ResolveSourceSecrets,
		func(src *source.Source) string {
			src = src.Clone()
			src.Location = src.Location.WithText(createFileIn(t, dir, src.Location.Reveal()))
			record := connectRecord(src)
			for _, d := range []string{dir, (&url.URL{Path: dir}).EscapedPath()} {
				record = strings.ReplaceAll(record, d, "<tmp>")
			}
			return record
		})
	golden.Check(t, goldenPath, got)
}

// createFileIn creates the database file that loc names, if it names one, and
// returns loc, with an absolute path that's outside dir moved into it. The
// working directory must be dir. The params of loc don't change.
func createFileIn(t *testing.T, dir, loc string) string {
	t.Helper()
	dsn, ok := strings.CutPrefix(loc, Prefix)
	if !ok {
		return loc
	}

	var path string
	if rest, isURI := strings.CutPrefix(dsn, "file:"); isURI {
		u, err := url.Parse(dsn)
		if err != nil || (u.Host != "" && u.Host != "localhost") {
			return loc // sq rejects it before it looks for a file.
		}
		if path = u.Path; u.Opaque != "" {
			if path, err = url.PathUnescape(u.Opaque); err != nil {
				return loc
			}
		}
		if strings.HasPrefix(path, "/") && !strings.HasPrefix(path, dir+"/") {
			// Insert dir in front of the path, after any "//authority".
			authority := ""
			if after, ok := strings.CutPrefix(rest, "//"); ok {
				i := strings.IndexByte(after, '/')
				require.GreaterOrEqual(t, i, 0, loc)
				authority, rest = "//"+after[:i], after[i:]
			}
			loc = Prefix + "file:" + authority + (&url.URL{Path: dir}).EscapedPath() + rest
			path = dir + path
		}
	} else {
		path, _, _ = strings.Cut(dsn, "?")
		if strings.HasPrefix(path, "/") && !strings.HasPrefix(path, dir+"/") {
			loc = Prefix + dir + dsn
			path = dir + path
		}
	}

	if path == "" || path == ":memory:" || strings.ContainsRune(path, 0) {
		return loc
	}
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	return loc
}

// connectRecord returns the golden entry of src, whose secrets are resolved.
func connectRecord(src *source.Source) string {
	modes := []struct {
		name string
		mode driver.AccessMode
	}{
		{"rw", driver.ModeReadWrite},
		{"ro", driver.ModeReadOnly},
		{"ro_explicit", driver.ModeReadOnlyExplicit},
	}

	var sb strings.Builder
	for _, m := range modes {
		dsn, err := connInput(src, m.mode)
		if err != nil {
			dsn = golden.ErrText(err)
		}
		fmt.Fprintf(&sb, "%s: %s\n", m.name, dsn)
	}
	return sb.String()
}
