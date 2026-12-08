package libsq

import (
	"context"

	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// subqueryAlias is the alias of a subquery that has no table, such as one
// that selects only literals. A subquery that has a table is aliased with
// that table's alias or name. See queryModel.Inner.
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
		if frags.From, err = p.renderFromSubquery(ctx, qm); err != nil {
			return "", err
		}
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

// renderFromSubquery renders qm.Inner, and returns the FROM clause, which
// reads from it as a subquery, and joins any of qm.Joins to it.
func (p *pipeline) renderFromSubquery(ctx context.Context, qm *queryModel) (string, error) {
	// The names of the subquery's tables, before rendering: rendering a
	// cross-source join can rename them.
	tblNames := qm.Inner.tableNames()

	innerSQL, err := p.renderModel(ctx, qm.Inner, true)
	if err != nil {
		return "", err
	}

	// The kinds recorded while rendering the subquery's columns
	// don't apply to this query's columns.
	p.rc.ResultColumnKinds = nil

	// The subquery is aliased with the name or alias of its left table, so
	// that a selector such as ".actor.first_name" still refers to it. A
	// selector of any other table that's inside the subquery is rendered
	// with that alias as its table.
	alias := qm.Inner.sourceAlias()
	for _, name := range tblNames {
		if name == alias {
			continue
		}
		if p.rc.TableRenames == nil {
			p.rc.TableRenames = map[string]string{}
		}
		p.rc.TableRenames[name] = alias
	}

	p.rc.Subquery = innerSQL
	defer func() { p.rc.Subquery = "" }()

	if len(qm.Joins) == 0 {
		return render.FromSubquery(p.rc, alias), nil
	}

	leftTbl := qm.Inner.sourceTable()
	if leftTbl == nil || qm.Inner.isCrossSource() {
		return "", errz.Errorf("invalid query: join {%s} can't follow a subquery of a cross-source join",
			qm.Joins[0].Text())
	}
	for _, join := range qm.Joins {
		if h := join.Table().Handle(); h != "" && h != leftTbl.Handle() {
			return "", errz.Errorf("invalid query: cross-source join {%s} can't follow a subquery",
				join.Text())
		}
	}

	return p.rc.Renderer.Join(p.rc, leftTbl, qm.Joins)
}
