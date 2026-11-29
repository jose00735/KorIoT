// Package plugins embeds the built-in device plugins so every hub build
// (PC, Raspberry Pi, Android) ships with them.
package plugins

import "embed"

// FS holds <id>/plugin.json for every built-in plugin.
//
//go:embed */plugin.json
var FS embed.FS
