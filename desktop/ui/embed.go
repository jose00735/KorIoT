// Package ui embeds the KorIoT interface (Mavericks skin) so every shell
// serves the same files: the Windows app, the Android app and the Pi.
package ui

import "embed"

//go:embed *.html *.css *.js
var FS embed.FS
