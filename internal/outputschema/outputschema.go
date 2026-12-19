// Package outputschema describes the JSON output of sq commands. Both the CLI
// and the release tooling use the same models and JSON Schema renderer.
package outputschema

import "strings"

// Contract is one entry in the JSON Schema catalog.
type Contract struct {
	Command     string
	Mode        string
	Title       string
	Description string
	Root        Model
}

// Path returns the schema's path relative to its collection.
func (c Contract) Path() string {
	path := strings.ReplaceAll(c.Command, " ", "/")
	if c.Mode != "" {
		path += "--" + c.Mode
	}
	return "cmd/" + path + ".schema.json"
}
