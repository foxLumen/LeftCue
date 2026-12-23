// Package web includes the browser application in the LeftCue binary.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var bundle embed.FS

func Assets() (fs.FS, error) {
	if _, err := bundle.Open("dist/static/index.html"); err != nil {
		return nil, err
	}
	return fs.Sub(bundle, "dist/static")
}
