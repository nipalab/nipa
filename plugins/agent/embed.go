// Package agent embeds the Nipa agent skill, so the client binary installs the
// same files the Claude Code plugin in this folder ships.
package agent

import (
	"embed"
	"io/fs"
)

//go:embed skills/nipa
var files embed.FS

// Skill returns the skill folder: SKILL.md and its references.
func Skill() fs.FS {
	sub, err := fs.Sub(files, "skills/nipa")
	if err != nil {
		panic(err) // the path is a constant that the embed directive checks
	}
	return sub
}
