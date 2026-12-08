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

// TestQuery_pipelineOracle checks the query planner against a reference
// rendering of SLQ's pipeline semantics, for generated pipelines that hold
// a unique or a row range. See #1583, #1604 and #1617.
//
// Each generated segment has an SLQ form, and a reference SQL form that
// applies it to the rows of the previous segment, as a subquery. The
// reference carries a hidden __ord column, which holds the rows' order:
// order_by sets it, and a row range takes rows by it. The reference is
// written by hand for each segment kind, independently of sq's renderer.
// The test runs both forms against SQLite, and compares their results: in
// order, if the pipeline's row order is defined, or else as a multiset.
func TestQuery_pipelineOracle(t *testing.T) {
	const seed = 1583
	pipelines := 600
	if testing.Short() {
		pipelines = 150
	}

	th := testh.New(t)
	src := th.Source(sakila.SL3)

	rng := rand.New(rand.NewPCG(seed, 1604))
	seen := map[string]bool{}
	var failures []string
	var parseErrs int

	for attempts := 0; len(seen) < pipelines && attempts < pipelines*50; attempts++ {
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

		gotSink, err := th.QuerySLQ(slq, nil)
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

	t.Logf("checked %d pipelines (%d not valid SLQ), %d mismatches", len(seen), parseErrs, len(failures))
	for i, f := range failures {
		if i == 30 {
			t.Errorf("... and %d more", len(failures)-i)
			break
		}
		t.Errorf("mismatch %d:\n%s", i+1, f)
	}
}

// oraclePipeline is a generated SLQ pipeline over the payment table, and
// its reference SQL.
type oraclePipeline struct {
	numeric map[string]bool
	slq     string
	ref     string

	// unique is a result column whose values are unique, or empty.
	unique string
	cols   []string

	segs []string

	// ordered is true if the rows' order is defined.
	ordered bool

	// agg is true if the pipeline has aggregated.
	agg bool

	// narrowedSinceAgg is true if a unique or row range follows the
	// aggregation.
	narrowedSinceAgg bool

	// projNonPlain is true if a projection with aliases, expressions or
	// functions follows the last unique or row range. A projection after
	// it, or a where after a rownum() in it, apply as on master, which is
	// a question for #1616: the generator doesn't produce them.
	projNonPlain, projRowNum bool

	narrowed, hasWhere, hasOrder, hasRange, hasRowNum bool
}

func (p *oraclePipeline) refSQL() string {
	sql := "SELECT " + strings.Join(p.cols, ", ") + " FROM (" + p.ref + ")"
	if p.ordered {
		sql += " ORDER BY __ord"
	}
	return sql
}

func (p *oraclePipeline) colList() string {
	return strings.Join(p.cols, ", ")
}

// wrap sets p.ref to tmpl, with "{R}" replaced by the current p.ref.
func (p *oraclePipeline) wrap(tmpl string) {
	p.ref = strings.Replace(tmpl, "{R}", p.ref, 1)
}

// oracleThresholds are where() thresholds by column, chosen so that a
// filter keeps some rows but not all.
var oracleThresholds = map[string]string{
	"payment_id": "8000", "customer_id": "300", "staff_id": "1", "rental_id": "8000",
	"amount": "3", "n": "20",
}

func genPipeline(rng *rand.Rand) *oraclePipeline {
	p := &oraclePipeline{
		cols: []string{
			"payment_id", "customer_id", "staff_id", "rental_id", "amount", "payment_date", "last_update",
		},
		numeric: map[string]bool{
			"payment_id": true, "customer_id": true, "staff_id": true, "rental_id": true, "amount": true,
		},
		unique: "payment_id",
		ref:    "SELECT *, row_number() OVER (ORDER BY payment_id) AS __ord FROM payment",
	}

	steps := 1 + rng.IntN(5)
	for range steps {
		// Try a few kinds until one applies.
		for try := 0; try < 10; try++ {
			if p.step(rng) {
				break
			}
		}
	}

	if !p.narrowed {
		// Pipelines without a unique or a row range render as one SELECT,
		// as they always have: out of scope here.
		return nil
	}

	p.slq = "payment | " + strings.Join(p.segs, " | ")
	return p
}

// step adds a random segment to p, and returns false if the chosen kind
// doesn't apply in p's state.
func (p *oraclePipeline) step(rng *rand.Rand) bool {
	switch rng.IntN(7) {
	case 0:
		return p.stepWhere(rng)
	case 1:
		return p.stepOrderBy(rng)
	case 2:
		return p.stepRange(rng)
	case 3:
		return p.stepUnique()
	case 4:
		return p.stepProject(rng)
	case 5:
		return p.stepAggregate(rng)
	default:
		return p.stepRowNum()
	}
}

func (p *oraclePipeline) stepWhere(rng *rand.Rand) bool {
	if p.hasWhere || (p.agg && !p.narrowedSinceAgg) || p.projRowNum {
		// A where between an aggregate projection and its group_by is a
		// question for #1616.
		return false
	}

	var candidates []string
	for _, c := range p.cols {
		if p.numeric[c] {
			if _, ok := oracleThresholds[c]; ok {
				candidates = append(candidates, c)
			}
		}
	}
	if len(candidates) == 0 {
		return false
	}

	c := candidates[rng.IntN(len(candidates))]
	p.segs = append(p.segs, fmt.Sprintf("where(.%s > %s)", c, oracleThresholds[c]))
	p.wrap(fmt.Sprintf("SELECT * FROM ({R}) WHERE %s > %s", c, oracleThresholds[c]))
	p.hasWhere = true
	return true
}

func (p *oraclePipeline) stepOrderBy(rng *rand.Rand) bool {
	if p.hasOrder || p.unique == "" {
		return false
	}

	dir, desc := "", ""
	if rng.IntN(2) == 0 {
		dir, desc = "-", " DESC"
	}
	p.segs = append(p.segs, fmt.Sprintf("order_by(.%s%s)", p.unique, dir))
	p.wrap(fmt.Sprintf("SELECT %s, row_number() OVER (ORDER BY %s%s) AS __ord FROM ({R})",
		p.colList(), p.unique, desc))
	p.hasOrder, p.ordered = true, true
	return true
}

func (p *oraclePipeline) stepRange(rng *rand.Rand) bool {
	if p.hasRange || !p.ordered {
		return false
	}

	ranges := [][2]int{{0, 5}, {2, 7}, {0, 1}, {1, 30}}
	r := ranges[rng.IntN(len(ranges))]
	p.segs = append(p.segs, fmt.Sprintf(".[%d:%d]", r[0], r[1]))
	p.wrap(fmt.Sprintf("SELECT * FROM ({R}) ORDER BY __ord LIMIT %d OFFSET %d", r[1]-r[0], r[0]))
	p.hasRange, p.narrowed, p.narrowedSinceAgg = true, true, true
	p.projNonPlain, p.projRowNum = false, false
	return true
}

func (p *oraclePipeline) stepUnique() bool {
	if p.unique == "payment_id" && len(p.cols) > 1 {
		// Unique over rows with a unique column changes nothing.
		return false
	}

	p.segs = append(p.segs, "unique")
	p.wrap(fmt.Sprintf("SELECT %s, min(__ord) AS __ord FROM ({R}) GROUP BY %s", p.colList(), p.colList()))
	p.ordered = false
	if len(p.cols) == 1 {
		p.unique = p.cols[0]
	}
	p.narrowed, p.narrowedSinceAgg = true, true
	p.projNonPlain, p.projRowNum = false, false
	return true
}

func (p *oraclePipeline) stepProject(rng *rand.Rand) bool {
	if (p.agg && !p.narrowedSinceAgg) || p.projNonPlain {
		return false
	}

	// Pick 1 to 3 columns, in order, and maybe alias one of them.
	n := 1 + rng.IntN(min(3, len(p.cols)))
	picked := make([]string, 0, n)
	for _, i := range rng.Perm(len(p.cols))[:n] {
		picked = append(picked, p.cols[i])
	}
	slices.SortFunc(picked, func(a, b string) int {
		return slices.Index(p.cols, a) - slices.Index(p.cols, b)
	})

	aliasIdx := -1
	if rng.IntN(3) == 0 {
		aliasIdx = rng.IntN(len(picked))
	}

	slqCols := make([]string, len(picked))
	refCols := make([]string, len(picked))
	newCols := make([]string, len(picked))
	numeric := map[string]bool{}
	unique := ""
	for i, c := range picked {
		name := c
		if i == aliasIdx {
			name = c + "_a"
			slqCols[i] = "." + c + ":" + name
			refCols[i] = c + " AS " + name
		} else {
			slqCols[i] = "." + c
			refCols[i] = c
		}
		newCols[i] = name
		numeric[name] = p.numeric[c]
		if c == p.unique {
			unique = name
		}
	}

	p.segs = append(p.segs, strings.Join(slqCols, ", "))
	p.wrap(fmt.Sprintf("SELECT %s, __ord FROM ({R})", strings.Join(refCols, ", ")))
	p.cols, p.numeric, p.unique = newCols, numeric, unique
	p.projNonPlain = aliasIdx >= 0
	return true
}

func (p *oraclePipeline) stepAggregate(rng *rand.Rand) bool {
	if p.agg || p.projNonPlain {
		return false
	}

	// The aggregate.
	type aggFn struct{ slq, sql string }
	aggs := []aggFn{{"count:n", "count(*) AS n"}}
	for _, c := range p.cols {
		if p.numeric[c] {
			aggs = append(aggs,
				aggFn{"count_unique(." + c + "):n", "count(DISTINCT " + c + ") AS n"},
				aggFn{"sum(." + c + "):n", "sum(" + c + ") AS n"},
			)
		}
	}
	agg := aggs[rng.IntN(len(aggs))]

	// The group key.
	var keys []string
	for _, c := range p.cols {
		if c != p.unique && c != "amount" && c != "payment_date" && c != "last_update" {
			keys = append(keys, c)
		}
	}

	variant := rng.IntN(6)
	if len(keys) == 0 {
		variant = 0
	}
	k := ""
	if len(keys) > 0 {
		k = keys[rng.IntN(len(keys))]
	}

	grouped := func(aggSQL string) {
		if aggSQL == "" {
			p.wrap(fmt.Sprintf("SELECT %s, min(__ord) AS __ord FROM ({R}) GROUP BY %s", k, k))
			p.cols = []string{k}
		} else {
			p.wrap(fmt.Sprintf("SELECT %s, %s, min(__ord) AS __ord FROM ({R}) GROUP BY %s", k, aggSQL, k))
			p.cols = []string{k, "n"}
		}
		p.numeric = map[string]bool{k: true, "n": true}
		p.unique = k
		p.ordered = false
	}

	switch variant {
	case 0:
		p.segs = append(p.segs, agg.slq)
		p.wrap(fmt.Sprintf("SELECT %s, 1 AS __ord FROM ({R})", agg.sql))
		p.cols, p.numeric, p.unique, p.ordered = []string{"n"}, map[string]bool{"n": true}, "n", true
	case 1:
		p.segs = append(p.segs, "."+k+", "+agg.slq, "group_by(."+k+")")
		grouped(agg.sql)
	case 2:
		p.segs = append(p.segs, "group_by(."+k+")", "."+k+", "+agg.slq)
		grouped(agg.sql)
	case 3:
		// The group_by modifies the earlier projection, across a range.
		if p.hasOrder || p.hasRange {
			return false
		}
		p.segs = append(p.segs, "."+k+", "+agg.slq, "order_by(."+k+")", ".[0:5]", "group_by(."+k+")")
		grouped(agg.sql)
		p.wrap(fmt.Sprintf("SELECT %s, row_number() OVER (ORDER BY %s) AS __ord FROM ({R})", p.colList(), k))
		p.wrap("SELECT * FROM ({R}) ORDER BY __ord LIMIT 5 OFFSET 0")
		p.hasOrder, p.hasRange, p.ordered, p.narrowed = true, true, true, true
		p.agg, p.narrowedSinceAgg = true, true
		return true
	case 4:
		p.segs = append(p.segs, "."+k+", "+agg.slq, "unique", "group_by(."+k+")")
		grouped(agg.sql)
		p.narrowed = true
		p.agg, p.narrowedSinceAgg = true, true
		return true
	default:
		// A group_by without an aggregate: the distinct keys.
		p.segs = append(p.segs, "."+k, "group_by(."+k+")")
		grouped("")
	}

	p.agg, p.narrowedSinceAgg = true, false
	return true
}

func (p *oraclePipeline) stepRowNum() bool {
	if p.hasRowNum || !p.hasOrder || !p.ordered || p.agg || p.projNonPlain {
		return false
	}

	c := p.cols[0]
	p.segs = append(p.segs, "rownum():rn, ."+c)
	p.wrap(fmt.Sprintf("SELECT row_number() OVER (ORDER BY __ord) AS rn, %s, __ord FROM ({R})", c))
	p.cols, p.numeric, p.unique = []string{"rn", c}, map[string]bool{"rn": true, c: p.numeric[c]}, "rn"
	p.hasRowNum, p.projNonPlain, p.projRowNum = true, true, true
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
