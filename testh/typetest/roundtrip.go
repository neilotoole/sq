package typetest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
)

// checkDefaultRoundTrip checks that each Defaulted column of cols, in table
// tbl, reports a default_value that's DDL-ready, as #1365's spec (D18)
// promises: it creates one more table, declaring each such column as its type
// with DEFAULT followed by the default_value the column reports, and requires
// each to report the same default_value on both inspect paths. Run calls it
// for a driver that sets Config.DefaultRoundTrip.
//
// Only Defaulted columns are redeclared. A Generated column has no default,
// and an Identity column's default (a Postgres nextval('<table>_seq'), for
// one) names what was created beside its own table, so redeclaring it would
// test nothing. cols are Resolve's columns for serverVer, so version gating
// is as for the rest of Run. The table is dropped when the test ends.
func checkDefaultRoundTrip(t *testing.T, th *testh.Helper, src *source.Source, cfg Config, serverVer,
	tbl string, cols []Column,
) {
	t.Helper()
	fold := foldName(cfg)

	tblMeta, err := th.TableMetadata(src, fold(tbl))
	require.NoError(t, err)
	rtCols, msgs := roundTripColumns(serverVer, tblMeta, cols, fold)
	if len(msgs) > 0 {
		t.Error(strings.Join(msgs, "\n"))
	}
	if len(rtCols) == 0 {
		return
	}

	colDecl := cfg.ColumnDecl
	if colDecl == nil {
		colDecl = DefaultColumnDecl
	}
	rtTbl := stringz.UniqTableName("type_test_rt")
	create := CreateTable(rtTbl, cfg.RowIDDecl, rtCols, colDecl, cfg.TableSuffix)
	db := th.OpenDB(src)
	if _, err = db.ExecContext(th.Context, create); err != nil {
		// Name the columns whose declarations fail, rather than leave the
		// reader to find them in the statement.
		t.Errorf("server %s: default round trip: create table: %v\n%s", serverVer, err, create)
		for _, col := range rtCols {
			one := stringz.UniqTableName("type_test_rt")
			stmt := CreateTable(one, cfg.RowIDDecl, []Column{col}, colDecl, cfg.TableSuffix)
			if _, colErr := db.ExecContext(th.Context, stmt); colErr != nil {
				t.Errorf("column %s (%s) on server %s: default_value %q isn't DDL-ready: declared %s: %v",
					col.Name, col.Case.Decl, serverVer, col.DefaultExpr, roundTripDecl(colDecl, col), colErr)
				continue
			}
			th.DropTable(src, tablefq.From(one))
		}
		return
	}
	t.Cleanup(func() { th.DropTable(src, tablefq.From(rtTbl)) })

	t.Run("TableMetadata", func(t *testing.T) {
		rtMeta, err := th.TableMetadata(src, fold(rtTbl))
		require.NoError(t, err)
		if msgs := diffDefaultRoundTrip("TableMetadata", serverVer, rtMeta, rtCols, colDecl, fold); len(msgs) > 0 {
			t.Error(strings.Join(msgs, "\n"))
		}
	})

	t.Run("SourceMetadata", func(t *testing.T) {
		srcMeta, err := th.SourceMetadata(src)
		require.NoError(t, err)
		rtMeta := srcMeta.Table(fold(rtTbl))
		require.NotNil(t, rtMeta, "SourceMetadata: table %s not found", fold(rtTbl))
		if msgs := diffDefaultRoundTrip("SourceMetadata", serverVer, rtMeta, rtCols, colDecl, fold); len(msgs) > 0 {
			t.Error(strings.Join(msgs, "\n"))
		}
	})
}

// roundTripColumns returns the Defaulted columns of cols, each with its
// DefaultExpr set to the default_value it reports in tblMeta, the metadata of
// the table that holds them, so that they can be declared again with it. It
// returns a message for each Defaulted column that tblMeta lacks or that
// reports no default_value, and leaves that column out.
func roundTripColumns(serverVer string, tblMeta *metadata.Table, cols []Column, fold func(string) string) (
	rtCols []Column, msgs []string,
) {
	for _, col := range cols {
		if col.Variant != Defaulted {
			continue
		}
		got := tblMeta.Column(fold(col.Name))
		switch {
		case got == nil:
			msgs = append(msgs, fmt.Sprintf("column %s (%s) on server %s: default round trip: column not "+
				"found in table %s", col.Name, col.Case.Decl, serverVer, tblMeta.Name))
			continue
		case got.DefaultValue == "":
			msgs = append(msgs, fmt.Sprintf("column %s (%s) on server %s: default round trip: the column "+
				"reports no default_value, so it can't be declared again", col.Name, col.Case.Decl, serverVer))
			continue
		}
		col.DefaultExpr = got.DefaultValue
		rtCols = append(rtCols, col)
	}
	return rtCols, msgs
}

// diffDefaultRoundTrip returns a message for each of rtCols, as returned by
// roundTripColumns, whose default_value in tblMeta, from the inspect path
// named by path, isn't the one it was declared with: its DefaultExpr, the
// default_value the original column reported. Each message names the column
// and shows its declaration, the reported default_value and the one read back
// (the round-tripped default_value).
func diffDefaultRoundTrip(path, serverVer string, tblMeta *metadata.Table, rtCols []Column,
	colDecl func(decl string, v Variant, expr string) string, fold func(string) string,
) []string {
	var msgs []string
	for _, col := range rtCols {
		got := tblMeta.Column(fold(col.Name))
		if got == nil {
			msgs = append(msgs, fmt.Sprintf("%s: column %s (%s) on server %s: default round trip: column not "+
				"found in table %s", path, col.Name, col.Case.Decl, serverVer, tblMeta.Name))
			continue
		}
		if got.DefaultValue != col.DefaultExpr {
			msgs = append(msgs, fmt.Sprintf("%s: column %s (%s) on server %s: default_value doesn't round-trip: "+
				"declared %s: reported %q, round-tripped %q", path, col.Name, col.Case.Decl, serverVer,
				roundTripDecl(colDecl, col), col.DefaultExpr, got.DefaultValue))
		}
	}
	return msgs
}

// roundTripDecl returns col's declaration in the round-trip table, as
// CreateTable writes it.
func roundTripDecl(colDecl func(decl string, v Variant, expr string) string, col Column) string {
	return col.Name + " " + colDecl(col.Case.Decl, col.Variant, col.DefaultExpr)
}
