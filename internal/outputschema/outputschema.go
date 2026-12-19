// Package outputschema describes the JSON output of sq commands. Both the CLI
// and the release tooling use the same models and JSON Schema renderer.
package outputschema

import (
	"reflect"
	"strings"
)

// Contract is one entry in the JSON Schema catalog.
type Contract struct {
	// FieldDocs looks up Go comments for fields on the declaring type.
	FieldDocs func(reflect.Type, string) string
	// Omit lists JSON properties suppressed by the writer on a plain struct root.
	Omit        []string
	Command     string
	Mode        string
	Title       string
	Description string
	Root        Model
	// Nullable allows null instead of a complete response object.
	Nullable bool
}

// Path returns the schema's path relative to its collection.
func (c Contract) Path() string {
	group, _, _ := strings.Cut(c.Command, " ")
	path := group + "/" + strings.ReplaceAll(c.Command, " ", "-")
	if c.Mode != "" {
		path += "--" + c.Mode
	}
	return "cmd/" + path + ".schema.json"
}
