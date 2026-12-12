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
// promises: it creates one more table of cols, declaring each Defaulted
// column as its type with DEFAULT followed by the default_value the column
// reports, and requires each to report the same default_value on both inspect
// paths. Run calls it for a driver that sets Config.DefaultRoundTrip.
//
// Only Defaulted columns are redeclared. A Generated column has no default,
// and an Identity column's default (a Postgres nextval('<table>_seq'), for
// one) names what was created beside its own table, so redeclaring it would
// test nothing. The other columns of cols are declared as before, so that a
// default that refers to another column still works. cols are Resolve's
// columns for serverVer, so version gating is as for the rest of Run. The
// table is created after cfg.CheckSettings, as the tested table is, and
// dropped when the test ends.
func checkDefaultRoundTrip(t *testing.T, th *testh.Helper, src *source.Source, cfg Config, serverVer,
	tbl string, cols []Column,
) {
	t.Helper()
	fold := foldName(cfg)

	tblMeta, err := th.TableMetadata(src, fold(tbl))
	require.NoError(t, err)
	rtCols, checks, msgs := roundTripColumns(serverVer, tblMeta, cols, fold)
	if len(msgs) > 0 {
		t.Error(strings.Join(msgs, "\n"))
	}
	if len(checks) == 0 {
		return
	}

	colDecl := columnDecl(cfg)
	rtTbl, ok := createRoundTripTable(t, th, src, cfg, serverVer, rtCols, checks)
	if !ok {
		return
	}

	t.Run("TableMetadata", func(t *testing.T) {
		rtMeta, err := th.TableMetadata(src, fold(rtTbl))
		require.NoError(t, err)
		if msgs := diffDefaultRoundTrip("TableMetadata", serverVer, rtMeta, checks, colDecl, fold); len(msgs) > 0 {
			t.Error(strings.Join(msgs, "\n"))
		}
	})

	t.Run("SourceMetadata", func(t *testing.T) {
		srcMeta, err := th.SourceMetadata(src)
		require.NoError(t, err)
		rtMeta := srcMeta.Table(fold(rtTbl))
		require.NotNil(t, rtMeta, "SourceMetadata: table %s not found", fold(rtTbl))
		if msgs := diffDefaultRoundTrip("SourceMetadata", serverVer, rtMeta, checks, colDecl, fold); len(msgs) > 0 {
			t.Error(strings.Join(msgs, "\n"))
		}
	})
}

// createRoundTripTable creates a table of rtCols on a connection of its own,
// after cfg.CheckSettings, registers its drop, and returns its name. If the
// table can't be created, it fails t and, to point at the cause, tries each
// column of checks declared alone in a table of its own, reporting each that
// fails too. ok reports whether the table was created. The connection is closed before it
// returns, so that inspecting the table can use it, as it must with a pool of
// one connection (conn.max-open=1).
func createRoundTripTable(t *testing.T, th *testh.Helper, src *source.Source, cfg Config, serverVer string,
	rtCols, checks []Column,
) (rtTbl string, ok bool) {
	t.Helper()
	colDecl := columnDecl(cfg)
	rtTbl = stringz.UniqTableName("type_test_rt")
	conn, err := th.OpenDB(src).Conn(th.Context)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close()) }()

	if cfg.CheckSettings != nil {
		require.NoError(t, cfg.CheckSettings(th.Context, conn, serverVer))
	}

	create := CreateTable(rtTbl, cfg.RowIDDecl, rtCols, colDecl, cfg.TableSuffix)
	if _, err = conn.ExecContext(th.Context, create); err == nil {
		t.Cleanup(func() { th.DropTable(src, tablefq.From(rtTbl)) })
		return rtTbl, true
	}

	t.Errorf("server %s: default round trip: create table: %v\n%s", serverVer, err, create)
	for _, col := range checks {
		one := stringz.UniqTableName("type_test_rt")
		stmt := CreateTable(one, cfg.RowIDDecl, []Column{col}, colDecl, cfg.TableSuffix)
		if _, colErr := conn.ExecContext(th.Context, stmt); colErr != nil {
			t.Errorf("column %s (%s) on server %s: default round trip: declared alone with its reported "+
				"default_value %q, as %s, it fails too: %v", col.Name, col.Case.Decl, serverVer,
				col.DefaultExpr, roundTripDecl(colDecl, col), colErr)
			continue
		}
		th.DropTable(src, tablefq.From(one))
	}
	return "", false
}

// columnDecl returns cfg.ColumnDecl, or DefaultColumnDecl if it's nil.
func columnDecl(cfg Config) func(decl string, v Variant, expr string) string {
	if cfg.ColumnDecl == nil {
		return DefaultColumnDecl
	}
	return cfg.ColumnDecl
}

// roundTripColumns returns the columns of the round-trip table: cols, with
// each Defaulted column's DefaultExpr set to the default_value it reports in
// tblMeta, the metadata of the table that holds cols. checks holds those
// redeclared Defaulted columns, in order. It returns a message for each
// Defaulted column that tblMeta lacks or that reports no default_value; that
// column keeps its declared default, and isn't in checks.
func roundTripColumns(serverVer string, tblMeta *metadata.Table, cols []Column, fold func(string) string) (
	rtCols, checks []Column, msgs []string,
) {
	for _, col := range cols {
		if col.Variant != Defaulted {
			rtCols = append(rtCols, col)
			continue
		}
		got := tblMeta.Column(fold(col.Name))
		switch {
		case got == nil:
			msgs = append(msgs, fmt.Sprintf("column %s (%s) on server %s: default round trip: column not "+
				"found in table %s", col.Name, col.Case.Decl, serverVer, tblMeta.Name))
		case got.DefaultValue == "":
			msgs = append(msgs, fmt.Sprintf("column %s (%s) on server %s: default round trip: the column "+
				"reports no default_value, so it can't be declared again", col.Name, col.Case.Decl, serverVer))
		default:
			col.DefaultExpr = got.DefaultValue
			checks = append(checks, col)
		}
		rtCols = append(rtCols, col)
	}
	return rtCols, checks, msgs
}

// diffDefaultRoundTrip returns a message for each of checks, as returned by
// roundTripColumns, whose default_value in tblMeta, from the inspect path
// named by path, isn't the one it was declared with: its DefaultExpr, the
// default_value the original column reported. Each message names the column
// and shows its declaration, the reported default_value and the one read back
// (the round-tripped default_value).
func diffDefaultRoundTrip(path, serverVer string, tblMeta *metadata.Table, checks []Column,
	colDecl func(decl string, v Variant, expr string) string, fold func(string) string,
) []string {
	var msgs []string
	for _, col := range checks {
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
