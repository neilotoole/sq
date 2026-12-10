package diff

import (
	"context"
	"slices"

	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// stableRead returns the dialect.StableRead of td's source: how its database
// reads a table's rows in an order that repeats from one read to the next. The
// positional path needs that, because it pairs the rows of the two tables in
// the order they arrive. See sq#1598.
//
// It returns the zero value, which reads the table as is, if td's source isn't
// a SQL source. A document source such as CSV is queried through sq's scratch
// database (SQLite or DuckDB), whose plain table read is already stable.
func stableRead(ctx context.Context, ru *run.Run, td source.Table) dialect.StableRead {
	src, err := ru.Config.Collection.Get(td.Handle)
	if err != nil {
		return dialect.StableRead{}
	}

	drvr, err := ru.DriverRegistry.SQLDriverFor(src.Type)
	if err != nil {
		lg.FromContext(ctx).Debug("Diff: no SQL driver for source; reading table as is",
			lga.Src, src, lga.Err, err)
		return dialect.StableRead{}
	}

	return drvr.Dialect().StableRead
}

// orderTerm is one term of an SLQ order_by: a column, and its direction.
type orderTerm struct {
	col  string
	desc bool
}

// ascTerms returns an ascending orderTerm for each of cols.
func ascTerms(cols []string) []orderTerm {
	if len(cols) == 0 {
		return nil
	}
	terms := make([]orderTerm, len(cols))
	for i, col := range cols {
		terms[i] = orderTerm{col: col}
	}
	return terms
}

// stableOrders returns the order_by terms of the stable reads of md1 and md2,
// the two sides of a positional diff, per sr1 and sr2 (see stableOrderTerms).
// A side whose StableRead doesn't set OrderByColumns gets nil.
//
// Each read is ordered by its table's sort order first (see sortPrefix), which
// makes the read cheap on ClickHouse, because each part of a table is stored
// sorted by its sorting key. If both sides are ordered, both must be read in
// the same order for their rows to line up, so both use the positions that
// the two sort orders share at their start. Two tables with different sort
// orders share none, and are ordered by all their columns, in column order.
//
// If both sides are ordered, a column whose type sorts differently in the two
// tables is left out of both orders, and the shared sort order ends before it
// (see sortMismatches). If that leaves either read with no column to order by,
// both are ordered by those columns after all, so that each read still
// repeats from one read to the next.
func stableOrders(md1, md2 *metadata.Table, sr1, sr2 dialect.StableRead) (terms1, terms2 []orderTerm) {
	ordered1 := sr1.OrderByColumns && md1 != nil
	ordered2 := sr2.OrderByColumns && md2 != nil

	var prefix1, prefix2 []orderTerm
	var mismatched map[string]bool
	var fallback []orderTerm
	switch {
	case ordered1 && ordered2:
		mismatched, fallback = sortMismatches(md1, md2, sr1, sr2)
		prefix1 = commonPrefix(sortPrefix(md1), sortPrefix(md2))
		if i := slices.IndexFunc(prefix1, func(t orderTerm) bool { return mismatched[t.col] }); i >= 0 {
			prefix1 = prefix1[:i:i]
		}
		if len(prefix1) == 0 {
			prefix1 = nil
		}
		prefix2 = prefix1
	case ordered1:
		prefix1 = sortPrefix(md1)
	case ordered2:
		prefix2 = sortPrefix(md2)
	}

	terms1 = stableOrderTerms(md1, sr1, prefix1, mismatched)
	terms2 = stableOrderTerms(md2, sr2, prefix2, mismatched)
	if ordered1 && ordered2 && (len(terms1) == 0 || len(terms2) == 0) {
		terms1 = append(terms1, fallback...)
		terms2 = append(terms2, fallback...)
	}
	return terms1, terms2
}

// sortMismatches returns the names of the columns that md1 and md2 both have,
// but whose types sort differently, per sr1.SortType and sr2.SortType (see
// sortTypeOf). It also returns fallback: an ascending term for each of those
// columns, in md1's column order, that both sides can order by.
//
// The database sorts each side by its own type, but the diff compares the
// values as sq reads them, and two types can read as the same values but sort
// them differently. For example, ClickHouse sorts an Enum8('b' = 1, 'a' = 2)
// column by its numbers, so "b" comes before "a", but a String column holding
// the same labels sorts "a" first. Ordered by such a column, rows that tie on
// every other column would come out in a different order on each side
// wherever the two types order their values differently, and would do so
// every time. Unordered, they often come out in the same order, such as the
// order in which a table and its copy store them. So the column is left out
// of both orders, like a column that can't be ordered by.
//
// The fallback terms are for a read that has no other column to order by,
// such as when every column's type differs. Unordered, the read wouldn't
// repeat from one read to the next. Ordered by the fallback terms it does,
// and two types that differ but do sort alike still line up.
func sortMismatches(md1, md2 *metadata.Table, sr1, sr2 dialect.StableRead) (mismatched map[string]bool,
	fallback []orderTerm,
) {
	for _, col1 := range md1.Columns {
		if col1 == nil {
			continue
		}
		col2 := md2.Column(col1.Name)
		if col2 == nil || sortTypeOf(sr1, col1.ColumnType) == sortTypeOf(sr2, col2.ColumnType) {
			continue
		}
		if mismatched == nil {
			mismatched = map[string]bool{}
		}
		mismatched[col1.Name] = true
		if col1.Name != "" && !col1.Invisible && !col2.Invisible &&
			!unsortable(sr1, col1.ColumnType) && !unsortable(sr2, col2.ColumnType) {
			fallback = append(fallback, orderTerm{col: col1.Name})
		}
	}
	return mismatched, fallback
}

// sortTypeOf returns sr.SortType(colType), or colType if sr.SortType is nil.
func sortTypeOf(sr dialect.StableRead, colType string) string {
	if sr.SortType == nil {
		return colType
	}
	return sr.SortType(colType)
}

// unsortable returns sr.Unsortable(colType), or false if sr.Unsortable is nil.
func unsortable(sr dialect.StableRead, colType string) bool {
	return sr.Unsortable != nil && sr.Unsortable(colType)
}

// sortPrefix returns the leading positions of md's sort order (its
// metadata.Layout.SortOrder) that are plain columns, up to the first
// expression, because SLQ order_by takes only columns, or the first column
// that SELECT * doesn't return (metadata.Column.Invisible). The diff doesn't
// compare such a column, so the two tables can hold different values in it for
// the same compared row, such as a ClickHouse MATERIALIZED column whose value
// was set on insert. It returns nil if md has no sort order.
func sortPrefix(md *metadata.Table) []orderTerm {
	if md == nil || md.Layout == nil {
		return nil
	}

	var terms []orderTerm
	for _, part := range md.Layout.SortOrder {
		if part == nil || part.Column == "" {
			break
		}
		if col := md.Column(part.Column); col == nil || col.Invisible {
			break
		}
		terms = append(terms, orderTerm{col: part.Column, desc: part.Direction == metadata.SortDesc})
	}
	return terms
}

// commonPrefix returns the terms that a and b share at their start: the same
// column, in the same direction.
func commonPrefix(a, b []orderTerm) []orderTerm {
	var n int
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	if n == 0 {
		return nil
	}
	return a[:n:n]
}

// stableOrderTerms returns the order_by terms of a stable read of md, per sr:
// nil if sr.OrderByColumns is false or md is nil, otherwise prefix, followed
// by every other column of md, ascending, except those sr.Unsortable reports
// and those in mismatched.
//
// A column that SELECT * doesn't return (metadata.Column.Invisible), such as a
// ClickHouse EPHEMERAL column, or a MATERIALIZED or ALIAS column by default,
// is skipped. The diff doesn't need it: rows that tie on every column it
// compares look the same to it, in any order. Ordering by it would also bring
// in values the diff can't see, and can fail where SELECT * doesn't:
// ClickHouse rejects ordering by an EPHEMERAL column, which has no value, and
// computes an ALIAS column, or a MATERIALIZED column that ALTER TABLE added
// after a part was written, for every row, which fails if the expression does,
// as toDate does on a string that isn't a date. A column with an empty name,
// which SQLite permits, is skipped too, because the SLQ parser rejects the
// empty selector `.""`.
func stableOrderTerms(md *metadata.Table, sr dialect.StableRead, prefix []orderTerm,
	mismatched map[string]bool,
) []orderTerm {
	if !sr.OrderByColumns || md == nil {
		return nil
	}

	terms := slices.Clone(prefix)
	for _, col := range md.Columns {
		if col == nil || col.Name == "" || col.Invisible || mismatched[col.Name] {
			continue
		}
		if slices.ContainsFunc(prefix, func(t orderTerm) bool { return t.col == col.Name }) {
			continue
		}
		if unsortable(sr, col.ColumnType) {
			continue
		}
		terms = append(terms, orderTerm{col: col.Name})
	}
	return terms
}
