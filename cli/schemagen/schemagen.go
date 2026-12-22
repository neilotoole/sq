// Package schemagen renders JSON Schemas for sq command output and global documents.
// The CLI and the release tool use the same contracts.
package schemagen

import (
	"reflect"
	"strings"

	"github.com/invopop/jsonschema"
)

// Contract describes a command response or a global schema in the catalog.
type Contract struct {
	// Generate builds a schema for a document that cannot be described by a
	// single Go type. Supply either Generate or Root. The renderer supplies
	// the dialect, ID, title and description for both paths.
	Generate func() (*jsonschema.Schema, error)
	// Examples annotates a custom schema. Reflected types carry examples on their models.
	Examples Examples
	// FieldDocs looks up Go comments for fields on the declaring type.
	FieldDocs func(reflect.Type, string) string
	// Omit lists JSON properties suppressed by the writer on a plain struct root.
	Omit []string
	// Global names a schema outside the command tree, such as error.
	Global      string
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
	if c.Global != "" {
		return c.Global + ".schema.json"
	}
	group, _, _ := strings.Cut(c.Command, " ")
	path := group + "/" + strings.ReplaceAll(c.Command, " ", "-")
	if c.Mode != "" {
		path += "--" + c.Mode
	}
	return "cmd/" + path + ".schema.json"
}
