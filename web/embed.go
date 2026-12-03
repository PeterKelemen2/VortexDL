// Package web embeds the built frontend.
//
// `make web` builds frontend/ and copies its output into web/dist before the
// Go build. Only web/dist/.gitkeep is tracked in git. Without a frontend
// build, the server still runs and answers page requests with a short
// "frontend not built" message.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var embedded embed.FS

// Dist returns the built frontend files, rooted at dist/.
func Dist() fs.FS {
	sub, err := fs.Sub(embedded, "dist")
	if err != nil {
		panic(err) // "dist" is a constant path that the embed directive guarantees
	}
	return sub
}
