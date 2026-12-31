package driver

import (
	"context"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/tablefq"
)

// TableReadPlanner is an optional interface that a SQLDriver implements if its
// engine can't execute the SQL that sq renders for SLQ. For example,
// Cassandra's CQL has no joins, subqueries, OR or arbitrary ORDER BY.
//
// For such a driver, sq asks PlanTableRead how to read each table that an SLQ
// query uses. If one read is the whole query, and the engine can do all of it,
// sq executes the read as the query. Otherwise it copies the rows of each read
// to the scratch database, as it does for a cross-source join, and executes
// the query there.
//
// The driver's Renderer isn't used for SLQ.
type TableReadPlanner interface {
	// TableReadCols returns the columns of tbl, or an error if there's no such
	// table.
	TableReadCols(ctx context.Context, grip Grip, tbl tablefq.T) ([]TableReadCol, error)

	// PlanTableRead returns the plan for read, or an error if the driver
	// refuses the read. It must not read the table's rows. sq calls it again
	// for a table, with Whole false, if the plan for the entire query isn't
	// complete.
	PlanTableRead(ctx context.Context, grip Grip, read *TableRead) (*TableReadPlan, error)
}

// PlanTableRead returns the plan for read, a read of a table of grip's source
// whose rows are copied to the scratch database. If grip's driver is a
// [TableReadPlanner], the driver plans the read. Otherwise the plan reads every
// column of every row, and applies none of the filters.
func PlanTableRead(ctx context.Context, grip Grip, read *TableRead) (*TableReadPlan, error) {
	drvr := grip.SQLDriver()
	if planner, ok := drvr.(TableReadPlanner); ok {
		return planner.PlanTableRead(ctx, grip, read)
	}
	stmt := "SELECT * FROM " + read.Table.Render(drvr.Dialect().Enquote)
	return &TableReadPlan{SQL: stmt, Stmt: stmt}, nil
}

// TableReadCol is a column of a table that a TableReadPlanner reads.
type TableReadCol struct {
	// Operand returns val, a value that a query compares with the column, as a
	// record would hold it. The scratch database compares the column with the
	// result. For example, a timestamp is a string in a query, and a time in a
	// record. The arg has the form of a value of TableReadFilter.Vals. The
	// result is nil if the query's own notation of the value is right, and
	// Operand is nil if it always is.
	Operand func(val any) any

	// Name is the column's name. A query has to match it exactly.
	Name string

	// Kind is the kind of the column's values in a record. A query's min or max
	// of the column has the same kind.
	Kind kind.Kind

	// Unordered is true if the engine doesn't order the column's values as the
	// scratch database orders the values that records hold, and the query should
	// fail rather than have the scratch database order them. For example,
	// Cassandra orders a timeuuid by its time, and a record holds its text.
	Unordered bool
}

// TableRead describes the rows and columns of a table that an SLQ query needs.
type TableRead struct {
	Table tablefq.T

	// CountAs, if non-empty, means that the query only counts the rows that
	// match Filters, as a column of this name. Cols is then nil.
	CountAs string

	// Cols holds the columns to read, in order. Nil means every column. If it's
	// empty, the rows still matter, and the plan can read anything. If Whole is
	// false, the plan also reads the column of each filter that it doesn't apply.
	Cols []TableReadOutput

	// Filters are the conditions that every row must meet. The plan may apply
	// any of them: see TableReadPlan.Applied.
	Filters []TableReadFilter

	// OrderBy is the order of the rows. It's set only if Whole is true.
	OrderBy []TableReadOrder

	// Offset is the number of rows to skip. It's zero unless Whole is true.
	Offset int

	// Limit is the maximum number of rows to return, after Offset, or -1. The
	// plan can use it only if it applies every filter, and OrderBy. The
	// exception is zero: the query needs the read's columns, but none of its
	// rows, so the plan can ignore the filters, OrderBy and Distinct. The scratch
	// database doesn't evaluate the filters either, whatever is in
	// TableReadPlan.Applied.
	Limit int

	// Distinct means that duplicate rows are dropped. It's set only if Whole is
	// true.
	Distinct bool

	// Whole is true if the read is the entire query, so that the rows of a
	// complete plan are the query's result.
	Whole bool

	// EveryRow is true if the query returns a row for each row of the table: it
	// doesn't filter, limit, aggregate, join or deduplicate them. A driver that
	// refuses costly reads can allow for this one's output being as large as
	// its input.
	EveryRow bool
}

// TableReadOutput is a column of a TableRead's result.
type TableReadOutput struct {
	Col   string
	Alias string // Empty if the column isn't renamed.
}

// TableReadOp is the comparison operator of a TableReadFilter.
type TableReadOp string

// The operators of a TableReadFilter.
const (
	TableReadOpEQ TableReadOp = "="
	TableReadOpLT TableReadOp = "<"
	TableReadOpLE TableReadOp = "<="
	TableReadOpGT TableReadOp = ">"
	TableReadOpGE TableReadOp = ">="

	// TableReadOpIn matches a column that's equal to any of the values.
	TableReadOpIn TableReadOp = "IN"
)

// TableReadFilter is a condition on one column. A row whose column is NULL
// doesn't match it.
type TableReadFilter struct {
	Col string
	Op  TableReadOp

	// Vals holds the operand: one value, or for TableReadOpIn, one or more. A value is a
	// string, a bool, or for a number, a [encoding/json.Number] with the text of
	// the literal. It's never nil.
	Vals []any
}

// TableReadOrder is a term of a TableRead's order.
type TableReadOrder struct {
	Col  string
	Desc bool
}

// TableReadPlan is how to execute a TableRead.
type TableReadPlan struct {
	// SQL is the statement with its values as literals, for display.
	SQL string

	// Stmt is the statement that's executed, with Args. The values of
	// TableRead.Filters belong in Args: sq logs Stmt, and a value can be a
	// secret.
	Stmt string
	Args []any

	// Applied holds the indexes of the TableRead.Filters that the statement
	// applies. The scratch database doesn't evaluate those again.
	Applied []int

	// Complete is true if the statement does everything that the TableRead asks.
	Complete bool
}
