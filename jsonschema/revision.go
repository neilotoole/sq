// Package jsonschema identifies the JSON Schemas shipped with this build of sq.
package jsonschema

import (
	_ "embed"
	"strings"
)

//go:embed REVISION
var revision string

// Revision returns the embedded collection revision, or "dev" for a development collection.
func Revision() string { return strings.TrimSuffix(revision, "\n") }
