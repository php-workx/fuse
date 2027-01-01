// Package webui provides the embedded local console assets.
package webui

import (
	"embed"
	"io/fs"
)

// Built by the pinned frontend toolchain and committed so a Go-only
// source installation can embed the same bundle as packaged releases.
//
//go:embed dist/*
var bundle embed.FS

// Assets returns only the static content bundled into the application.
func Assets() fs.FS {
	// The literal is a valid fs path and go:embed requires a matching directory.
	assets, _ := fs.Sub(bundle, "dist")
	return assets
}
