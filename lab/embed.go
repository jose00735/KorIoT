// Package lab embeds the lab's Python tools and the compiled Frida agent so the
// KorIoT desktop app can extract and run them without a repository checkout.
package lab

import "embed"

// Files holds the runnable lab scripts, keyed by their path inside lab/.
//
//go:embed requirements.txt labctl.py tools/*.py mitm/*.py ble/*.py frida/run_frida.py frida/_agent.js
var Files embed.FS
