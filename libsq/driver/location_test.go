package driver_test

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

func TestLocationError(t *testing.T) {
	const known = "a known problem"
	libErr := errors.New("bad value 'hunter2'")
	fileErr := fmt.Errorf("can't read hunter2: %w",
		&fs.PathError{Op: "open", Path: "/hunter2", Err: syscall.ENOENT})
	noFile := syscall.ENOENT.Error()

	// The fake library rejects text that has any of these in it.
	rejects := func(parts ...string) func(string) bool {
		return func(text string) bool {
			for _, part := range parts {
				if strings.Contains(text, part) {
					return false
				}
			}
			return true
		}
	}

	testCases := []struct {
		typ     drivertype.Type
		loc     string
		libErr  error
		accepts func(string) bool
		want    string
	}{
		{drivertype.MySQL, "mysql://a@h/d?x=1&tls=hunter2&y=2", libErr, rejects("tls="), "invalid param {tls}"},
		{drivertype.MySQL, "mysql://a@h/d?tls=hunter2", libErr, rejects("tls="), "invalid param {tls}"},
		// The name is as it's typed.
		{drivertype.Oracle, "oracle://a@h:1/d?os%20user=hunter2", libErr, rejects("os%20user"), "invalid param {os%20user}"},
		{
			drivertype.MSSQL, "server=h; Packet Size = hunter2 ;uid=a", libErr, rejects("hunter2"),
			"invalid param {Packet Size}",
		},
		{drivertype.MSSQL, `server=h;uid="a=;b";encrypt="hunter2"`, libErr, rejects("hunter2"), ""},
		{drivertype.MSSQL, `odbc:server=h;encrypt={hunter2};uid=a`, libErr, rejects("hunter2"), "invalid param {encrypt}"},
		// It can be either of these, so it's the first.
		{
			drivertype.MSSQL, "sqlserver://a@h?database=x&Database=hunter2", libErr,
			func(text string) bool { return strings.Count(strings.ToLower(text), "database=") < 2 },
			"invalid param {database}",
		},
		// There's no param without which the library accepts these.
		{drivertype.MySQL, "mysql://a@h/d?tls=hunter2&loc=x", libErr, rejects("tls=", "loc="), ""},
		{drivertype.MySQL, "mysql://a@h/d?x=1", libErr, rejects("mysql"), ""},
		{drivertype.MySQL, "mysql://a@h/d", nil, rejects("mysql"), ""},
		// A param with no "=" can be part of a password.
		{drivertype.Oracle, "oracle://a@h:1/d?hunter2", libErr, rejects("hunter2"), ""},
		{drivertype.MySQL, "mysql://a@h/d?tls", libErr, rejects("tls"), ""},
		// It's ambiguous.
		{drivertype.Oracle, "oracle://a:12?hunter2=x@h:1/d", libErr, rejects("hunter2"), ""},
		{drivertype.MySQL, "mysql://a:p?tls=b@c:pw@h/d?loc=hunter2", libErr, rejects("loc"), "invalid port at byte 11"},
		// It doesn't parse.
		{drivertype.MySQL, "mysql://a:hunter2/x?tls=y", libErr, rejects("tls="), "invalid port at byte 11"},
		{drivertype.MySQL, "a:hunter2@tcp(h)/d", libErr, rejects("a"), "doesn't start with 'mysql://'"},
		// Known text comes first.
		{drivertype.MySQL, "mysql://a:hunter2/x?tls=y", errors.New(known), rejects("tls="), known},
		{
			drivertype.MySQL, "mysql://a@h/d?tls=hunter2", fmt.Errorf("%s: hunter2", known),
			rejects("tls="), "invalid param {tls}",
		},
		// A file.
		{
			drivertype.Oracle, "oracle://a@h:1/d?wallet=/hunter2", fileErr,
			rejects("wallet"), "invalid param {wallet}: " + noFile,
		},
		{drivertype.Oracle, "oracle://a@h:1/d?wallet=/hunter2", fileErr, rejects("oracle"), ""},
		{drivertype.Rqlite, "rqlite://a:hunter2@h/d?level=x", libErr, rejects("level"), "invalid param {level}"},
		// The location has no param {level}, because the login can hide it, or there's no driver.
		{drivertype.DuckDB, "duckdb://a:hunter2@h/d?level=x", libErr, rejects("level"), ""},
		{drivertype.None, "a:hunter2", libErr, rejects("a"), ""},
	}
	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.loc), func(t *testing.T) {
			src := &source.Source{Handle: "@h", Location: location.ParseLiteral(tc.typ, tc.loc)}
			err := driver.LocationError(src, tc.libErr, tc.accepts, "another problem", known)
			want := "source @h: invalid " + tc.typ.String() + " location"
			if tc.want != "" {
				want += ": " + tc.want
			}
			require.EqualError(t, err, want)
			require.NotContains(t, fmt.Sprintf("%+v", err), "hunter2")
			require.False(t, tc.libErr != nil && errors.Is(err, tc.libErr))
			require.NotErrorIs(t, err, fs.ErrNotExist)
		})
	}
}
