package cassandra_test

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// colTypeCase is a column type, with a value of it.
type colTypeCase struct {
	name     string
	decl     string
	baseType string // If it isn't decl.
	kind     kind.Kind
	literal  string
	want     any

	// minVer is the first server version with the type.
	minVer string
}

// colTypeCases are the CQL types. A collection, a tuple, a vector or a value of
// a user-defined type is JSON text. ADDR stands for a user-defined type.
var colTypeCases = []colTypeCase{
	{name: "ascii", decl: "ascii", kind: kind.Text, literal: "'a'", want: "a"},
	{name: "text", decl: "text", kind: kind.Text, literal: "'hé''\"'", want: `hé'"`},
	{name: "empty", decl: "text", kind: kind.Text, literal: "''", want: ""},
	{name: "tinyint", decl: "tinyint", kind: kind.Int, literal: "-128", want: int64(math.MinInt8)},
	{name: "smallint", decl: "smallint", kind: kind.Int, literal: "-32768", want: int64(math.MinInt16)},
	{name: "int", decl: "int", kind: kind.Int, literal: "-2147483648", want: int64(math.MinInt32)},
	{name: "bigint", decl: "bigint", kind: kind.Int, literal: "9223372036854775807", want: int64(math.MaxInt64)},
	{
		name: "varint", decl: "varint", kind: kind.Decimal, literal: "123456789012345678901234567890",
		want: decimal.RequireFromString("123456789012345678901234567890"),
	},
	{
		name: "decimal", decl: "decimal", kind: kind.Decimal, literal: "1.000000000000000000010",
		want: decimal.RequireFromString("1.000000000000000000010"),
	},
	{
		// To Cassandra, it isn't 1000.
		name: "decimalexp", decl: "decimal", kind: kind.Decimal, literal: "1e3", want: decimal.RequireFromString("1e3"),
	},
	{name: "float", decl: "float", kind: kind.Float, literal: "1.1", want: 1.1},
	{name: "double", decl: "double", kind: kind.Float, literal: "-Infinity", want: math.Inf(-1)},
	{name: "boolean", decl: "boolean", kind: kind.Bool, literal: "true", want: true},
	{name: "blob", decl: "blob", kind: kind.Bytes, literal: "0x00ff", want: []byte{0, 0xff}},
	{
		name: "timestamp", decl: "timestamp", kind: kind.Datetime, literal: "'1969-12-31T23:59:59.999Z'",
		want: time.Date(1969, 12, 31, 23, 59, 59, 999e6, time.UTC),
	},
	{
		name: "date", decl: "date", kind: kind.Date, literal: "'1969-12-31'",
		want: time.Date(1969, 12, 31, 0, 0, 0, 0, time.UTC),
	},
	{
		// Go's zero time.
		name: "zerotimestamp", decl: "timestamp", kind: kind.Datetime, literal: "'0001-01-01T00:00:00Z'", want: time.Time{},
	},
	{name: "zerodate", decl: "date", kind: kind.Date, literal: "'0001-01-01'", want: time.Time{}},
	{name: "time", decl: "time", kind: kind.Time, literal: "'01:02:03.000000004'", want: "01:02:03.000000004"},
	{
		name: "uuid", decl: "uuid", kind: kind.UUID, literal: "8F3E9C2A-0000-4000-8000-0000000000AB",
		want: "8f3e9c2a-0000-4000-8000-0000000000ab",
	},
	{
		name: "timeuuid", decl: "timeuuid", kind: kind.UUID, literal: "13814000-1dd2-11b2-8080-808080808080",
		want: "13814000-1dd2-11b2-8080-808080808080",
	},
	{name: "inet", decl: "inet", kind: kind.Text, literal: "'2001:db8::1'", want: "2001:db8::1"},
	{name: "duration", decl: "duration", kind: kind.Text, literal: "-1y2mo3h4ns", want: "-1y2mo3h4ns"},
	{
		name: "list", decl: "list<decimal>", baseType: "list", kind: kind.Text,
		literal: "[1.50, 2.00000000000000000001]", want: "[1.50,2.00000000000000000001]",
	},
	{
		name: "set", decl: "set<text>", baseType: "set", kind: kind.Text,
		literal: "{'b', 'a\"'}", want: `["a\"","b"]`,
	},
	{
		name: "map", decl: "map<int, frozen<list<double>>>", baseType: "map", kind: kind.Text,
		literal: "{1: [1.5, NaN], 2: []}", want: `{"1":[1.5,"NaN"],"2":[]}`,
	},
	{
		name: "mapts", decl: "map<timestamp, blob>", baseType: "map", kind: kind.Text,
		literal: "{'2020-01-01': 0xab}", want: `{"2020-01-01T00:00:00.000Z":"0xab"}`,
	},
	{
		// The keys are the same as doubles.
		name: "maptuple", decl: "map<frozen<tuple<decimal, text>>, int>", baseType: "map", kind: kind.Text,
		literal: "{(1.00000000000000000001, 'a\"'): 1, (1.00000000000000000002, 'a\"'): 2}",
		want:    `{"[\"1.00000000000000000001\",\"a\\\"\"]":1,"[\"1.00000000000000000002\",\"a\\\"\"]":2}`,
	},
	{
		name: "tuple", decl: "frozen<tuple<int, text>>", baseType: "tuple", kind: kind.Text,
		literal: "(1, null)", want: "[1,null]",
	},
	{
		name: "udt", decl: "ADDR", kind: kind.Text,
		literal: `{street: 'Main', "Zip": 1}`, want: `{"street":"Main","\"Zip\"":1}`,
	},
	{
		name: "vector", decl: "vector<float, 2>", baseType: "vector", kind: kind.Text,
		literal: "[1.5, -2.5]", want: "[1.5,-2.5]", minVer: "v5.0.0",
	},
	{
		name: "textvector", decl: "vector<text, 2>", baseType: "vector", kind: kind.Text,
		literal: "['p', '']", want: `["p",""]`, minVer: "v5.0.0",
	},
}

// TestColumnTypes checks what sq reports for each CQL type: the inspect fields,
// the kind of a query's result, and the value. It then copies the rows with
// --insert, which must keep every value.
//
// typetest.Run can't create or read a Cassandra table: CQL has no NOT NULL and
// no DEFAULT, SELECT * returns the columns in alphabetical order, and ORDER BY
// applies only within a partition.
func TestColumnTypes(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	src := th.Source(sakila.Cass)

	addr := stringz.UniqSuffix("addr")
	cases := lo.Filter(colTypeCases, func(tc colTypeCase, _ int) bool {
		return tc.minVer == "" || th.DBSemverAtLeast(src.Handle, tc.minVer)
	})
	names, literals, decls := []string{"id"}, []string{"1"}, []string{"id int PRIMARY KEY"}
	for i := range cases {
		cases[i].decl = strings.Replace(cases[i].decl, "ADDR", addr, 1)
		names = append(names, "c_"+cases[i].name)
		literals = append(literals, cases[i].literal)
		decls = append(decls, "c_"+cases[i].name+" "+cases[i].decl)
	}
	ddl := "(" + strings.Join(decls, ", ") + ")"

	th.ExecSQL(src, "CREATE TYPE "+addr+` (street text, "Zip" int)`)
	t.Cleanup(func() { th.ExecSQL(src, "DROP TYPE IF EXISTS "+addr) })
	tbl, copyTbl := createTable(t, th, src, ddl), createTable(t, th, src, ddl)
	th.ExecSQL(src, "INSERT INTO "+tbl+" ("+strings.Join(names, ", ")+") VALUES ("+strings.Join(literals, ", ")+")")
	th.ExecSQL(src, "INSERT INTO "+tbl+" (id) VALUES (2)")

	tblMeta, err := th.TableMetadata(src, tbl)
	require.NoError(t, err)
	srcMeta, err := th.SourceMetadata(src)
	require.NoError(t, err)

	require.NoError(t, testrun.New(th.Context, t, nil).Add(*src).
		Exec(src.Handle+"."+tbl, "--insert", src.Handle+"."+copyTbl))

	query := "SELECT " + strings.Join(names, ", ") + " FROM "
	for _, name := range []string{tbl, copyTbl} {
		sink, err := th.QuerySQL(src, nil, query+name)
		require.NoError(t, err)
		require.Len(t, sink.Recs, 2)
		rows := map[any]record.Record{sink.Recs[0][0]: sink.Recs[0], sink.Recs[1][0]: sink.Recs[1]}

		for i, tc := range cases {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				for _, md := range []*metadata.Table{tblMeta, srcMeta.Table(tbl)} {
					col := md.Column("c_" + tc.name)
					require.Equal(t, tc.decl, col.ColumnType)
					require.Equal(t, lo.CoalesceOrEmpty(tc.baseType, tc.decl), col.BaseType)
					require.Equal(t, tc.kind, col.Kind)
					require.True(t, col.Nullable)
				}
				require.Equal(t, tc.kind.String(), sink.RecMeta[i+1].Kind().String())
				require.Equal(t, tc.want, rows[int64(1)][i+1])
				require.Nil(t, rows[int64(2)][i+1])
			})
		}
	}
}

// createTable creates a table with ddl, which follows its name in the CREATE
// TABLE statement, and returns the name. The table is dropped after the test.
func createTable(t *testing.T, th *testh.Helper, src *source.Source, ddl string) string {
	t.Helper()
	tbl := stringz.UniqTableName("cass_test")
	th.ExecSQL(src, "CREATE TABLE "+tbl+" "+ddl)
	t.Cleanup(func() { th.ExecSQL(src, "DROP TABLE IF EXISTS "+tbl) })
	return tbl
}
