package location

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// partKindNames names the kinds of part. A param is named by its key instead.
var partKindNames = map[partKind]string{
	partUser:     "user",
	partPassword: "password",
	partHost:     "host",
	partPort:     "port",
	partDatabase: "database",
	partParam:    "param",
	partFragment: "fragment",
	partPath:     "path",
}

// partStrings returns each part of p as "kind=text", or "key=text" for a param.
func partStrings(p parsed, text string) []string {
	var got []string
	for _, pt := range p.parts {
		name := pt.key
		if pt.kind != partParam {
			name = partKindNames[pt.kind]
		}
		got = append(got, name+"="+text[pt.start:pt.end])
	}
	return got
}

// TestParse_Grammar checks which locations there's a grammar for.
func TestParse_Grammar(t *testing.T) {
	for _, tc := range []struct {
		typ     drivertype.Type
		text    string
		want    bool
		wantURL bool
	}{
		{drivertype.Pg, "postgres://h/d", true, true},
		{drivertype.Pg, "postgresql://h/d", true, true},
		{drivertype.Pg, "host=h", true, false},
		{drivertype.Pg, "host=h dbname=postgres://h/d", true, false},
		{drivertype.Pg, "", true, false},
		{drivertype.None, "postgres://h/d", true, true},
		{drivertype.None, "postgresql://h/d", true, true},
		{drivertype.None, "host=h", false, false},
		{drivertype.None, "${env:DSN}", false, false},
		{drivertype.None, "", false, false},
		{drivertype.MySQL, "mysql://h/d", true, true},
		{drivertype.MySQL, "alice:pw@tcp(h)/d", true, true},
		{drivertype.None, "alice:pw@tcp(h)/d", false, false},
		{drivertype.MSSQL, "sqlserver://h", true, true},
		{drivertype.MSSQL, "server=h", true, false},
		{drivertype.MSSQL, "odbc:server=h", true, false},
		{drivertype.MSSQL, "postgres://h/d", true, false},
		{drivertype.MSSQL, "", true, false},
		{drivertype.None, "server=h", false, false},
		{drivertype.None, "odbc:server=h", false, false},
		{drivertype.Rqlite, "rqlite://h", true, true},
		{drivertype.Databricks, "jdbc:databricks://h", true, true},
		{drivertype.BigQuery, "bigquery://p/d", true, true},
		{drivertype.CSV, "HTTPS://h/a.csv", true, true},
		{drivertype.None, "http://h/a.csv", true, true},
		{"ppl", "https://h/a.ppl", false, false},
	} {
		p, ok := locData{typ: tc.typ, text: tc.text}.parse()
		require.Equal(t, tc.want, ok, "%s %q", tc.typ, tc.text)
		require.Equal(t, tc.wantURL, p.isURL(), "%s %q", tc.typ, tc.text)
	}
}

// TestGrammarType checks which driver's grammar reads a location.
func TestGrammarType(t *testing.T) {
	for _, tc := range []struct {
		typ  drivertype.Type
		text string
		want drivertype.Type
	}{
		{drivertype.Pg, "postgres://h", drivertype.Pg},
		{drivertype.Pg, "host=h", drivertype.Pg},
		{drivertype.Pg, "mysql://h", drivertype.Pg},
		{drivertype.Pg, "", drivertype.Pg},
		{drivertype.None, "postgres://h", drivertype.Pg},
		{drivertype.None, "postgresql://h", drivertype.Pg},
		{drivertype.None, "host=h", drivertype.None},
		{drivertype.None, "sqlserver://h", drivertype.MSSQL},
		{drivertype.None, "mysql://h", drivertype.MySQL},
		{drivertype.None, "clickhouse://h", drivertype.ClickHouse},
		{drivertype.None, "oracle://h", drivertype.Oracle},
		{drivertype.None, "MySQL://h", drivertype.None},
		{drivertype.None, "rqlite://h", drivertype.Rqlite},
		{drivertype.None, "cassandra://h", drivertype.Cassandra},
		{drivertype.None, "CASSANDRA://h", drivertype.Cassandra},
		{drivertype.None, "RQLITE://h", drivertype.None},
		{drivertype.None, "databricks://h", drivertype.Databricks},
		{drivertype.None, "jdbc:databricks://h", drivertype.None},
		{drivertype.None, "bigquery://p/d", drivertype.BigQuery},
		{drivertype.None, "BigQuery://p/d", drivertype.None},
		{drivertype.None, "http://h", drivertype.None},
		{drivertype.None, "//h", drivertype.None},
		{drivertype.None, "/a/b.db", drivertype.None},
		{drivertype.MSSQL, "sqlserver://h", drivertype.MSSQL},
		{drivertype.MSSQL, "server=h", drivertype.MSSQL},
		{drivertype.MSSQL, "odbc:server=h", drivertype.MSSQL},
		{drivertype.MSSQL, "", drivertype.MSSQL},
		{drivertype.MySQL, "mysql://h", drivertype.MySQL},
		{drivertype.MySQL, "postgres://h", drivertype.MySQL},
		{drivertype.MySQL, "", drivertype.MySQL},
		{drivertype.ClickHouse, "http://h", drivertype.ClickHouse},
		{drivertype.Oracle, "tcp://h", drivertype.Oracle},
		{drivertype.Rqlite, "rqlite://h", drivertype.Rqlite},
		{drivertype.Databricks, "https://h", drivertype.Databricks},
		{drivertype.BigQuery, "bigquery://p/d", drivertype.BigQuery},
		{drivertype.None, "duckdb:///x", drivertype.DuckDB},
		{drivertype.None, "sqlite3:///x", drivertype.SQLite},
		{drivertype.None, "sqlite3:/x", drivertype.None},
		{drivertype.None, "SQLITE3:///x", drivertype.None},
		{drivertype.DuckDB, "mysql://h", drivertype.DuckDB},
		{drivertype.SQLite, "/a/b.db", drivertype.SQLite},
		{drivertype.CSV, "mysql://h", drivertype.CSV},
		{drivertype.CSV, "/a.csv", drivertype.CSV},
		{drivertype.CSV, "", drivertype.CSV},
		{drivertype.CSV, "${env:URL}", drivertype.CSV},
		{drivertype.JSONL, "HTTPS://h/a.jsonl", drivertype.JSONL},
		{"ppl", "/a.xml", drivertype.None},
	} {
		d := locData{typ: tc.typ, text: tc.text}
		require.Equal(t, tc.want, d.grammarType(), "%s %q", tc.typ, tc.text)

		p, ok := d.parse()
		wantOK := tc.want != drivertype.None || tc.text == "http://h"
		require.Equal(t, wantOK, ok, "%s %q", tc.typ, tc.text)
		require.Equal(t, tc.want, p.typ, "%s %q", tc.typ, tc.text)
	}
}

// TestParse_Prefix checks that nothing after a leading placeholder is parsed,
// because the placeholder can supply the scheme or more.
func TestParse_Prefix(t *testing.T) {
	for _, tc := range []struct {
		text string
		want int
	}{
		{"${env:BASE}/db", 11},
		{"${env:DSN}", 10},
		{"${env:A} host=h", 8},
		{"${env:A}${env:B}@h", 16},
		{"$${env:A}=b", 0},
		{" ${env:A} host=h", 0},
	} {
		d := locData{typ: drivertype.Pg, text: tc.text}
		p, ok := d.parse()
		require.True(t, ok, tc.text)
		require.Equal(t, tc.want, p.prefix, tc.text)
		require.Equal(t, tc.want > 0, len(p.parts) == 0, tc.text)
		require.Nil(t, p.err, tc.text)

		d.resolved = true
		p, ok = d.parse()
		require.True(t, ok, tc.text)
		require.Zero(t, p.prefix, tc.text)
	}
}

func TestParse_Shape(t *testing.T) {
	const text = "postgres://é:${env:P@/w}@h/$${x:y}"
	d := locData{typ: drivertype.Pg, text: text}
	p, ok := d.parse()
	require.True(t, ok)
	require.Nil(t, p.err)
	require.Equal(t, "postgres://é:\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00@h/$${x:y}", p.shape)
	require.Equal(t, []span{{14, 25}}, p.refs)

	// The text of a resolved location has no placeholders.
	d.resolved = true
	p, ok = d.parse()
	require.True(t, ok)
	require.Equal(t, text, p.shape)
	require.Empty(t, p.refs)
}
