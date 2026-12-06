// Package ui is the hub's built frontend: web/ is built into dist (make web) and embedded in the
// binary; internal/hub/uiapi serves it.
package ui

import (
	"embed"
	"io/fs"
)

//go:embed dist
var dist embed.FS

// Dist — the files of the web/ build: index.html and assets/.
func Dist() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // the embedded directory always exists: the compiler checks it
	}
	return sub
}
