// Package plugins embeds the agent skill distributed with sq.
package plugins

import (
	"embed"
	"io/fs"
)

//go:embed sq/skills/sq
var files embed.FS

// Skill returns the end-user skill, rooted at the directory containing SKILL.md.
func Skill() fs.FS {
	skill, err := fs.Sub(files, "sq/skills/sq")
	if err != nil {
		panic(err) // The path is a valid constant checked by go:embed.
	}
	return skill
}
