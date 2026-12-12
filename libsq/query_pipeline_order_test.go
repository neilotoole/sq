package libsq_test

import (
	"fmt"
	rand "math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestQuery_pipelineOrder checks the query planner against a reference
// rendering of SLQ's pipeline semantics, for generated pipelines that hold
// a unique or a row range, or an order_by before a projection that swaps
// two columns' names. See #1583, #1604 and #1617.
//
// Each generated segment has an SLQ form, and a reference SQL form that
// applies it to the rows of the previous segment, as a subquery. The
// reference carries a hidden __ord column, which holds the rows' order:
// order_by sets it, and a row range takes rows by it. The reference is
// written by hand for each segment kind, independently of sq's renderer.
// The test runs both forms against SQLite, and compares their results: in
// order, if the pipeline's row order is defined, or else as a multiset.
//
// The pipelines read the payment table, and may join the customer table,
// at the start or after a unique or a row range. Selectors may be qualified
// with the table's name or alias. From a join on, they all are: a selector
// that names a table finds only a column that a join's projection selected
// with that table. In a pipeline that joins after a unique, a row range or a
// projection, they all are from the start: there, a selector without a table
// names a column of the rows before the join. A unique may select every
// column of the table. An order_by may follow the join, before the projection
// that selects the join's columns.
//
// A group_by may precede the aggregate projection that it groups, with a
// where, a join, a unique, an order_by or a row range between the two: the
// order_by sorts the groups on their key or on the aggregate's alias, in
// either direction, and may name the key otherwise than the projection does,
// with or without its table. The order_by may follow a row range that takes
// every group. The projection may swap the names of the key and the
// aggregate, or give the key's name to an expression. A having may follow the
// group_by: it filters the groups on an aggregate, or on their key, whatever
// the projection names the key. Right after a join, the group key may be a
// column of the joined table, or the join's column, which both tables have.
//
// An order_by may also precede the grouping: on the group key, with a unique
// between the two, and a projection that may omit the key or rename it, or
// give the key's name to the aggregate, after a unique; or on the
// aggregate's alias, where that name can only be the alias. Right
// after a unique of the table's rows, whose columns aren't known, that name
// could be a column: the groups then have no order, and a row range or
// rownum() after them is an error, which the test expects.
//
// A projection after an order_by may swap the names of the sort column and
// another column: the order_by sorts on the column that the projection
// reads.
//
// An order_by may also sort on an alias that the projection after it
// defines, and then on a column whose name that projection gives to a result
// column: that column itself, an expression over it, or another column. The
// two share a SELECT, whose ORDER BY sorts on the column that the projection
// reads. Such a pipeline ends there, or with a row range.
//
// After a unique or a row range, an order_by may follow a projection, and
// sort on an alias that it defines. A second projection then gives that name
// to another column, renames the alias, or drops it: it reads the order_by's
// SELECT as a subquery, and its rows stay sorted on the first projection's
// alias.
//
// A subquery's rows have no order of their own (#1619). The rows keep their
// order through a subquery that selects the columns that they're sorted on.
// A projection may drop such a column: its SELECT still sorts its rows, and
// a segment that reads that SELECT as a subquery gets them in no order. That's
// a where on one of the projection's aliases, after a unique or a row range,
// and a where or a join after a row range. The test then compares the
// results as a multiset, and expects an error from a row range that follows.
//
// After a unique or a row range that follows a projection, a projection may
// select a column that the earlier one dropped: an error, which the test
// expects.
//
// Right after a join that reads a subquery, an order_by may sort on a column
// of the subquery that the projection can't name with its table: an alias.
// A projection that gives that name to another column makes the order_by's
// name ambiguous: an error, which the test expects.
//
// Shapes whose meaning is still open (#1616) aren't generated: a projection
// after a projection with aliases or functions, before any unique or row
// range; a where after a projection whose alias shadows a column, before any
// unique or row range (#1613); and a where after rownum() (#1631), or after
// an aggregation before any unique or row range.
func TestQuery_pipelineOrder(t *testing.T) {
	const seed = 1583
	pipelines := 800
	if testing.Short() {
		pipelines = 200
	}

	th := testh.New(t)
	src := th.Source(sakila.SL3)

	rng := rand.New(rand.NewPCG(seed, 1604))
	seen := map[string]bool{}
	var failures []string
	var checked, parseErrs, swapped, keySwapped, keyShadowed, keyHaving, joinedKey, aggAsKey, forward, wantErrs int
	var orderLost, joinSplit, joinWhere, between, dropped int

	for attempts := 0; checked < pipelines && attempts < pipelines*50; attempts++ {
		p := genPipeline(rng)
		if p == nil || seen[p.slq] {
			continue
		}
		seen[p.slq] = true

		slq := src.Handle + "." + p.slq
		if _, err := ast.Parse(lg.Discard(), slq); err != nil {
			// Some generated pipelines aren't valid SLQ.
			parseErrs++
			continue
		}
		checked++
		if p.swapped {
			swapped++
		}
		if p.keySwapped {
			keySwapped++
		}
		if p.keyShadowed {
			keyShadowed++
		}
		if p.keyHaving {
			keyHaving++
		}
		if p.joinedKey {
			joinedKey++
		}
		if p.aggAsKey {
			aggAsKey++
		}
		if p.forward {
			forward++
		}
		if p.orderLost {
			orderLost++
		}
		if p.joinSplit {
			joinSplit++
		}
		if p.joinWhere {
			joinWhere++
		}
		if p.between {
			between++
		}
		if p.dropped {
			dropped++
		}

		gotSink, err := th.QuerySLQ(slq, nil)
		if p.wantErr != "" {
			wantErrs++
			if err == nil || !strings.Contains(err.Error(), p.wantErr) {
				failures = append(failures, fmt.Sprintf("%s\n  want error: %s\n  got: %v", slq, p.wantErr, err))
			}
			continue
		}
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s\n  sq error: %v\n  ref: %s", slq, err, p.refSQL()))
			continue
		}

		wantSink, err := th.QuerySQL(src, nil, p.refSQL())
		require.NoError(t, err, "reference SQL for %s: %s", slq, p.refSQL())

		got, want := sinkRows(gotSink.Recs), sinkRows(wantSink.Recs)
		if !p.ordered {
			slices.Sort(got)
			slices.Sort(want)
		}
		if !slices.Equal(got, want) {
			failures = append(failures, fmt.Sprintf("%s\n  ref: %s\n  got %d rows: %s\n  want %d rows: %s",
				slq, p.refSQL(), len(got), head(got), len(want), head(want)))
		}
	}

	t.Logf("checked %d pipelines, of which %d swap column names after an order_by, %d swap the names "+
		"of a group key and its aggregate, %d give the key's name to an expression, %d filter the groups "+
		"on their key, %d group by a joined table's column, %d give the key's name to the aggregate, "+
		"%d sort on a later alias and a column that it shadows, %d sort on an alias between two "+
		"projections, %d read sorted rows as a subquery that doesn't select the sort column, %d give "+
		"another column the name that an order_by sorts on after a join, %d filter on an alias of a join's "+
		"projection that the subquery before the join has a column of, %d select a column that an earlier "+
		"projection dropped, and %d are errors (%d more weren't valid SLQ), %d mismatches",
		checked, swapped, keySwapped, keyShadowed, keyHaving, joinedKey, aggAsKey, forward, between,
		orderLost, joinSplit, joinWhere, dropped, wantErrs, parseErrs, len(failures))
	for i, f := range failures {
		if i == 30 {
			t.Errorf("... and %d more", len(failures)-i)
			break
		}
		t.Errorf("mismatch %d:\n%s", i+1, f)
	}
}

// pipeCol is a result column of a generated pipeline.
type pipeCol struct {
	// name is the column's name in the pipeline's results.
	name string

	// table is the column's table, "payment" or "customer", or empty if the
	// column is computed, such as an aggregate.
	table string

	// base is the column's name in its table.
	base string

	// alias is true if the pipeline's latest projection gave the column its
	// name, and no unique or row range has followed that projection.
	alias bool
}

// orderPipeline is a generated SLQ pipeline, and its reference SQL.
type orderPipeline struct {
	numeric map[string]bool
	slq     string
	ref     string

	// unique is the name of a result column whose values are unique, or
	// empty.
	unique string

	// groupKey is the group key of the pipeline's aggregation, if it groups
	// its rows.
	groupKey pipeCol

	// wantErr is part of the error that the pipeline results in, or empty. A
	// pipeline that results in an error has no further segments.
	wantErr string

	// payment and customer are the names the SLQ uses for the tables: their
	// names or aliases.
	payment, customer string

	cols []pipeCol
	segs []string

	// ordered is true if the rows' order is defined.
	ordered bool

	// agg is true if the pipeline has aggregated, and narrowedSinceAgg is
	// true if a unique or row range follows the aggregation. aggAfterNarrow
	// is true if the aggregation follows a unique or row range: it reads
	// from a subquery.
	agg, narrowedSinceAgg, aggAfterNarrow bool

	// projNonPlain is true if a projection with aliases or functions
	// follows the last unique or row range, and projRowNum is true if it
	// holds rownum().
	projNonPlain, projRowNum bool

	// mustProject is true after a join: the join's columns are selected
	// next, since MySQL and SQL Server reject the duplicate column names of
	// "SELECT *" on a join in a subquery (#1618).
	mustProject bool

	// keySwapped is true if an aggregate projection swapped the names of
	// its group key and its aggregate, and keyShadowed is true if it gave
	// the key's name to an expression.
	keySwapped, keyShadowed bool

	// projected is true if the pipeline has a projection, and knownInput is
	// true if it had one before its latest unique or row range: the columns
	// that the SELECT after them reads are then known. projSinceNarrow is
	// true if it has one after its latest unique or row range.
	projected, knownInput, projSinceNarrow bool

	// keyHaving is true if a having filters the groups on their key, and
	// joinedKey is true if the group key is a column of the joined table,
	// in the SELECT that joins it.
	keyHaving, joinedKey bool

	// sortKeyOmitted is true if an aggregate projection omits the group key
	// that its groups are sorted on. A row range right after it takes the
	// sorted groups, in order. The rows of any other later segment have no
	// defined order: they don't hold the key.
	sortKeyOmitted bool

	// rangeAfterOmitted is true if a row range followed the projection that
	// set sortKeyOmitted.
	rangeAfterOmitted bool

	// aggAsKey is true if that projection gave its aggregate the key's name.
	aggAsKey bool

	// swapped is true if a projection swapped the names of the sort column
	// and another column.
	swapped bool

	// forward is true if an order_by sorts on an alias that the projection
	// after it defines, and on a column whose name that projection gives to
	// a result column: see stepOrderForward. The pipeline has no further
	// segments.
	forward bool

	// sortCols holds the names of the result columns that hold the values
	// that the pipeline's order_by sorted on, if sortSet is true. It's empty
	// if a projection since dropped one of those columns: see sortDropped.
	sortCols []string
	sortSet  bool

	// rangeHere is true if the pipeline's row range is in the SELECT that
	// the next segment is added to, or reads from: no segment since has read
	// that SELECT as a subquery.
	rangeHere bool

	// orderAfterJoin is true if the pipeline's order_by is written right
	// after its join, before the projection that selects the join's columns.
	orderAfterJoin bool

	// between is true if an order_by sorts on an alias of the projection
	// before it, and another projection follows: see stepOrderBetween.
	between bool

	// dropped is true if a projection reads a column that the rows no longer
	// hold: see projectDropped.
	dropped bool

	// orderLost is true if a segment read sorted rows as a subquery that
	// doesn't select a column that they're sorted on, and joinSplit is true
	// if a projection gave another column the name that an order_by sorts
	// on, right after a join, in a way that's an error: see stepProject.
	// joinWhere is true if a where names an alias of a join's projection
	// that could also be a column of the subquery before the join, which is
	// an error: see stepWhere.
	orderLost, joinSplit, joinWhere bool

	// subJoin is true if the pipeline's join follows a unique or a row
	// range: it joins the customer table to a subquery. There, a selector
	// names its table, unless it names an alias.
	subJoin bool

	// subNames holds the names of the columns of the subquery that the
	// pipeline's join reads, if stepJoin added the join after a unique or a
	// row range, unless that subquery selects every column of the table: its
	// columns aren't known then. subKnown is true if its columns are sure to
	// be known: a projection after the unique or the row range may share the
	// join's SELECT, which then reads rows whose columns aren't known.
	// joinProjSeg is the number of the pipeline's segments up to the
	// projection that selects that join's columns, or zero. A where that
	// directly follows that projection, on an alias of it that's also a
	// name of the subquery's columns, is an error: see stepWhere.
	subNames    map[string]bool
	subKnown    bool
	joinProjSeg int

	// qualifyAll is true if every selector of a table's column names its
	// table: see sel.
	qualifyAll bool

	narrowed, joined, hasWhere, hasOrder, hasRange, hasRowNum bool
}

func (p *orderPipeline) names() []string {
	names := make([]string, len(p.cols))
	for i, c := range p.cols {
		names[i] = c.name
	}
	return names
}

func (p *orderPipeline) colList() string {
	return strings.Join(p.names(), ", ")
}

func (p *orderPipeline) refSQL() string {
	sql := "SELECT " + p.colList() + " FROM (" + p.ref + ")"
	if p.ordered {
		sql += " ORDER BY __ord"
	}
	return sql
}

// wrap sets p.ref to tmpl, with "{R}" replaced by the current p.ref.
func (p *orderPipeline) wrap(tmpl string) {
	p.ref = strings.Replace(tmpl, "{R}", p.ref, 1)
}

func (p *orderPipeline) find(name string) (pipeCol, bool) {
	for _, c := range p.cols {
		if c.name == name {
			return c, true
		}
	}
	return pipeCol{}, false
}

// sortDropped returns true if the rows no longer hold a column that the
// pipeline's order_by sorted on. The SELECT of the projection that dropped
// the column still sorts its rows. A SELECT that reads it as a subquery
// can't: its rows have no order.
func (p *orderPipeline) sortDropped() bool {
	return p.sortSet && len(p.sortCols) == 0
}

// clearAliases marks p's columns as those of a subquery: a unique or a row
// range follows the projection that named them.
func (p *orderPipeline) clearAliases() {
	for i := range p.cols {
		p.cols[i].alias = false
	}
}

// sel returns an SLQ selector for c: qualified with its table, at random,
// or always if both tables have a column of that name, or if p.qualifyAll
// is true. It's true from a pipeline's join on: a selector that names a
// table finds only a column that a join's projection selected with that
// table, so the projections after a join all name it. It's true from the
// start of a pipeline that may join after a unique, a row range or a
// projection: there, a column that's written without its table is one of
// the subquery that the join reads, and the join's projection may not find
// it otherwise. See mayJoin.
func (p *orderPipeline) sel(rng *rand.Rand, c pipeCol) string {
	if c.table == "" || c.name != c.base {
		return "." + c.name
	}

	tbl := p.payment
	if c.table == "customer" {
		tbl = p.customer
	}
	if c.base == "customer_id" || c.base == "last_update" || p.qualifyAll || rng.IntN(2) == 0 {
		return "." + tbl + "." + c.base
	}
	return "." + c.base
}

// orderThresholds are where() thresholds by column, chosen so that a
// filter keeps some rows but not all.
var orderThresholds = map[string]string{
	"payment_id": "8000", "customer_id": "300", "staff_id": "1", "rental_id": "8000",
	"amount": "3", "n": "20", "store_id": "1", "address_id": "300",
}

func genPipeline(rng *rand.Rand) *orderPipeline {
	p := &orderPipeline{
		numeric: map[string]bool{
			"payment_id": true, "customer_id": true, "staff_id": true, "rental_id": true, "amount": true,
		},
		unique:     "payment_id",
		qualifyAll: rng.IntN(2) == 0,
		ref:        "SELECT *, row_number() OVER (ORDER BY payment_id) AS __ord FROM payment",
		payment:    "payment",
		customer:   "customer",
	}
	for _, c := range []string{
		"payment_id", "customer_id", "staff_id", "rental_id", "amount", "payment_date", "last_update",
	} {
		p.cols = append(p.cols, pipeCol{name: c, table: "payment", base: c})
	}

	head := "payment"
	if rng.IntN(3) == 0 {
		head, p.payment, p.customer = "payment:p", "p", "c"
	}

	steps := 1 + rng.IntN(6)
	for range steps {
		// Try a few kinds until one applies.
		for try := 0; try < 12; try++ {
			if p.step(rng) {
				break
			}
		}
	}

	if (!p.narrowed && !p.swapped && !p.forward) || p.mustProject {
		// Other pipelines without a unique or a row range render as one
		// SELECT, as they always have: out of scope here.
		return nil
	}

	p.slq = head + " | " + strings.Join(p.segs, " | ")
	return p
}

// unknownInput returns true if a segment that's added to p joins the SELECT of
// a unique of a table's rows, whose columns aren't known.
func (p *orderPipeline) unknownInput() bool {
	return p.narrowed && !p.hasRange && !p.knownInput && !p.projSinceNarrow && !p.joined
}

// readsUnknown returns true if the SELECT that a segment added to p joins
// reads the rows of a unique of a table, whose columns aren't known. A
// projection that follows the unique doesn't change that: it shares the
// segment's SELECT, or is read by it as a subquery that the names of the
// unique's columns pass through.
func (p *orderPipeline) readsUnknown() bool {
	return p.narrowed && !p.hasRange && !p.knownInput && !p.joined
}

// step adds a random segment to p, and returns false if the chosen kind
// doesn't apply in p's state.
func (p *orderPipeline) step(rng *rand.Rand) bool {
	if p.wantErr != "" || p.forward {
		return false
	}
	omitted, n := p.sortKeyOmitted, len(p.segs)
	ok := p.stepKind(rng)
	switch {
	case !ok || !omitted:
	case len(p.segs) == n+1 && strings.HasPrefix(p.segs[n], ".[") && !p.rangeAfterOmitted:
		// The row range shares the grouped query's SELECT, which sorts its
		// groups.
		p.rangeAfterOmitted = true
	default:
		p.ordered = false
	}
	return ok
}

// stepKind implements step.
func (p *orderPipeline) stepKind(rng *rand.Rand) bool {
	if p.mustProject {
		// The join's columns are selected next: by a projection, or by an
		// aggregate projection, which shares the join's SELECT. An order_by
		// may come first.
		switch rng.IntN(5) {
		case 0:
			if p.stepOrderBy(rng) {
				p.orderAfterJoin = true
				return true
			}
		case 1:
			if p.stepAggregate(rng) {
				p.mustProject = false
				return true
			}
		}
		return p.stepProject(rng)
	}

	if p.unknownInput() && !p.agg && !p.hasOrder && rng.IntN(3) == 0 && p.stepAggregate(rng) {
		// Favor an aggregation right after a unique of a table's rows: see
		// stepOrderBeforeGroup.
		return true
	}

	if rng.IntN(12) == 0 && p.projectDropped(rng) {
		// Favor a projection of a dropped column: few pipelines are in a
		// state that it applies in.
		return true
	}

	if !p.hasOrder && rng.IntN(48) == 0 && p.stepOrderBetween(rng) {
		// Favor an order_by between two projections: few pipelines are in a
		// state that it applies in.
		return true
	}

	switch rng.IntN(9) {
	case 0:
		return p.stepWhere(rng)
	case 8:
		// Such a pipeline ends there, so it's generated less often.
		return rng.IntN(4) == 0 && p.stepOrderForward(rng)
	case 1:
		return p.stepOrderBy(rng)
	case 2:
		return p.stepRange(rng)
	case 3:
		return p.stepUnique(rng)
	case 4:
		return p.stepProject(rng)
	case 5:
		return p.stepAggregate(rng)
	case 6:
		return p.stepJoin(rng)
	default:
		return p.stepRowNum(rng)
	}
}

func (p *orderPipeline) stepJoin(rng *rand.Rand) bool {
	if !p.mayJoin() {
		return false
	}
	if p.joined || p.projNonPlain || (p.agg && !p.narrowedSinceAgg && !p.aggAfterNarrow) {
		// A join after an aggregation in the first SELECT joins before
		// aggregating, as on master: a question for #1616.
		return false
	}
	if c, ok := p.find("customer_id"); !ok || c.table != "payment" {
		return false
	}

	p.segs = append(p.segs, p.joinSeg(rng))
	p.wrapJoin()
	if p.narrowed && (p.projected || p.agg) {
		p.subNames, p.subKnown = map[string]bool{}, p.knownInput || p.agg
		for _, name := range p.names() {
			p.subNames[name] = true
		}
	}
	for _, c := range []string{"store_id", "address_id", "first_name"} {
		p.cols = append(p.cols, pipeCol{name: c, table: "customer", base: c})
	}
	p.numeric["store_id"], p.numeric["address_id"] = true, true
	p.joined, p.mustProject = true, true
	p.subJoin, p.qualifyAll = p.narrowed, true
	if p.rangeHere && p.sortDropped() {
		// The join reads the row range's SELECT as a subquery, which doesn't
		// select the column that its rows are sorted on.
		p.ordered, p.orderLost = false, true
	}
	p.rangeHere = false
	return true
}

// mayJoin returns true if a join can be added to p: see sel.
func (p *orderPipeline) mayJoin() bool {
	return p.qualifyAll || (!p.narrowed && !p.projected)
}

// joinSeg returns an SLQ segment that joins the customer table.
func (p *orderPipeline) joinSeg(rng *rand.Rand) string {
	tbl := ".customer"
	if p.customer != "customer" {
		tbl = ".customer:" + p.customer
	}

	// Every payment has a customer, so a left join gives the same rows.
	switch rng.IntN(3) {
	case 0:
		return fmt.Sprintf("join(%s, .customer_id)", tbl)
	case 1:
		return fmt.Sprintf("join(%s, .%s.customer_id == .%s.customer_id)", tbl, p.payment, p.customer)
	default:
		return fmt.Sprintf("left_join(%s, .%s.customer_id == .%s.customer_id)", tbl, p.payment, p.customer)
	}
}

// wrapJoin joins the customer table to the reference's rows.
func (p *orderPipeline) wrapJoin() {
	p.wrap("SELECT r.*, cu.store_id, cu.address_id, cu.first_name FROM ({R}) r " +
		"JOIN customer cu ON r.customer_id = cu.customer_id")
}

// whereCandidates returns the columns that a where can filter on.
func (p *orderPipeline) whereCandidates() []pipeCol {
	var candidates []pipeCol
	for _, c := range p.cols {
		if !p.numeric[c.name] {
			continue
		}
		if _, ok := orderThresholds[c.base]; ok {
			candidates = append(candidates, c)
		} else if _, ok := orderThresholds[c.name]; ok {
			candidates = append(candidates, c)
		}
	}
	return candidates
}

func (p *orderPipeline) stepWhere(rng *rand.Rand) bool {
	if p.hasWhere {
		return false
	}
	if (p.agg && !p.narrowedSinceAgg && !p.aggAfterNarrow) || (p.projRowNum && !p.narrowed) {
		// The where would share a SELECT with the aggregation or rownum(),
		// and filter before it, as in master: only a pipeline that reads
		// from a subquery is planned.
		return false
	}
	if p.swapped && !p.narrowed {
		// The where would share a SELECT with the projection, and read the
		// table's column, not the result column of that name (#1613).
		return false
	}

	// After the projection of a join to a subquery, an alias that has the
	// name of one of the subquery's columns could be either. A where that
	// directly follows the projection is then an error, if the subquery's
	// columns are known. Such a where isn't generated where they may not
	// be, nor later in the pipeline: there it's an error too, unless a
	// unique or a row range has since taken the projection's rows.
	ambiguous := func(c pipeCol) bool { return c.alias && p.subNames[c.name] }
	candidates := p.whereCandidates()
	if !p.subKnown || p.joinProjSeg != len(p.segs) {
		candidates = slices.DeleteFunc(candidates, ambiguous)
	}
	if len(candidates) == 0 {
		return false
	}

	c := candidates[rng.IntN(len(candidates))]
	threshold := orderThresholds[c.base]
	if threshold == "" {
		threshold = orderThresholds[c.name]
	}
	if ambiguous(c) {
		p.segs = append(p.segs, fmt.Sprintf("where(.%s > %s)", c.name, threshold))
		p.wantErr = fmt.Sprintf("column {.%s} is ambiguous, in a join after unique or a row range", c.name)
		p.hasWhere, p.joinWhere = true, true
		return true
	}
	p.segs = append(p.segs, fmt.Sprintf("where(%s > %s)", p.sel(rng, c), threshold))
	p.wrap(fmt.Sprintf("SELECT * FROM ({R}) WHERE %s > %s", c.name, threshold))
	p.hasWhere = true

	// The where reads the SELECT before it as a subquery if that SELECT has
	// the row range, or, after a unique or a row range, if the where names
	// an alias of its projection, or if the projection holds rownum(). If
	// the subquery doesn't select a column that its rows are sorted on, the
	// where's rows have no order, and a row range can't take them.
	subquery := p.rangeHere || (p.narrowed && (c.alias || p.projRowNum))
	if subquery && p.ordered && p.sortDropped() {
		p.ordered, p.orderLost = false, true
		if !p.hasRange && rng.IntN(2) == 0 {
			p.segs = append(p.segs, ".[0:3]")
			p.wantErr = "can't reach the row range"
		}
	}
	p.rangeHere = false
	return true
}

func (p *orderPipeline) stepOrderBy(rng *rand.Rand) bool {
	if p.hasOrder || p.unique == "" {
		return false
	}

	c, _ := p.find(p.unique)
	dir, desc := "", ""
	if rng.IntN(2) == 0 {
		dir, desc = "-", " DESC"
	}
	p.segs = append(p.segs, fmt.Sprintf("order_by(%s%s)", p.sel(rng, c), dir))
	p.wrap(fmt.Sprintf("SELECT %s, row_number() OVER (ORDER BY %s%s) AS __ord FROM ({R})",
		p.colList(), p.unique, desc))
	p.hasOrder, p.ordered = true, true
	p.sortCols, p.sortSet = []string{p.unique}, true
	return true
}

// stepOrderForward adds an order_by, and the projection that it's written
// before. The order_by sorts on fwd, an alias that the projection defines,
// and then on the pipeline's unique column, whose name the projection gives
// to a result column: the unique column itself, an expression over it, or
// another column. A row range may follow.
//
// The order_by precedes the projection, so it sorts on the unique column
// that the projection reads, whatever the result columns are named. It also
// needs the projection, for fwd, so the two share a SELECT. That takes the
// names of the columns that the SELECT reads to be known: after a unique or
// a row range, a projection precedes them. Half of the pipelines that read
// the table get such a projection and a unique first: see narrowKnown.
func (p *orderPipeline) stepOrderForward(rng *rand.Rand) bool {
	if p.hasOrder || p.unique == "" || p.joined || p.agg || p.projNonPlain || p.mustProject ||
		(p.narrowed && !p.knownInput) {
		return false
	}

	u, _ := p.find(p.unique)
	var others []pipeCol
	for _, c := range p.cols {
		if c.name != u.name && c.name != "customer_id" && c.name != "last_update" {
			others = append(others, c)
		}
	}
	if len(others) == 0 {
		return false
	}
	v := others[rng.IntN(len(others))]

	if !p.narrowed && rng.IntN(2) == 0 {
		p.narrowKnown(rng, u, v)
	}

	dir, desc := "", ""
	if rng.IntN(2) == 0 {
		dir, desc = "-", " DESC"
	}
	p.segs = append(p.segs, fmt.Sprintf("order_by(.fwd%s, .%s)", dir, u.name))
	p.wrap(fmt.Sprintf("SELECT %s, row_number() OVER (ORDER BY %s%s, %s) AS __ord FROM ({R})",
		p.colList(), v.name, desc, u.name))

	us, vs := p.sel(rng, u), p.sel(rng, v)
	fwd := pipeCol{name: "fwd", table: v.table, base: v.base}
	var slq, ref string
	numeric := map[string]bool{"fwd": p.numeric[v.name]}
	switch variant := rng.IntN(3); {
	case variant == 0 && p.numeric[u.name]:
		// An expression over the unique column takes its name.
		slq = fmt.Sprintf("1000000-%s:%s, %s:fwd", us, u.name, vs)
		ref = fmt.Sprintf("1000000-%s AS %s, %s AS fwd", u.name, u.name, v.name)
		p.cols = []pipeCol{{name: u.name}, fwd}
		numeric[u.name] = true
	case variant == 1:
		// Another column takes the unique column's name.
		slq = fmt.Sprintf("%s:uk, %s:fwd, %s:%s", us, vs, vs, u.name)
		ref = fmt.Sprintf("%s AS uk, %s AS fwd, %s AS %s", u.name, v.name, v.name, u.name)
		p.cols = []pipeCol{
			{name: "uk", table: u.table, base: u.base},
			fwd,
			{name: u.name, table: v.table, base: v.base},
		}
		numeric["uk"], numeric[u.name] = p.numeric[u.name], p.numeric[v.name]
		p.unique = "uk"
	default:
		// The unique column keeps its name, as an alias.
		slq = fmt.Sprintf("%s:%s, %s:fwd", us, u.name, vs)
		ref = fmt.Sprintf("%s AS %s, %s AS fwd", u.name, u.name, v.name)
		p.cols = []pipeCol{{name: u.name, table: u.table, base: u.base}, fwd}
		numeric[u.name] = p.numeric[u.name]
	}
	p.segs = append(p.segs, slq)
	p.wrap(fmt.Sprintf("SELECT %s, __ord FROM ({R})", ref))
	p.numeric = numeric
	p.hasOrder, p.ordered, p.projected, p.projNonPlain, p.forward = true, true, true, true, true

	if rng.IntN(2) == 0 {
		p.segs = append(p.segs, ".[0:5]")
		p.wrap("SELECT * FROM ({R}) ORDER BY __ord LIMIT 5 OFFSET 0")
		p.hasRange, p.narrowed = true, true
	}
	return true
}

// stepOrderBetween adds a projection, an order_by and a second projection,
// after a unique or a row range. The first projection gives a column the
// alias btw. The order_by sorts on that alias, and then on the pipeline's
// unique column. Only the first projection gives btw its meaning, so the
// second never takes its place in the order_by's SELECT: it reads that SELECT
// as a subquery. It gives the alias's name to the unique column, renames the
// alias, drops it, or selects btw's column again, the same way, with or
// without btw2, another alias of the first projection. The rows stay sorted
// on the first projection's btw. An order_by that also sorts on an alias of
// the second projection is an error, since its SELECT doesn't have that
// column: see orderBetweenLaterAlias and orderBetweenInputName. See
// orderBetweenRenamed for a column that the projections select with its
// table.
//
// A pipeline that has no unique or row range gets a projection and a unique
// first: see narrowKnown.
func (p *orderPipeline) stepOrderBetween(rng *rand.Rand) bool {
	if p.hasOrder || p.unique == "" || p.joined || p.agg || p.projNonPlain || p.mustProject {
		return false
	}

	u, _ := p.find(p.unique)
	var others []pipeCol
	for _, c := range p.cols {
		if c.name != u.name && c.name != "customer_id" && c.name != "last_update" {
			others = append(others, c)
		}
	}
	if len(others) == 0 {
		return false
	}
	v := others[rng.IntN(len(others))]
	known := !p.narrowed
	if known {
		p.narrowKnown(rng, u, v)
	}

	dir, desc := "", ""
	if rng.IntN(2) == 0 {
		dir, desc = "-", " DESC"
	}

	selU, selV := p.sel(rng, u), p.sel(rng, v)
	variant := rng.IntN(8)
	switch {
	case variant == 5 && known:
		p.orderBetweenInputName(v, selU, dir)
		return true
	case variant == 6 && u.table == "payment" && v.table == "payment" && u.name == u.base && v.name == v.base:
		p.orderBetweenRenamed(u, v, selU, selV, dir, desc)
		return true
	case variant == 7:
		p.orderBetweenLaterAlias(rng, u, v, selU, selV, dir)
		return true
	case variant >= 5:
		variant = rng.IntN(5)
	}

	// also is a second alias of the first projection, for the unique column.
	also, alsoSQL := "", ""
	if variant == 3 {
		also, alsoSQL = fmt.Sprintf(", %s:btw2", selU), fmt.Sprintf(", %s AS btw2", u.name)
	}
	p.segs = append(p.segs, fmt.Sprintf("%s, %s:btw%s", selU, selV, also),
		fmt.Sprintf("order_by(.btw%s, .%s)", dir, u.name))
	p.wrap(fmt.Sprintf("SELECT %s, %s AS btw%s, __ord FROM ({R})", u.name, v.name, alsoSQL))
	if variant == 3 {
		alsoSQL = ", btw2"
	}
	p.wrap(fmt.Sprintf("SELECT %s, btw%s, row_number() OVER (ORDER BY btw%s, %s) AS __ord FROM ({R})",
		u.name, alsoSQL, desc, u.name))

	btw := pipeCol{name: "btw", table: v.table, base: v.base, alias: true}
	switch variant {
	case 0:
		// The unique column takes the alias's name.
		p.segs = append(p.segs, "."+u.name+":btw")
		p.wrap(fmt.Sprintf("SELECT %s AS btw, __ord FROM ({R})", u.name))
		p.cols = []pipeCol{{name: "btw", table: u.table, base: u.base, alias: true}}
		p.numeric = map[string]bool{"btw": p.numeric[u.name]}
		p.unique, p.sortCols, p.projNonPlain = "btw", nil, true
	case 1:
		// The alias gets another name.
		p.segs = append(p.segs, ".btw:btw2, ."+u.name)
		p.wrap(fmt.Sprintf("SELECT btw AS btw2, %s, __ord FROM ({R})", u.name))
		btw.name = "btw2"
		p.cols = []pipeCol{btw, u}
		p.numeric = map[string]bool{"btw2": p.numeric[v.name], u.name: p.numeric[u.name]}
		p.sortCols, p.projNonPlain = []string{"btw2", u.name}, true
	case 2:
		// The projection gives the alias to the same column, written the
		// same way. It reads the order_by's SELECT all the same, in which
		// its selector names the column that holds that column: btw.
		p.segs = append(p.segs, fmt.Sprintf("%s:btw, %s", selV, selU))
		p.wrap(fmt.Sprintf("SELECT btw, %s, __ord FROM ({R})", u.name))
		p.cols = []pipeCol{btw, u}
		p.numeric = map[string]bool{"btw": p.numeric[v.name], u.name: p.numeric[u.name]}
		p.sortCols, p.projNonPlain = []string{"btw", u.name}, true
	case 3:
		// As above, and the projection reads btw2, which only the first
		// projection defines.
		p.segs = append(p.segs, selV+":btw, .btw2")
		p.wrap("SELECT btw, btw2, __ord FROM ({R})")
		p.cols = []pipeCol{btw, {name: "btw2", table: u.table, base: u.base, alias: true}}
		p.numeric = map[string]bool{"btw": p.numeric[v.name], "btw2": p.numeric[u.name]}
		p.unique, p.sortCols, p.projNonPlain = "btw2", []string{"btw", "btw2"}, true
	default:
		// The projection drops the alias.
		p.segs = append(p.segs, "."+u.name)
		p.wrap(fmt.Sprintf("SELECT %s, __ord FROM ({R})", u.name))
		p.cols = []pipeCol{u}
		p.numeric = map[string]bool{u.name: p.numeric[u.name]}
		p.sortCols = nil
	}
	p.hasOrder, p.ordered, p.sortSet = true, true, true
	p.projected, p.projSinceNarrow, p.between = true, true, true
	return true
}

// orderBetweenLaterAlias implements stepOrderBetween for an order_by that
// sorts on btw, the first projection's alias, and on fw, which only the second
// projection defines. That projection selects btw's column again, the same
// way. It doesn't take the first one's place, so the order_by's SELECT has no
// fw: an error.
//
// That SELECT may read the rows of a unique of a table, whose columns aren't
// known: fw may then be one of them, so it's no error. The second projection
// reads the order_by's SELECT as a subquery that doesn't select that column,
// so its rows have no order, and a row range can't take them.
func (p *orderPipeline) orderBetweenLaterAlias(rng *rand.Rand, u, v pipeCol, selU, selV, dir string) {
	unknown := p.readsUnknown()
	p.segs = append(p.segs, fmt.Sprintf("%s, %s:btw", selU, selV),
		fmt.Sprintf("order_by(.btw%s, .fw)", dir),
		fmt.Sprintf("%s:btw, %s:fw", selV, selU))
	p.hasOrder, p.projected, p.projSinceNarrow, p.projNonPlain, p.between = true, true, true, true, true
	if !unknown {
		p.wantErr = "column {.fw} isn't selected by the subquery"
		return
	}

	p.orderLost = true
	if rng.IntN(2) == 0 {
		p.segs = append(p.segs, ".[0:3]")
		p.wantErr = "can't reach the row range"
		return
	}
	p.wrap(fmt.Sprintf("SELECT %s AS btw, %s AS fw, __ord FROM ({R})", v.name, u.name))
	p.cols = []pipeCol{
		{name: "btw", table: v.table, base: v.base, alias: true},
		{name: "fw", table: u.table, base: u.base, alias: true},
	}
	p.numeric = map[string]bool{"btw": p.numeric[v.name], "fw": p.numeric[u.name]}
	p.unique, p.sortCols, p.sortSet = "fw", nil, true
}

// orderBetweenInputName implements stepOrderBetween for an alias that has the
// name of a column that the SELECT reads, whose columns are known. The first
// projection gives the unique column, which selU selects, the name of the
// column v. The order_by sorts on that name, the unique column's values, and
// on fw, which only the second projection defines. That projection selects
// the unique column again, the same way. It can't take the first one's
// place, where the order_by would sort on the column v, so it reads the
// order_by's SELECT as a subquery, which has no fw: an error.
func (p *orderPipeline) orderBetweenInputName(v pipeCol, selU, dir string) {
	p.segs = append(p.segs, fmt.Sprintf("%s:%s", selU, v.name),
		fmt.Sprintf("order_by(.%s%s, .fw)", v.name, dir),
		fmt.Sprintf("%s:%s, %s:fw", selU, v.name, selU))
	p.wantErr = "column {.fw} isn't selected by the subquery"
	p.hasOrder, p.projected, p.projSinceNarrow, p.projNonPlain, p.between = true, true, true, true, true
}

// orderBetweenRenamed implements stepOrderBetween for a column that the
// projections select with its table, from a subquery that holds another
// column under that name. A projection first swaps the names of the unique
// column u and the column v, and a unique follows it. The first projection
// then selects the table's u, which that subquery holds under v's name. The
// order_by sorts on u's name: that result column. The second projection
// selects the table's u again. It can't take the first one's place, where
// the order_by would sort on the subquery's column of u's name, which holds
// v's values, so it reads the order_by's SELECT as a subquery.
func (p *orderPipeline) orderBetweenRenamed(u, v pipeCol, selU, selV, dir, desc string) {
	proj := fmt.Sprintf(".%s.%s", p.payment, u.base)
	p.segs = append(p.segs, fmt.Sprintf("%s:%s, %s:%s", selU, v.name, selV, u.name), "unique",
		proj, fmt.Sprintf("order_by(.%s%s)", u.base, dir), proj)
	p.wrap(fmt.Sprintf("SELECT %s, row_number() OVER (ORDER BY %s%s) AS __ord FROM ({R})", u.name, u.name, desc))

	p.cols = []pipeCol{u}
	p.numeric = map[string]bool{u.name: p.numeric[u.name]}
	p.sortCols = []string{u.name}
	p.hasOrder, p.ordered, p.sortSet = true, true, true
	p.projected, p.knownInput, p.projSinceNarrow, p.between = true, true, true, true
	p.narrowed, p.narrowedSinceAgg = true, true
}

// narrowKnown adds a projection of the columns u and v, and a unique. The
// SELECT of a segment that follows them reads a subquery whose columns are
// known. u is the pipeline's unique column, so the unique keeps every row.
func (p *orderPipeline) narrowKnown(rng *rand.Rand, u, v pipeCol) {
	p.segs = append(p.segs, p.sel(rng, u)+", "+p.sel(rng, v), "unique")
	p.wrap(fmt.Sprintf("SELECT %s, %s, __ord FROM ({R})", u.name, v.name))
	p.numeric = map[string]bool{u.name: p.numeric[u.name], v.name: p.numeric[v.name]}
	p.cols = []pipeCol{u, v}
	p.wrap(fmt.Sprintf("SELECT %s, min(__ord) AS __ord FROM ({R}) GROUP BY %s", p.colList(), p.colList()))
	p.projected, p.knownInput, p.projSinceNarrow = true, true, false
	p.narrowed, p.narrowedSinceAgg = true, true
}

func (p *orderPipeline) stepRange(rng *rand.Rand) bool {
	if p.hasRange || !p.ordered {
		return false
	}

	ranges := [][2]int{{0, 5}, {2, 7}, {0, 1}, {1, 30}}
	r := ranges[rng.IntN(len(ranges))]
	p.segs = append(p.segs, fmt.Sprintf(".[%d:%d]", r[0], r[1]))
	p.wrap(fmt.Sprintf("SELECT * FROM ({R}) ORDER BY __ord LIMIT %d OFFSET %d", r[1]-r[0], r[0]))
	p.hasRange, p.narrowed, p.narrowedSinceAgg = true, true, true
	p.knownInput, p.projSinceNarrow = p.projected, false
	p.projNonPlain, p.projRowNum = false, false
	p.rangeHere = true
	p.clearAliases()
	return true
}

func (p *orderPipeline) stepUnique(rng *rand.Rand) bool {
	if p.unique == "payment_id" && len(p.cols) > 1 && rng.IntN(4) != 0 {
		// Unique over rows with a unique column changes nothing: it's
		// generated less often. It still makes a subquery, whose columns
		// aren't known if it selects every column of the table.
		return false
	}

	// A row range takes the sorted rows, and a subquery's rows have no order
	// of their own. So the rows of a unique after the range, which doesn't
	// select the column that they were sorted on, have no order: rownum()
	// can't number them, which is an error.
	lost := p.sortDropped() && p.ordered && p.hasRange && !p.agg && !p.hasRowNum

	p.segs = append(p.segs, "unique")
	p.wrap(fmt.Sprintf("SELECT %s, min(__ord) AS __ord FROM ({R}) GROUP BY %s", p.colList(), p.colList()))
	p.ordered = false
	if len(p.cols) == 1 {
		p.unique = p.cols[0].name
	}
	p.narrowed, p.narrowedSinceAgg = true, true
	p.knownInput, p.projSinceNarrow = p.projected, false
	p.projNonPlain, p.projRowNum = false, false
	p.rangeHere = false
	p.clearAliases()
	if lost && rng.IntN(2) == 0 {
		p.segs = append(p.segs, "rownum():rn, "+p.sel(rng, p.cols[0]))
		p.wantErr = "can't reach {rownum()}"
	}
	return true
}

func (p *orderPipeline) stepProject(rng *rand.Rand) bool {
	if (p.agg && !p.narrowedSinceAgg) || p.projNonPlain {
		return false
	}

	// Pick 1 to 3 columns, in order, and maybe alias one of them. After a
	// join, keep the unique column, so that ordering stays possible.
	n := 1 + rng.IntN(min(3, len(p.cols)))
	idx := rng.Perm(len(p.cols))[:n]
	slices.Sort(idx)
	picked := make([]pipeCol, 0, n+1)
	for _, i := range idx {
		picked = append(picked, p.cols[i])
	}
	if p.mustProject && p.unique != "" && !slices.ContainsFunc(picked, func(c pipeCol) bool {
		return c.name == p.unique
	}) {
		c, _ := p.find(p.unique)
		picked = append([]pipeCol{c}, picked...)
	}

	aliasIdx := -1
	if rng.IntN(3) == 0 {
		aliasIdx = rng.IntN(len(picked))
	}

	// A projection after the order_by may swap the names of the sort column
	// and another column. The order_by precedes the projection, so it sorts
	// on the column that the projection reads, whatever the result columns
	// are named. The other column isn't one that both tables have: a later
	// join would make its new selector ambiguous.
	swapA, swapB := -1, -1
	if p.hasOrder && p.ordered && rng.IntN(2) == 0 {
		swapA = slices.IndexFunc(picked, func(c pipeCol) bool { return c.name == p.unique })
		var others []int
		for i, c := range picked {
			if i != swapA && c.name != "customer_id" && c.name != "last_update" {
				others = append(others, i)
			}
		}
		if swapA >= 0 && len(others) > 0 {
			swapB = others[rng.IntN(len(others))]
			aliasIdx = -1
		} else {
			swapA = -1
		}
	}

	// After a unique or a row range, an alias may take the name of a column
	// that the projection drops, so that it shadows that column. Before
	// them, a where after such an alias reads the column, as on master
	// (#1613). The column isn't one that both tables have, unless the
	// pipeline has joined them: a later join would make the alias's selector
	// ambiguous. After a join to a subquery, an alias doesn't take such a
	// name: an order_by on it could name the subquery's column or the alias,
	// which is an error.
	shadow := ""
	if aliasIdx >= 0 && p.narrowed && !p.subJoin && rng.IntN(2) == 0 {
		for _, c := range p.cols {
			shared := c.name == "customer_id" || c.name == "last_update"
			if (!shared || p.joined) && c.name != picked[aliasIdx].base &&
				!slices.ContainsFunc(picked, func(pc pipeCol) bool { return pc.name == c.name }) {
				shadow = c.name
				break
			}
		}
	}

	slqCols := make([]string, len(picked))
	refCols := make([]string, len(picked))
	newCols := make([]pipeCol, len(picked))
	numeric := map[string]bool{}
	unique := ""
	for i, c := range picked {
		nc := c
		nc.alias = i == swapA || i == swapB || i == aliasIdx
		switch i {
		case swapA:
			// In a join, the projection names the sort column's table.
			nc.name = picked[swapB].name
			slqCols[i] = p.tableSel(c, p.sel(rng, c)) + ":" + nc.name
			refCols[i] = c.name + " AS " + nc.name
		case swapB:
			nc.name = picked[swapA].name
			slqCols[i] = p.sel(rng, c) + ":" + nc.name
			refCols[i] = c.name + " AS " + nc.name
		case aliasIdx:
			nc.name = c.name + "_a"
			if shadow != "" {
				nc.name = shadow
			}
			slqCols[i] = p.sel(rng, c) + ":" + nc.name
			refCols[i] = c.name + " AS " + nc.name
		default:
			slqCols[i] = p.sel(rng, c)
			refCols[i] = c.name
		}
		newCols[i] = nc
		numeric[nc.name] = p.numeric[c.name]
		if c.name == p.unique {
			unique = nc.name
		}
	}

	// The columns that the rows are sorted on, under the projection's names.
	var sortCols []string
	for _, name := range p.sortCols {
		i := slices.IndexFunc(picked, func(c pipeCol) bool { return c.name == name })
		if i < 0 {
			sortCols = nil
			break
		}
		sortCols = append(sortCols, newCols[i].name)
	}

	// The order_by follows the join, so its column could be either table's,
	// unless the projection names the column's table. An alias of the
	// subquery that the join reads has no table to name. The projection
	// gives that name to another column, so it can't share the order_by's
	// SELECT. After a join to a subquery, that's an error: the order_by's
	// name is ambiguous. Otherwise the projection reads the join as a
	// subquery, which selects every column of the join: a selector there that
	// names the joined table is an error.
	splitJoin := swapA >= 0 && p.mustProject && p.orderAfterJoin &&
		!strings.HasPrefix(p.tableSel(picked[swapA], ""), ".")

	p.segs = append(p.segs, strings.Join(slqCols, ", "))
	if p.mustProject && p.subNames != nil {
		p.joinProjSeg = len(p.segs)
	}
	p.wrap(fmt.Sprintf("SELECT %s, __ord FROM ({R})", strings.Join(refCols, ", ")))
	p.cols, p.numeric, p.unique, p.sortCols = newCols, numeric, unique, sortCols
	p.projected, p.projSinceNarrow = true, true
	p.projNonPlain = aliasIdx >= 0 || swapA >= 0
	p.swapped = p.swapped || swapA >= 0
	p.mustProject = false
	switch {
	case !splitJoin:
	case p.subJoin:
		p.wantErr, p.joinSplit = "is ambiguous, in a join after unique or a row range", true
	case slices.ContainsFunc(slqCols, func(sel string) bool { return strings.HasPrefix(sel, "."+p.customer+".") }):
		p.wantErr, p.joinSplit = "the subquery selects all columns of a join", true
	}
	return true
}

// projectDropped adds a projection of a column that the rows no longer hold:
// a unique or a row range has followed a projection that didn't select it.
// The projection reads those segments' result, so it's an error, and the
// pipeline ends there. It returns false if p isn't in such a state, or if a
// projection has given a column a name that isn't its own: a selector could
// then name a column otherwise than by its name.
func (p *orderPipeline) projectDropped(rng *rand.Rand) bool {
	if !p.narrowed || !p.knownInput || p.projSinceNarrow || p.joined || p.mustProject {
		return false
	}
	if (p.agg && !p.narrowedSinceAgg) || p.projNonPlain {
		// A projection doesn't follow these: see stepProject.
		return false
	}
	if slices.ContainsFunc(p.cols, func(c pipeCol) bool { return c.table != "payment" || c.name != c.base }) {
		return false
	}

	for _, name := range []string{"rental_id", "amount", "staff_id", "customer_id", "payment_id"} {
		if slices.ContainsFunc(p.cols, func(c pipeCol) bool { return c.name == name }) {
			continue
		}

		sel := "." + name
		if rng.IntN(2) == 0 {
			sel = "." + p.payment + sel
		}
		p.segs = append(p.segs, sel)
		p.wantErr, p.dropped = fmt.Sprintf("column {%s} isn't selected by the subquery", sel), true
		return true
	}
	return false
}

// stepAggregate adds an aggregate projection, and the segments that go with
// it. Right after a join, the aggregation shares the join's SELECT: its group
// key may be a column of the joined table.
func (p *orderPipeline) stepAggregate(rng *rand.Rand) bool {
	joinHere := p.mustProject
	if !p.aggregate(rng, joinHere) {
		return false
	}
	p.joinedKey = p.joinedKey || (joinHere && p.groupKey.table == "customer")
	return true
}

// aggregate implements stepAggregate. If joinHere is true, the previous
// segment is the join.
func (p *orderPipeline) aggregate(rng *rand.Rand, joinHere bool) bool {
	if p.agg || p.projNonPlain {
		return false
	}
	p.aggAfterNarrow = p.narrowed

	// The aggregate.
	// exact is false for a sum of floats, whose value can depend on the
	// order of the rows: the groups aren't sorted on it.
	type aggFn struct {
		slq, sql string
		exact    bool
	}
	aggs := []aggFn{{"count:n", "count(*) AS n", true}}
	for _, c := range p.cols {
		if p.numeric[c.name] {
			aggs = append(aggs,
				aggFn{"count_unique(" + p.sel(rng, c) + "):n", "count(DISTINCT " + c.name + ") AS n", true},
				aggFn{"sum(" + p.sel(rng, c) + "):n", "sum(" + c.name + ") AS n", c.base != "amount"},
			)
		}
	}
	agg := aggs[rng.IntN(len(aggs))]

	// The group key.
	var keys []pipeCol
	for _, c := range p.cols {
		if c.name != p.unique && p.numeric[c.name] && c.base != "amount" {
			keys = append(keys, c)
		}
	}

	variant := rng.IntN(12)
	if p.unknownInput() && rng.IntN(2) == 0 {
		// An order_by before the grouping, right after a unique of a table's
		// rows: see stepOrderBeforeGroup.
		variant = 8
	}
	if len(keys) == 0 {
		variant = 0
	}
	var k pipeCol
	if len(keys) > 0 {
		k = keys[rng.IntN(len(keys))]
	}
	if joinHere && k.name == "customer_id" && k.table == "payment" && rng.IntN(2) == 0 {
		// Both tables have the join's column, with the same values: the key
		// may be either table's.
		k.table = "customer"
	}
	ks, ks2 := p.sel(rng, k), p.sel(rng, k)

	// A having, at random: it filters the groups, on an aggregate over one of
	// the rows' columns, or on the group key.
	havingSLQ, havingSQL, keyHaving := "", "", false
	if candidates := p.whereCandidates(); variant != 0 && len(candidates) > 0 && rng.IntN(3) == 0 {
		c := candidates[rng.IntN(len(candidates))]
		threshold := orderThresholds[c.base]
		if threshold == "" {
			threshold = orderThresholds[c.name]
		}
		fn := []string{"max", "min", "sum"}[rng.IntN(3)]
		havingSLQ = fmt.Sprintf("having(%s(%s) > %s)", fn, p.sel(rng, c), threshold)
		havingSQL = fmt.Sprintf(" HAVING %s(%s) > %s", fn, c.name, threshold)

		if threshold = orderThresholds[k.base]; threshold != "" && rng.IntN(2) == 0 {
			havingSLQ = fmt.Sprintf("having(%s > %s)", p.sel(rng, k), threshold)
			havingSQL = fmt.Sprintf(" HAVING %s > %s", k.name, threshold)
			keyHaving = true
		}
	}
	// withHaving returns segs, with the having after the group_by at index i.
	withHaving := func(i int, segs ...string) []string {
		if havingSLQ == "" {
			return segs
		}
		return slices.Insert(segs, i+1, havingSLQ)
	}

	grouped := func(aggSQL string) {
		if aggSQL == "" {
			p.wrap(fmt.Sprintf("SELECT %s, min(__ord) AS __ord FROM ({R}) GROUP BY %s%s", k.name, k.name, havingSQL))
			p.cols = []pipeCol{k}
		} else {
			p.wrap(fmt.Sprintf("SELECT %s, %s, min(__ord) AS __ord FROM ({R}) GROUP BY %s%s",
				k.name, aggSQL, k.name, havingSQL))
			p.cols = []pipeCol{k, {name: "n"}}
		}
		p.numeric = map[string]bool{k.name: true, "n": true}
		p.unique = k.name
		p.ordered = false
		p.sortCols, p.sortSet, p.rangeHere = nil, false, false
		p.groupKey = k
		p.keyHaving = p.keyHaving || (keyHaving && havingSQL != "")
	}

	// orderedRange applies order_by(k) and then a range of 3, to the
	// grouped rows.
	orderedRange := func() {
		p.wrap(fmt.Sprintf("SELECT %s, row_number() OVER (ORDER BY %s) AS __ord FROM ({R})", p.colList(), k.name))
		p.wrap("SELECT * FROM ({R}) ORDER BY __ord LIMIT 3 OFFSET 0")
		p.hasOrder, p.hasRange, p.ordered, p.narrowed, p.narrowedSinceAgg = true, true, true, true, true
		p.sortCols, p.sortSet, p.rangeHere = []string{k.name}, true, true
	}

	g := groupBetween{
		k: k, ks: ks, ks2: ks2, aggSLQ: agg.slq, aggExact: agg.exact, havingSLQ: havingSLQ, joinHere: joinHere,
		grouped: func() { grouped(agg.sql) },
	}

	switch variant {
	case 0:
		p.segs = append(p.segs, agg.slq)
		p.wrap(fmt.Sprintf("SELECT %s, 1 AS __ord FROM ({R})", agg.sql))
		p.cols, p.numeric, p.unique, p.ordered = []pipeCol{{name: "n"}}, map[string]bool{"n": true}, "n", true
		p.sortCols, p.sortSet, p.rangeHere = nil, false, false
	case 1:
		p.segs = append(p.segs, withHaving(1, ks+", "+agg.slq, "group_by("+ks2+")")...)
		grouped(agg.sql)
	case 2:
		p.segs = append(p.segs, withHaving(0, "group_by("+ks2+")", ks+", "+agg.slq)...)
		grouped(agg.sql)
	case 3:
		// The group_by groups the aggregate projection before it, across
		// a range.
		if p.hasOrder || p.hasRange {
			return false
		}
		p.segs = append(p.segs,
			withHaving(3, ks+", "+agg.slq, "order_by("+ks+")", ".[0:3]", "group_by("+ks2+")")...)
		grouped(agg.sql)
		orderedRange()
		p.agg = true
		return true
	case 4:
		// The group_by groups the aggregate projection after it, across a
		// range: the grouping applies at the group_by.
		if p.hasOrder || p.hasRange {
			return false
		}
		p.segs = append(p.segs,
			withHaving(0, "group_by("+ks2+")", "order_by("+ks+")", ".[0:3]", ks+", "+agg.slq)...)
		grouped(agg.sql)
		orderedRange()
		p.agg = true
		return true
	case 5:
		p.segs = append(p.segs, withHaving(2, ks+", "+agg.slq, "unique", "group_by("+ks2+")")...)
		grouped(agg.sql)
		p.narrowed = true
		p.agg, p.narrowedSinceAgg = true, true
		return true
	case 6:
		// Without an aggregate projection, a group_by after a range groups
		// the range's rows.
		if p.hasOrder || p.hasRange || p.unique == "" {
			return false
		}
		u, _ := p.find(p.unique)
		p.segs = append(p.segs, ks+", "+p.sel(rng, u), "order_by("+p.sel(rng, u)+")", ".[0:10]",
			"group_by("+ks2+")", ks)
		p.wrap(fmt.Sprintf("SELECT %s, %s, row_number() OVER (ORDER BY %s) AS __ord FROM ({R})", k.name, u.name, u.name))
		p.wrap("SELECT * FROM ({R}) ORDER BY __ord LIMIT 10 OFFSET 0")
		havingSQL = ""
		grouped("")
		p.hasOrder, p.hasRange, p.narrowed, p.narrowedSinceAgg = true, true, true, true
		p.agg = true
		return true
	case 7:
		// A group_by without an aggregate: the distinct keys.
		p.segs = append(p.segs, ks, "group_by("+ks2+")")
		havingSQL = ""
		grouped("")
	case 8, 9:
		// An order_by before the grouping.
		return p.stepOrderBeforeGroup(rng, g)
	default:
		// The group_by groups the aggregate projection after it, with
		// other segments between the two: a where or a join applies to the
		// rows before they're grouped, a having filters the groups, and a
		// unique, an order_by or a row range applies to the groups.
		return p.stepGroupBetween(rng, g)
	}

	p.agg, p.narrowedSinceAgg = true, false
	return true
}

// groupBetween describes a group_by, and the aggregate projection that it
// groups, for stepGroupBetween and stepOrderBeforeGroup.
type groupBetween struct {
	// grouped applies the grouping, and the having, to the reference.
	grouped func()

	// ks and ks2 are selectors of k, for the projection and the group_by.
	ks, ks2 string

	// aggSLQ is the aggregate of the projection.
	aggSLQ string

	// havingSLQ is a having segment, or empty. It's written after the
	// group_by.
	havingSLQ string

	// k is the group key.
	k pipeCol

	// aggExact is true if the groups may be sorted on the aggregate.
	aggExact bool

	// joinHere is true if the previous segment is the join: the grouping
	// shares its SELECT.
	joinHere bool
}

// The projections of a group key and its aggregate, for a group_by that
// precedes its projection: the key and the aggregate, or with their names
// swapped, or with the key's name given to an expression.
const (
	projKey = iota
	projSwap
	projShadow
)

// keyProj returns the SLQ projection of the group key k and the aggregate
// aggSLQ, of the kind proj. ks is the key's selector, and kp is its selector
// that names its table, if the pipeline has joined: a projection that renames
// the key names the key's table, so that the order_by's column is known to
// be that table's.
func keyProj(proj int, k pipeCol, ks, kp, aggSLQ string) string {
	switch proj {
	case projSwap:
		return kp + ":n, " + strings.TrimSuffix(aggSLQ, ":n") + ":" + k.name
	case projShadow:
		return kp + ":orig, 1000-" + kp + ":" + k.name + ", " + aggSLQ
	default:
		return ks + ", " + aggSLQ
	}
}

// tableSel returns the selector of the column k that names its table, if the
// pipeline has joined and k is a table's column under its own name, or else
// ks.
func (p *orderPipeline) tableSel(k pipeCol, ks string) string {
	if !p.joined || k.table == "" || k.name != k.base {
		return ks
	}
	tbl := p.payment
	if k.table == "customer" {
		tbl = p.customer
	}
	return "." + tbl + "." + k.base
}

// renameKey applies a projection of the kind proj, which renames the group
// key k, to the reference's grouped rows.
func (p *orderPipeline) renameKey(proj int, k pipeCol) {
	switch proj {
	case projSwap:
		p.wrap(fmt.Sprintf("SELECT %s AS n, n AS %s, __ord FROM ({R})", k.name, k.name))
		// The key is now a result column, n: a later selector names it
		// without its table.
		p.cols = []pipeCol{{name: "n", base: k.base}, {name: k.name}}
		p.unique = "n"
		p.keySwapped = true
	case projShadow:
		p.wrap(fmt.Sprintf("SELECT %s AS orig, 1000-%s AS %s, n, __ord FROM ({R})", k.name, k.name, k.name))
		p.cols = []pipeCol{{name: "orig", base: k.base}, {name: k.name}, {name: "n"}}
		p.numeric = map[string]bool{"orig": true, k.name: true, "n": true}
		p.unique = "orig"
		p.keyShadowed = true
	}
}

// stepOrderBeforeGroup adds an order_by, then a unique at random, then the
// group_by on g.k and the aggregate projection that it groups, in either
// order. On the group key, the groups keep the order_by's order, as a single
// SELECT's do, so that a row range can follow, and the projection may omit
// the key, or rename it: see keyProj. The order_by may instead name the
// aggregate's alias, which sorts the groups on the aggregate, as it always
// has: in the first SELECT, or in a later one whose columns are known not to
// include that name. Right after a unique of a table's rows, whose columns
// aren't known, that name could be a column: the order_by sorts the unique's
// rows, the groups have no order, and a row range or rownum() that follows
// them is an error. After a projection that follows that unique, that's so
// only where the group_by follows the aggregate projection.
func (p *orderPipeline) stepOrderBeforeGroup(rng *rand.Rand, g groupBetween) bool {
	if p.hasOrder || p.hasRange {
		return false
	}
	k := g.k

	// Right after a unique of a table's rows, most pipelines sort on the
	// aggregate's alias.
	favorAlias := p.unknownInput() && g.aggExact && rng.IntN(4) != 0

	// A unique right after a join would select every column of the join.
	between := !g.joinHere && !favorAlias && rng.IntN(2) == 0

	// A projection that renames the key follows the group_by. The order_by
	// may then name the key without its table: it's the group key of that
	// name, whichever table's.
	proj := projKey
	ko := p.sel(rng, k)
	if !favorAlias && rng.IntN(2) == 0 {
		proj = projSwap + rng.IntN(2)
		if !p.subJoin && rng.IntN(2) == 0 {
			ko = "." + k.name
		}
	}

	type order struct {
		slq, sql string
		alias    bool
	}
	orders := []order{{ko, k.name, false}, {ko + "-", k.name + " DESC", false}}
	if g.aggExact && !between && proj == projKey && (!p.narrowed || !p.joined) {
		orders = append(orders,
			order{".n-, " + ko, "n DESC, " + k.name, true},
			order{".n, " + ko + "-", "n, " + k.name + " DESC", true})
	}
	o := orders[rng.IntN(len(orders))]
	if favorAlias {
		o = orders[2+rng.IntN(2)]
	}

	// n isn't known not to be a column of the rows of the unique that the
	// order_by's SELECT reads.
	unknown := o.alias && p.readsUnknown()
	sharesProj := p.projSinceNarrow

	// The aggregate projection may omit the group key that the order_by
	// sorts on: the groups are still sorted on it.
	omitKey := proj == projKey && !o.alias && rng.IntN(3) == 0
	projSLQ := keyProj(proj, k, g.ks, p.tableSel(k, g.ks), g.aggSLQ)
	if omitKey {
		projSLQ = g.aggSLQ
	}

	// The aggregate may then take the key's name. The order_by and the
	// group_by precede the projection, so they still name the key: a column
	// of the rows of a unique before the grouping, which the order_by sorts.
	aggAsKey := omitKey && (between || (p.narrowed && !p.projSinceNarrow)) && !p.joined && !g.joinHere &&
		g.havingSLQ == "" && rng.IntN(2) == 0
	if aggAsKey {
		projSLQ = strings.TrimSuffix(g.aggSLQ, ":n") + ":" + k.name
	}

	p.segs = append(p.segs, "order_by("+o.slq+")")
	if !o.alias {
		p.wrap(fmt.Sprintf("SELECT %s, row_number() OVER (ORDER BY %s) AS __ord FROM ({R})", p.colList(), o.sql))
	}
	if between {
		p.segs = append(p.segs, "unique")
		p.wrap(fmt.Sprintf("SELECT %s, min(__ord) AS __ord FROM ({R}) GROUP BY %s", p.colList(), p.colList()))
		p.narrowed, p.aggAfterNarrow = true, true
	}

	// The having follows the group_by.
	groupBy := []string{"group_by(" + g.ks2 + ")"}
	if g.havingSLQ != "" {
		groupBy = append(groupBy, g.havingSLQ)
	}
	projFirst := proj == projKey && !aggAsKey && rng.IntN(2) == 0
	if projFirst {
		p.segs = append(append(p.segs, projSLQ), groupBy...)
	} else {
		p.segs = append(append(p.segs, groupBy...), projSLQ)
	}

	// The order_by joins the SELECT of the unique, or shares that of a
	// projection after it. In the unique's SELECT, it sorts the unique's
	// rows, which the grouping reads as a subquery. In the projection's, the
	// aggregate projection that follows the order_by would give n to the
	// aggregate, so it reads the order_by's SELECT as a subquery too, unless
	// its group_by precedes it: the two then share the order_by's SELECT, as
	// they always have, and the order_by sorts on the aggregate.
	lost := unknown && (projFirst || !sharesProj)

	g.grouped()
	p.hasOrder = true
	p.agg, p.narrowedSinceAgg = true, false
	if lost {
		switch rng.IntN(3) {
		case 0:
			p.segs = append(p.segs, ".[0:3]")
			p.wantErr = "can't reach the row range"
		case 1:
			p.segs = append(p.segs, "unique", "rownum():rn, "+p.sel(rng, k))
			p.wantErr = "can't reach {rownum()}"
		}
		return true
	}

	if o.alias {
		p.wrap(fmt.Sprintf("SELECT %s, row_number() OVER (ORDER BY %s) AS __ord FROM ({R})", p.colList(), o.sql))
	}
	if omitKey {
		name := "n"
		if aggAsKey {
			name = k.name
			p.aggAsKey = true
		}
		p.wrap(fmt.Sprintf("SELECT n AS %s, __ord FROM ({R})", name))
		p.cols, p.numeric, p.unique = []pipeCol{{name: name}}, map[string]bool{name: true}, ""
		p.sortKeyOmitted = true
	}
	p.renameKey(proj, k)
	p.ordered = true
	p.sortCols, p.sortSet = p.groupSortCols(proj, k, o.alias, omitKey), true
	if rng.IntN(2) == 0 {
		p.segs = append(p.segs, ".[0:3]")
		p.wrap("SELECT * FROM ({R}) ORDER BY __ord LIMIT 3 OFFSET 0")
		p.hasRange, p.narrowed, p.narrowedSinceAgg = true, true, true
		p.rangeHere = true
	}
	return true
}

// groupSortCols returns the names of the result columns that hold the values
// that a grouped query's order_by sorted on, after a projection of the kind
// proj: the group key k, preceded by the aggregate if byAgg is true. It
// returns nil if the projection omits the key.
func (p *orderPipeline) groupSortCols(proj int, k pipeCol, byAgg, omitKey bool) []string {
	if omitKey {
		return nil
	}

	key := k.name
	switch proj {
	case projSwap:
		key = "n"
	case projShadow:
		key = "orig"
	}
	if byAgg {
		return []string{"n", key}
	}
	return []string{key}
}

// stepGroupBetween adds a group_by on g.k, then segments that apply before
// or after the grouping, then the aggregate projection that the group_by
// groups.
func (p *orderPipeline) stepGroupBetween(rng *rand.Rand, g groupBetween) bool {
	k, ks, ks2 := g.k, g.ks, g.ks2

	// seg is a segment between the group_by and its projection: its SLQ, and
	// its effect on the reference.
	type seg struct {
		ref func()
		slq string
	}

	// The segments that apply to the rows, before the grouping.
	var before []seg
	if candidates := p.whereCandidates(); !p.hasWhere && len(candidates) > 0 && rng.IntN(2) == 0 {
		c := candidates[rng.IntN(len(candidates))]
		threshold := orderThresholds[c.base]
		if threshold == "" {
			threshold = orderThresholds[c.name]
		}
		before = append(before, seg{
			slq: fmt.Sprintf("where(%s > %s)", p.sel(rng, c), threshold),
			ref: func() {
				p.wrap(fmt.Sprintf("SELECT * FROM ({R}) WHERE %s > %s", c.name, threshold))
				p.hasWhere = true
			},
		})
	}
	subJoin := p.subJoin
	if c, ok := p.find("customer_id"); ok && c.table == "payment" && !p.joined && p.mayJoin() && rng.IntN(3) == 0 {
		subJoin = p.narrowed
		before = append(before, seg{
			slq: p.joinSeg(rng),
			ref: func() {
				p.wrapJoin()
				p.joined, p.subJoin, p.qualifyAll = true, subJoin, true
			},
		})
	}
	rng.Shuffle(len(before), func(i, j int) { before[i], before[j] = before[j], before[i] })

	// The segments that apply to the groups, in order. A row range without
	// an order_by before it isn't generated: the rows' order must be defined
	// for a row range.
	//
	// A unique after the order_by keeps the groups' order: the projection
	// selects the columns that the order_by sorts on.
	unique := seg{slq: "unique", ref: func() {
		p.wrap(fmt.Sprintf("SELECT %s, min(__ord) AS __ord FROM ({R}) GROUP BY %s", p.colList(), p.colList()))
		p.narrowed, p.narrowedSinceAgg = true, true
		p.rangeHere = false
	}}

	// The projection may swap the names of the group key and the aggregate,
	// or give the key's name to an expression. An order_by on the key
	// precedes the projection, so it sorts the groups on the key, though
	// another result column takes the key's name. Without a join, the
	// order_by may name the key without its table, so that only its position
	// tells the key from that result column. Otherwise it names the key with
	// or without its table, whatever the projection does.
	proj := rng.IntN(3)
	ko := p.sel(rng, k)
	if proj != projKey && !subJoin && rng.IntN(2) == 0 {
		ko = "." + k.name
	}

	// The order_by sorts the groups on their key, or on the aggregate's
	// alias and then the key. With swapped names, it doesn't name the
	// aggregate's alias, which would name the key.
	orders := [][2]string{{ko, k.name}, {ko + "-", k.name + " DESC"}}
	if g.aggExact && proj != projSwap {
		orders = append(orders,
			[2]string{".n-, " + ko, "n DESC, " + k.name},
			[2]string{".n, " + ko + "-", "n, " + k.name + " DESC"})
	}
	orderIdx := rng.IntN(len(orders))
	order := orders[orderIdx]
	sorted := false
	orderBy := seg{slq: "order_by(" + order[0] + ")", ref: func() {
		p.wrap(fmt.Sprintf("SELECT %s, row_number() OVER (ORDER BY %s) AS __ord FROM ({R})", p.colList(), order[1]))
		p.hasOrder, p.ordered = true, true
		sorted = true
	}}
	rowRange := seg{slq: ".[0:3]", ref: func() {
		p.wrap("SELECT * FROM ({R}) ORDER BY __ord LIMIT 3 OFFSET 0")
		p.hasRange, p.narrowed, p.narrowedSinceAgg = true, true, true
		p.rangeHere = true
	}}

	// A row range that takes every group, so that the groups needn't be
	// ordered before it. An order_by after it is in a later SELECT than the
	// projection, which it precedes.
	allRange := seg{slq: ".[0:100000]", ref: func() {
		p.hasRange, p.narrowed, p.narrowedSinceAgg = true, true, true
	}}

	after := [][]seg{{}, {unique}}
	if !p.hasOrder && !p.hasRange {
		after = append(after, []seg{orderBy, rowRange}, []seg{unique, orderBy, rowRange},
			[]seg{orderBy, rowRange, unique}, []seg{orderBy}, []seg{unique, orderBy}, []seg{orderBy, unique},
			[]seg{allRange, orderBy})
	}
	groups := after[rng.IntN(len(after))]

	// The segments are written in a random order, which keeps the order of
	// those that apply before the grouping, and of those that apply after
	// it.
	p.segs = append(p.segs, "group_by("+ks2+")")
	if g.havingSLQ != "" {
		// A having follows its group_by. The grouping applies it to the
		// reference.
		p.segs = append(p.segs, g.havingSLQ)
	}
	b, a := before, groups
	for len(b)+len(a) > 0 {
		if len(a) == 0 || (len(b) > 0 && rng.IntN(2) == 0) {
			p.segs, b = append(p.segs, b[0].slq), b[1:]
		} else {
			p.segs, a = append(p.segs, a[0].slq), a[1:]
		}
	}
	// The reference applies them in pipeline order. The join among them
	// sets p.joined.
	for _, s := range before {
		s.ref()
	}
	// After a join, the projection names the key's table.
	kp := p.tableSel(k, ks)
	p.segs = append(p.segs, keyProj(proj, k, kp, kp, g.aggSLQ))
	p.agg, p.narrowedSinceAgg = true, false
	g.grouped()
	for _, s := range groups {
		s.ref()
	}
	p.renameKey(proj, k)
	p.projected = true
	if sorted {
		p.sortCols, p.sortSet = p.groupSortCols(proj, k, orderIdx >= 2, false), true
	}
	return true
}

func (p *orderPipeline) stepRowNum(rng *rand.Rand) bool {
	if p.hasRowNum || !p.hasOrder || !p.ordered || p.agg || p.projNonPlain {
		return false
	}
	if p.hasRange && p.sortDropped() {
		// The rows that the row range took no longer hold the column that
		// they were sorted on. rownum() numbers them in their order if it
		// shares the range's SELECT, and is an error if it reads that SELECT
		// as a subquery, whose rows have no order. Which of the two it is
		// depends on the plan, which the reference doesn't model: see
		// stepUnique for a pipeline that's known to be an error.
		return false
	}

	c := p.cols[0]
	p.segs = append(p.segs, "rownum():rn, "+p.sel(rng, c))
	p.wrap(fmt.Sprintf("SELECT row_number() OVER (ORDER BY __ord) AS rn, %s, __ord FROM ({R})", c.name))
	p.cols = []pipeCol{{name: "rn"}, c}
	p.numeric = map[string]bool{"rn": true, c.name: p.numeric[c.name]}
	p.unique = "rn"
	if !slices.Equal(p.sortCols, []string{c.name}) {
		p.sortCols = nil
	}
	p.hasRowNum, p.projNonPlain, p.projRowNum, p.projected, p.projSinceNarrow = true, true, true, true, true
	return true
}

// sinkRows returns recs as strings, one per row, with values normalized so
// that sq's and the reference's results compare equal: a decimal and a
// float of the same value, for example.
func sinkRows(recs []record.Record) []string {
	rows := make([]string, len(recs))
	for i, rec := range recs {
		vals := make([]string, len(rec))
		for j, v := range rec {
			vals[j] = normValue(v)
		}
		rows[i] = strings.Join(vals, "|")
	}
	return rows
}

func normValue(v any) string {
	switch v := v.(type) {
	case nil:
		return "NULL"
	case int64:
		return strconv.FormatFloat(float64(v), 'f', 4, 64)
	case float64:
		return strconv.FormatFloat(v, 'f', 4, 64)
	case decimal.Decimal:
		return v.StringFixed(4)
	case time.Time:
		return v.UTC().Format(time.RFC3339)
	case *time.Time:
		if v == nil {
			return "NULL"
		}
		return v.UTC().Format(time.RFC3339)
	default:
		return fmt.Sprintf("%v", v)
	}
}

func head(rows []string) string {
	if len(rows) > 5 {
		return strings.Join(rows[:5], "; ") + "; ..."
	}
	return strings.Join(rows, "; ")
}
