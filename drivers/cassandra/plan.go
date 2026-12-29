package cassandra

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/samber/lo"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
)

var _ driver.TableReadPlanner = (*driveri)(nil)

// TableReadCols implements driver.TableReadPlanner.
func (d *driveri) TableReadCols(ctx context.Context, grip driver.Grip, tbl tablefq.T) ([]driver.TableReadCol, error) {
	cols, err := tableColsOf(ctx, grip, tbl, true)
	return lo.Map(cols, func(col *columnRow, _ int) driver.TableReadCol {
		return driver.TableReadCol{
			Name:      col.name,
			Kind:      kindFromType(col.typ),
			Unordered: col.typ == typeTimeuuid,
			Operand:   func(val any) any { return scratchOperand(col.typ, val) },
		}
	}), err
}

// scratchOperand implements driver.TableReadCol.Operand for a column of type
// typ.
func scratchOperand(typ string, val any) any {
	switch typ {
	case typeTinyint, typeSmallint, typeInt, typeBigint, typeCounter:
		if n, ok := intOf(val, 64); ok {
			return n
		}
	case typeTimestamp, typeDate:
		if t, ok := timeOf(val); ok {
			return t
		}
	case typeTime:
		if d, ok := timeOfDay(val); ok {
			return formatTime(d)
		}
	case typeDecimal, typeVarint:
		if d, ok := decimalOf(val); ok {
			return d
		}
	case typeFloat, typeDouble:
		// SQLite reads a number in the query as Cassandra does. But the value of
		// an --arg is text, and SQLite converts that to compare it with a column,
		// but not with an aggregate of one.
		if _, isNumber := val.(json.Number); isNumber {
			return nil
		}
		if f, ok := floatOf(val, 64); ok {
			return f
		}
	case typeBoolean, typeBlob:
		if converted, err := convertValue(typ, val); err == nil {
			return converted
		}
	case typeInet, typeUUID, typeTimeuuid:
		if converted, err := convertValue(typ, val); err == nil {
			return fmt.Sprint(converted)
		}
	}
	return nil
}

// PlanTableRead implements driver.TableReadPlanner. It returns the most
// selective statement that Cassandra executes efficiently.
//
// It doesn't know Cassandra's rules for that, which differ by version and by
// type of index. Instead, it asks the server: a server that prepares a
// statement without ALLOW FILTERING finds the rows by the primary key or an
// index. A statement that needs ALLOW FILTERING is fine too if it reads only
// the rows of some partitions, or of an index lookup. Otherwise the statement
// reads the whole table, which is an error unless the query returns every row or
// only counts them all, or OptAllowFullScan is set, or it's a virtual table, which
// is in the memory of one node.
func (d *driveri) PlanTableRead(ctx context.Context, grip driver.Grip, read *driver.TableRead) (
	*driver.TableReadPlan, error,
) {
	db, err := grip.DB(ctx)
	if err != nil {
		return nil, err
	}
	cols, err := tableColsOf(ctx, grip, read.Table, false)
	if err != nil {
		return nil, err
	}

	p := &readPlanner{db: db, read: read, cols: cols}
	if err = p.checkCols(); err != nil {
		return nil, err
	}
	if p.schemaTag, err = schemaTag(ctx, db); err != nil {
		return nil, err
	}
	p.allowScan = cols[0].isVirtual ||
		OptAllowFullScan.Get(options.Merge(options.FromContext(ctx), grip.Source().Options))
	var filters []readFilter
	if !p.returnsNoRows() {
		if filters, err = p.filters(ctx); err != nil {
			return nil, err
		}
	}
	stmt, err := p.choose(ctx, filters)
	if err != nil {
		return nil, err
	}
	if len(stmt.filters) == 0 && !p.allowScan && !read.EveryRow && !p.countsTable() && !p.usesLimit(stmt) {
		semver, _ := grip.DBSemver(ctx) // Only for the error.
		return nil, p.refuse(grip.Source().Handle, semver)
	}
	return p.plan(stmt), nil
}

// readFilter is a filter that a statement can apply.
type readFilter struct {
	col   *columnRow
	op    driver.TableReadOp
	vals  []any // As convertValue returns them.
	index int   // In TableRead.Filters.

	// isLoose is true if the server can return rows that don't match, so that
	// the query has to apply the filter too.
	isLoose bool
}

// readStmt is a SELECT for a driver.TableRead.
type readStmt struct {
	filters        []readFilter
	ordered        bool
	allowFiltering bool
}

// readPlanner chooses the statement for a driver.TableRead.
type readPlanner struct {
	db   sqlz.DB
	read *driver.TableRead
	cols []*columnRow

	// schemaTag is what the function of that name returns. Without it, a
	// statement that used an index would still seem to after the index is
	// dropped.
	schemaTag string

	// notes explain why the server can't apply some of the read's filters. They
	// don't include the filters' values, which can come from --arg.
	notes     []string
	allowScan bool
}

// checkCols returns an error if the table doesn't have a column that the read
// names. The caller of PlanTableRead uses only names from TableReadCols, but the
// table can change between the two calls.
func (p *readPlanner) checkCols() error {
	names := lo.Map(p.read.Cols, func(col driver.TableReadOutput, _ int) string { return col.Col })
	for _, f := range p.read.Filters {
		names = append(names, f.Col)
	}
	for _, term := range p.read.OrderBy {
		names = append(names, term.Col)
	}
	for _, name := range names {
		if p.col(name) == nil {
			return errz.Errorf("table {%s} no longer has column {%s}", p.read.Table.Table, name)
		}
	}
	return nil
}

// col returns the column of that name, or nil. It isn't nil for a column that
// the read names: see checkCols.
func (p *readPlanner) col(name string) *columnRow {
	col, _ := lo.Find(p.cols, func(col *columnRow) bool { return col.name == name })
	return col
}

// choose returns the statement to execute the read with, given the filters that
// it can apply.
func (p *readPlanner) choose(ctx context.Context, all []readFilter) (*readStmt, error) {
	inKey := lo.Filter(all, func(f readFilter, _ int) bool {
		return f.col.kind == kindPartitionKey || f.col.kind == kindClustering
	})
	inPartitionKey := lo.Filter(all, func(f readFilter, _ int) bool { return f.col.kind == kindPartitionKey })

	// Cassandra can't combine some filters, so try fewer of them until the
	// server accepts a statement. In order of preference: the rows of some
	// partitions or of an index lookup, and then a scan that applies filters.
	keySets := lo.UniqBy([][]readFilter{all, inKey, inPartitionKey}, func(set []readFilter) int { return len(set) })
	efficient := keySets
	if pinned, _ := p.pinsPartitions(all); !pinned {
		efficient = [][]readFilter{all}
		if len(all) > 1 {
			efficient = append(efficient, lo.Chunk(all, 1)...)
		}
	}
	stmt, err := p.firstAccepted(ctx, efficient, false)
	if stmt == nil && err == nil && p.allowScan {
		stmt, err = p.firstAccepted(ctx, keySets, true)
	}
	if stmt != nil || err != nil {
		return stmt, err
	}
	return &readStmt{}, errw(p.prepare(ctx, &readStmt{}))
}

// firstAccepted returns the statement of the first of sets for which tryFilters
// returns one, or nil.
func (p *readPlanner) firstAccepted(ctx context.Context, sets [][]readFilter, allowScan bool) (*readStmt, error) {
	for _, filters := range sets {
		if len(filters) == 0 {
			continue
		}
		if stmt, err := p.tryFilters(ctx, filters, allowScan); stmt != nil || err != nil {
			return stmt, err
		}
	}
	return nil, nil //nolint:nilnil
}

// tryFilters returns a statement that applies filters, with the read's ordering
// if the server can, or nil if the server doesn't accept one, or if it would
// read the whole table and allowScan is false.
func (p *readPlanner) tryFilters(ctx context.Context, filters []readFilter, allowScan bool) (*readStmt, error) {
	pinned, single := p.pinsPartitions(filters)
	orders := []bool{false}
	if single && len(p.read.OrderBy) > 0 && p.canOrder() {
		orders = []bool{true, false}
	}
	for _, allowFiltering := range []bool{false, true} {
		if allowFiltering && !allowScan && !pinned {
			if indexed, err := p.usesIndex(ctx, filters); err != nil || !indexed {
				return nil, err
			}
		}
		for _, ordered := range orders {
			stmt := &readStmt{filters: filters, ordered: ordered, allowFiltering: allowFiltering}
			switch err := p.prepare(ctx, stmt); {
			case err == nil:
				return stmt, nil
			case !isInvalid(err):
				return nil, errw(err)
			}
		}
	}
	return nil, nil //nolint:nilnil
}

// pinsPartitions returns whether filters name the partitions to read, and
// whether it's a single partition.
func (p *readPlanner) pinsPartitions(filters []readFilter) (pinned, single bool) {
	pinned, single = true, true
	for _, col := range p.cols {
		if col.kind != kindPartitionKey {
			continue
		}
		i := slices.IndexFunc(filters, func(f readFilter) bool { return f.col == col && isEquality(f.op) })
		pinned = pinned && i >= 0
		single = single && i >= 0 && len(filters[i].vals) == 1
	}
	return pinned, single
}

// usesIndex returns true if the server finds the rows of one of filters with an
// index.
func (p *readPlanner) usesIndex(ctx context.Context, filters []readFilter) (bool, error) {
	if len(filters) == 1 {
		// The caller tried it already.
		return false, nil
	}
	for _, f := range filters {
		err := p.prepare(ctx, &readStmt{filters: []readFilter{f}})
		if err == nil || !isInvalid(err) {
			return err == nil, errw(err)
		}
	}
	return false, nil
}

// prepare asks the server to prepare stmt, which doesn't execute it.
func (p *readPlanner) prepare(ctx context.Context, stmt *readStmt) error {
	query, _ := p.render(stmt, false)
	prepared, err := p.db.PrepareContext(ctx, query+p.schemaTag)
	if err != nil {
		return err
	}
	lg.WarnIfCloseError(lg.FromContext(ctx), lgm.CloseDBStmt, prepared)
	return nil
}

func isEquality(op driver.TableReadOp) bool {
	return op == driver.TableReadOpEQ || op == driver.TableReadOpIn
}

// filters returns the read's filters that CQL can evaluate as SLQ does. Of the
// filters on one column, it returns only as many as CQL accepts: one = or IN,
// or else a lower and an upper bound.
func (p *readPlanner) filters(ctx context.Context) ([]readFilter, error) {
	var filters []readFilter
	taken := map[string]bool{}
	for _, equality := range []bool{true, false} {
		for i, f := range p.read.Filters {
			bound := f.Col + "\x00" + string(f.Op[0])
			if isEquality(f.Op) != equality || taken[f.Col] || (!equality && taken[bound]) {
				continue
			}
			filter := readFilter{col: p.col(f.Col), op: f.Op, index: i}
			var note string
			if filter.vals, note = p.filterVals(filter.col, f.Op, f.Vals); note != "" {
				p.notes = append(p.notes, "Cassandra can't use the filter on "+f.Col+": "+note)
				continue
			}
			if equality {
				taken[f.Col] = true
			} else {
				taken[bound] = true
			}
			filters = append(filters, filter)
		}
	}

	isText := func(f readFilter) bool { return f.col.typ == typeText || f.col.typ == typeASCII }
	if !slices.ContainsFunc(filters, isText) {
		return filters, nil
	}
	keyspace, err := keyspaceOr(ctx, p.db, p.read.Table.Schema)
	if err != nil {
		return nil, err
	}
	indexes, err := loadIndexes(ctx, p.db, keyspace, p.read.Table.Table)
	if err != nil {
		return nil, err
	}
	for i, f := range filters {
		filters[i].isLoose = isText(f) && slices.ContainsFunc(indexes[p.read.Table.Table], func(idx *indexRow) bool {
			return idx.normalizes && slices.Contains(idx.Columns, f.col.name)
		})
	}
	return filters, nil
}

// filterVals returns vals, the operand of a filter on col, as CQL values. If CQL
// wouldn't compare them as SLQ does, it returns a note that says why.
func (p *readPlanner) filterVals(col *columnRow, op driver.TableReadOp, vals []any) (out []any, note string) {
	switch {
	case col.typ == typeDecimal && isEquality(op) && (col.kind == kindPartitionKey || len(vals) > 1):
		return nil, "Cassandra compares the digits of a decimal, in which 1.5 isn't 1.50."
	case col.typ == typeCounter, needsFromJSON(col.typ):
		return nil, "Cassandra can't compare a " + baseType(col.typ) + "."
	case !isEquality(op) && !ordersAsRecords(col.typ):
		return nil, "Cassandra doesn't order a " + col.typ + " by its text."
	}

	for _, val := range vals {
		converted, err := convertValue(col.typ, val)
		switch {
		case err != nil:
			// SQLite can still match it, as it does 2.0000000000000001 with 2.
			return nil, "its value isn't a valid " + col.typ + "."
		case p.isOnlyPartitionKey(col) && isEmpty(converted):
			// No row has it, and Cassandra doesn't accept it.
			continue
		}
		if note = inexactNote(col.typ, val, converted); note != "" {
			return nil, note
		}
		out = append(out, converted)
	}
	if len(out) == 0 {
		return nil, "a partition key can't be empty."
	}
	return out, ""
}

// isEmpty returns true if val, from convertValue, is empty text or an empty blob.
func isEmpty(val any) bool {
	b, isBytes := val.([]byte)
	return val == any("") || (isBytes && len(b) == 0)
}

// isOnlyPartitionKey returns true if col is the whole partition key.
func (p *readPlanner) isOnlyPartitionKey(col *columnRow) bool {
	return col.kind == kindPartitionKey &&
		lo.CountBy(p.cols, func(c *columnRow) bool { return c.kind == kindPartitionKey }) == 1
}

// inexactNote returns a note that says why converted, which convertValue
// returned for val and typ, doesn't compare as val does. It returns "" if it
// does.
func inexactNote(typ string, val, converted any) string {
	switch converted := converted.(type) {
	case float32:
		return inexactFloatNote(val, widen(converted))
	case float64:
		return inexactFloatNote(val, converted)
	case time.Time:
		if exact, _ := timeOf(val); typ == typeDate && !exact.Equal(converted) {
			return "its value has a time of day."
		} else if !exact.Equal(converted.Truncate(time.Millisecond)) {
			return "its value is finer than the milliseconds that Cassandra stores."
		}
	case string:
		switch val.(type) {
		case string:
		case json.Number:
			// The scratch database compares the number as it would write it.
			if n, err := strconv.ParseInt(converted, 10, 64); err != nil || strconv.FormatInt(n, 10) != converted {
				return "its value isn't text."
			}
		default:
			return "its value isn't text."
		}
	}
	return ""
}

// inexactFloatNote is inexactNote for f, the value of a float or a double.
func inexactFloatNote(val any, f float64) string {
	switch exact, _ := floatOf(val, 64); {
	case f == 0:
		return "to Cassandra, -0.0 is less than 0.0."
	case math.IsNaN(f), math.IsInf(f, 0):
		return "its value isn't a finite number."
	case f != exact:
		return "its value has more digits than a float."
	}
	// SQLite compares an integer with a float exactly.
	if n, ok := intOf(val, 64); ok && new(big.Float).SetInt64(n).Cmp(big.NewFloat(f)) != 0 {
		return "its value has more digits than a double."
	}
	return ""
}

// ordersAsRecords returns true if CQL orders the values of type typ as the
// scratch database orders the values that sq's records hold. It's true for a
// timeuuid, though CQL orders that by its time, because sq never lets the
// scratch database order one: see driver.TableReadCol.Unordered.
func ordersAsRecords(typ string) bool {
	return typ != typeUUID && typ != typeInet && !needsFromJSON(typ)
}

// canOrder returns true if CQL can order the read as SLQ does.
func (p *readPlanner) canOrder() bool {
	return !slices.ContainsFunc(p.read.OrderBy, func(term driver.TableReadOrder) bool {
		return !ordersAsRecords(p.col(term.Col).typ)
	})
}

// returnsNoRows returns true if the query needs the read's columns, but none of
// its rows. What the read does to the rows then makes no difference.
func (p *readPlanner) returnsNoRows() bool {
	return p.read.Limit == 0 && p.read.CountAs == ""
}

// countsTable returns true if the query is only a count of the table's rows.
// That reads the whole table, as Cassandra does for the same CQL without ALLOW
// FILTERING. The user can't make it cheaper, and it costs less than returning the
// rows, which is always allowed.
func (p *readPlanner) countsTable() bool {
	return p.read.CountAs != "" && len(p.read.Filters) == 0
}

// usesLimit returns true if stmt can apply the read's limit: it applies
// everything that comes before the limit, or the limit is zero.
func (p *readPlanner) usesLimit(stmt *readStmt) bool {
	return p.returnsNoRows() ||
		(p.read.Limit >= 0 && p.read.CountAs == "" && p.appliesAll(stmt) && p.maxRows() <= math.MaxInt32)
}

// maxRows returns the number of rows to read for the read's limit, which must
// not be negative.
func (p *readPlanner) maxRows() int64 {
	if p.read.Offset > math.MaxInt-p.read.Limit {
		return math.MaxInt64
	}
	return int64(p.read.Offset) + int64(p.read.Limit)
}

// appliesAll returns true if stmt applies the read's filters, ordering and
// distinct.
func (p *readPlanner) appliesAll(stmt *readStmt) bool {
	return len(stmt.filters) == len(p.read.Filters) &&
		!slices.ContainsFunc(stmt.filters, func(f readFilter) bool { return f.isLoose }) &&
		stmt.ordered == (len(p.read.OrderBy) > 0) &&
		(!p.read.Distinct || p.distinctPartitions(stmt))
}

// distinctPartitions returns true if stmt can be a SELECT DISTINCT, which CQL
// allows only for exactly the columns of the partition key. It compares their
// encoded values, so it returns both 1.5 and 1.50, or both 0.0 and -0.0, which
// are equal in SLQ.
func (p *readPlanner) distinctPartitions(stmt *readStmt) bool {
	key := lo.Filter(p.cols, func(col *columnRow, _ int) bool { return col.kind == kindPartitionKey })
	if !p.read.Distinct || len(p.read.Cols) != len(key) || stmt.ordered {
		return false
	}
	for _, col := range key {
		switch col.typ {
		case typeDecimal, typeFloat, typeDouble:
			return false
		}
		if !slices.ContainsFunc(p.read.Cols, func(c driver.TableReadOutput) bool { return c.Col == col.name }) {
			return false
		}
	}
	return !slices.ContainsFunc(stmt.filters, func(f readFilter) bool { return f.col.kind != kindPartitionKey })
}

// plan returns the plan that executes stmt.
func (p *readPlanner) plan(stmt *readStmt) *driver.TableReadPlan {
	plan := &driver.TableReadPlan{
		Complete: p.read.Whole && (p.usesLimit(stmt) || (p.read.Limit < 0 && p.appliesAll(stmt))),
	}
	for _, f := range stmt.filters {
		if !f.isLoose {
			plan.Applied = append(plan.Applied, f.index)
		}
	}
	plan.Stmt, plan.Args = p.render(stmt, false)
	plan.SQL, _ = p.render(stmt, true)

	// CQL has no OFFSET, and no LIMIT 0.
	switch {
	case p.returnsNoRows():
		plan.Args = append(plan.Args, describeOnly{})
		plan.SQL += " /* sq returns the columns, and no rows */"
	case plan.Complete && p.read.Offset > 0:
		plan.Args = append(plan.Args, skipRows(p.read.Offset))
		plan.SQL += fmt.Sprintf(" /* sq skips the first %d rows */", p.read.Offset)
	}
	return plan
}

// render returns the text of stmt, and its args. If literals is true, the text
// has the values in place of placeholders.
func (p *readPlanner) render(stmt *readStmt, literals bool) (query string, args []any) {
	arg := func(typ string, val any) string {
		args = append(args, convertedValue{val: val})
		if literals {
			return literal(typ, val)
		}
		return "?"
	}

	var sb strings.Builder
	sb.WriteString("SELECT ")
	if p.distinctPartitions(stmt) {
		sb.WriteString("DISTINCT ")
	}
	sb.WriteString(p.renderCols(stmt))
	sb.WriteString(" FROM " + p.read.Table.Render(stringz.DoubleQuote))

	for i, f := range stmt.filters {
		sb.WriteString([]string{" WHERE ", " AND "}[min(i, 1)])
		name := stringz.DoubleQuote(f.col.name)
		switch {
		case f.op == driver.TableReadOpIn:
			vals := lo.Map(f.vals, func(val any, _ int) string { return arg(f.col.typ, val) })
			sb.WriteString(name + " IN (" + strings.Join(vals, driver.Comma) + ")")
		case f.op == driver.TableReadOpEQ && f.col.typ == typeDecimal:
			// Cassandra's original index compares the digits for =, so that 1.5
			// isn't 1.50, and doesn't accept a range.
			sb.WriteString(name + " >= " + arg(f.col.typ, f.vals[0]) + " AND " + name + " <= " + arg(f.col.typ, f.vals[0]))
		default:
			sb.WriteString(name + " " + string(f.op) + " " + arg(f.col.typ, f.vals[0]))
		}
	}
	if stmt.ordered {
		terms := lo.Map(p.read.OrderBy, func(term driver.TableReadOrder, _ int) string {
			if term.Desc {
				return stringz.DoubleQuote(term.Col) + " DESC"
			}
			return stringz.DoubleQuote(term.Col)
		})
		sb.WriteString(" ORDER BY " + strings.Join(terms, driver.Comma))
	}
	if p.usesLimit(stmt) && p.read.Limit > 0 {
		sb.WriteString(" LIMIT " + arg(typeInt, int32(p.maxRows()))) //nolint:gosec // usesLimit checks the range.
	}
	if stmt.allowFiltering {
		sb.WriteString(" ALLOW FILTERING")
	}
	return sb.String(), args
}

// renderCols returns the columns for stmt to select.
func (p *readPlanner) renderCols(stmt *readStmt) string {
	switch {
	case p.read.CountAs != "":
		return "count(*) AS " + stringz.DoubleQuote(p.read.CountAs)
	case p.read.Cols == nil:
		return "*"
	}
	var cols []string
	for _, col := range p.read.Cols {
		s := stringz.DoubleQuote(col.Col)
		if col.Alias != "" {
			s += " AS " + stringz.DoubleQuote(col.Alias)
		}
		cols = append(cols, s)
	}
	for i, f := range p.read.Filters {
		// The scratch database applies the filters that stmt doesn't.
		isApplied := slices.ContainsFunc(stmt.filters, func(sf readFilter) bool { return sf.index == i && !sf.isLoose })
		if col := stringz.DoubleQuote(f.Col); !p.read.Whole && !isApplied && !slices.Contains(cols, col) {
			cols = append(cols, col)
		}
	}
	if len(cols) == 0 {
		// The query needs the rows, but none of the columns.
		return `(int)1 AS "1"`
	}
	return strings.Join(cols, driver.Comma)
}

// onlyOrderNeedsScan returns true if a read that needs a scan of the whole table
// wouldn't need one without its ordering, since Cassandra could apply its limit.
// It's false for a read that isn't the whole query, whose ordering p can't see.
func (p *readPlanner) onlyOrderNeedsScan() bool {
	if len(p.read.OrderBy) == 0 {
		return false
	}
	read := *p.read
	read.OrderBy = nil
	unordered := &readPlanner{read: &read, cols: p.cols}
	return unordered.usesLimit(&readStmt{})
}

// refuse returns the error for a read that needs a scan of the whole table.
func (p *readPlanner) refuse(handle, semver string) error {
	var key []string
	for _, col := range p.cols {
		if col.kind == kindPartitionKey {
			key = append(key, col.name)
		}
	}
	tbl := p.read.Table.Table
	columns := "usable filter on the partition key (" + strings.Join(key, driver.Comma) + ") or an indexed column."
	reason := "The query has to read every row of " + tbl + ", but doesn't return every row. It has no " + columns
	if p.onlyOrderNeedsScan() {
		reason = "The query has to read every row of " + tbl + " to sort them, but doesn't return every row. " +
			"Cassandra sorts only the rows of a partition, and the query has no " + columns
	}
	lines := []string{reason}
	lines = append(lines, p.notes...)

	return errz.Err(&driver.FeatureUnavailableError{
		Err:      errz.WithHuman(errz.New("query reads the whole table"), strings.Join(lines, "\n")),
		Driver:   Type,
		Handle:   handle,
		Feature:  "scan of table " + strconv.Quote(tbl),
		Reason:   driver.ReasonDisabled,
		Option:   OptAllowFullScan.Key(),
		DBMS:     productName,
		DBSemver: semver,
	})
}
