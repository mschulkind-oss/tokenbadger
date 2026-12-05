package web

import (
	"embed"
	"io/fs"
)

//go:embed static/*.js static/*.css static/*.html static/vendor/*
var StaticFS embed.FS

// FS returns an fs.FS rooted at the static directory.
func FS() fs.FS {
	sub, err := fs.Sub(StaticFS, "static")
	if err != nil {
		return StaticFS
	}
	return sub
}
