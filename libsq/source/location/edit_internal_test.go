package location

import (
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/drivertype"
)

func TestLoc_WithoutLogin(t *testing.T) {
	testCases := []struct {
		typ        drivertype.Type
		text, want string
	}{
		{drivertype.Pg, "postgres://alice:${env:PW}@h/d?sslmode=require", "postgres://h/d?sslmode=require"},
		{drivertype.Pg, "postgres://${env:LOGIN}@h1,h2/d", "postgres://h1,h2/d"},
		{drivertype.MySQL, "mysql://alice:p@ss@h/d", "mysql://h/d"},
		{drivertype.CSV, "https://alice@h/x.csv", "https://h/x.csv"},
		{drivertype.Pg, "postgres://h/d", "postgres://h/d"},
		{drivertype.Pg, "host=h user=alice", "host=h user=alice"},
		{drivertype.SQLite, "sqlite3:///data/a@b.db", "sqlite3:///data/a@b.db"},
		{drivertype.MySQL, "mysql://alice:hunter2@h:x/d", "mysql://alice:hunter2@h:x/d"}, // It isn't valid.
	}
	for _, tc := range testCases {
		require.Equal(t, tc.want, Parse(tc.typ, tc.text).WithoutLogin().Reveal())
	}
}

func TestLoc_WithDatabase(t *testing.T) {
	for _, tc := range []struct {
		loc  string
		name string
		want string
	}{
		{"postgres://alice:p?s@h/old?sslmode=disable", "new", "postgres://alice:p?s@h/new?sslmode=disable"},
		{"postgres://alice@h?sslmode=disable", "new", "postgres://alice@h/new?sslmode=disable"},
		{"postgres://alice@h", "a/b?c%d e$", "postgres://alice@h/a%2Fb%3Fc%25d%20e$"},
		{"postgresql://h1:1,[::1]:2/", "new", "postgresql://h1:1,[::1]:2/new"},
		{"postgres://h/ old ?a=1", " é ", "postgres://h/%20%C3%A9%20?a=1"},

		// Only the path changes, so a param can still name another database.
		{"postgres://h/old?dbname=x&database=y", "new", "postgres://h/new?dbname=x&database=y"},
		{"postgres://h?dbname=/x", "new", "postgres://h/new?dbname=/x"},
	} {
		loc := ParseLiteral(drivertype.Pg, tc.loc)
		got, err := loc.WithDatabase(tc.name)
		require.NoError(t, err, tc.loc)
		require.Equal(t, ParseLiteral(drivertype.Pg, tc.want), got, tc.loc)
		require.Equal(t, tc.loc, loc.Reveal()) // It's a copy.
	}

	// In a template, "$$" stands for "$".
	got, err := Parse(drivertype.None, "postgres://alice@h").WithDatabase("e$")
	require.NoError(t, err)
	require.Equal(t, Parse(drivertype.None, "postgres://alice@h/e$$"), got)
}

func TestLoc_EditParams(t *testing.T) {
	keep := func(_, value string) (string, bool) { return value, true }
	remove := func(string, string) (string, bool) { return "", false }

	for _, tc := range []struct {
		name string
		loc  string
		edit func(key, value string) (string, bool)
		add  []string
		want string
	}{
		{
			name: "remove_change_add",
			loc:  "postgres://h/d?a=1&connect_timeout=5&options=-c%20x%3Dy&b=%41",
			edit: func(key, value string) (string, bool) {
				if key == "options" {
					value = "-c z=1 2"
				}
				return value, key != "connect_timeout"
			},
			add:  []string{"connect_timeout=10"},
			want: "postgres://h/d?a=1&options=-c%20z%3D1%202&b=%41&connect_timeout=10",
		},
		{name: "remove_all", loc: "postgres://h/d?a=1&b=2", edit: remove, want: "postgres://h/d"},
		{name: "remove_all_no_database", loc: "postgres://h?a=1", edit: remove, want: "postgres://h"},
		{name: "no_params", loc: "postgres://h/d?", edit: keep, want: "postgres://h/d"},
		{
			name: "add_no_database", loc: "postgres://h", edit: keep, add: []string{"connect_timeout=10"},
			want: "postgres://h/?connect_timeout=10",
		},
		{
			name: "add_empty_database", loc: "postgres://h/", edit: keep, add: []string{"a=1", "b=2"},
			want: "postgres://h/?a=1&b=2",
		},
		{
			// Without the "/", the text before the "@" would be the userinfo.
			name: "at_sign_in_param",
			loc:  "postgres://h?search_path=/x&password=p@ss",
			edit: func(key, value string) (string, bool) { return value, key != "search_path" },
			want: "postgres://h/?password=p@ss",
		},
		{
			name: "text_as_typed", loc: "postgres://u:p?w@h1:1,[::1]/d#e? a =%7e+& b%62= x &",
			edit: keep, want: "postgres://u:p?w@h1:1,[::1]/d#e? a =%7e+& b%62= x ",
		},
		{
			name: "encode",
			loc:  "postgres://h/d?%61=1",
			edit: func(string, string) (string, bool) { return "+ &=%#$@/\né\xff", true },
			want: "postgres://h/d?%61=%2B%20%26%3D%25%23$%40%2F%0A%C3%A9%FF",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loc := ParseLiteral(drivertype.Pg, tc.loc)
			got, err := loc.EditParams(tc.edit, tc.add...)
			require.NoError(t, err)
			require.Equal(t, ParseLiteral(drivertype.Pg, tc.want), got)
			require.Equal(t, tc.loc, loc.Reveal()) // It's a copy.
		})
	}
}

// TestLoc_EditParams_Decoded checks that edit gets the names and values that pgx
// reads after sq resolves the location.
func TestLoc_EditParams_Decoded(t *testing.T) {
	const text = "postgres://h/d?db%6Eame= a%20b &database=c+d&x$$y=a$$b&z=%24%24$%24$"
	got := url.Values{}
	collect := func(key, value string) (string, bool) {
		got.Add(key, value)
		return value, true
	}

	loc := Parse(drivertype.Pg, text)
	edited, err := loc.EditParams(collect)
	require.NoError(t, err)
	require.Equal(t, loc, edited)
	require.Equal(t, url.Values{"dbname": {"a b"}, "database": {"c+d"}, "x$y": {"a$b"}, "z": {"$$$$$"}}, got)

	got = url.Values{}
	loc = ParseLiteral(drivertype.Pg, text)
	edited, err = loc.EditParams(collect)
	require.NoError(t, err)
	require.Equal(t, loc, edited)
	require.Equal(t, url.Values{"dbname": {"a b"}, "database": {"c+d"}, "x$$y": {"a$$b"}, "z": {"$$$$$"}}, got)
}

func TestLoc_EditParams_TemplateDollar(t *testing.T) {
	appendX := func(_, value string) (string, bool) { return value + "x", true }
	for text, want := range map[string]string{
		"postgres://h/d?options=a$$b":   "postgres://h/d?options=a$$bx",
		"postgres://h/d?options=a%24$c": "postgres://h/d?options=a$$$$cx",
	} {
		got, err := Parse(drivertype.Pg, text).EditParams(appendX)
		require.NoError(t, err)
		require.Equal(t, Parse(drivertype.Pg, want), got)
	}

	got, err := ParseLiteral(drivertype.Pg, "postgres://h/d?options=a$$b").EditParams(appendX)
	require.NoError(t, err)
	require.Equal(t, ParseLiteral(drivertype.Pg, "postgres://h/d?options=a$$bx"), got)
}

// TestLoc_Edit_Error checks which locations can't be edited, and that the error
// doesn't quote them.
func TestLoc_Edit_Error(t *testing.T) {
	const (
		notURL      = "can't change location: not a Postgres URL"
		placeholder = "can't change location: it has a placeholder"
		invalid     = "invalid postgres location: "
	)
	for _, tc := range []struct {
		loc  Loc
		want string
	}{
		{Parse(drivertype.Pg, "postgres://alice@h/${env:DB}"), placeholder},
		{Parse(drivertype.Pg, "postgres://h/d?${env:PARAMS}"), placeholder},
		{Parse(drivertype.Pg, "postgres://alice:hunter2${env:AT}/db"), placeholder},
		{ParseLiteral(drivertype.Pg, "postgres://alice:hunter2/sakila"), invalid + "invalid port at byte 18"},
		{Parse(drivertype.Pg, "postgres://h/${env:hunter2"), invalid + "malformed placeholder"},
		{ParseLiteral(drivertype.Pg, "host=h dbname=old password=hunter2"), notURL},
		{ParseLiteral(drivertype.Pg, "host=h dbname=postgres://hunter2"), notURL},
		{Parse(drivertype.Pg, "${env:DSN}"), notURL},
		{ParseLiteral(drivertype.MySQL, "mysql://alice@h/old"), notURL},
		{Loc{}, notURL},
	} {
		text := tc.loc.Reveal()
		got, err := tc.loc.WithDatabase("new")
		require.EqualError(t, err, tc.want, text)
		require.True(t, got.IsZero(), text)

		got, err = tc.loc.EditParams(func(string, string) (string, bool) {
			t.Errorf("edit was called: %s", text)
			return "", false
		}, "a=1")
		require.EqualError(t, err, tc.want, text)
		require.True(t, got.IsZero(), text)
	}

	// A resolved location has no placeholders.
	got, err := ParseLiteral(drivertype.Pg, "postgres://alice:${env:PW}@h").WithDatabase("new")
	require.NoError(t, err)
	require.Equal(t, "postgres://alice:${env:PW}@h/new", got.Reveal())
}

// TestLoc_Edit_Pgx checks that pgx reads back each name and value that's encoded.
func TestLoc_Edit_Pgx(t *testing.T) {
	var all []byte
	for c := 1; c < 256; c++ {
		all = append(all, byte(c))
	}
	want := string(all)

	loc, err := ParseLiteral(drivertype.Pg, "postgres://alice:p?w@h?application_name=x").WithDatabase(want)
	require.NoError(t, err)
	loc, err = loc.EditParams(func(string, string) (string, bool) { return want, true })
	require.NoError(t, err)
	cfg, err := pgconn.ParseConfig(loc.Reveal())
	require.NoError(t, err)
	require.Equal(t, want, cfg.Database)
	require.Equal(t, want, cfg.RuntimeParams["application_name"])
	require.Equal(t, "p?w", cfg.Password)
	require.Equal(t, "h", cfg.Host)
}
