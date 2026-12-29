package sqlite3

import (
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/loccorpus"
)

func TestConnParams_Classified(t *testing.T) {
	for key := range (&driveri{}).ConnParams() {
		require.NotEqual(t, location.ParamUnlisted, location.ClassifyParam(drivertype.SQLite, key), key)
	}
}

// FuzzLocation_SQLite checks that location.Loc reads a location as the driver does, and that it
// doesn't show the value of a param, unless it's safe. It doesn't open anything.
func FuzzLocation_SQLite(f *testing.F) {
	for _, seed := range []string{
		"sqlite3:///x.db",
		"sqlite3://:memory:?cache=shared",
		"sqlite3://C:\\x.db?_fk=1",
		"sqlite3:///x.db?_auth_user=alice&_auth_pass=hunter2&foo=hunter3",
		"sqlite3:///a#b.db?_loc=UTC#hunter2&x=1?y",
		"sqlite3:///x.db?_Auth%5FPass=hunter2&_timeout=9&&hunter3",
		"sqlite3://file:/a%20b.db?_txlock=deferred&vfs=unix",
		"sqlite3://file:x.db?_auth_salt=hunter2#frag",
		"sqlite3://file:///Users/a@b.com/x.db?psow=1",
		"sqlite3://file:/a#b?_auth_pass=hunter2",
		"sqlite3://file::memory:?_auth_pass=a+b%2Bcd",
		"sqlite3://alice:hun/ter2@h/d",
		"sqlite3:///data/server=db;uid=alice;pwd=hunter2",
		"sqlite3:///data/10:30@home.db?=1",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, text string) {
		dsn, err := dsnFromLocation(text)
		if err != nil || strings.Contains(text, "\x00") {
			return // The path of a file can't have a NUL.
		}
		// It's an error if the location says that the file must exist, and it doesn't.
		uri, err := connDSN("@h", dsn, driver.ModeReadWrite)
		if err != nil {
			return
		}
		// The query of uri isn't always the same as that of the location: connDSN can change
		// "cache", and add "_txlock".
		dsnPath, query, _ := strings.Cut(dsn, "?")
		query, _, _ = strings.Cut(query, "#")
		loccorpus.CheckFile(t, drivertype.SQLite, text, Prefix+dsnPath, query)

		if strings.HasPrefix(dsn, "file:") && strings.Contains(dsnPath, "#") {
			return // To net/url, what follows the "#" is a fragment, so there are no params.
		}
		_, uriQuery, _ := strings.Cut(uri, "?")
		uriQuery, _, _ = strings.Cut(uriQuery, "#")
		got, err := url.ParseQuery(query)
		require.NoError(t, err, "%q", text)
		want, err := url.ParseQuery(uriQuery) // As go-sqlite3 does.
		require.NoError(t, err, "%q", text)
		if got.Get("_txlock") == "" {
			got.Del("_txlock")
			want.Del("_txlock")
		}
		got.Del("cache")
		want.Del("cache")
		require.Equal(t, want, got, "%q", text)

		if strings.HasPrefix(dsn, "file:") || !strings.HasPrefix(uri, "file:") {
			return // The path is dsnPath as it is.
		}
		u, err := url.Parse(uri)
		require.NoError(t, err)
		uriPath := u.Path
		if u.Opaque != "" {
			uriPath, err = url.PathUnescape(u.Opaque)
			require.NoError(t, err)
		}
		// On Windows, connDSN puts a "/" before the drive.
		noSlash := func(s string) string { return strings.TrimPrefix(filepath.ToSlash(s), "/") }
		require.Equal(t, noSlash(uriPath), noSlash(dsnPath), "%q", text)
	})
}
