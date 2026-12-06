// Package web holds the production SPA. The frontend builds directly into dist.
package web

import (
	"embed"
	"io/fs"
)

// The tracked sibling marker keeps an unbuilt checkout compilable. Vite may
// replace dist entirely without deleting tracked files; a rebuild embeds its output.
//
//go:embed all:dist*
var embedded embed.FS

func Assets() fs.FS {
	assets, err := fs.Sub(embedded, "dist")
	if err != nil {
		panic(err)
	}
	return assets
}
