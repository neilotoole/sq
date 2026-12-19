package jsonschema

import (
	"embed"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
)

//go:embed cmd
var commands embed.FS

// Command returns the shipped JSON Schema for a command path such as
// "driver ls" or "inspect". Use an empty mode for a single-output command.
func Command(command, mode string) ([]byte, error) {
	name := strings.ReplaceAll(command, " ", "/")
	if mode != "" {
		name += "--" + mode
	}
	data, err := commands.ReadFile("cmd/" + name + ".schema.json")
	if err != nil {
		return nil, errz.Wrap(err, "read embedded JSON Schema")
	}
	return data, nil
}
