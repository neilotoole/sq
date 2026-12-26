package ast

import (
	"github.com/neilotoole/sq/libsq/ast/internal/slq"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

// extractAliasValue returns the alias value from ctx, handling every token
// shape permitted by the grammar's alias rule:
//
//	alias: ':' (ARG | ID | STRING | keyword)
//
// The shapes are:
//
//   - ID: e.g. ":given_name" yields "given_name".
//   - STRING: e.g. the quoted form :"given name" yields "given name".
//   - keyword: a reserved word, which the lexer reads as its own token
//     rather than as an ID, e.g. ":count" or ":where" yields "count" or
//     "where", as written. See issue #1880.
//   - ARG: e.g. ":$x" is rejected. An ARG (e.g. "$x") is a parameter
//     reference, not a name, and sq does not substitute it in the alias
//     position. Rather than silently produce a literal "$x" column, it is
//     reported as an error.
//
// It returns ("", nil) when ctx is nil or carries no alias token.
func extractAliasValue(ctx slq.IAliasContext) (string, error) {
	if ctx == nil {
		return "", nil
	}

	switch {
	case ctx.ID() != nil:
		return ctx.ID().GetText(), nil
	case ctx.STRING() != nil:
		raw := ctx.STRING().GetText()
		if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
			return "", errorf("illegal alias string: %s", raw)
		}
		return stringz.DecodeStringLiteralBody(raw[1 : len(raw)-1])
	case ctx.Keyword() != nil:
		return ctx.Keyword().GetText(), nil
	case ctx.ARG() != nil:
		return "", errorf("alias may not be an argument reference: %s", ctx.ARG().GetText())
	default:
		return "", nil
	}
}

// VisitKeyword implements slq.SLQVisitor. A keyword is visited only as an
// alias name, which VisitAlias reads.
func (v *parseTreeVisitor) VisitKeyword(_ *slq.KeywordContext) any {
	// no-op
	return nil
}

// VisitAlias implements slq.SLQVisitor.
func (v *parseTreeVisitor) VisitAlias(ctx *slq.AliasContext) any {
	if ctx == nil {
		return nil
	}

	alias, err := extractAliasValue(ctx)
	if err != nil {
		return err
	}

	switch node := v.cur.(type) {
	case *SelectorNode:
		node.alias = alias
	case *TblSelectorNode:
		node.alias = alias
	case *ExprElementNode:
		node.alias = alias
	case *FuncNode:
		node.alias = alias
	default:
		return errorf("alias not allowed for type %T: %v", node, ctx.GetText())
	}

	return nil
}
