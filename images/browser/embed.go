// Package browser embeds the companion's DOM inspection code for the desktop shell.
package browser

import "embed"

//go:embed inspect.mjs
var Inspection embed.FS
