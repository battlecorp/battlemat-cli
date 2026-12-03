// Package docs holds what the binary carries to explain itself: the guide
// for agents and the schemas of what the CLI reads and writes.
package docs

import _ "embed"

// Skill is the guide to using the CLI, written for an agent.
//
//go:embed skill.md
var Skill string

// MatState is the JSON Schema of a mat's state.
//
//go:embed mat-state.schema.json
var MatState string

// GameDocument is the JSON Schema of the document "game import" reads and
// "game export" writes, as the server takes it.
//
//go:embed game-document.schema.json
var GameDocument string
