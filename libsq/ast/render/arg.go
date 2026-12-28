package render

import (
	"encoding/json"
	"strconv"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// ArgValue returns the value in args of a query variable, such as $name. It
// returns an error if there's no value, or if it isn't one that Context.Args
// allows. The error doesn't include the value, which can be sensitive.
func ArgValue(args map[string]any, arg *ast.ArgNode) (any, error) {
	val, ok := args[arg.Key()]
	if !ok {
		return nil, errz.Errorf("no --arg or --argjson value found for query variable %s", arg.Text())
	}

	switch val := val.(type) {
	case nil, bool, string:
	case json.Number:
		// The text goes into the SQL as is, so it must be a number. A
		// json.Number can hold any string.
		if !isJSONNumber(string(val)) {
			return nil, errz.Errorf("invalid number for query variable %s", arg.Text())
		}
	default:
		return nil, errz.Errorf("unsupported type %T for query variable %s", val, arg.Text())
	}
	return val, nil
}

// doArg renders a query variable, such as $name, as the SLQ literal that's
// equivalent to its value in rc.Args.
func doArg(rc *Context, arg *ast.ArgNode) (string, error) {
	val, err := ArgValue(rc.Args, arg)
	if err != nil {
		return "", err
	}

	switch val := val.(type) {
	case bool:
		return rc.Renderer.Literal(rc, ast.NewLiteralNode(ast.LiteralBool, strconv.FormatBool(val)))
	case json.Number:
		return rc.Renderer.Literal(rc, ast.NewLiteralNode(ast.LiteralAnyNumber, string(val)))
	case string:
		return quoteString(rc, val), nil
	default:
		// ArgValue permits no other type, so it's null.
		return rc.Renderer.Literal(rc, ast.NewLiteralNode(ast.LiteralNull, "null"))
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
