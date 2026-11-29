// Package webui embeds the built Vue app (web/, built by `make web-build` into
// dist/). Before the first build dist/ holds only .gitkeep, and the server
// answers 503 for the shell.
package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// FS returns the built tree rooted at dist.
func FS() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		// fs.Sub fails only on an invalid path, and "dist" is valid.
		panic(err)
	}
	return sub
}
