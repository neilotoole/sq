// Package ast holds types and functionality for the SLQ AST.
//
// The entrypoint is ast.Parse, which accepts a SLQ query, and
// returns an *ast.AST. The ast is a tree of ast.Node instances.
//
// Note that much of the testing of package ast is performed in
// package libsq.
package ast

import (
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"unicode/utf8"

	antlr "github.com/antlr4-go/antlr/v4"

	"github.com/neilotoole/sq/libsq/ast/internal/slq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
)

// Parse parses the SLQ input string and builds the AST.
func Parse(_ *slog.Logger, input string) (*AST, error) {
	return parse(input, false)
}

// parse implements Parse. If catalogSchema is true, input is the SLQ that
// ParseCatalogSchema builds from a --src.schema value: see parseSLQ.
func parse(input string, catalogSchema bool) (*AST, error) {
	// REVISIT: We need a better solution for disabling parser logging.
	log := lg.Discard() // Disable parser logging.
	ptree, err := parseSLQ(log, input, catalogSchema)
	if err != nil {
		return nil, err
	}

	ast, err := buildAST(log, ptree)
	if err != nil {
		return nil, err
	}

	if err = verify(ast, catalogSchema); err != nil {
		return nil, err
	}

	return ast, nil
}

// buildAST constructs sq's AST from a parse tree.
func buildAST(log *slog.Logger, query slq.IQueryContext) (*AST, error) {
	if query == nil {
		return nil, errorf("query is nil")
	}

	q, ok := query.(*slq.QueryContext)
	if !ok {
		return nil, errorf("unable to convert %T to *parser.QueryContext", query)
	}

	tree := &parseTreeVisitor{log: log}

	if err := q.Accept(tree); err != nil {
		return nil, err.(error)
	}

	visitors := []struct {
		typ reflect.Type
		fn  nodeVisitorFn
	}{
		{typeSelectorNode, narrowTblSel},
		{typeSelectorNode, narrowTblColSel},
		{typeSelectorNode, narrowColSel},
		{typeRowRangeNode, verifyRowRange},
	}

	for _, visitor := range visitors {
		w := NewWalker(tree.ast).AddVisitor(visitor.typ, visitor.fn)
		if err := w.Walk(); err != nil {
			return nil, err
		}
	}

	return tree.ast, nil
}

// verify performs additional checks on the state of the built AST.
func verify(ast *AST, catalogSchema bool) error {
	selCount := NewInspector(ast).CountNodes(typeSelectorNode)
	if selCount != 0 {
		return errorf("AST should have zero nodes of type %T but found %d",
			(*SelectorNode)(nil), selCount)
	}

	// ParseCatalogSchema uses a two-part selector for catalog.schema, not a table.
	if catalogSchema {
		return nil
	}

	for i, seg := range ast.segs {
		var first *TblSelectorNode
		var targets []*TblSelectorNode
		for _, child := range seg.Children() {
			tbl, ok := child.(*TblSelectorNode)
			if !ok {
				continue
			}
			if tbl.name1 != "" {
				return errorf("table selector %s must have only one name", tbl.Text())
			}
			if first == nil {
				first = tbl
				continue
			}
			if targets == nil {
				targets = joinTargets(ast.segs[i+1:])
			}
			if !matchJoinTarget(targets, first.Handle(), tbl) {
				return errorf("table %s has no matching join", tbl.Text())
			}
		}
	}

	return nil
}

// Only the first table supplies the FROM clause. A further table listed
// before a join, as in .a, .b | join(.b, .id), must be a join target.
func joinTargets(segs []*SegmentNode) []*TblSelectorNode {
	var targets []*TblSelectorNode
	for _, seg := range segs {
		for _, child := range seg.Children() {
			if join, ok := child.(*JoinNode); ok {
				targets = append(targets, join.Table())
			}
		}
	}
	return targets
}

// matchJoinTarget consumes one matching target. Unqualified tables use the
// leftmost table's source.
func matchJoinTarget(targets []*TblSelectorNode, handle string, tbl *TblSelectorNode) bool {
	source := func(t *TblSelectorNode) string {
		if t.Handle() != "" {
			return t.Handle()
		}
		return handle
	}
	for i, target := range targets {
		if target != nil && target.Table().Table == tbl.Table().Table && source(target) == source(tbl) &&
			(tbl.Alias() == "" || tbl.Alias() == target.Alias()) {
			targets[i] = nil
			return true
		}
	}
	return false
}

var _ Node = (*AST)(nil)

// AST is the Abstract Syntax Tree. It is the root node of a SQL query/stmt.
type AST struct {
	ctx  *slq.QueryContext
	text string
	segs []*SegmentNode
}

// ast implements ast.Node.
func (a *AST) ast() *AST {
	return a
}

// Parent implements ast.Node.
func (a *AST) Parent() Node {
	return nil
}

// SetParent implements ast.Node.
func (a *AST) SetParent(parent Node) error {
	return errorf("root node (%T) cannot have parent: tried to add parent %T", a, parent)
}

// Children implements ast.Node.
func (a *AST) Children() []Node {
	nodes := make([]Node, len(a.segs))

	for i, seg := range a.segs {
		nodes[i] = seg
	}

	return nodes
}

// Segments returns the AST's segments (its direct children).
func (a *AST) Segments() []*SegmentNode {
	return a.segs
}

// AddChild implements ast.Node.
func (a *AST) AddChild(node Node) error {
	seg, ok := node.(*SegmentNode)
	if !ok {
		return errorf("expected *SegmentNode but got: %T", node)
	}

	a.AddSegment(seg)
	return nil
}

// SetChildren implements ast.Node.
func (a *AST) SetChildren(children []Node) error {
	segs := make([]*SegmentNode, len(children))

	for i, child := range children {
		seg, ok := child.(*SegmentNode)
		if !ok {
			return errorf("expected child of type %s, but got: %T", typeSegmentNode, child)
		}

		segs[i] = seg
	}

	a.segs = segs
	return nil
}

// context implements ast.Node.
func (a *AST) context() antlr.ParseTree {
	return a.ctx
}

// setContext implements ast.Node.
func (a *AST) setContext(ctx antlr.ParseTree) error {
	qCtx, ok := ctx.(*slq.QueryContext)
	if !ok {
		return errorf("expected *parser.QueryContext, but got %T", ctx)
	}

	a.ctx = qCtx
	return nil
}

// String implements ast.Node.
func (a *AST) String() string {
	return nodeString(a)
}

// Text implements ast.Node.
func (a *AST) Text() string {
	return a.text
}

// WithSegments returns an AST that holds segs, which must be segments of a,
// in the order given. The returned AST shares its segments with a, and the
// segments' parent remains a: it is intended for inspection, for example via
// Inspector, and must not be modified.
func (a *AST) WithSegments(segs []*SegmentNode) *AST {
	texts := make([]string, len(segs))
	for i, seg := range segs {
		texts[i] = seg.Text()
	}

	return &AST{ctx: a.ctx, text: strings.Join(texts, " | "), segs: segs}
}

// AddSegment appends seg to the AST.
func (a *AST) AddSegment(seg *SegmentNode) {
	_ = seg.SetParent(a)
	a.segs = append(a.segs, seg)
}

// errorf builds an error. Error creation for this package
// was centralized here in the expectation that an AST-specific
// error type (annotated appropriately) would be returned.
func errorf(format string, v ...any) error {
	return errz.Errorf(format, v...)
}

// ParseCatalogSchema parses a string of the form 'catalog.schema'
// and returns the catalog and schema. It is permissible for one of the
// components to be empty (but not both). Leading and trailing whitespace is
// trimmed. A part may be quoted, and a quoted part may contain any
// character. Otherwise s may contain only the catalog and schema names: no
// whitespace between the parts, no comment, no ';', no alias such as
// "sales:x", and no second element such as "sales, .x".
//
// Examples:
//
//	`catalog.schema` 						-> "catalog", "schema", nil
//	`catalog.` 									-> "catalog", "", nil
//	`schema`										-> "", "schema", nil
//	`"my catalog"."my schema"` 	-> "my catalog", "my schema", nil
//
// An error is returned if s is empty.
func ParseCatalogSchema(s string) (catalog, schema string, err error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", "", errz.New("catalog.schema is empty")
	}

	// We'll hijack the existing parser code. A value "catalog.schema" is
	// not valid, but ".catalog.schema" works as a selector.
	//
	// Being that we accept "catalog." as valid (indicating the default schema),
	// we'll use a hack to make the parser work: we append a const string to
	// the input (which the parser will think is the schema name), and later
	// on we check for that const string, and set schema to empty string if
	// that const is found.
	const schemaNameHack = "DEFAULT_SCHEMA_HACK_be8hx64wd45vxusdebez2e6tega8ussy"
	sel := "." + s
	if strings.HasSuffix(s, ".") {
		sel += schemaNameHack
	}

	// Parse in catalogSchema mode, so that SLQ with no place in a
	// catalog.schema value, such as a comment ("sales #2024"), a ';'
	// ("sales;") or an alias ("sales:x"), is an error rather than dropped.
	a, err := parse(sel, true)
	if err != nil {
		var ene *emptyNameError
		if errors.As(err, &ene) {
			// The error names the selector built from s, such as `.""`.
			return "", "", errz.Errorf("invalid catalog.schema %q: empty name", s)
		}

		var pe *ParseError
		if !errors.As(err, &pe) || pe.First() == nil {
			return "", "", errz.Wrapf(err, "invalid catalog.schema %q", s)
		}

		// Don't return the *ParseError itself: its position and input refer
		// to sel, the SLQ built above, not to the value the user gave.
		return "", "", errz.Errorf("invalid catalog.schema %q: %s", s,
			catalogSchemaIssueMsg(s, pe.First(), schemaNameHack))
	}

	if len(a.Segments()) != 1 {
		return "", "", errz.Errorf("invalid catalog.schema %q: expected single segment, got %d",
			s, len(a.Segments()))
	}

	insp := NewInspector(a)

	tblSel := insp.FindFirstTableSelector()
	if tblSel == nil {
		return "", "", errz.Errorf("invalid catalog.schema %q: no valid selector found", s)
	}

	if tblSel.name1 == "" {
		schema = tblSel.name0
	} else {
		catalog = tblSel.name0
		schema = tblSel.name1
	}
	switch schema {
	case "":
		return "", "", errz.Errorf("invalid catalog.schema %q: schema name is required", s)
	case schemaNameHack:
		if catalog == "" {
			// The only selector the parser found is the one appended
			// above, so s named neither a catalog nor a schema.
			return "", "", errz.Errorf("invalid catalog.schema %q: no catalog or schema name", s)
		}
		schema = ""
	}

	return catalog, schema, nil
}

// catalogSchemaIssueMsg returns the message of iss, an issue from parsing
// the SLQ that ParseCatalogSchema builds from the user's value s, phrased in
// terms of s. That SLQ prepends "." to s, and may append hack, a placeholder
// schema name, so neither must appear in the message.
func catalogSchemaIssueMsg(s string, iss *ParseIssue, hack string) string {
	if iss.Span != nil && iss.Span.Start == 0 {
		// The issue starts at the prepended ".". Usually that's because the
		// first character of s can't start a name. But a lexer issue for a
		// character at the start of s that joins the one before it, such as
		// a combining mark, a zero-width joiner, a variation selector or a
		// skin-tone modifier, starts at the "." too, since the two form one
		// user-perceived character: then the issue's text, less the ".", is
		// s's.
		if t, ok := strings.CutPrefix(iss.Token, "."); ok && t != "" && iss.stage == "lexer" {
			return fmt.Sprintf("unexpected '%s'", t)
		}
		r, _ := utf8.DecodeRuneInString(s)
		return fmt.Sprintf("unexpected '%c'", r)
	}

	if strings.Contains(iss.Token, hack) {
		// The issue is at the placeholder, so s ends with ".".
		if strings.HasPrefix(iss.Msg, "unexpected whitespace") {
			return "unexpected whitespace before the trailing '.'"
		}
		return strings.ReplaceAll(iss.Msg, hack, "")
	}

	return iss.Msg
}
