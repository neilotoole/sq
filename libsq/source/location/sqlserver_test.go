package location_test

import (
	"strings"
	"testing"

	"github.com/microsoft/go-mssqldb/msdsn"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// adoSynonyms has the names in go-mssqldb's adoSynonyms, which isn't exported, and what each
// stands for.
var adoSynonyms = map[string]string{
	"app":                       "app name",
	"application name":          "app name",
	"data source":               "server",
	"address":                   "server",
	"network address":           "server",
	"addr":                      "server",
	"user":                      "user id",
	"uid":                       "user id",
	"pwd":                       "password",
	"initial catalog":           "database",
	"connect timeout":           "connection timeout",
	"timeout":                   "connection timeout",
	"failover partner":          "failoverpartner",
	"failover partner spn":      "failoverpartnerspn",
	"application intent":        "applicationintent",
	"trust server certificate":  "trustservercertificate",
	"multi subnet failover":     "multisubnetfailover",
	"host name in certificate":  "hostnameincertificate",
	"server spn":                "serverspn",
	"server certificate":        "servercertificate",
	"wsid":                      "workstation id",
	"column encryption setting": "columnencryption",
	"authentication":            "fedauth",
}

// TestClassifyParam_ADO checks that sq treats each synonym in the same way as the name that it
// stands for.
func TestClassifyParam_ADO(t *testing.T) {
	for synonym, name := range adoSynonyms {
		// An error, such as for a timeout that isn't a number, doesn't matter.
		cfg, _ := msdsn.Parse(synonym + "=x")
		require.Equal(t, map[string]string{name: "x"}, cfg.Parameters)

		class := location.ClassifyParam(drivertype.MSSQL, synonym)
		require.NotEqual(t, location.ParamUnlisted, class, synonym)
		require.Equal(t, location.ClassifyParam(drivertype.MSSQL, name), class, synonym)
	}
}

func TestLoc_Err_SQLServer(t *testing.T) {
	for _, tc := range []struct{ loc, want string }{
		{"odbc:server=db;=hunter2", "'=' has no keyword at byte 16"},
		{"odbc: =hunter2", "'=' has no keyword at byte 7"},
		{"odbc:server=db;password= {hunter2", "brace isn't closed at byte 26"},
		{"odbc:server=db;password={hunter2}}", "brace isn't closed at byte 25"},
		{"odbc:server=db;password={a}\u00a0hunter2", "text after a closing brace at byte 30"},
		{"odbc:server=db;password=\x00", "NUL isn't allowed at byte 25"},
		{"server=db;password=${", "malformed placeholder"},

		{"odbc:server=db;password={a}}b} ;x", ""},
		{"=hunter2;password={hunter2", ""},
		{`server=db;password="hunter2`, ""},
		{"", ""},
	} {
		err := location.Parse(drivertype.MSSQL, tc.loc).Err()
		if tc.want == "" {
			require.NoError(t, err, tc.loc)
			continue
		}
		require.EqualError(t, err, "invalid sqlserver location: "+tc.want, tc.loc)
	}
}

// FuzzParseSQLServerKeywords checks that sq accepts every keyword string that go-mssqldb does, and
// that both read it the same way.
func FuzzParseSQLServerKeywords(f *testing.F) {
	addCorpus(f, drivertype.MSSQL)
	for _, text := range []string{
		`Server=tcp:db\inst,1433; UID = alice ;pwd="a;""b" ;Password;=x;Foo=y=z;server=admin:db2,;Port=1`,
		`"a=b;c"=d;password=x"y;z"";` + "\u00a0App\u3000=\u2003K\xff;K\xff\u212a=\"",
		"odbc: Server = tcp:db,1433 ;UID=a;Password= {a}}b;} \u00a0;x;y={};z=\u00a0;w=d{e}\xff ;K\xff\u212a",
		"odbc:=a", "odbc:a={b", "odbc:a={b}c", "odbc:a={b}}", "odbc:a= ",
	} {
		f.Add(text)
	}

	f.Fuzz(func(t *testing.T, text string) {
		if strings.HasPrefix(text, "sqlserver://") {
			return // It's a URL.
		}
		cfg, err := msdsn.Parse(text)
		if err != nil {
			return
		}
		fields, err := location.KeywordFields(location.ParseLiteral(drivertype.MSSQL, text))
		if err != nil && strings.Contains(text, "\x00") {
			return // To sq, a NUL is part of a placeholder.
		}
		require.NoError(t, err)

		// The rest is what splitConnectionString and splitConnectionStringOdbc do in go-mssqldb with
		// each field. It doesn't read what's in the server field of an ODBC string.
		isADO := !strings.HasPrefix(text, "odbc:")
		want := map[string]string{}
		for _, field := range fields {
			name, value := strings.ToLower(field[0]), field[1]
			if synonym, ok := adoSynonyms[name]; ok && isADO {
				name = synonym
			}
			switch {
			case name == "":
				continue
			case name == "server" && isADO:
				for _, protocol := range []string{"tcp", "admin"} {
					if rest, ok := strings.CutPrefix(value, protocol+":"); ok {
						want["protocol"], value = protocol, rest
					}
				}
				if host, port, _ := strings.Cut(value, ","); port != "" && !strings.Contains(port, ",") {
					want["port"], value = port, host
				}
			}
			want[name] = value
		}
		require.Equal(t, want, cfg.Parameters)
	})
}
