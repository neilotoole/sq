// Package themes embeds sq's built-in color themes: each <name>.yml file in
// this directory is a theme. To add a built-in theme, add a file. Parsing and
// resolution live in package cli/output/theme.
package themes

import "embed"

// FS holds the built-in theme files.
//
//go:embed *.yml
var FS embed.FS
