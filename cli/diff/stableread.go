package diff

import (
	"context"
	"slices"

	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// stableRead returns the driver type and the dialect.StableRead of td's source:
// how its database reads a table's rows in an order that repeats from one read to the next. The
// positional path needs that, because it pairs the rows of the two tables in
// the order they arrive. See sq#1598.
//
// It returns zero values, which read the table as is, if td's source isn't
// a SQL source. A document source such as CSV is queried through sq's scratch
// database (SQLite or DuckDB), whose plain table read is already stable.
func stableRead(ctx context.Context, ru *run.Run, td source.Table) (drivertype.Type, dialect.StableRead) {
	src, err := ru.Config.Collection.Get(td.Handle)
	if err != nil {
		return "", dialect.StableRead{}
	}

	drvr, err := ru.DriverRegistry.SQLDriverFor(src.Type())
	if err != nil {
		lg.FromContext(ctx).Debug("Diff: no SQL driver for source; reading table as is",
			lga.Src, src, lga.Err, err)
		return "", dialect.StableRead{}
	}

	d := drvr.Dialect()
	return d.Type, d.StableRead
}

// orderPair reports whether to order a side's read, whose dialect.StableRead is
// sr, in a diff of the tables whose metadata is md1 and md2 (nil if a table has
// none). The two are of the same database type if sameType is true. See
// dialect.StableRead.OrderPair.
func orderPair(sr dialect.StableRead, sameType bool, md1, md2 *metadata.Table) bool {
	if !sr.OrderByColumns || sr.OrderPair == nil {
		return sr.OrderByColumns
	}
	return sameType && md1 != nil && md2 != nil && sr.OrderPair(md1.DBTableType, md2.DBTableType)
}

// orderTerm is one term of an SLQ order_by: a column, and its direction.
type orderTerm struct {
	col string
	// sortClause, if non-empty, is the SQL that follows the column in the
	// rendered ORDER BY (see dialect.StableRead.SortClause).
	sortClause string
	desc       bool
}

// newOrderTerm returns the term for the column of the given name and database
// type, per sr.SortClause.
func newOrderTerm(sr dialect.StableRead, col, colType string, desc bool) orderTerm {
	term := orderTerm{col: col, desc: desc}
	if sr.SortClause != nil && !desc {
		term.sortClause = sr.SortClause(colType)
	}
	return term
}

// sortClauses returns the libsq.QueryContext.SortClauses of a read that's
// ordered by terms.
func sortClauses(terms []orderTerm) map[string]string {
	var clauses map[string]string
	for _, term := range terms {
		if term.sortClause == "" {
			continue
		}
		if clauses == nil {
			clauses = make(map[string]string, len(terms))
		}
		clauses[term.col] = term.sortClause
	}
	return clauses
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

// keyTerm is one term of an order over the columns that a diff compares (see
// comparedColumns): the index of a column among them, and its direction.
type keyTerm struct {
	pos  int
	desc bool
}

// stableOrders returns the order_by terms of the stable reads of md1 and md2,
// the two sides of a positional diff, per sr1 and sr2. The names of the
// columns that a read of each table returns, in the order it returns them,
// are names1 and names2 (see resultColumns). A side whose StableRead doesn't
// set OrderByColumns, or that has no metadata or no names (nil), gets nil.
//
// If only one side is ordered, it's ordered by its own columns (see
// sideOrder). If both are, both must be read in the same order for their rows
// to line up (see pairedOrders), and sameOrder reports whether they are: both
// reads are ordered by every column the diff compares, and each column sorts
// the same way in both tables. Then two tables that hold the same rows line
// up, whatever order they store them in.
func stableOrders(md1, md2 *metadata.Table, names1, names2 []string, sr1, sr2 dialect.StableRead,
) (terms1, terms2 []orderTerm, sameOrder bool) {
	ordered1 := sr1.OrderByColumns && md1 != nil && names1 != nil
	ordered2 := sr2.OrderByColumns && md2 != nil && names2 != nil

	switch {
	case ordered1 && ordered2:
		return pairedOrders(md1, md2, names1, names2, sr1, sr2)
	case ordered1:
		terms1 = sideOrder(md1, names1, sr1)
	case ordered2:
		terms2 = sideOrder(md2, names2, sr2)
	}
	return terms1, terms2, false
}

// sideOrder returns the order_by terms of the stable read of md, whose read
// returns the columns named names, when the other side of the diff isn't
// ordered. The read is ordered by the table's sort order first (see
// sortPrefix), which makes it cheap on ClickHouse, because each part of a
// table is stored sorted by its sorting key. Every other column that the diff
// compares, and that sr can order by (see sortable), follows, in the order
// the read returns them. If that leaves out a compared column, the table's
// stored order comes last (see storedOrder).
func sideOrder(md *metadata.Table, names []string, sr dialect.StableRead) []orderTerm {
	cols := comparedColumns(md, names)
	order := sortPrefix(md, sr, cols)
	for i, col := range cols {
		if sortable(sr, col) && !hasPos(order, i) {
			order = append(order, keyTerm{pos: i})
		}
	}
	return orderTerms(cols, sr, order, len(cols), storedOrder(md, sr))
}

// pairedOrders returns the order_by terms of the stable reads of md1 and md2
// when both sides of the diff are ordered: both must be read in the same
// order for their rows to line up. See stableOrders for sameOrder.
//
// The diff compares the two tables' rows column by column, by position: the
// first column that a read of md1 returns with the first that a read of md2
// returns, whatever their names. So the two orders are built from positions
// among the compared columns (see comparedColumns), which names1 and names2
// name, and each side orders by its own column at each position. A column
// renamed in one table is still ordered with its counterpart, and a column
// isn't ordered with a column of the other table that only shares its name.
//
// The order starts with the positions that the two tables' sort orders share
// at their start, in the same direction (see sortPrefix), then every other
// position that can be ordered by (see below), in the order the reads return
// the columns. Two tables whose sort orders differ at their first position
// share none, and are ordered by those other positions alone.
//
// A position is ordered by only if both sides can order by their column
// there (see sortable), and both columns sort the same values in the same
// order, per sr1.SortType and sr2.SortType (see sortTypeOf). The shared sort
// order ends before a position that isn't. The database sorts each side by
// its own type, but the diff compares the values as sq reads them, and two
// types can read as the same values but sort them differently. For example,
// ClickHouse sorts an Enum8('b' = 1, 'a' = 2) column by its numbers, so "b"
// comes before "a", but a String column holding the same labels sorts "a"
// first. Ordered by such a pair of columns, rows that tie on every other
// column would come out in a different order on each side wherever the two
// types order their values differently, and would do so every time.
//
// Rows that tie on every position ordered by, but differ in a column that's
// left out, need an order too: the database's sort doesn't keep them in any
// particular order, and can order them differently in the two tables. So if
// an order leaves out a compared column, the table's stored order comes last
// (see storedOrder), if it has one. A table and a copy of it that store such
// rows in the same order then line up.
//
// If no position can be ordered by, such as when every column's type
// differs, both tables are read in their stored order alone. If either has
// none, both are ordered instead by the positions whose types differ, but
// that both sides can order by: the reads wouldn't otherwise repeat from one
// read to the next, and two types that differ but do sort alike still line
// up.
//
// A column past the last position that both tables have is ordered by after
// the shared positions. No row of the two tables compares as equal then, but
// each read still repeats.
func pairedOrders(md1, md2 *metadata.Table, names1, names2 []string, sr1, sr2 dialect.StableRead,
) (terms1, terms2 []orderTerm, sameOrder bool) {
	cols1, cols2 := comparedColumns(md1, names1), comparedColumns(md2, names2)
	n := min(len(cols1), len(cols2))

	// alike[i] reports whether both sides can order by their column at
	// position i, and sort it alike. differ holds the positions that both
	// sides can order by, but sort differently.
	alike := make([]bool, n)
	var differ []keyTerm
	for i := range n {
		switch {
		case !sortable(sr1, cols1[i]) || !sortable(sr2, cols2[i]):
		case sortTypeOf(sr1, cols1[i].ColumnType) == sortTypeOf(sr2, cols2[i].ColumnType):
			alike[i] = true
		default:
			differ = append(differ, keyTerm{pos: i})
		}
	}

	var order []keyTerm
	key1, key2 := sortPrefix(md1, sr1, cols1), sortPrefix(md2, sr2, cols2)
	for i := 0; i < len(key1) && i < len(key2) && key1[i] == key2[i] && alike[key1[i].pos]; i++ {
		order = append(order, key1[i])
	}
	for i := range n {
		if alike[i] && !hasPos(order, i) {
			order = append(order, keyTerm{pos: i})
		}
	}
	sameOrder = n > 0 && len(order) == n && len(cols1) == len(cols2)

	stored1, stored2 := storedOrder(md1, sr1), storedOrder(md2, sr2)
	if len(order) == 0 && (stored1 == nil || stored2 == nil) {
		order = differ
	}

	terms1 = orderTerms(cols1, sr1, order, n, stored1)
	terms2 = orderTerms(cols2, sr2, order, n, stored2)
	return terms1, terms2, sameOrder
}

// orderTerms returns the order_by terms of a read whose compared columns are
// cols: the column at each position of order, then each column from index n
// on that sr can order by (see sortable), and then, if that leaves out any
// of cols, the terms of stored, the table's stored order (see storedOrder).
// It returns nil if there are no terms.
func orderTerms(cols []*metadata.Column, sr dialect.StableRead, order []keyTerm, n int,
	stored []orderTerm,
) []orderTerm {
	var terms []orderTerm
	for _, k := range order {
		col := cols[k.pos]
		terms = append(terms, newOrderTerm(sr, col.Name, col.ColumnType, k.desc))
	}
	for _, col := range cols[n:] {
		if sortable(sr, col) {
			terms = append(terms, newOrderTerm(sr, col.Name, col.ColumnType, false))
		}
	}
	if len(terms) < len(cols) {
		terms = append(terms, stored...)
	}
	return terms
}

// hasPos reports whether order has a term for position pos.
func hasPos(order []keyTerm, pos int) bool {
	return slices.ContainsFunc(order, func(k keyTerm) bool { return k.pos == pos })
}

// comparedColumns returns the columns that the diff compares of the table
// whose metadata is md: the columns that a read of the table returns, in the
// order it returns them, which names names (see resultColumns). The diff
// compares each with the column at the same index in the other table.
//
// The names come from the database, because md can't give them. A read
// doesn't return every column: SELECT * leaves out a ClickHouse EPHEMERAL
// column, and a MATERIALIZED or ALIAS column unless a source setting such as
// asterisk_include_alias_columns includes it. And it doesn't always return
// them in the table's column order: ClickHouse returns an ALIAS column that
// the setting includes after the table's ordinary columns, wherever the table
// declares it.
//
// A column of the table that the read doesn't return is never ordered by.
// (The columns of a table's stored order aren't the table's own columns: see
// storedOrder.) The diff doesn't need it: rows that tie on every column it
// compares look the same to it, in any order. Ordering by it would also
// bring in values the diff can't see, and can fail where the read doesn't: ClickHouse rejects
// ordering by an EPHEMERAL column, which has no value, and computes an ALIAS
// column, or a MATERIALIZED column that ALTER TABLE added after a part was
// written, for every row, which fails if the expression does, as toDate does
// on a string that isn't a date.
//
// A name that md has no column for, as when the table changed after its
// metadata was fetched, gets a column with no name and no type, which keeps
// its position, and which no read is ordered by (see sortable).
func comparedColumns(md *metadata.Table, names []string) []*metadata.Column {
	cols := make([]*metadata.Column, len(names))
	for i, name := range names {
		if cols[i] = md.Column(name); cols[i] == nil {
			cols[i] = &metadata.Column{}
		}
	}
	return cols
}

// sortable reports whether a read can be ordered by col, per sr: the column's
// type can appear in ORDER BY (see dialect.StableRead.Unsortable), and it has
// a name. SQLite permits a column with an empty name, but the SLQ parser
// rejects the empty selector `.""`.
func sortable(sr dialect.StableRead, col *metadata.Column) bool {
	return col.Name != "" && (sr.Unsortable == nil || !sr.Unsortable(col.ColumnType))
}

// sortTypeOf returns sr.SortType(colType), or colType if sr.SortType is nil.
func sortTypeOf(sr dialect.StableRead, colType string) string {
	if sr.SortType == nil {
		return colType
	}
	return sr.SortType(colType)
}

// storedOrder returns ascending terms for the columns that give the position
// at which md's table stores each row, per sr.StoredOrder: ordered by them,
// the rows come back in the order the table stores them. It returns nil if
// the table has no such columns.
//
// The columns aren't ones that a read of the table returns: on ClickHouse
// they are virtual columns of a MergeTree table. If md has a column of its
// own with the name of one of them, the name refers to that column instead,
// and storedOrder returns nil.
func storedOrder(md *metadata.Table, sr dialect.StableRead) []orderTerm {
	if sr.StoredOrder == nil {
		return nil
	}

	cols := sr.StoredOrder(md.DBTableType)
	if slices.ContainsFunc(cols, func(col string) bool { return md.Column(col) != nil }) {
		return nil
	}
	var terms []orderTerm
	for _, col := range cols {
		terms = append(terms, newOrderTerm(sr, col, "", false))
	}
	return terms
}

// sortPrefix returns the leading positions of md's sort order (its
// metadata.Layout.SortOrder) that a read of md can be ordered by, as indexes
// into cols, md's compared columns (see comparedColumns). It returns nil if
// md has no sort order. It stops at the first position that is any of:
//
//   - An expression, because SLQ order_by takes only columns.
//   - A column that isn't in cols, which a read of md doesn't return. The
//     diff doesn't compare such a column, so the two tables can hold
//     different values in it for the same compared row, such as a ClickHouse
//     MATERIALIZED column whose value was set on insert.
//   - A column that sr can't order by (see sortable).
//   - A column that an earlier position of the sort order already has.
func sortPrefix(md *metadata.Table, sr dialect.StableRead, cols []*metadata.Column) []keyTerm {
	if md.Layout == nil {
		return nil
	}

	var key []keyTerm
	for _, part := range md.Layout.SortOrder {
		if part == nil || part.Column == "" {
			break
		}
		pos := slices.IndexFunc(cols, func(col *metadata.Column) bool { return col.Name == part.Column })
		if pos < 0 || !sortable(sr, cols[pos]) || hasPos(key, pos) {
			break
		}
		key = append(key, keyTerm{pos: pos, desc: part.Direction == metadata.SortDesc})
	}
	return key
}
