package libsq

import (
	"context"

	"github.com/neilotoole/sq/libsq/ast/render"
)

// subqueryAlias is the alias of the derived table that a query reads from
// when it aggregates the output of a subquery. See queryModel.Inner.
const subqueryAlias = "sq_subquery"

// prepare prepares the pipeline to execute queryModel.
// When this method returns, targetGrip and targetSQL will be set,
// as will any tasks (which may be empty). The tasks must be executed
// against targetGrip before targetSQL is executed (the pipeline.execute
// method does this work).
func (p *pipeline) prepare(ctx context.Context, qm *queryModel) error {
	var err error
	p.targetSQL, err = p.renderModel(ctx, qm, false)
	return err
}

// renderModel renders qm into a SQL query. If qm reads from a subquery
// (qm.Inner), that subquery is rendered first, as the FROM clause. If isInner
// is true, qm is itself rendered as a subquery.
func (p *pipeline) renderModel(ctx context.Context, qm *queryModel, isInner bool) (string, error) {
	var err error

	frags := &render.Fragments{}

	// After this switch, p.rc will be set.
	switch {
	case qm.Inner != nil:
		var innerSQL string
		if innerSQL, err = p.renderModel(ctx, qm.Inner, true); err != nil {
			return "", err
		}

		// The derived table's alias is rendered without AS: Oracle
		// rejects AS before a table alias.
		frags.From = "FROM (" + innerSQL + ") " + p.rc.Dialect.Enquote(subqueryAlias)

		// The kinds recorded while rendering the subquery's columns
		// don't apply to this query's columns.
		p.rc.ResultColumnKinds = nil
	case qm.Table == nil:
		if err = p.prepareNoTable(ctx, qm); err != nil {
			return "", err
		}
	case len(qm.Joins) > 0:
		jc := &joinClause{leftTbl: qm.Table, joins: qm.Joins}
		if frags.From, p.targetGrip, err = p.prepareFromJoin(ctx, jc); err != nil {
			return "", err
		}
	default:
		if frags.From, p.targetGrip, err = p.prepareFromTable(ctx, qm.Table); err != nil {
			return "", err
		}
	}

	p.rc.Fragments = frags
	rndr := p.rc.Renderer
	if frags.Columns, err = rndr.SelectCols(p.rc, qm.Cols); err != nil {
		return "", err
	}

	if qm.Distinct != nil {
		if frags.Distinct, err = rndr.Distinct(p.rc, qm.Distinct); err != nil {
			return "", err
		}
	}

	if qm.Range != nil {
		if frags.Range, err = rndr.Range(p.rc, qm.Range); err != nil {
			return "", err
		}
	}

	if qm.Where != nil {
		if frags.Where, err = rndr.Where(p.rc, qm.Where); err != nil {
			return "", err
		}
	}

	// A subquery's row order only matters when it has a row range: without
	// one, the ORDER BY can't change the outer query's result. And SQL
	// Server rejects an ORDER BY in a subquery that has no OFFSET.
	if qm.OrderBy != nil && (!isInner || qm.Range != nil) {
		if frags.OrderBy, err = rndr.OrderBy(p.rc, qm.OrderBy); err != nil {
			return "", err
		}
	}

	if qm.GroupBy != nil {
		if frags.GroupBy, err = rndr.GroupBy(p.rc, qm.GroupBy); err != nil {
			return "", err
		}
	}

	if qm.Having != nil {
		if frags.Having, err = rndr.Having(p.rc, qm.Having); err != nil {
			return "", err
		}
	}

	for _, fn := range rndr.PreRender {
		if err = fn(p.rc, frags); err != nil {
			return "", err
		}
	}

	var sql string
	if sql, err = rndr.Render(p.rc, frags); err != nil {
		return "", err
	}

	p.qc.PreExecStmts = append(p.qc.PreExecStmts, frags.PreExecStmts...)
	p.qc.PostExecStmts = append(p.qc.PostExecStmts, frags.PostExecStmts...)

	return sql, nil
}
