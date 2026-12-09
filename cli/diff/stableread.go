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
func stableOrders(md1, md2 *metadata.Table, sr1, sr2 dialect.StableRead) (terms1, terms2 []orderTerm) {
	ordered1 := sr1.OrderByColumns && md1 != nil
	ordered2 := sr2.OrderByColumns && md2 != nil

	var prefix1, prefix2 []orderTerm
	switch {
	case ordered1 && ordered2:
		prefix1 = commonPrefix(sortPrefix(md1), sortPrefix(md2))
		prefix2 = prefix1
	case ordered1:
		prefix1 = sortPrefix(md1)
	case ordered2:
		prefix2 = sortPrefix(md2)
	}

	return stableOrderTerms(md1, sr1, prefix1), stableOrderTerms(md2, sr2, prefix2)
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
// by every other column of md, ascending, except those sr.Unsortable reports.
//
// The columns that SELECT * returns, which the diff compares, come first, in
// column order. The stored columns that SELECT * doesn't return
// (metadata.Column.Invisible), such as ClickHouse MATERIALIZED columns, come
// last: there, they only order rows that are the same in every compared
// column, so they can't change which rows the diff pairs.
//
// A column that SELECT * doesn't return and that has no stored value
// (metadata.Column.Unstored) is skipped. A ClickHouse EPHEMERAL column has no
// value, so ClickHouse rejects ordering by it. A ClickHouse ALIAS column is
// computed from the stored columns, and ordering by it would evaluate its
// expression for every row, which SELECT * doesn't, and which can fail, as
// toDate does on a string that isn't a date. A column with an empty name,
// which SQLite permits, is skipped too, because the SLQ parser rejects the
// empty selector `.""`.
func stableOrderTerms(md *metadata.Table, sr dialect.StableRead, prefix []orderTerm) []orderTerm {
	if !sr.OrderByColumns || md == nil {
		return nil
	}

	terms := slices.Clone(prefix)
	var invisible []orderTerm
	for _, col := range md.Columns {
		if col == nil || col.Name == "" || (col.Invisible && col.Unstored) {
			continue
		}
		if slices.ContainsFunc(prefix, func(t orderTerm) bool { return t.col == col.Name }) {
			continue
		}
		if sr.Unsortable != nil && sr.Unsortable(col.ColumnType) {
			continue
		}
		if col.Invisible {
			invisible = append(invisible, orderTerm{col: col.Name})
			continue
		}
		terms = append(terms, orderTerm{col: col.Name})
	}
	return append(terms, invisible...)
}
