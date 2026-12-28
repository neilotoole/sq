package render

import (
	"encoding/json"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// doArg renders a query variable, such as $name, as the SLQ literal that's
// equivalent to its value in rc.Args.
func doArg(rc *Context, arg *ast.ArgNode) (string, error) {
	val, ok := rc.Args[arg.Key()]
	if !ok {
		return "", errz.Errorf("no --arg or --argjson value found for query variable %s", arg.Text())
	}

	switch val := val.(type) {
	case nil:
		return rc.Renderer.Literal(rc, ast.NewLiteralNode(ast.LiteralNull, "null"))
	case bool:
		text := "false"
		if val {
			text = "true"
		}
		return rc.Renderer.Literal(rc, ast.NewLiteralNode(ast.LiteralBool, text))
	case json.Number:
		// The text goes into the SQL as is, so it must be a number. A
		// json.Number can hold any string.
		if !isJSONNumber(string(val)) {
			return "", errz.Errorf("invalid number for query variable %s", arg.Text())
		}
		return rc.Renderer.Literal(rc, ast.NewLiteralNode(ast.LiteralAnyNumber, string(val)))
	case string:
		return quoteString(rc, val), nil
	default:
		return "", errz.Errorf("unsupported type %T for query variable %s", val, arg.Text())
	}
}

// isJSONNumber reports whether s is exactly a JSON number.
func isJSONNumber(s string) bool {
	if s == "" || !json.Valid([]byte(s)) {
		return false
	}
	isDigit := func(c byte) bool { return c >= '0' && c <= '9' }
	// JSON permits surrounding whitespace, but a number starts with a minus
	// or a digit, and ends with a digit.
	return (s[0] == '-' || isDigit(s[0])) && isDigit(s[len(s)-1])
}
