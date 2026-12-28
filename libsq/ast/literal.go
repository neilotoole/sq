package ast

import (
	"github.com/neilotoole/sq/libsq/ast/internal/slq"
)

// LiteralType is an enum of literal types.
type LiteralType string

const (
	LiteralNull          LiteralType = "null"
	LiteralNaturalNumber LiteralType = "int"
	LiteralAnyNumber     LiteralType = "float"
	LiteralString        LiteralType = "string"
	LiteralBool          LiteralType = "bool"
)

// LiteralNode is a leaf node representing a literal such as a number or a string.
type LiteralNode struct {
	typ LiteralType
	baseNode
}

// NewLiteralNode returns a LiteralNode that isn't part of an AST. The text is
// that of the literal in an SLQ query, such as "null", "-1.5" or "\"a\"".
func NewLiteralNode(typ LiteralType, text string) *LiteralNode {
	return &LiteralNode{typ: typ, baseNode: baseNode{text: text}}
}

// String returns a log/debug-friendly representation.
func (n *LiteralNode) String() string {
	return nodeString(n)
}

// Text implements ast.Node.
func (n *LiteralNode) Text() string {
	if n.ctx == nil {
		// The node is from NewLiteralNode.
		return n.text
	}
	return n.baseNode.Text()
}

// LiteralType returns the literal type (number, string, etc).
func (n *LiteralNode) LiteralType() LiteralType {
	return n.typ
}

// VisitLiteral implements slq.SLQVisitor.
func (v *parseTreeVisitor) VisitLiteral(ctx *slq.LiteralContext) any {
	node := &LiteralNode{}
	node.ctx = ctx
	node.text = ctx.GetText()

	switch {
	case ctx.NN() != nil:
		node.typ = LiteralNaturalNumber
	case ctx.NUMBER() != nil:
		node.typ = LiteralAnyNumber
	case ctx.NULL() != nil:
		node.typ = LiteralNull
	case ctx.STRING() != nil:
		node.typ = LiteralString
	case ctx.BOOL() != nil:
		node.typ = LiteralBool
	default:
		// Shouldn't happen
		return errorf("unable to determine literal type for: %s", ctx.GetText())
	}

	if err := node.SetParent(v.cur); err != nil {
		return err
	}
	return v.cur.AddChild(node)
}
