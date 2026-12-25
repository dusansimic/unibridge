// SPDX-License-Identifier: BSD-2-Clause

// Package webdist embeds the production build of the admin SPA.
// The `web:embed` mise task copies web/dist into dist/. Without a web build,
// dist/ holds only a .gitkeep file and the embedded FS has no index.html.
package webdist

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var embedded embed.FS

// FS returns the SPA files with dist/ as root.
func FS() fs.FS {
	sub, err := fs.Sub(embedded, "dist")
	if err != nil {
		panic(err) // dist is always embedded
	}
	return sub
}
