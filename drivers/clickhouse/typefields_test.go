package clickhouse_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
	"github.com/neilotoole/sq/testh/typetest"
)

func TestTypeFieldsViewAndReplay(t *testing.T) {
	tu.SkipShort(t, true)
	th := testh.New(t)
	src := th.Source(sakila.CH)

	const labels = `Enum16('a,(b)' = 1, 'don\'t' = 256)`
	const composite = "Tuple(`a,(b)` Array(Nullable(Decimal(9, 0))), `b\\`c` " + labels + ")"
	tbl := stringz.UniqTableName("type_fields")
	view := stringz.UniqTableName("type_fields_view")
	th.ExecSQL(src, "CREATE TABLE "+tbl+` (
		id INTEGER,
		label LowCardinality(Nullable(String)) DEFAULT 'a\'b\\c',
		stamp DateTime64(0, 'America/Denver') DEFAULT '2020-01-01 00:00:00',
		choice `+labels+`,
		details `+composite+`
	) ENGINE = Memory`)
	t.Cleanup(func() { th.DropTable(src, tablefq.From(tbl)) })
	th.ExecSQL(src, "CREATE VIEW "+view+" AS SELECT id, label, stamp, choice, details FROM "+tbl)
	t.Cleanup(func() { th.ExecSQL(src, "DROP VIEW IF EXISTS "+view) })

	want := []*metadata.Column{
		{Name: "id", BaseType: "Int32", ColumnType: "Int32", Kind: kind.Int},
		{
			Name: "label", BaseType: "String", ColumnType: "LowCardinality(Nullable(String))",
			Kind: kind.Text, Nullable: true, TypeParams: &sqlz.TypeParams{LowCardinality: true},
		},
		{
			Name: "stamp", BaseType: "DateTime64", ColumnType: "DateTime64(0, 'America/Denver')", Kind: kind.Datetime,
			TypeParams: &sqlz.TypeParams{DatetimePrecision: new(int64(0)), TimeZone: sqlz.TimeZone{Name: "America/Denver"}},
		},
		{Name: "choice", BaseType: "Enum16", ColumnType: labels, Kind: kind.Text},
		{Name: "details", BaseType: composite, ColumnType: composite, Kind: kind.Text},
	}
	for i, col := range want {
		col.Position = int64(i + 1)
	}
	tableMD, err := th.TableMetadata(src, tbl)
	require.NoError(t, err)
	viewMD, err := th.TableMetadata(src, view)
	require.NoError(t, err)
	sourceMD, err := th.SourceMetadata(src)
	require.NoError(t, err)
	require.Equal(t, want, viewMD.Columns)
	for _, target := range []*metadata.Table{viewMD, tableMD} {
		fromSource := sourceMD.Table(target.Name)
		require.NotNil(t, fromSource)
		require.Equal(t, target.Columns, fromSource.Columns)
	}

	// Replay the supported types from their serialized fields. Collections
	// (#1836) and inline enums (#1833) use their native declarations.
	var decls []string
	for _, col := range tableMD.Columns {
		decl := col.ColumnType
		if col.Name != "details" && col.Name != "choice" {
			b, marshalErr := json.Marshal(col)
			require.NoError(t, marshalErr)
			var fields typetest.TypeFields
			require.NoError(t, json.Unmarshal(b, &fields))
			decl = chRebuild(fields)
		}
		if col.DefaultValue != "" {
			decl += " DEFAULT " + col.DefaultValue
		}
		decls = append(decls, col.Name+" "+decl)
	}
	replay := stringz.UniqTableName("type_fields_replayed")
	th.ExecSQL(src, "CREATE TABLE "+replay+" ("+strings.Join(decls, ", ")+") ENGINE = Memory")
	t.Cleanup(func() { th.DropTable(src, tablefq.From(replay)) })
	replayMD, err := th.TableMetadata(src, replay)
	require.NoError(t, err)
	require.Equal(t, tableMD.Columns, replayMD.Columns)

	// Omit the defaulted column on insert and read its value through sq.
	th.ExecSQL(src, "INSERT INTO "+replay+" (id) VALUES (1)")
	sink, err := th.QuerySQL(src, nil, "SELECT label, toString(stamp) FROM "+replay)
	require.NoError(t, err)
	require.Len(t, sink.Recs, 1)
	require.Equal(t, `a'b\c`, sink.Recs[0][0])
	require.Equal(t, "2020-01-01 00:00:00", sink.Recs[0][1])
}

func TestTypeFieldsEphemeralDefault(t *testing.T) {
	tu.SkipShort(t, true)
	th := testh.New(t)
	src := th.Source(sakila.CH)
	tbl := stringz.UniqTableName("type_fields_ephemeral")
	th.ExecSQL(src, "CREATE TABLE "+tbl+` (
		id UInt32,
		seed UInt32 EPHEMERAL 7,
		derived UInt32 DEFAULT seed + 1
	) ENGINE = Memory`)
	t.Cleanup(func() { th.DropTable(src, tablefq.From(tbl)) })

	tableMD, err := th.TableMetadata(src, tbl)
	require.NoError(t, err)
	seed := tableMD.Column("seed")
	require.NotNil(t, seed)
	require.Equal(t, "7", seed.DefaultValue)
	require.False(t, seed.Generated)
	require.Empty(t, seed.GeneratedExpr)

	sourceMD, err := th.SourceMetadata(src)
	require.NoError(t, err)
	fromSource := sourceMD.Table(tbl)
	require.NotNil(t, fromSource)
	require.Equal(t, seed, fromSource.Column("seed"))

	th.ExecSQL(src, "INSERT INTO "+tbl+" (id) VALUES (1)")
	sink, err := th.QuerySQL(src, nil, "SELECT derived FROM "+tbl)
	require.NoError(t, err)
	require.Equal(t, int64(8), sink.Result())
}

func TestTypeFieldsJSON(t *testing.T) {
	tu.SkipShort(t, true)
	th := testh.New(t)
	src := th.Source(sakila.CH)
	tbl := stringz.UniqTableName("type_fields_json")
	th.ExecSQL(src, "CREATE TABLE "+tbl+" (plain JSON, uint_doc JSON(x UInt8), string_doc JSON(x String)) ENGINE = Memory")
	t.Cleanup(func() { th.DropTable(src, tablefq.From(tbl)) })

	serverVer, err := th.Open(src).DBSemver(th.Context)
	require.NoError(t, err)
	tableMD, err := th.TableMetadata(src, tbl)
	require.NoError(t, err)
	sourceMD, err := th.SourceMetadata(src)
	require.NoError(t, err)
	sourceTable := sourceMD.Table(tbl)
	require.NotNil(t, sourceTable)

	const typedPaths = "typed JSON paths have no type_params fields (#1836)"
	cases := []struct {
		name, native, rebuildExempt string
	}{
		{"plain", "JSON", ""},
		{"uint_doc", "JSON(x UInt8)", typedPaths},
		{"string_doc", "JSON(x String)", typedPaths},
	}
	for _, path := range []struct {
		name  string
		table *metadata.Table
	}{
		{"TableMetadata", tableMD},
		{"SourceMetadata", sourceTable},
	} {
		for _, tc := range cases {
			got := path.table.Column(tc.name)
			require.NotNil(t, got, "%s: %s", path.name, tc.name)
			want := typetest.Column{
				Name: tc.name, Case: &typetest.Case{Decl: tc.native},
				BaseType: tc.native, ColumnType: tc.native, Kind: kind.Text, RebuildExempt: tc.rebuildExempt,
			}
			require.Empty(t, typetest.DiffMeta(path.name, serverVer, got, want))
			require.Empty(t, typetest.DiffRebuild(path.name, serverVer, chRebuild, got, want))
		}
	}
}
