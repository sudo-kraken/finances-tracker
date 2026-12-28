// Package webui embeds the React build output (web/dist copied to
// server/webui/dist by the Dockerfile). A tiny placeholder index.html is
// checked in so the server builds and tests without the frontend.
package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// Assets returns the dist tree rooted at "dist" (served under /assets/ and
// for the SPA shell).
func Assets() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic("webui: embedded dist missing: " + err.Error())
	}
	return sub
}

// IndexHTML returns the SPA shell bytes.
func IndexHTML() []byte {
	data, err := fs.ReadFile(dist, "dist/index.html")
	if err != nil {
		panic("webui: embedded index.html missing: " + err.Error())
	}
	return data
}
