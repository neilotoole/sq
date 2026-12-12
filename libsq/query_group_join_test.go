package libsq_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestQuery_groupedJoinNames checks what a name without a table refers to, in
// the group_by, having and order_by of a query that groups the rows of a
// join whose two tables each have a column of that name. See #1606.
//
// The query joins the customer table to the payment table on the payment's
// staff_id, so that payment.customer_id and customer.customer_id hold
// different values. It groups on one of the two, which its projection names
// with its table. The test enumerates the ways of writing the query, and
// compares each with reference SQL that names every column in full:
//
//   - The payment rows are the table's, or those of a unique before the join:
//     of all the table's columns, which aren't known, or of a projection,
//     which are.
//   - The group_by names the key with or without its table.
//   - A having filters the groups on their key, named with or without its
//     table.
//   - The projection selects the key under an alias, or under its own name.
//   - An order_by sorts on the key, named with or without its table: before
//     the join, after it, between the group_by and the projection, or after
//     the projection, by the result column's name. A row range follows it.
//
// An order_by before the join sorts the payment rows. The groups keep that
// order if the grouping is on that column. If it's on the customer table's
// column, they don't, and the row range is an error.
//
// A join that follows a unique reads the unique's rows as a subquery. There,
// a name without a table could be either table's column, so each way of
// writing the query that names the key so, at or after the join, is an error.
//
// The pipelines run against SQLite, and against Postgres, which rejects a
// name that SQLite binds leniently, if it's available. Under -short, the test
// runs every fifth query: the number of queries in each of the nested loops
// of groupedJoinQueries has no factor of five, so that still covers each way
// of writing each segment.
func TestQuery_groupedJoinNames(t *testing.T) {
	for _, handle := range []string{sakila.SL3, sakila.Pg} {
		t.Run(handle, func(t *testing.T) {
			th := testh.New(t)
			src := th.Source(handle)

			var failures []string
			var checked, wantErrs int
			for i, q := range groupedJoinQueries() {
				if testing.Short() && i%5 != 0 {
					continue
				}
				checked++

				slq := src.Handle + q.slq
				gotSink, err := th.QuerySLQ(slq, nil)
				if q.wantErr != "" {
					wantErrs++
					if err == nil || !strings.Contains(err.Error(), q.wantErr) {
						failures = append(failures, fmt.Sprintf("%s\n  want error: %s\n  got: %v", slq, q.wantErr, err))
					}
					continue
				}
				if err != nil {
					failures = append(failures, fmt.Sprintf("%s\n  sq error: %v\n  ref: %s", slq, err, q.ref))
					continue
				}

				wantSink, err := th.QuerySQL(src, nil, q.ref)
				require.NoError(t, err, "reference SQL for %s: %s", slq, q.ref)

				got, want := sinkRows(gotSink.Recs), sinkRows(wantSink.Recs)
				if q.ordered {
					// The reference has no row range: SQL's syntax for one
					// differs by database.
					want = want[:min(len(want), groupedJoinRange)]
				} else {
					slices.Sort(got)
					slices.Sort(want)
				}
				if !slices.Equal(got, want) {
					failures = append(failures, fmt.Sprintf("%s\n  ref: %s\n  got %d rows: %s\n  want %d rows: %s",
						slq, q.ref, len(got), head(got), len(want), head(want)))
				}
			}

			t.Logf("checked %d queries, of which %d are errors, %d mismatches", checked, wantErrs, len(failures))
			for i, f := range failures {
				if i == 30 {
					t.Errorf("... and %d more", len(failures)-i)
					break
				}
				t.Errorf("mismatch %d:\n%s", i+1, f)
			}
		})
	}
}

// groupedJoinRange is the size of the row range that follows an order_by in
// the queries of groupedJoinQueries.
const groupedJoinRange = 2

// groupedJoinQuery is a query of TestQuery_groupedJoinNames.
type groupedJoinQuery struct {
	// slq is the query, without its source handle.
	slq string

	// ref is the reference SQL, without the row range.
	ref string

	// wantErr is part of the error that the query results in, or empty.
	wantErr string

	// ordered is true if the query sorts its rows, and takes the first
	// groupedJoinRange of them.
	ordered bool
}

// The places of the order_by in a query of groupedJoinQueries, and how it
// names the group key.
const (
	orderNone = iota
	orderBeforeJoin
	orderBeforeJoinTable
	orderAfterJoin
	orderAfterJoinTable
	orderBeforeProj
	orderBeforeProjTable
	orderAfterProj
	orderPlaces
)

// groupedJoinHead is the payment rows of a query of groupedJoinQueries: the
// table's, or those of a unique.
type groupedJoinHead struct {
	// slq is the segments that result in the rows.
	slq string

	// sub is true if the rows are a subquery's.
	sub bool

	// known is true if the columns that the join's SELECT reads from the
	// rows are known.
	known bool
}

// groupedJoinSpec is a way of writing a query of groupedJoinQueries.
type groupedJoinSpec struct {
	head groupedJoinHead

	// tbl is the table whose customer_id column is the group key.
	tbl string

	// groupKey and havingKey are the selectors of the key in the group_by
	// and in the having. There's no having if havingKey is empty.
	groupKey, havingKey string

	// alias is the alias that the projection gives to the key, or empty.
	alias string

	// order is the place of the order_by: see orderNone.
	order int
}

// query returns the query that's written as s specifies, or false if there's
// no such query.
func (s groupedJoinSpec) query() (groupedJoinQuery, bool) {
	const (
		join = "join(.customer, .payment.staff_id == .customer.customer_id)"
		from = " FROM payment JOIN customer ON payment.staff_id = customer.customer_id"
	)

	key, bare := "."+s.tbl+".customer_id", ".customer_id"
	col := s.tbl + ".customer_id"
	beforeJoin := s.order == orderBeforeJoin || s.order == orderBeforeJoinTable
	if beforeJoin && !s.head.sub {
		// A single SELECT applies an order_by to its result, wherever it's
		// written.
		return groupedJoinQuery{}, false
	}

	// The having keeps some of the groups, but not all: there's a group for
	// each of 599 customers of the payment table, and for each of the two
	// customers that the staff_id values join.
	threshold := map[string][2]string{"payment": {"> 590", "> 590"}, "customer": {"== 2", "= 2"}}[s.tbl]

	q := groupedJoinQuery{ordered: s.order != orderNone}
	orderBy := func(sel string) string { return "order_by(" + sel + "-)" }
	segs := []string{s.head.slq}
	switch s.order {
	case orderBeforeJoin:
		segs = append(segs, orderBy(bare))
	case orderBeforeJoinTable:
		segs = append(segs, orderBy(".payment.customer_id"))
	}
	segs = append(segs, join)
	switch s.order {
	case orderAfterJoin:
		segs = append(segs, orderBy(bare))
	case orderAfterJoinTable:
		segs = append(segs, orderBy(key))
	}
	segs = append(segs, "group_by("+s.groupKey+")")
	q.ref = "SELECT " + col + " AS k, count(*) AS n" + from + " GROUP BY " + col
	if s.havingKey != "" {
		segs = append(segs, "having("+s.havingKey+" "+threshold[0]+")")
		q.ref += " HAVING " + col + " " + threshold[1]
	}
	switch s.order {
	case orderBeforeProj:
		segs = append(segs, orderBy(bare))
	case orderBeforeProjTable:
		segs = append(segs, orderBy(key))
	}

	name := "customer_id"
	if s.alias == "" {
		segs = append(segs, key+", count:n")
	} else {
		name = s.alias
		segs = append(segs, key+":"+s.alias+", count:n")
	}
	if s.order == orderAfterProj {
		segs = append(segs, orderBy("."+name))
	}
	if q.ordered {
		segs = append(segs, fmt.Sprintf(".[0:%d]", groupedJoinRange))
		q.ref += " ORDER BY " + col + " DESC"
	}
	if beforeJoin && s.tbl == "customer" {
		q.wantErr = "can't reach the row range"
	}
	if s.head.sub && s.namesKeyWithoutTable() {
		q.wantErr = "in a join after unique or a row range"
	}

	q.slq = strings.Join(segs, " | ")
	return q, true
}

// namesKeyWithoutTable returns true if a segment of the query that s
// specifies, at or after the join, names the group key without its table. An
// order_by after a projection that gives the key an alias names the alias.
func (s groupedJoinSpec) namesKeyWithoutTable() bool {
	const bare = ".customer_id"
	switch s.order {
	case orderAfterJoin, orderBeforeProj:
		return true
	case orderAfterProj:
		if s.alias == "" {
			return true
		}
	}
	return s.groupKey == bare || s.havingKey == bare
}

// groupedJoinQueries returns the queries of TestQuery_groupedJoinNames.
func groupedJoinQueries() []groupedJoinQuery {
	heads := []groupedJoinHead{
		{slq: ".payment"},
		{slq: ".payment | unique", sub: true},
		{slq: ".payment | .payment_id, .customer_id, .staff_id | unique", sub: true, known: true},
	}

	var queries []groupedJoinQuery
	for _, head := range heads {
		for _, tbl := range []string{"payment", "customer"} {
			key, bare := "."+tbl+".customer_id", ".customer_id"
			for _, groupKey := range []string{key, bare} {
				if groupKey == bare && head.known && tbl == "customer" {
					// The name is the subquery's column, payment's
					// customer_id, which isn't the column that the
					// projection selects.
					continue
				}
				for _, havingKey := range []string{"", key, bare} {
					for _, alias := range []string{"k", ""} {
						for order := range orderPlaces {
							spec := groupedJoinSpec{
								head: head, tbl: tbl, groupKey: groupKey, havingKey: havingKey,
								alias: alias, order: order,
							}
							if q, ok := spec.query(); ok {
								queries = append(queries, q)
							}
						}
					}
				}
			}
		}
	}
	return queries
}
