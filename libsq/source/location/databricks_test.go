package location_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

const (
	// dbxPAT is a fake personal access token.
	dbxPAT       = "dapiFAKE0123456789"
	dbxWorkspace = "dbc-1a2b3c4d-5e6f"
	dbxHost      = dbxWorkspace + ".cloud.databricks.com"
	dbxWH        = "/sql/1.0/warehouses/0123456789abcdef"
	// dbxCanon is the canonical form A of the test location.
	dbxCanon = "databricks://token:" + dbxPAT + "@" + dbxHost + ":443" + dbxWH
	// dbxNoCreds is dbxCanon without credentials.
	dbxNoCreds = "databricks://" + dbxHost + ":443" + dbxWH
	// dbxCluster is a cluster HTTP path.
	dbxCluster = "/sql/protocolv1/o/7474651956624955/0123-456789-abcdefgh"
)

func TestClassifyDatabricks(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		// Canonical.
		{in: dbxCanon, want: dbxCanon},
		{in: dbxNoCreds, want: dbxNoCreds},
		{in: dbxCanon + "?catalog=cat1&schema=sakila", want: dbxCanon + "?catalog=cat1&schema=sakila"},
		{in: "databricks://token:" + dbxPAT + "@" + dbxHost + dbxWH, want: dbxCanon},
		{in: "databricks://${env:DBX}", want: "databricks://${env:DBX}"},

		// Scheme-less, token userinfo.
		{in: "token:" + dbxPAT + "@" + dbxHost + ":443" + dbxWH, want: dbxCanon},
		{in: "token:" + dbxPAT + "@" + dbxHost + dbxWH, want: dbxCanon},
		{in: "token@" + dbxHost + dbxWH, want: "databricks://token@" + dbxHost + ":443" + dbxWH},
		{
			in:   "token:" + dbxPAT + "@" + dbxHost + dbxWH + "?catalog=cat1",
			want: dbxCanon + "?catalog=cat1",
		},
		{
			in:   "token:${env:DBX_PAT}@" + dbxHost + dbxWH,
			want: "databricks://token:${env:DBX_PAT}@" + dbxHost + ":443" + dbxWH,
		},

		// Scheme-less, host plus a Databricks HTTP path.
		{in: dbxHost + ":443" + dbxWH, want: dbxNoCreds},
		{in: dbxHost + dbxWH, want: dbxNoCreds},
		{in: dbxHost + dbxCluster, want: "databricks://" + dbxHost + ":443" + dbxCluster},
		{
			in:   "token:" + dbxPAT + "@" + dbxHost + dbxCluster,
			want: "databricks://token:" + dbxPAT + "@" + dbxHost + ":443" + dbxCluster,
		},

		// The ?o= routing key moves into the encoded path.
		{
			in:   "token:" + dbxPAT + "@" + dbxHost + dbxWH + "?o=7474651956624955",
			want: dbxCanon + "%3Fo%3D7474651956624955",
		},
		{
			in:   dbxHost + dbxWH + "?catalog=cat1&o=7474651956624955&schema=s",
			want: dbxNoCreds + "%3Fo%3D7474651956624955?catalog=cat1&schema=s",
		},

		// https.
		{in: "https://token:" + dbxPAT + "@" + dbxHost + ":443" + dbxWH, want: dbxCanon},
		{in: "https://" + dbxHost + dbxWH, want: dbxNoCreds},
		{
			in:   "https://" + dbxHost + dbxWH + "?o=7474651956624955",
			want: dbxNoCreds + "%3Fo%3D7474651956624955",
		},

		// JDBC.
		{
			in: "jdbc:databricks://" + dbxHost + ":443/default;transportMode=http;ssl=1;AuthMech=3;" +
				"httpPath=" + dbxWH + ";UID=token;PWD=" + dbxPAT,
			want: dbxCanon + "?schema=default",
		},
		{
			in: "jdbc:databricks://" + dbxHost + ":443/default;transportMode=http;ssl=1;AuthMech=3;" +
				"httpPath=" + dbxWH + ";",
			want: dbxNoCreds + "?schema=default",
		},
		{
			in:   "jdbc:databricks://" + dbxHost + ":443;AuthMech=3;httpPath=" + dbxWH + ";UID=token",
			want: dbxNoCreds,
		},
		{
			in: "jdbc:spark://" + dbxHost + "/default;authmech=3;HTTPPATH=" + dbxWH +
				"?o=7474651956624955;ConnSchema=sakila;ConnCatalog=cat1;uid=token;pwd=" + dbxPAT,
			want: dbxCanon + "%3Fo%3D7474651956624955?catalog=cat1&schema=sakila",
		},
		{
			in:   "jdbc:databricks://" + dbxHost + ":443;AuthMech=3;httpPath=" + dbxCluster,
			want: "databricks://" + dbxHost + ":443" + dbxCluster,
		},
		{
			in: "jdbc:databricks://" + dbxHost + ":443;AuthMech=3;httpPath=" + dbxWH +
				";UID=token;PWD=${env:DBX_PAT}",
			want: "databricks://token:${env:DBX_PAT}@" + dbxHost + ":443" + dbxWH,
		},
		// No AuthMech: UID=token with PWD is a token login.
		{
			in:   "jdbc:databricks://" + dbxHost + ":443;httpPath=" + dbxWH + ";UID=token;PWD=" + dbxPAT,
			want: dbxCanon,
		},
		{
			in: "jdbc:databricks://" + dbxHost + ":443/default;transportMode=http;ssl=1;httpPath=" + dbxWH +
				";UID=token;PWD=" + dbxPAT,
			want: dbxCanon + "?schema=default",
		},
		// No AuthMech, and no UID or PWD: no credentials.
		{
			in:   "jdbc:databricks://" + dbxHost + ":443/default;transportMode=http;ssl=1;httpPath=" + dbxWH,
			want: dbxNoCreds + "?schema=default",
		},

		// A "%" in the host stays escaped (gh2107).
		{
			in:   "databricks://token:" + dbxPAT + "@ws%2525.cloud.databricks.com" + dbxWH,
			want: "databricks://token:" + dbxPAT + "@ws%2525.cloud.databricks.com:443" + dbxWH,
		},
		{
			in:   "databricks://token:" + dbxPAT + "@ws%2525.cloud.databricks.com:443" + dbxWH,
			want: "databricks://token:" + dbxPAT + "@ws%2525.cloud.databricks.com:443" + dbxWH,
		},
		{
			in:   "jdbc:databricks://ws%2525.cloud.databricks.com;httpPath=" + dbxWH + ";UID=token;PWD=" + dbxPAT,
			want: "databricks://token:" + dbxPAT + "@ws%2525.cloud.databricks.com:443" + dbxWH,
		},
		{
			in:   "jdbc:databricks://ws%2525.cloud.databricks.com:443;httpPath=" + dbxWH + ";UID=token;PWD=" + dbxPAT,
			want: "databricks://token:" + dbxPAT + "@ws%2525.cloud.databricks.com:443" + dbxWH,
		},
		{
			in:   "databricks://token:" + dbxPAT + "@ws%25${env:DBX_WS}.cloud.databricks.com" + dbxWH,
			want: "databricks://token:" + dbxPAT + "@ws%25${env:DBX_WS}.cloud.databricks.com" + dbxWH,
		},
		{
			in:   "databricks://token:" + dbxPAT + "@[fe80::1%25en0]" + dbxWH,
			want: "databricks://token:" + dbxPAT + "@[fe80::1%25en0]:443" + dbxWH,
		},

		// The userinfo and host are kept as typed, so a "$" escaped as "%24"
		// stays escaped, and can't form "$$", the escape for a literal "$",
		// with a placeholder or another "$" (gh2163).
		{
			in:   "databricks://token:%24${env:P}@" + dbxHost + dbxWH,
			want: "databricks://token:%24${env:P}@" + dbxHost + ":443" + dbxWH,
		},
		{
			in:   "token:%24${env:P}@" + dbxHost + dbxWH,
			want: "databricks://token:%24${env:P}@" + dbxHost + ":443" + dbxWH,
		},
		{
			in:   "https://token:%24${env:P}@" + dbxHost + dbxWH,
			want: "databricks://token:%24${env:P}@" + dbxHost + ":443" + dbxWH,
		},
		{
			in:   "databricks://token:$$${env:P}@" + dbxHost + dbxWH,
			want: "databricks://token:$$${env:P}@" + dbxHost + ":443" + dbxWH,
		},
		{
			in:   "databricks://token:a%24%24b@" + dbxHost + dbxWH,
			want: "databricks://token:a%24%24b@" + dbxHost + ":443" + dbxWH,
		},
		{
			// A raw "@" or ":" in the password isn't escaped.
			in:   "databricks://token:a@b:c@" + dbxHost + dbxWH,
			want: "databricks://token:a@b:c@" + dbxHost + ":443" + dbxWH,
		},
		{
			// An escaped byte that isn't valid UTF-8 stays escaped.
			in:   "databricks://token:" + dbxPAT + "@h%C3${env:X}.cloud.databricks.com" + dbxWH,
			want: "databricks://token:" + dbxPAT + "@h%C3${env:X}.cloud.databricks.com" + dbxWH,
		},
		{
			// No port is added, since the placeholder may carry it.
			in:   "databricks://token:" + dbxPAT + "@[fe80::1%25%24${env:H}]" + dbxWH,
			want: "databricks://token:" + dbxPAT + "@[fe80::1%25%24${env:H}]" + dbxWH,
		},
		{
			in:   "jdbc:databricks://[fe80::1%25%24${env:H}]:443;httpPath=" + dbxWH + ";UID=token;PWD=" + dbxPAT,
			want: "databricks://token:" + dbxPAT + "@[fe80::1%25%24${env:H}]:443" + dbxWH,
		},
	}

	for i, tc := range valid {
		t.Run(tu.Name(i, "valid"), func(t *testing.T) {
			for _, strict := range []bool{false, true} {
				got, ok, err := location.ClassifyDatabricks(tc.in, strict)
				require.NoError(t, err)
				require.True(t, ok)
				require.Equal(t, tc.want, got)

				// Classifying is idempotent.
				again, ok, err := location.ClassifyDatabricks(got, strict)
				require.NoError(t, err)
				require.True(t, ok)
				require.Equal(t, got, again)
			}
		})
	}

	notDBX := []string{
		"",
		"postgres://alice:SENTINEL@localhost/sakila",
		"./data.csv",
		"data.csv",
		"/abs/path/data.csv",
		`C:\data\actor.csv`,
		"https://sq.io/testdata/actor.csv",
		"https://alice:SENTINEL@example.com/data.csv",
		"alice:SENTINEL@example.com/db",
		"sqlite3:foo.db",
		"jdbc:postgresql://localhost/sakila",
		"${env:DSN}",
		"@stdin",
	}
	for i, in := range notDBX {
		t.Run(tu.Name(i, "not_databricks"), func(t *testing.T) {
			got, ok, err := location.ClassifyDatabricks(in, false)
			require.NoError(t, err)
			require.False(t, ok)
			require.Empty(t, got)

			got, ok, err = location.ClassifyDatabricks(in, true)
			require.False(t, ok)
			require.Empty(t, got)
			if in == "${env:DSN}" {
				// A whole-location placeholder is never classified.
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.NotContains(t, err.Error(), "SENTINEL")
		})
	}

	invalid := []struct {
		in      string
		wantErr string
	}{
		// Missing host.
		{in: "token:SENTINEL@" + dbxWH, wantErr: "no host"},
		{in: "token:SENTINEL@:443" + dbxWH, wantErr: "no host"},
		{in: "https://token:SENTINEL@:443" + dbxWH, wantErr: "no host"},
		{
			in:      "jdbc:databricks://:443/default;AuthMech=3;httpPath=" + dbxWH + ";UID=token;PWD=SENTINEL",
			wantErr: "no host",
		},

		// Not a Databricks HTTP path.
		{in: "token:SENTINEL@" + dbxHost + ":443/foo/bar", wantErr: "HTTP path"},
		{in: "token:" + dbxPAT + "@" + dbxHost, wantErr: "HTTP path"},
		{in: "https://token:SENTINEL@" + dbxHost + "/data.csv", wantErr: "HTTP path"},
		{
			in:      "jdbc:databricks://" + dbxHost + ":443;AuthMech=3;httpPath=/foo/SENTINEL;UID=token;PWD=" + dbxPAT,
			wantErr: "HTTP path",
		},
		{
			in:      "jdbc:databricks://" + dbxHost + ":443;AuthMech=3;UID=token;PWD=SENTINEL",
			wantErr: "httpPath",
		},

		// Auth.
		{
			in: "jdbc:databricks://" + dbxHost + ":443/default;AuthMech=11;Auth_Flow=1;" +
				"OAuth2ClientId=id;OAuth2Secret=SENTINEL;httpPath=" + dbxWH,
			wantErr: "only personal access token (PAT) authentication is supported",
		},
		{
			in:      "jdbc:databricks://" + dbxHost + ":443;AuthMech=;httpPath=" + dbxWH + ";UID=token;PWD=SENTINEL",
			wantErr: "only personal access token (PAT) authentication is supported",
		},
		{
			in:      "jdbc:databricks://" + dbxHost + ":443;AuthMech=0;httpPath=" + dbxWH + ";UID=token;PWD=SENTINEL",
			wantErr: "only personal access token (PAT) authentication is supported",
		},
		{
			// With no AuthMech, the UID and PWD rules still apply.
			in:      "jdbc:databricks://" + dbxHost + ":443;httpPath=" + dbxWH + ";UID=bob;PWD=SENTINEL",
			wantErr: "UID",
		},
		{
			in:      "jdbc:databricks://" + dbxHost + ":443;httpPath=" + dbxWH + ";PWD=SENTINEL",
			wantErr: "UID",
		},
		{
			in:      "jdbc:databricks://" + dbxHost + ":443;AuthMech=3;httpPath=" + dbxWH + ";UID=bob;PWD=SENTINEL",
			wantErr: "UID",
		},
		{
			in:      "jdbc:databricks://" + dbxHost + ":443;AuthMech=3;httpPath=" + dbxWH + ";PWD=SENTINEL",
			wantErr: "UID",
		},
		{in: "bob:SENTINEL@" + dbxHost + dbxWH, wantErr: "token"},
		{in: "https://bob:SENTINEL@" + dbxHost + dbxWH, wantErr: "token"},
		{in: ":SENTINEL@" + dbxHost + dbxWH, wantErr: "token"},

		// Malformed.
		{
			in:      "jdbc:databricks://" + dbxHost + ":443;AuthMech=3;PWD=SENTINEL;httpPath=" + dbxWH + ";pwd=x",
			wantErr: "duplicate",
		},
		{
			in:      "jdbc:databricks://" + dbxHost + ":443;AuthMech=3;SENTINEL;httpPath=" + dbxWH,
			wantErr: "malformed",
		},
		{in: "token:SENTINEL@" + dbxHost + dbxWH + "?o=SENTINEL", wantErr: "workspace ID"},
		{in: "token:SENTINEL@" + dbxHost + dbxWH + "?o=1&o=2", wantErr: "workspace ID"},
		{in: "token:SENTINEL@" + dbxHost + dbxWH + "%3Fo%3D1?o=2", wantErr: "workspace ID"},
		{in: "databricks://token:SENTINEL@" + dbxHost + "?o=7474651956624955", wantErr: "HTTP path"},
		{in: "databricks://token:SENTINEL@" + dbxHost + ":443/?o=7474651956624955", wantErr: "HTTP path"},
		{in: "databricks://" + dbxHost + ":443?catalog=c&o=7474651956624955", wantErr: "HTTP path"},
		{in: "token:SENTINEL@" + dbxHost + dbxWH + "#SENTINEL", wantErr: "invalid location"},
		{in: "token:SENTINEL@" + dbxHost + ":SENTINEL" + dbxWH, wantErr: "invalid location"},

		// An escaped bracket in an IPv6 zone, which the driver can't parse
		// once it writes the host back decoded.
		{in: "databricks://token:SENTINEL@[fe80::1%25x%5By]" + dbxWH, wantErr: "invalid location"},
		{in: "databricks://token:SENTINEL@[fe80::1%25x%5Dy]:443" + dbxWH, wantErr: "invalid location"},
		{
			in:      "jdbc:databricks://[fe80::1%25x%5By]:443;httpPath=" + dbxWH + ";UID=token;PWD=SENTINEL",
			wantErr: "invalid location",
		},
	}

	for i, tc := range invalid {
		t.Run(tu.Name(i, "invalid"), func(t *testing.T) {
			for _, strict := range []bool{false, true} {
				got, ok, err := location.ClassifyDatabricks(tc.in, strict)
				require.Error(t, err)
				require.False(t, ok)
				require.Empty(t, got)
				require.Contains(t, err.Error(), tc.wantErr)
				require.NotContains(t, err.Error(), "SENTINEL")
				require.NotContains(t, err.Error(), dbxPAT)
				require.NotContains(t, err.Error(), dbxHost)
			}
		})
	}
}

// TestClassifyDatabricks_ORouting verifies that the encoded ?o= suffix the
// classifier writes into the path survives ParseFields, Loc.Short and Loc.Display.
func TestClassifyDatabricks_ORouting(t *testing.T) {
	const in = "token:" + dbxPAT + "@" + dbxHost + dbxWH + "?o=7474651956624955&catalog=cat1"
	const want = dbxCanon + "%3Fo%3D7474651956624955?catalog=cat1"

	got, ok, err := location.ClassifyDatabricks(in, false)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, want, got)

	fields, err := location.ParseFields(got)
	require.NoError(t, err)
	require.Equal(t, drivertype.Databricks, fields.DriverType)
	require.Equal(t, got, fields.DSN)
	require.Equal(t, "cat1", fields.Name)
	require.Equal(t, dbxHost, fields.Hostname)
	require.Equal(t, 443, fields.Port)

	short := location.Parse(drivertype.None, got).Short()
	require.Equal(t, dbxWorkspace+"/cat1", short)
	require.NotContains(t, short, "?o=")

	redacted := location.Parse(drivertype.None, got).Display()
	require.Equal(t, "databricks://token:xxxxx@"+dbxHost+":443"+dbxWH+
		"%3Fo%3D7474651956624955?catalog=cat1", redacted)
}

// TestClassifyDatabricks_JDBCShort verifies the short form of a JDBC URL
// after classification: the cluster path is dropped, a non-default port
// written as "0443" is kept, and the schema is masked because it has a "=" in it.
func TestClassifyDatabricks_JDBCShort(t *testing.T) {
	const in = "jdbc:spark://" + dbxHost + ":0443/default;httpPath=/sql/protocolv1/o/123/0123-456789-abcdefgh;" +
		"ConnSchema=a=b;UID=token;PWD=" + dbxPAT

	got, ok, err := location.ClassifyDatabricks(in, false)
	require.NoError(t, err)
	require.True(t, ok)

	short := location.Parse(drivertype.None, got).Short()
	require.Equal(t, dbxWorkspace+":0443/?schema=xxxxx", short)
	require.NotContains(t, short, dbxPAT)
}

// TestClassifyDatabricks_ORoutingTrailingSlash verifies that a trailing
// slash before ?o= in a canonical location is kept by the classifier and
// doesn't show in the short form. The DSN forms reject a trailing slash.
func TestClassifyDatabricks_ORoutingTrailingSlash(t *testing.T) {
	const in = dbxCanon + "/?o=123&catalog=cat1"

	got, ok, err := location.ClassifyDatabricks(in, false)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, dbxCanon+"/%3Fo%3D123?catalog=cat1", got)
	require.Equal(t, dbxWorkspace+"/cat1", location.Parse(drivertype.None, got).Short())
}

// TestClassifyDatabricks_ORoutingPlaceholder verifies that a placeholder
// workspace ID is hidden in the short form, like a numeric one.
func TestClassifyDatabricks_ORoutingPlaceholder(t *testing.T) {
	const in = dbxCanon + "/?o=${env:WS}&catalog=cat1"

	got, ok, err := location.ClassifyDatabricks(in, false)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, dbxWorkspace+"/cat1", location.Parse(drivertype.None, got).Short())
}

func TestDatabricksWithTokenUser(t *testing.T) {
	testCases := []struct {
		in   string
		want string
	}{
		{in: dbxNoCreds, want: "databricks://token@" + dbxHost + ":443" + dbxWH},
		{in: dbxCanon, want: dbxCanon},
		{in: "databricks://bob@" + dbxHost + ":443" + dbxWH, want: "databricks://bob@" + dbxHost + ":443" + dbxWH},
		{in: "postgres://localhost/sakila", want: "postgres://localhost/sakila"},
	}
	for i, tc := range testCases {
		t.Run(tu.Name(i), func(t *testing.T) {
			require.Equal(t, tc.want, location.DatabricksWithTokenUser(tc.in))
		})
	}
}

func TestMungeForDriver_Databricks(t *testing.T) {
	const jdbc = "jdbc:databricks://" + dbxHost + ":443/default;AuthMech=3;httpPath=" + dbxWH +
		";UID=token;PWD=" + dbxPAT

	got, err := location.MungeForDriver(drivertype.Databricks, jdbc)
	require.NoError(t, err)
	require.Equal(t, dbxCanon+"?schema=default", got)

	got, err = location.MungeForDriver(drivertype.Databricks, dbxCanon)
	require.NoError(t, err)
	require.Equal(t, dbxCanon, got)

	// A resolved location keeps its escapes. See #2163.
	const escaped = "databricks://token:%24" + dbxPAT + "@" + dbxHost + ":443" + dbxWH
	got, err = location.MungeForDriver(drivertype.Databricks, escaped)
	require.NoError(t, err)
	require.Equal(t, escaped, got)

	_, err = location.MungeForDriver(drivertype.Databricks,
		"jdbc:databricks://"+dbxHost+":443;AuthMech=11;httpPath="+dbxWH+";PWD=SENTINEL")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "SENTINEL")

	// Not a Databricks location: left for the driver to reject.
	got, err = location.MungeForDriver(drivertype.Databricks, "postgres://localhost/sakila")
	require.NoError(t, err)
	require.Equal(t, "postgres://localhost/sakila", got)
}

// TestRedact_PathUserinfo verifies that Loc.Display masks a "user:password@"
// inside a file path, such as a scheme-less DSN that was absolutized.
func TestRedact_PathUserinfo(t *testing.T) {
	testCases := []struct {
		in   string
		want string
	}{
		{
			in:   "/home/alice/token:" + dbxPAT + "@" + dbxHost + ":443" + dbxWH,
			want: "/home/alice/token:xxxxx@" + dbxHost + ":443" + dbxWH,
		},
		{
			in:   "/data/alice:" + dbxPAT + "@host/x.csv",
			want: "/data/alice:xxxxx@host/x.csv",
		},
		{in: "/data/actor.csv", want: "/data/actor.csv"},
		{in: "/data/a@b.csv", want: "/data/a@b.csv"},
		{
			in:   "sqlite3:///data/alice:" + dbxPAT + "@x.db",
			want: "sqlite3:///data/alice:xxxxx@x.db",
		},
	}
	for i, tc := range testCases {
		t.Run(tu.Name(i), func(t *testing.T) {
			got := location.Parse(drivertype.None, tc.in).Display()
			require.Equal(t, tc.want, got)
			require.NotContains(t, got, dbxPAT)
		})
	}
}
