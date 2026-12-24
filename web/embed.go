// Package web holds the built dashboard.
package web

import "embed"

// Files has the output of "npm run build" in dist. Without a build there is only
// .gitkeep, which lets this compile in a fresh checkout.
//
//go:embed all:dist
var Files embed.FS
