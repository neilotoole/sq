package location_test

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
	"unicode"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/loccorpus"
)

func TestLoc_RegisterSecrets(t *testing.T) {
	const pg = drivertype.Pg
	testCases := []struct {
		typ      drivertype.Type
		loc      string
		refs     []string
		in, want string
	}{
		{
			pg, "postgres://alice:p%40ss1@db.example/sales", nil,
			"alice p@ss1 p%40ss1 db.example sales", "alice xxxxx xxxxx db.example sales",
		},
		{
			pg, "postgres://alice:p%40ss1@db.example:5432/sales",
			[]string{"alice", "p@ss1", "db.example", "5432", "sales"},
			"alice p@ss1 db.example:5432 sales", "alice xxxxx db.example:5432 sales",
		},
		{
			pg, "postgres://alice:p%40ss1@db.example:5432/sales",
			[]string{"db.example:5432"},
			"p@ss1 db.example:5432 (1.2.3.4)", "xxxxx db.example:5432 (1.2.3.4)",
		},
		{
			pg, "postgres://alice@db.example/sales?timezone=Mars/Base&x=Venus/9",
			[]string{"Mars/Base", "Venus/9"},
			"Mars/Base Venus/9", "Mars/Base xxxxx",
		},
		{
			pg, "postgres://alice@[::1]:1/d",
			[]string{"[::1]:1"},
			"dial tcp [::1]:1: refused", "dial tcp [::1]:1: refused",
		},
		{
			pg, "postgres://alice@staging.db.example/app_staging?sslrootcert=/Users/me/ca.crt",
			[]string{"staging", "/Users/me"},
			"app_staging staging.db.example /Users/me/x", "app_staging staging.db.example /Users/me/x",
		},
		{
			pg, "postgres://alice@db.example/sales?role=reader1&jit=on&work_mem=64&x=1234", nil,
			"reader1 on 64 1234", "xxxxx on 64 xxxxx",
		},
		{
			pg, "postgres://alice@db.example/sales?options=-c%20work_mem%3Dabc1%20-c%20jit%3Doff", nil,
			`-c work_mem=abc1 -c jit=off; "abc1" off`, `xxxxx; "xxxxx" off`,
		},
		{
			pg, `postgres://alice@h/d?options=-c%20work_mem%3Dalpha9%5C%20beta9%20--app.tok%3Dabc12`, nil,
			`"alpha9 beta9" "abc12"`, `"xxxxx" "xxxxx"`,
		},
		// The space has no backslash before it, so "cd34" isn't part of the setting.
		{
			pg, "postgres://alice@h/d?options=-c%20a.b%3Dab12%20cd34%20-e%20on%20alice", nil,
			"ab12 cd34 -e on alice", "xxxxx xxxxx -e on alice",
		},
		{
			pg, "postgres://alice@h/d?options=--search-path%3Dpublic", nil,
			"public.actor", "public.actor",
		},
		{
			pg, "postgres://alice@ep-cool-123.example/d?options=endpoint%3Dep-cool-123%20-c%20search_path%3Dpublic", nil,
			"ep-cool-123.example public.actor", "ep-cool-123.example public.actor",
		},
		{
			pg, "postgres://alice@db.example/sales?lock_timeout=postgres://u:hunter2@h/d", nil,
			`"postgres://u:hunter2@h/d" hunter2 u`, `"xxxxx" xxxxx u`,
		},
		{
			pg, "postgres://alice@h/d?work_mem=alpha%3A%2F%2Fu%3As%2523cret99%40h%2Fd", nil,
			"s#cret99 s%23cret99", "xxxxx xxxxx",
		},
		{pg, "postgres://alice:sales@db.example/sales", nil, "sales", "sales"},
		{
			pg, `host=db.example user=alice password='it\'s1' dbname=sales`, nil,
			`it's1 it\'s1 alice`, "xxxxx xxxxx alice",
		},
		{pg, "postgres://alice:h1,h2@h1,h2:1/d", nil, "h1,h2", "h1,h2"},
		{pg, "host=h1,h2 user=alice password=h2 dbname=sales", nil, "h1 h2 alice", "h1 h2 alice"},
		// A safe setting can still have a login in it.
		{
			pg, `postgres://alice@h/d?options=-c%20search_path%3Dx://u:alpha9%5C%20beta9@h2`, nil,
			`"x://u:alpha9 beta9@h2"`, `"x://u:xxxxx@h2"`,
		},
		// The placeholder is the whole location. A password that's also the user, or the word
		// "postgres", isn't masked.
		{
			pg, "postgres://alice:alice@h/d",
			[]string{"postgres://alice:alice@h/d"},
			"alice postgres", "alice postgres",
		},
		{
			pg, "postgres://alice:postgres@h/d",
			[]string{"postgres://alice:postgres@h/d"},
			"alice postgres", "alice postgres",
		},
		{
			pg, "postgres://alice:p%40ss1@h/d",
			[]string{"postgres://alice:p%40ss1@h/d"},
			"p@ss1 p%40ss1 p", "xxxxx xxxxx p",
		},

		// Ambiguous.
		{
			pg, "postgres://alice:2024/Winter9@db.example/sales", nil,
			"alice 2024 Winter9@db.example/sales Winter9", "xxxxx xxxxx xxxxx@xxxxx/xxxxx xxxxx",
		},
		{
			pg, "postgres://db.example?user=alice&password=hun1@ter2", nil,
			"db.example?user=alice&password=hun1 ter2 password sslmode",
			"xxxxx?user=xxxxx&password=xxxxx xxxxx password sslmode",
		},
		{
			pg, "postgres://h:hunter2/d",
			[]string{"postgres://h:hunter2/d"},
			"postgres://h:hunter2/d hunter2", "xxxxx xxxxx",
		},
		{
			pg, "postgres://alice:2024/Winter9@h/postgres?sslmode=disable&connect_timeout=10&jit=on", nil,
			"postgres sslmode connect_timeout=10 on", "postgres sslmode connect_timeout=10 on",
		},
		{
			pg, "postgres://alice:h%zz/p%2523ss9@h/d", nil,
			"p%2523ss9 p%23ss9", "xxxxx xxxxx",
		},
		// pgx rejects this.
		{pg, "postgres://alice@h/d?hunter2", nil, `"hunter2"`, `"xxxxx"`},

		// Drivers with no grammar.
		{
			drivertype.MySQL, "mysql://alice:p%40ss1@db.example/sales",
			[]string{"p@ss1"},
			"alice p@ss1 db.example sales", "alice xxxxx db.example sales",
		},
		{
			drivertype.MSSQL, "server=db.example;user id=alice;password=p@ss1",
			[]string{"p@ss1"},
			"alice p@ss1 db.example", "alice xxxxx db.example",
		},
		{
			drivertype.MSSQL, "server=db.example;port=1444;user id=alice;password=p@ss1",
			[]string{"db.example", "1444", "alice", "p@ss1"},
			"db.example:1444 alice p@ss1", "db.example:1444 alice xxxxx",
		},
		{
			drivertype.MySQL, "mysql://u:p%40hunter2pass!@h.example/d", nil,
			"p%40hunter2pass! p@hunter2pass!", "xxxxx xxxxx",
		},
		{
			drivertype.MySQL, "mysql://alice:2024/Winter9x%40db.example/sales", nil,
			"'Winter9x@db.example/sales'", "'xxxxx@xxxxx/xxxxx'",
		},
		{
			drivertype.DuckDB, "duckdb:///x/postgres:/u:hunter2pass@h.example/d",
			[]string{"postgres://u:hunter2pass@h.example/d"},
			"/x/postgres:/u:hunter2pass@h.example/d", "/x/postgres:/u:xxxxx@h.example/d",
		},
		{
			drivertype.SQLite, "sqlite3:///data/x/app.db?_auth_pass=k3y",
			[]string{"/data/x", "k3y"},
			"/data/x/app.db k3y", "/data/x/app.db xxxxx",
		},
		// ParseFields finds the database "Winter9" in this.
		{
			drivertype.MySQL, "mysql://alice:2024/Winter9#x@db.example/sales", nil,
			"mysql: unknown database 'Winter9'", "mysql: unknown database 'xxxxx'",
		},
		{drivertype.CSV, "/data/x/a.csv", []string{"/data/x"}, "/data/x/a.csv", "/data/x/a.csv"},
		{
			drivertype.CSV, "https://alice:hunter2@h.example/a.csv?token=tok12345", nil,
			"alice hunter2 tok12345 a.csv", "alice xxxxx xxxxx a.csv",
		},
		{
			drivertype.CSV, "https://h.example/a.csv?token=p%40tok!123", nil,
			"token=p%40tok!123", "token=xxxxx",
		},
		{drivertype.MySQL, "mysql://alice:sales@h/sales", nil, "sales mysql", "sales mysql"},
		// The value of a param ends at the "#", or doesn't, depending on who reads it.
		{
			drivertype.CSV, "https://h.example/a.csv?token=tok12#x9", nil,
			"tok12 tok12#x9", "xxxxx xxxxx",
		},
		// net/url rejects these two.
		{
			drivertype.CSV, "ftp://alice:hunter2%zz@h.example/a.csv", nil,
			"open ftp://alice:hunter2%zz@h.example/a.csv", "open ftp://alice:xxxxx@h.example/a.csv",
		},
		{
			drivertype.SQLite, `sqlite3://C:\data\app.db?_auth_pass=k3y`, nil,
			`C:\data\app.db k3y`, `C:\data\app.db xxxxx`,
		},
		// There's no "@", so the password is in place of the port.
		{drivertype.MySQL, "mysql://alice:hunter2/sales", nil, "alice hunter2", "alice xxxxx"},
	}

	for _, tc := range testCases {
		s := &secret.Scrubber{}
		location.ParseLiteral(tc.typ, tc.loc).RegisterSecrets(s, tc.refs)
		require.Equal(t, tc.want, s.Scrub(tc.in), "%s", tc.loc)
	}
}

// FuzzRegisterSecrets checks that if pgx accepts a location, no part of its password is
// in text that quotes what pgx read, unless Display shows it too.
func FuzzRegisterSecrets(f *testing.F) {
	templates := []string{
		"postgres://alice:PW@db.example/sakila",
		"postgres://PW@db.example/sakila",
		"postgres://db.example?user=alice&password=PW",
		"postgres://db.example:5432?user=alice&password=PW",
		"postgres://alice@db.example/sakila?PW",
		"postgres://alice@db.example/sakila?statement_timeout=postgres://u:PW@h/d",
		"postgres://alice@db.example/sakila?options=-c%20app.token%3DPW",
		"postgres://alice@db.example/sakila?options=-c%20app.token%3Dx%5C%20PW",
		"host=db.example user=alice password=PW dbname=sakila",
		"host=db.example user=alice password='PW' dbname=sakila",
		"host=db.example;user=alice;password=PW;dbname=sakila",
		"postgres://alice/PW@db.example/sakila",
	}
	for i := range templates {
		for _, pw := range []string{
			"hunter2", "hun1/ter2", "hun1@ter2", "hun1?x=ter2", "hun1#ter2", "hun1%40ter2", `hun1\ter2`,
			"0\n00A0", "\u200a00A0",
		} {
			f.Add(uint8(i), pw)
		}
	}
	loccorpus.Setup(f)

	f.Fuzz(func(t *testing.T, i uint8, pw string) {
		if len(pw) > 100 {
			return
		}
		text := strings.ReplaceAll(templates[int(i)%len(templates)], "PW", pw)
		cfg, err := pgconn.ParseConfig(text)
		if err != nil {
			return
		}

		loc := location.ParseLiteral(drivertype.Pg, text)
		s := &secret.Scrubber{}
		loc.RegisterSecrets(s, nil)
		got, shown := s.Scrub(quotePostgresConfig(cfg, text)), loc.Display()

		words := strings.FieldsFunc(pw, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		for _, word := range words {
			if len(word) < 4 || !strings.ContainsFunc(word, unicode.IsLetter) ||
				!strings.ContainsFunc(word, unicode.IsDigit) || strings.Contains(shown, word) {
				continue
			}
			require.NotContains(t, got, word, "%q, shown as %q", text, shown)
		}
	})
}

// quotePostgresConfig returns text that quotes loc, and each part of it that pgx read, in
// the ways that an error can.
func quotePostgresConfig(cfg *pgconn.Config, loc string) string {
	values := []string{loc, cfg.Password, cfg.User, cfg.Host, cfg.Database}
	for _, fallback := range cfg.Fallbacks {
		values = append(values, fallback.Host)
	}
	for name, value := range cfg.RuntimeParams {
		values = append(values, name, value)
	}

	var sb strings.Builder
	for _, v := range values {
		fmt.Fprintf(&sb, "a %s b, %q, `%s`, (%s), %s.\n", v, v, v, url.QueryEscape(v), url.PathEscape(v))
	}
	return sb.String()
}
