package location

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// keywordTest is what's shown of a keyword string of SQL Server. For display, "=" means the
// location, and for stripped, it means the same as display. Loc.Short is the same as display.
type keywordTest struct {
	loc, display, stripped string
	ambiguous              bool
}

func (tc keywordTest) run(t *testing.T) {
	t.Helper()
	display, stripped := tc.display, tc.stripped
	if display == "=" {
		display = tc.loc
	}
	if stripped == "=" {
		stripped = display
	}
	loc := Parse(drivertype.MSSQL, tc.loc)
	require.Equal(t, display, loc.Display(), tc.loc)
	require.Equal(t, display, loc.String(), tc.loc)
	require.Equal(t, display, loc.Short(), tc.loc)
	require.Equal(t, stripped, loc.Stripped(), tc.loc)
	require.Equal(t, tc.ambiguous, loc.Ambiguous(), tc.loc)
	require.Equal(t, stripped, loc.WithText(stripped).Stripped(), "%s: stripped twice", tc.loc)
}

func TestDisplayADO(t *testing.T) {
	for _, tc := range []keywordTest{
		{
			`server=db;user id=alice;password="hun;ter2";database=d`,
			"server=db;user id=alice;password=xxxxx;database=d",
			"server=db;user id=alice;password=;database=d", false,
		},
		{
			"Server=tcp:db.example,1433;Initial Catalog=d;Persist Security Info=False;User ID=alice;Password=hunter2;" +
				"MultipleActiveResultSets=False;Encrypt=True;TrustServerCertificate=False;Connection Timeout=30;",
			"Server=tcp:db.example,1433;Initial Catalog=d;Persist Security Info=False;User ID=alice;Password=xxxxx;" +
				"MultipleActiveResultSets=False;Encrypt=True;TrustServerCertificate=False;Connection Timeout=30;",
			"Server=tcp:db.example,1433;Initial Catalog=d;Persist Security Info=False;User ID=alice;Password=;" +
				"MultipleActiveResultSets=False;Encrypt=True;TrustServerCertificate=False;Connection Timeout=30;",
			false,
		},
		{
			"Data Source=srv1;Initial Catalog=db1;User ID=alice;Password=hunter2;" +
				"Multiple Active Result Sets=True;Encrypt=True;Trust Server Certificate=True",
			"Data Source=srv1;Initial Catalog=db1;User ID=alice;Password=xxxxx;" +
				"Multiple Active Result Sets=True;Encrypt=True;Trust Server Certificate=True",
			"Data Source=srv1;Initial Catalog=db1;User ID=alice;Password=;" +
				"Multiple Active Result Sets=True;Encrypt=True;Trust Server Certificate=True",
			false,
		},
		// Names from .NET's SqlConnection, which go-mssqldb ignores.
		{
			"Command Timeout=30;Connect Retry Count=1;Connect Retry Interval=10;Load Balance Timeout=0;" +
				"Connection Lifetime=0;Pool Blocking Period=Auto;Network Library=dbmssocn;" +
				"Type System Version=SQL Server 2012;Transaction Binding=Implicit Unbind;User Instance=False;" +
				"Current Language=us_english;IP Address Preference=IPv4First;Attestation Protocol=HGS;" +
				`Extended Properties=C:\data\a.mdf;Initial File Name=C:\data\a.mdf;` +
				`AttachDbFilename=|DataDirectory|\a.mdf;Enlist=True;PersistSecurityInfo=False;Replication=False;` +
				"Language=Français",
			"=", "=", false,
		},
		{
			"server=db;Enclave Attestation Url=https://hgs.example/Attestation;database=d",
			"server=db;Enclave Attestation Url=xxxxx;database=d", "server=db;Enclave Attestation Url=;database=d", false,
		},
		{
			"server=db;PWD=hunter2;hunter3;database=d",
			"server=db;PWD=xxxxx;xxxxx;database=d", "server=db;PWD=;;database=d", false,
		},
		{"server=db;password=${env:PW};${env:MORE}", "=", "=", false},
		{
			`server=db;password=a"b;c"d;app name=sq`,
			"server=db;password=xxxxx;app name=sq", "server=db;password=;app name=sq", false,
		},
		{`server=db;password="hunter2;database=d`, "server=db;password=xxxxx", "server=db;password=", false},
		{`server=db;app name="password=hunter2"`, "server=db;app name=xxxxx", "server=db;app name=", true},
		{"server=alice:hunter2@db;foo=hunter2", "server=xxxxx;foo=xxxxx", "server=;foo=", true},
		{"server=db,hunter2", "server=xxxxx", "server=", false},
		{`server=db\inst,1433`, "=", "=", false},
		{"postgres://alice:hunter2@h/d", "xxxxx", "", false},

		// Any part of these can be the password.
		{"server=db;pass word=hunter2", "xxxxx", "", true},
		{"/work/server=db;password=hunter2", "xxxxx", "", true},
		{`"server=db;password=hunter2"`, "xxxxx", "", true},
		{"ODBC:server=db;password=hunter2", "xxxxx", "", true},
		{"server=db;password=${hunter2", "xxxxx", "", true},
		{"${env:BASE};password=hunter2", "${env:BASE}xxxxx", "", true},

		{"", "=", "=", false},
		{" ; ;", "=", "=", false},
		{"${env:DSN}", "=", "=", false},

		// A name with no "=" is shown only if sq knows it. One with no name, or a name that sq
		// doesn't know, has its value masked.
		{"Password;User ID;hunter2", "Password;User ID;xxxxx", "Password;User ID;", false},
		{"server=db;=hunter2; = hunter2", "server=db;=xxxxx; = xxxxx", "server=db;=; = ", false},
		{"token=hunter2;p${env:X}=x", "token=xxxxx;p${env:X}=xxxxx", "token=;p${env:X}=", false},

		// Every one of a repeated field is masked, though only the last counts.
		{"password=hunter2;PWD=hunter3;password=", "password=xxxxx;PWD=xxxxx;password=", "password=;PWD=;password=", false},

		// The spaces around a value, which can be of any kind, aren't part of it.
		{
			"\u00a0Server = db ;\tPassword\u3000=\u2003hun ter2\u00a0; Database = d ",
			"\u00a0Server = db ;\tPassword\u3000=\u2003xxxxx\u00a0; Database = d ",
			"\u00a0Server = db ;\tPassword\u3000=\u2003\u00a0; Database = d ", false,
		},
		{`password= "hun;ter2" ;server=db`, `password= xxxxx ;server=db`, "password=  ;server=db", false},

		// Only double quotes count, and only if they're around all of the value.
		{`password="hun""ter2;";server=db`, "password=xxxxx;server=db", "password=;server=db", false},
		{`password='hun;ter2';server=db`, "password=xxxxx;xxxxx;server=db", "password=;;server=db", false},
		{`password={hun;ter2};server=db`, "password=xxxxx;xxxxx;server=db", "password=;;server=db", false},
		{`password="";server=""`, "=", "=", false},
		{`password="${env:PW}";server="${env:H}"`, "=", "=", false},
		{`password=";server=db`, "password=xxxxx", "password=", false},
		{`password="${env:PW}x"`, "password=xxxxx", "password=", false},

		// A placeholder's delimiters aren't those of the string.
		{"password=${file:/a;b=c};server=db", "=", "=", false},
		{`password=${file:/a"b};server=db`, "=", "=", false},
		{"uid=a; ${env:A}${env:B} ;${env:A}b", "uid=a; ${env:A}${env:B} ;xxxxx", "uid=a; ${env:A}${env:B} ;", false},

		// The value of a safe field has a login or a "=" in it.
		{"server=db;user id=alice:hunter2", "server=db;user id=xxxxx", "server=db;user id=", true},
		{"server=db;UID=me@corp.example", "=", "=", false},
		{`server=db;uid=corp\alice`, "=", "=", false},
		{"server=db;initial catalog=x://hunter2", "server=db;initial catalog=xxxxx", "server=db;initial catalog=", true},
		{"server=db;app name=u:hunter2@h", "server=db;app name=xxxxx", "server=db;app name=", false},
		{"server=db;serverspn=MSSQLSvc/db.example:1433", "=", "=", false},
		{"server=db;port=hunter2", "server=db;port=xxxxx", "server=db;port=", false},
		{`server=db;port="1433"`, "=", "=", false},
	} {
		tc.run(t)
	}
}

func TestDisplayODBC(t *testing.T) {
	for _, tc := range []keywordTest{
		{
			"odbc:server=db;user id=alice;password={hun;t}}er2};database=d",
			"odbc:server=db;user id=alice;password=xxxxx;database=d",
			"odbc:server=db;user id=alice;password=;database=d", false,
		},
		{"odbc:server=db;password={hunter2", "xxxxx", "", true},
		{"odbc:server=db;password={a}hunter2", "xxxxx", "", true},
		{"odbc:driver={ODBC Driver 18 for SQL Server};server=db", "=", "=", false},

		{"odbc:server=db;=hunter2", "xxxxx", "", true},
		{"odbc:server=db;pass word=hunter2", "xxxxx", "", true},
		{"odbc:sqlserver://alice:hunter2@h", "odbc:xxxxx", "odbc:", false},
		{"odbc:sqlserver://alice:hunter2@h?database=d", "xxxxx", "", true},

		{"odbc:", "=", "=", false},
		{"odbc:; ;", "=", "=", false},
		{"odbc:${env:DSN};pwd=hunter2", "odbc:${env:DSN};pwd=xxxxx", "odbc:${env:DSN};pwd=", false},
		{"odbc:Trusted_Connection;hunter2", "odbc:Trusted_Connection;xxxxx", "odbc:Trusted_Connection;", false},
		{"odbc:server=db;password=;database=d", "=", "=", false},

		// The spaces around a value, which can be of any kind, aren't part of it.
		{
			"odbc:\u00a0Server = db ;\tPassword\u3000=\u2003hun ter2\u00a0; Database = d ",
			"odbc:\u00a0Server = db ;\tPassword\u3000=\u2003xxxxx\u00a0; Database = d ",
			"odbc:\u00a0Server = db ;\tPassword\u3000=\u2003\u00a0; Database = d ", false,
		},
		{
			"odbc:password= \u00a0{hun;ter2}\u00a0 ;server=db",
			"odbc:password= \u00a0xxxxx\u00a0 ;server=db",
			"odbc:password= \u00a0\u00a0 ;server=db", false,
		},

		// A brace counts only at the start of the value, and a quote never does.
		{"odbc:password=hun{ter2;x};server=db", "odbc:password=xxxxx;xxxxx;server=db", "odbc:password=;;server=db", false},
		{`odbc:password="hun;ter2";server=db`, "odbc:password=xxxxx;xxxxx;server=db", "odbc:password=;;server=db", false},
		{"odbc:password={};server={db}", "=", "=", false},
		{"odbc:password={${env:PW}};server={${env:H}}", "=", "=", false},
		{"odbc:password={${env:PW}}};x};server=db", "odbc:password=xxxxx;server=db", "odbc:password=;server=db", false},

		{"odbc:server=db;app name={x;password=hunter2}", "odbc:server=db;app name=xxxxx", "odbc:server=db;app name=", true},
		{"odbc:server={alice:hunter2}", "odbc:server=xxxxx", "odbc:server=", true},
		{"odbc:server=db,hunter2", "odbc:server=xxxxx", "odbc:server=", false},
	} {
		tc.run(t)
	}
}

// TestDisplaySQLServer_Host checks which values of a server field are shown. It can have a
// protocol before the host, and an instance and a port after it.
func TestDisplaySQLServer_Host(t *testing.T) {
	for _, tc := range []struct {
		host             string
		shown, ambiguous bool
	}{
		{"db", true, false},
		{".", true, false},
		{"(local)", true, false},
		{"db:1433", true, false},
		{"db,", true, false},
		{"db,1433", true, false},
		{`db\inst`, true, false},
		{`tcp:db\inst,1433`, true, false},
		{"admin:db", true, false},
		{"lpc:db", true, false},
		{"sm:db", true, false},
		{`np:\\db\pipe\sql\query`, true, false},
		{"::1", true, false},
		{`tcp:::1\inst,1433`, true, false},
		{"[::1],1433", true, false},
		{"tcp:${env:H},${env:P}", true, false},
		{`${env:H}\${env:I},${env:A}${env:B}`, true, false},

		{"db,hunter2", false, false},
		{"db, 1433", false, false},
		{`db,1433\hunter2`, false, false},
		{"db,1433,hunter2", false, false},
		{"db,hunter2,1433", false, false},
		{"db,1${env:P}", false, false},
		{"${env:H},hunter2", false, false},

		{"alice:hunter2", false, true},
		{"alice:hunter2,1433", false, true},
		{"alice:,hunter2", false, true},
		{"tcp:alice:hunter2", false, true},
		{"tcp:alice@hunter2", false, true},
		{`tcp:db\alice:hunter2`, false, true},
		{"${env:H}:hunter2", false, true},
		{"tcp://hunter2", false, true},
		// A host can't have an "@" in it.
		{"alice/hunter2@db", false, true},
		{"hunter2@db", false, true},
		{"tcp:hunter2@db,1433", false, true},
		{`db\alice@hunter2`, false, true},
		{"db,hunter2@h", false, true},
		{"@hunter2", false, true},
		// The library doesn't decode a value, and this is an IPv6 address with a zone.
		{"fe80::1%40", true, false},
		// The library ignores a protocol that isn't in lower case.
		{"TCP:hunter2", false, true},
	} {
		for _, format := range []string{"server=%s;app name=sq", `Data Source="%s"`, "odbc:SERVER=%s", "odbc:server={%s}"} {
			loc := Parse(drivertype.MSSQL, fmt.Sprintf(format, tc.host))
			require.Equal(t, tc.shown, loc.Display() == loc.Reveal(), "%s: %s", loc.Reveal(), loc.Display())
			require.NotContains(t, loc.Display(), "hunter2")
			require.Equal(t, tc.ambiguous, loc.Ambiguous(), loc.Reveal())
		}
	}
}

// sqlServerPositions are like postgresPositions, for the keyword strings of SQL Server.
var sqlServerPositions = []struct {
	format string
	whole  bool
}{
	{"server=h;user id=alice;password=%s;database=d", true},
	{`server=h;pwd="%s";database=d`, true},
	{`server=h;password="%s;database=d`, true},
	{`password=a" %s"`, false},
	{"server=h;0%s;database=d", false}, // With the "0", it isn't the name of a param.
	{"server=h; =%s;database=d", true},
	{"server=h;foo=%s;database=d", true},
	{"server=h;pass word=%s;database=d", true},
	{"server=h;encrypt=true password=%s", true},
	{`server=h;app name="password=%s"`, true},
	{"server=u:%s@h", true},
	{"server=tcp:u:%s", true},
	{"server=h,%s", true},
	{"server=h;user id=u:%s;database=d", true},
	{"server=h;database=x://u:%s@h", true},
	{"sqlserver:/alice:%s@h/d", true},
	{"mysql://alice:%s@h/d?a=b", true},

	{"odbc:server=h;user id=alice;password=%s;database=d", true},
	{"odbc:server=h;pwd={%s};database=d", true},
	{"odbc:server=h;password={%s;database=d", true},
	{"odbc:server=h;password={a}%s;database=d", true},
	{"odbc:server=h;0%s;database=d", false},
	{"odbc:server=h;foo={%s};database=d", true},
	{"odbc:server=h;app name={password=%s};database=d", true},
	{"odbc:server={u:%s@h};database=d", true},
	{"odbc:server=h,%s;database=d", true},
	{"odbc:sqlserver://alice:%s@h?database=d", true},
}

// TestDisplaySQLServer_Symbols is like TestDisplayPostgres_Symbols.
func TestDisplaySQLServer_Symbols(t *testing.T) {
	for _, position := range sqlServerPositions {
		if position.whole {
			checkSymbols(t, drivertype.MSSQL, position.format)
		}
	}
}

func TestParseSQLServer(t *testing.T) {
	for _, tc := range []struct {
		text   string
		want   []string
		quoted []bool
	}{
		{
			`Server=db; User ID = alice ;pwd="a;""b" ;Foo=;x=y=z;`,
			[]string{"host=db", "user=alice", `password="a;""b"`, "Foo=", "x=y=z"},
			[]bool{false, false, true, false, false},
		},
		{"a=\"", []string{`a="`}, []bool{false}},
		{`"a=b;c"=d`, []string{`"a=b;c"=d`}, []bool{false}},
		{"Database;hunter2;=x", []string{"database=Database", "=hunter2", "=x"}, []bool{false, false, false}},
		{"odbc", []string{"=odbc"}, []bool{false}},
		{
			"odbc: Server = db ;User ID={a}}b;}\t;x;y={ c };z=\u00a0;w=d{e}",
			[]string{"host=db", "user={a}}b;}", "=x", "y={ c }", "z=", "w=d{e}"},
			[]bool{false, true, false, true, false, false},
		},
	} {
		p, ok := locData{typ: drivertype.MSSQL, text: tc.text}.parse()
		require.True(t, ok)
		require.Nil(t, p.err, tc.text)
		require.NoError(t, checkSpans(p), tc.text)
		require.Equal(t, tc.want, partStrings(p, tc.text), tc.text)
		var quoted []bool
		for _, pt := range p.parts {
			quoted = append(quoted, pt.quoted)
		}
		require.Equal(t, tc.quoted, quoted, tc.text)
	}
}
