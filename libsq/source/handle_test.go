package source_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

// isValidGroupTests seeds both TestIsValidGroup and FuzzHandle.
var isValidGroupTests = []struct {
	in    string
	valid bool
}{
	{"", true},
	{" ", false},
	{"/", true},
	{"//", false},
	{"prod", true},
	{"/prod", false},
	{"prod/", false},
	{"prod/user", true},
	{"prod/user/", false},
	{"prod/user/pg", true},
	{"pr_od", true},
}

func TestIsValidGroup(t *testing.T) {
	for i, tc := range isValidGroupTests {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			gotValid := source.IsValidGroup(tc.in)
			require.Equal(t, tc.valid, gotValid)
		})
	}
}

// validHandleTests seeds both TestValidHandle and FuzzHandle.
var validHandleTests = []struct {
	in      string
	wantErr bool
}{
	{in: "", wantErr: true},
	{in: "  ", wantErr: true},
	{in: "handle", wantErr: true},
	{in: "@", wantErr: true},
	{in: "1handle", wantErr: true},
	{in: "@ handle", wantErr: true},
	{in: "@handle ", wantErr: true},
	{in: "@handle#", wantErr: true},
	{in: "@1handle", wantErr: true},
	{in: "@1", wantErr: true},
	{in: "@?handle", wantErr: true},
	{in: "@?handle#", wantErr: true},
	{in: "@ha\nndle", wantErr: true},
	{in: "@group/handle"},
	{in: "@group/sub/sub2/handle"},
	{in: "@group/handle"},
	{in: "@group/", wantErr: true},
	{in: "@group/wub/", wantErr: true},
	{in: "@handle"},
	{in: "@handle1"},
	{in: "@h1"},
	{in: "@h_"},
	{in: "@h__1"},
	{in: "@h__1__a___"},
}

func TestValidNewHandle(t *testing.T) {
	for _, handle := range []string{"@in", "@active", "@stdin/archive"} {
		require.NoError(t, source.ValidHandle(handle))
		require.ErrorContains(t, source.ValidNewHandle(handle), "handle reserved for system use")
	}
	require.NoError(t, source.ValidNewHandle("@prod/active"))
	require.EqualError(t, source.ValidNewHandle("@bad-name"), source.ValidHandle("@bad-name").Error())
}

func TestValidHandle(t *testing.T) {
	for i, tc := range validHandleTests {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			gotErr := source.ValidHandle(tc.in)
			if tc.wantErr {
				require.Error(t, gotErr)
			} else {
				require.NoError(t, gotErr)
			}
		})
	}
}

// TestValidHandle_ErrorMessages pins the specific diagnostic text
// for each invalid-handle category. The error needs to name the
// offending part so users can self-correct; "invalid handle: <s>"
// alone is not enough.
func TestValidHandle_ErrorMessages(t *testing.T) {
	testCases := []struct {
		in   string
		want string // substring that must appear in the error
	}{
		{in: "", want: "empty"},
		{in: "  ", want: "whitespace"},
		{in: "handle", want: "must start with '@'"},
		{in: "@", want: "no name after '@'"},
		{in: "@1handle", want: `must start with a letter`},
		{in: "@_handle", want: `must start with a letter`},
		{in: "@sakila/1bad", want: `segment "1bad" must start with a letter`},
		{in: "@sakila/local/pg-keyring1", want: `illegal character "-"`},
		{in: "@sakila/local/pg-keyring1", want: `letters, digits, and underscore`},
		{in: "@sakila/", want: "empty segment"},
		{in: "@sakila//x", want: "empty segment"},
		{in: "@sakila/x.y", want: `illegal character "."`},
	}
	for _, tc := range testCases {
		t.Run(tc.in+" => "+tc.want, func(t *testing.T) {
			err := source.ValidHandle(tc.in)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.want,
				"diagnostic should explain why %q is invalid", tc.in)
		})
	}
}

// TestValidGroup_ErrorMessages mirrors TestValidHandle_ErrorMessages
// for groups: the leading '@' is rejected, illegal chars and empty
// segments still surface their specifics.
func TestValidGroup_ErrorMessages(t *testing.T) {
	testCases := []struct {
		in   string
		want string
	}{
		{in: "@prod", want: "leading '@' is reserved for handles"},
		{in: "prod-x", want: `illegal character "-"`},
		{in: "prod//x", want: "empty segment"},
		{in: "1prod", want: "must start with a letter"},
	}
	for _, tc := range testCases {
		t.Run(tc.in+" => "+tc.want, func(t *testing.T) {
			err := source.ValidGroup(tc.in)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.want)
		})
	}
}

// TestSuggestHandle_FromPlaceholder verifies the per-scheme handle
// derivation for bare-placeholder Locations. The goal: a non-ugly
// default for `sq add '${env:FOO}'` and friends, without consulting
// the resolver (which would make the suggestion machine-dependent).
func TestSuggestHandle_FromPlaceholder(t *testing.T) {
	testCases := []struct {
		loc  string
		want string // expected handle (with no active group set)
	}{
		// env: name verbatim, lowercased. No suffix-stripping —
		// the user's discriminators (_PROD, _DEV) must survive.
		{loc: "${env:PBDSN}", want: "@pbdsn"},
		{loc: "${env:SAKILA_DSN}", want: "@sakila_dsn"},
		{loc: "${env:SAKILA_DSN_PROD}", want: "@sakila_dsn_prod"},
		{loc: "${env:DB}", want: "@db"},
		{loc: "${env:already_lower}", want: "@already_lower"},

		// file: basename without extension. Drops the trailing
		// extension structurally (matches existing ./actor.csv
		// behavior), but does not interpret the user's name.
		{loc: "${file:./pg.dsn}", want: "@pg"},
		{loc: "${file:/etc/sq/sakila.dsn}", want: "@sakila"},
		{loc: "${file:~/secrets/db}", want: "@db"},
		{loc: "${file:/abs/path/Sakila.DSN}", want: "@sakila"},

		// op://<vault>/<item>/[<section>/]<field> — the item slot
		// is the identity-bearing segment.
		{loc: "${op://Private/sakila/dsn}", want: "@sakila"},
		{loc: "${op://Private/sakila/Custom/password}", want: "@sakila"},

		// pass://<store-path>: last path segment.
		{loc: "${pass://db/sakila}", want: "@sakila"},
		{loc: "${pass://sakila}", want: "@sakila"},
		{loc: "${pass://db/Sakila-PG}", want: "@sakila_pg"},

		// vault path: last segment, fragment stripped.
		{loc: "${vault:secret/data/sakila}", want: "@sakila"},
		{loc: "${vault:secret/data/sakila#password}", want: "@sakila"},

		// keyring legacy handle-encoded form — extract handle name.
		{loc: "${keyring:@sakila/conn_str}", want: "@sakila"},
		{loc: "${keyring:@prod_db/password}", want: "@prod_db"},

		// Names containing runes illegal in handles (hyphens, dots,
		// spaces) must be sanitized to underscore, matching the URL
		// branch of SuggestHandle. Without this, the suggested handle
		// fails ValidHandle and the add aborts.
		{loc: "${file:/secrets/pg-prod.dsn}", want: "@pg_prod"},
		{loc: "${file:/secrets/my db.dsn}", want: "@my_db"},
		{loc: "${env:MY-DSN}", want: "@my_dsn"},
		{loc: "${op://Private/sakila-pg/dsn}", want: "@sakila_pg"},
		{loc: "${vault:secret/data/pg.prod}", want: "@pg_prod"},

		// Non-ASCII letters are also illegal in handles (the handle
		// grammar is ASCII [a-zA-Z][a-zA-Z0-9_]*), so they sanitize to
		// underscore too.
		{loc: "${file:/secrets/börse.dsn}", want: "@b_rse"},
		{loc: "${env:CAFÉ_DSN}", want: "@caf__dsn"},

		// keyring opaque (Crockford) — falls through to the generic
		// path, which produces the existing "h"-prefixed ugly form.
		// We don't try to make this pretty; rare hand-crafted case.
		{loc: "${keyring:j2k7m3pxtz}", want: "@h__keyring_j2k7m3pxtz_"},

		// Note: the cloud-SM schemes sketched in the design doc
		// (AWS Secrets Manager, GCP Secret Manager, Azure Key Vault)
		// are not exercised here. The placeholder grammar currently
		// requires [a-z][a-z0-9]* scheme names — no hyphens — so a
		// hyphenated scheme like "aws-sm" would be rejected by the
		// parser anyway. When those schemes land they'll either pick
		// hyphen-free names or the grammar will be widened; handle
		// suggestions will be added then.
		//
		// Composition Locations (placeholders embedded inside a
		// literal URL, e.g. postgres://...:${env:PW}@host/db) are
		// also not covered here: location.ParseFields rejects them with
		// "invalid userinfo" — a pre-existing limitation independent
		// of this branch. Users with composition Locations need to
		// pass --handle today.
	}

	for _, tc := range testCases {
		t.Run(tc.loc, func(t *testing.T) {
			coll := &source.Collection{}
			got, err := source.SuggestHandle(coll, drivertype.None, tc.loc)
			require.NoError(t, err)
			require.Equal(t, tc.want, got,
				"placeholder-derived handle for %q", tc.loc)
		})
	}
}

// suggestHandleTests seeds both TestSuggestHandle and
// FuzzSuggestHandle.
var suggestHandleTests = []struct {
	typ   drivertype.Type
	loc   string
	want  string
	taken []string
}{
	{
		loc:  "/path/to/actor@home.csv",
		want: "@actor_home",
	},
	{
		loc:  "https://example.test/actor@home.csv",
		want: "@actor_home",
	},
	{
		loc:  "https://[2001:db8::1]/report@home.csv",
		want: "@report_home",
	},
	{
		loc:  "https://[2001:db8::1]:8443/report@home.csv",
		want: "@report_home",
	},
	{
		loc:  "https://reader@[2001:db8::1]/report@home.csv",
		want: "@report_home",
	},
	{
		loc:  "postgres://app@db.example:5432/sakila?application_name=worker@batch",
		want: "@sakila",
	},
	{
		loc:  "postgres://app@db.example:5432/sakila?application_name=worker%40batch",
		want: "@sakila",
	},
	{
		loc:  "https://[2001:db8::1]/report.csv?contact=team%40example.test",
		want: "@report",
	},
	{
		loc:  "https://alice:pass%2Fword@example.test:8443/actor.csv",
		want: "@actor",
	},
	{
		loc:  "postgres://alice:${file:/dir/pw}@db.test/sakila",
		want: "@sakila",
	},
	{
		typ:  drivertype.CSV,
		loc:  "/path/to/actor.csv",
		want: "@actor",
	},
	{
		typ:  drivertype.None,
		loc:  "/path/to/actor.csv",
		want: "@actor",
	},
	{
		typ:  drivertype.XLSX,
		loc:  "/path/to/sakila.xlsx",
		want: "@sakila",
	},
	{
		typ:  drivertype.XLSX,
		loc:  "/path/to/123_sakila.xlsx",
		want: "@h123_sakila",
	},
	{
		typ:  drivertype.XLSX,
		loc:  "/path/to/__sakila.xlsx",
		want: "@h__sakila",
	},
	{
		typ:  drivertype.XLSX,
		loc:  "/path/to/sakila.something.xlsx",
		want: "@sakila_something",
	},
	{
		typ:  drivertype.XLSX,
		loc:  "/path/to/😀abc123😀",
		want: "@h_abc123_",
	},
	{
		typ:  drivertype.None,
		loc:  "/path/to/sakila.xlsx",
		want: "@sakila",
	},
	{
		typ:   drivertype.XLSX,
		loc:   "/path/to/sakila.xlsx",
		want:  "@sakila2",
		taken: []string{"@sakila", "@sakila1"},
	},
	{
		typ:  drivertype.SQLite,
		loc:  "sqlite3:///path/to/sakila.db",
		want: "@sakila",
	},
	{
		typ:  drivertype.None,
		loc:  "sqlite3:///path/to/sakila.db",
		want: "@sakila",
	},
	{
		typ:  drivertype.SQLite,
		loc:  "/path/to/sakila.db",
		want: "@sakila",
	},
	{
		typ:  drivertype.MSSQL,
		loc:  "sqlserver://sakila_p_ssW0rd@localhost?database=sakila",
		want: "@sakila",
	},
	{
		typ:  drivertype.None,
		loc:  "sqlserver://sakila_p_ssW0rd@localhost?database=sakila",
		want: "@sakila",
	},
	{
		typ:   drivertype.None,
		loc:   "sqlserver://sakila_p_ssW0rd@localhost?database=sakila",
		want:  "@sakila2",
		taken: []string{"@sakila"},
	},
	{
		typ:  drivertype.Pg,
		loc:  "postgres://sakila_p_ssW0rd@localhost/sakila",
		want: "@sakila",
	},
	{
		typ:  drivertype.None,
		loc:  "postgres://sakila_p_ssW0rd@localhost/sakila",
		want: "@sakila",
	},
	{
		typ:  drivertype.Pg,
		loc:  "postgres://sakila_p_ssW0rd@localhost/sakila",
		want: "@sakila",
	},
	{
		typ:  drivertype.MySQL,
		loc:  "mysql://sakila_p_ssW0rd@localhost:3306/sakila",
		want: "@sakila",
	},
	{
		typ:  drivertype.None,
		loc:  "mysql://sakila_p_ssW0rd@localhost:3306/sakila",
		want: "@sakila",
	},
}

func TestSuggestHandle(t *testing.T) {
	for i, tc := range suggestHandleTests {
		t.Run(tu.Name(i, tc.typ, tc.loc), func(t *testing.T) {
			set := &source.Collection{}
			for i := range tc.taken {
				err := set.Add(&source.Source{
					Handle:   tc.taken[i],
					Location: location.Parse(drivertype.SQLite, "/tmp/taken.db"),
				})
				require.NoError(t, err)
			}

			got, err := source.SuggestHandle(set, tc.typ, tc.loc)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestSuggestHandle_AmbiguousUserinfo(t *testing.T) {
	const canary = "SqHandleCanary1816"
	for _, loc := range []string{
		"http://alice:1234/" + canary + "@host.csv",
		"hTtPs://alice:1234/" + canary + "%40host.csv",
		"https://alice:1234/" + canary + "?arg@host.csv",
		"postgres://alice:1234/" + canary + "#tail@db.test/sakila",
	} {
		handle, err := source.SuggestHandle(&source.Collection{}, drivertype.None, loc)
		require.NoError(t, err)
		require.Equal(t, "@source", handle)
	}
}

// TestSuggestHandle_Postgres checks that the handle has no part of a location that's
// masked, or that isn't a URL. Only a placeholder's name can be used.
func TestSuggestHandle_Postgres(t *testing.T) {
	const canary = "SqHandleCanary1816"
	for _, tc := range []struct{ loc, want string }{
		{"postgres://localhost?user=alice&password=x@" + canary, "@source"},
		{"postgres://alice:x@localhost/sakila?application_name=" + canary, "@sakila"},
		{"postgres://alice:" + canary + "@localhost:x/sakila", ""},
		{"postgres://alice%3A" + canary + "@localhost/sakila", "@source"},
		{"postgres://IAM%3Aalice:" + canary + "@localhost/dev", "@dev"},
		{"postgres://alice/" + canary + "@db.example:5432/sakila", "@source"},

		{"host=db;user=alice;password=" + canary, "@source"},
		{"host=db user=alice password=" + canary, "@source"},
		{"host=db user=alice password=" + canary + " dbname=${env:DB}", "@source"},
		{"host=db user=alice password=" + canary + " sslrootcert=C:/x", "@source"},
		{"host=db password=" + canary + " dbname=postgres://h/d", "@source"},
		{"${env:BASE}/" + canary, "@source"},
		{"${env:SCHEME}://alice:" + canary + "@h/d", "@source"},
		{"mysql://alice:x@localhost/" + canary, "@source"},

		{"${env:PG_DSN}", "@pg_dsn"},
		{"${keyring:abc}", "@h__keyring_abc_"},
	} {
		handle, err := source.SuggestHandle(&source.Collection{}, drivertype.Pg, tc.loc)
		require.Equal(t, tc.want, handle, tc.loc)
		if tc.want == "" {
			require.Error(t, err)
			require.NotContains(t, fmt.Sprintf("%+v", err), canary)
			continue
		}
		require.NoError(t, err)
	}
}

// TestSuggestHandle_Grammar checks that for a driver whose locations sq can parse, the handle has
// no part of a location that isn't one of the driver's URLs.
func TestSuggestHandle_Grammar(t *testing.T) {
	const placeholderURL = "${env:BASE}?user=alice&password=hunter2"
	for _, tc := range []struct {
		typ       drivertype.Type
		loc, want string
	}{
		{drivertype.Pg, placeholderURL, "@source"},
		{drivertype.MSSQL, placeholderURL, "@source"},
		{drivertype.MySQL, placeholderURL, "@source"},
		{drivertype.ClickHouse, placeholderURL, "@source"},
		{drivertype.Oracle, placeholderURL, "@source"},
		{drivertype.MSSQL, "server=db;user id=alice;password=hunter2", "@source"},
		{drivertype.MSSQL, "odbc:server=db;password=hunter2", "@source"},
		{drivertype.MSSQL, "postgres://alice:hunter2@h/d", "@source"},
		{drivertype.MySQL, "postgres://alice:hunter2@h/d", "@source"},
		{drivertype.MySQL, "alice:hunter2@tcp(h:3306)/sakila", "@source"},
		{drivertype.MySQL, "alice:hunter2:/x@tcp(h:3306)/sakila", "@source"},
		{drivertype.Oracle, "alice/hunter2@h", "@source"},
		// ClickHouse's library accepts a URL with no scheme.
		{drivertype.ClickHouse, "//alice:hunter2@h", "@source"},
		{drivertype.ClickHouse, "//alice:hunter2@h:9000/d", "@source"},

		{drivertype.Pg, "postgres://alice:pw@h/sakila", "@sakila"},
		{drivertype.MSSQL, "sqlserver://alice:pw@h?database=sakila", "@sakila"},
		{drivertype.MySQL, "mysql://alice:pw@h/sakila", "@sakila"},
		{drivertype.MySQL, "mysql://alice:${env:PW}@h/sakila", "@sakila"},
		{drivertype.MySQL, "mysql://${env:LOGIN}@h/sakila", "@sakila"},
		{drivertype.ClickHouse, "clickhouse://alice:pw@h/sakila", "@sakila"},
		{drivertype.ClickHouse, "http://alice:pw@h:8123/sakila", "@sakila"},
		{drivertype.Oracle, "oracle://alice:pw@h:1521/sakila", "@sakila"},
		{drivertype.MSSQL, "sqlserver://alice:pw@h?database=sakila#hunter2", "@sakila"},
		{drivertype.ClickHouse, "clickhouse://alice:pw@h:9000?database=sakila#hunter2", "@sakila"},
		{drivertype.MSSQL, "sqlserver://alice:pw@2001:db8::1234?database=sakila", "@sakila"},
		// go-sql-driver reads what follows the "%3F" as params.
		{drivertype.MySQL, "mysql://alice:pw@h:3306/sakila%3Fapp_token%3Dhunter2", "@source"},
		{drivertype.None, "mysql://alice:pw@h:3306/sakila%3Fapp_token%3Dhunter2", "@source"},

		{drivertype.MSSQL, "${env:SAKILA}", "@sakila"},
		{drivertype.MySQL, "${env:SAKILA}", "@sakila"},
		{drivertype.ClickHouse, "${env:SAKILA}", "@sakila"},
		{drivertype.Oracle, "${env:SAKILA}", "@sakila"},
		{drivertype.Oracle, "${keyring:abc}", "@h__keyring_abc_"},

		// It's the rest of a path, even though it has an "@".
		{drivertype.CSV, "${env:DIR}/me@corp.com/actor.csv", "@actor"},
		{drivertype.None, "${env:DIR}/me@corp.com/actor.csv", "@actor"},
		{drivertype.CSV, "${env:BASE}ter2@h/a.csv", "@source"},
		{drivertype.CSV, "/data/host=db password=hunter2", "@source"},
		{drivertype.DuckDB, "duckdb://https://h/me@1.2/x.duckdb", "@x"},

		{drivertype.None, placeholderURL, "@source"},
		{drivertype.None, "host=db password=hunter2 dbname=${env:DB}", "@source"},
		{drivertype.None, "alice:hunter2@${env:H}", "@source"},
		{drivertype.None, "//alice:hunter2@${env:H}", "@source"},
		{drivertype.None, "${env:DIR}/actor.csv", "@actor"},
		{drivertype.None, "${env:DIR}\\me@corp.com/actor.csv", "@actor"},
		{drivertype.None, "/a=b.csv", "@a_b"},
		{drivertype.None, "a=b.csv", "@source"},
		{drivertype.Cassandra, "cassandra://h/ks", "@ks"},
		{drivertype.Cassandra, "alice:hunter2@h/ks", "@source"},
		{drivertype.Rqlite, "rqlite://h:4001/ks#hunter2", "@ks"},
		{drivertype.Databricks, "databricks://token:x@h:443/sql?catalog=main#hunter2", "@source"},
	} {
		t.Run(tu.Name(tc.typ, tc.loc), func(t *testing.T) {
			handle, err := source.SuggestHandle(&source.Collection{}, tc.typ, tc.loc)
			require.NoError(t, err)
			require.Equal(t, tc.want, handle)
		})
	}

	// A URL that's invalid is still an error.
	_, err := source.SuggestHandle(&source.Collection{}, drivertype.MySQL, "mysql://alice:hunter2@h:x/d")
	require.ErrorContains(t, err, "parse location")
	require.NotContains(t, err.Error(), "hunter2")
}

func TestSuggestHandle_AmbiguousUserinfoInGroup(t *testing.T) {
	coll := &source.Collection{}
	for _, h := range []string{"@prod/source", "@prod/source2/actor"} {
		require.NoError(t, coll.Add(&source.Source{
			Handle: h, Location: location.Parse(drivertype.CSV, "/tmp/actor.csv"),
		}))
	}
	require.NoError(t, coll.SetActiveGroup("prod"))
	handle, err := source.SuggestHandle(coll, drivertype.CSV, "https://example.test:8443/report@home.csv")
	require.NoError(t, err)
	require.Equal(t, "@prod/source3", handle)
}

func TestSuggestHandle_Databricks(t *testing.T) {
	const base = "databricks://token:dapiFAKE@dbc-1a2b3c4d-5e6f.cloud.databricks.com:443/sql/1.0/warehouses/abc"
	testCases := []struct {
		loc  string
		want string
	}{
		{loc: base + "?catalog=cat1&schema=sakila", want: "@cat1"},
		{loc: base, want: "@dbc_1a2b3c4d_5e6f"},
		{loc: base + "?schema=sakila", want: "@dbc_1a2b3c4d_5e6f"},
		{loc: "databricks://localhost:443/sql/1.0/warehouses/abc", want: "@localhost"},
		// net/url rejects a placeholder in the userinfo.
		{loc: "databricks://token:${env:DBX_PAT}@h:443/sql/1.0/warehouses/abc?catalog=c", want: "@c"},
		{
			loc:  "databricks://token:${env:DBX_PAT}@dbc-1a2b3c4d-5e6f.cloud.databricks.com:443/sql/1.0/warehouses/abc",
			want: "@dbc_1a2b3c4d_5e6f",
		},
	}
	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.want), func(t *testing.T) {
			got, err := source.SuggestHandle(&source.Collection{}, drivertype.None, tc.loc)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)

			got, err = source.SuggestHandle(&source.Collection{}, drivertype.Databricks, tc.loc)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestIsValidHandle(t *testing.T) {
	testCases := []struct {
		in    string
		valid bool
	}{
		{"", false},
		{"@handle", true},
		{"@h1", true},
		{"@1handle", false},
		{"handle", false},
		{"@group/handle", true},
		{"@", false},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			got := source.IsValidHandle(tc.in)
			require.Equal(t, tc.valid, got)
		})
	}
}

func TestValidGroup(t *testing.T) {
	testCases := []struct {
		in      string
		wantErr bool
	}{
		{"", false},         // root group is valid
		{"/", false},        // root group is valid
		{"prod", false},     // simple group
		{"prod/sub", false}, // nested group
		{" ", true},         // whitespace invalid
		{"//", true},        // double slash invalid
		{"/prod", true},     // leading slash invalid
		{"prod/", true},     // trailing slash invalid
		{"prod//sub", true}, // double slash invalid
		{"1prod", true},     // starts with digit
		{"@prod", true},     // @ not allowed
		{"prod sub", true},  // space not allowed
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.in), func(t *testing.T) {
			err := source.ValidGroup(tc.in)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestTable_String(t *testing.T) {
	testCases := []struct {
		tbl  source.Table
		want string
	}{
		{source.Table{Handle: "@sakila", Name: "actor"}, "@sakila.actor"},
		{source.Table{Handle: "@prod/db", Name: "users"}, "@prod/db.users"},
		{source.Table{Handle: "@src", Name: ""}, "@src."},
		{source.Table{Handle: "", Name: "tbl"}, ".tbl"},
	}

	for _, tc := range testCases {
		t.Run(tc.want, func(t *testing.T) {
			got := tc.tbl.String()
			require.Equal(t, tc.want, got)
		})
	}
}

func TestHandle2SafePath(t *testing.T) {
	testCases := []struct {
		handle string
		want   string
	}{
		{"@sakila", "sakila"},
		{"@prod/sakila", "prod__sakila"},
		{"@a/b/c/d", "a__b__c__d"},
		{"@handle_with_underscore", "handle_with_underscore"},
		{"", ""},
	}

	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.handle), func(t *testing.T) {
			got := source.Handle2SafePath(tc.handle)
			require.Equal(t, tc.want, got)
		})
	}
}

// parseTableHandleTests seeds both TestParseTableHandle and
// FuzzHandle.
var parseTableHandleTests = []struct {
	input  string
	valid  bool
	handle string
	table  string
}{
	{"@handle1", true, "@handle1", ""},
	{"  @handle1 ", true, "@handle1", ""},
	{"@handle1.tbl1", true, "@handle1", "tbl1"},
	{"  @handle1.tbl1  ", true, "@handle1", "tbl1"},
	{"@handle1 .tbl1", false, "", ""},
	{"@handle1. tbl1", false, "", ""},
	{"@handle1 . tbl1", false, "", ""},
	{".tbl1", true, "", "tbl1"},
	{" .tbl1 ", true, "", "tbl1"},
	{" ._tbl1 ", true, "", "_tbl1"},
	{"invalidhandle", false, "", ""},
	{"invalidhandle.tbl1", false, "", ""},
	{"invalidhandle.@tbl1", false, "", ""},
	{".invalid table", false, "", ""},
	{"", false, "", ""},
	{"  ", false, "", ""},
}

func TestParseTableHandle(t *testing.T) {
	for i, tc := range parseTableHandleTests {
		t.Run(fmt.Sprintf("[%d]__%s", i, tc.input), func(t *testing.T) {
			handle, table, err := source.ParseTableHandle(tc.input)
			if tc.valid {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
			assert.Equal(t, tc.handle, handle)
			assert.Equal(t, tc.table, table)
		})
	}
}

// TestParseTableHandle_extra covers the remaining ParseTableHandle
// branches (multi-period input).
func TestParseTableHandle_extra(t *testing.T) {
	// More than one period -> invalid.
	_, _, err := source.ParseTableHandle("@h.a.b")
	require.Error(t, err)
}

// TestSuggestHandle_extra covers SuggestHandle branches not hit by the
// existing tests: location parse error, empty-name fallback to "h", and
// the active-group prefix.
func TestSuggestHandle_extra(t *testing.T) {
	t.Run("parse_error", func(t *testing.T) {
		coll := &source.Collection{}
		// A bare scheme with no driver and an unparseable location.
		_, err := source.SuggestHandle(coll, drivertype.None, "://://bad")
		require.Error(t, err)
	})

	t.Run("active_group_prefix", func(t *testing.T) {
		coll := &source.Collection{}
		addSrc(t, coll, "@prod/seed")
		require.NoError(t, coll.SetActiveGroup("prod"))
		got, err := source.SuggestHandle(coll, drivertype.SQLite, "/path/to/actor.csv")
		require.NoError(t, err)
		require.Equal(t, "@prod/actor", got)
	})

	t.Run("empty_name_becomes_h", func(t *testing.T) {
		coll := &source.Collection{}
		// A SQL Server DSN with no database yields an empty parsed
		// Name, so finalizeSuggestedHandle falls back to "h".
		got, err := source.SuggestHandle(coll, drivertype.MSSQL, "sqlserver://user:pass@localhost")
		require.NoError(t, err)
		require.Equal(t, "@h", got)
	})
}

// FuzzHandle checks the handle, group and table-handle parsers on
// arbitrary input. ValidHandle and IsValidHandle agree, as do
// ValidGroup and IsValidGroup; a rejected handle gets a specific
// diagnosis rather than the generic fallback message; a valid handle
// parses as a table handle with no table; and ParseTableHandle output
// is valid and parses back to itself.
func FuzzHandle(f *testing.F) {
	for _, tc := range validHandleTests {
		f.Add(tc.in)
	}
	for _, tc := range isValidGroupTests {
		f.Add(tc.in)
	}
	for _, tc := range parseTableHandleTests {
		f.Add(tc.input)
	}
	f.Add("@h.a.b")
	f.Add("@prod/sakila/pg.actor")

	f.Fuzz(func(t *testing.T, s string) {
		err := source.ValidHandle(s)
		require.Equal(t, err == nil, source.IsValidHandle(s))
		if err != nil {
			require.NotEqual(t, "invalid handle: "+s, err.Error(),
				"rejected handle got the generic fallback, not a specific diagnosis")
		} else {
			h, tbl, perr := source.ParseTableHandle(s)
			require.NoError(t, perr)
			require.Equal(t, s, h)
			require.Empty(t, tbl)
			_ = source.Handle2SafePath(s)
		}

		gerr := source.ValidGroup(s)
		require.Equal(t, gerr == nil, source.IsValidGroup(s))
		if gerr != nil {
			require.NotEqual(t, "invalid group: "+s, gerr.Error(),
				"rejected group got the generic fallback, not a specific diagnosis")
		}

		handle, table, err := source.ParseTableHandle(s)
		if err != nil {
			require.Empty(t, handle)
			require.Empty(t, table)
			return
		}
		require.False(t, handle == "" && table == "")

		var canonical string
		switch {
		case handle == "":
			canonical = "." + table
		case table == "":
			require.NoError(t, source.ValidHandle(handle))
			canonical = handle
		default:
			require.NoError(t, source.ValidHandle(handle))
			canonical = source.Table{Handle: handle, Name: table}.String()
		}

		handle2, table2, err := source.ParseTableHandle(canonical)
		require.NoError(t, err)
		require.Equal(t, handle, handle2)
		require.Equal(t, table, table2)
	})
}

// FuzzSuggestHandle checks that SuggestHandle, given any location,
// either returns an error or suggests a valid handle that isn't
// already taken.
func FuzzSuggestHandle(f *testing.F) {
	for _, tc := range suggestHandleTests {
		f.Add(tc.loc)
	}
	f.Add("${env:PBDSN}")
	f.Add("${keyring:@prod/dsn}")
	f.Add("sqlserver://user:pass@localhost")
	f.Add("://://bad")

	f.Fuzz(func(t *testing.T, loc string) {
		coll := &source.Collection{}
		for _, h := range []string{"@h", "@sakila", "@actor", "@prod/actor"} {
			require.NoError(t, coll.Add(&source.Source{
				Handle:   h,
				Location: location.Parse(drivertype.SQLite, "/tmp/taken.db"),
			}))
		}

		for _, group := range []string{"", "prod"} {
			require.NoError(t, coll.SetActiveGroup(group))
			for _, typ := range []drivertype.Type{
				drivertype.None, drivertype.Pg, drivertype.MSSQL, drivertype.MySQL,
				drivertype.ClickHouse, drivertype.Oracle,
			} {
				got, err := source.SuggestHandle(coll, typ, loc)
				if err != nil {
					continue
				}
				require.NoError(t, coll.ValidNewHandle(got), "loc %q", loc)
				require.False(t, coll.IsExistingSource(got), "suggested handle %q is taken", got)
			}
		}
	})
}

func TestRedactArg(t *testing.T) {
	for _, tc := range []struct{ arg, want string }{
		{"@prod/sales", "@prod/sales"},
		{"@prod=eu", "@prod=eu"},
		{"@prod.actor", "@prod.actor"},
		{"rqlite://alice:hunter2@db", "rqlite://alice:xxxxx@db"},
		{"@postgres://alice:hunter2@db/sakila", "postgres://alice:xxxxx@db/sakila"},
		{"foo://alice:hunter2@db", "xxxxx"},
		{"/data/hunter2@home.csv", "xxxxx"},
		{"@h.PWD=hunter2", "xxxxx"},
		{"password=hunter2", "xxxxx"},
	} {
		require.Equal(t, tc.want, source.RedactArg(tc.arg), tc.arg)
	}
}
