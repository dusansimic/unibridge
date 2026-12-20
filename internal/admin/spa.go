// SPDX-License-Identifier: BSD-2-Clause

package admin

import (
	"bytes"
	"errors"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"
)

const noWebPage = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>unibridge</title></head>
<body><h1>unibridge</h1>
<p>The web UI was not built into this binary. The API is available. Run the web build and rebuild the binary.</p>
</body></html>
`

func (s *Server) spaHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		p := path.Clean("/" + r.URL.Path)
		if strings.HasPrefix(p, "/unibridge.") {
			http.NotFound(w, r)
			return
		}
		index, err := fs.ReadFile(s.web, "index.html")
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(http.StatusServiceUnavailable)
				if r.Method == http.MethodGet {
					_, _ = w.Write([]byte(noWebPage))
				}
				return
			}
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		name := strings.TrimPrefix(p, "/")
		if name != "" && name != "index.html" {
			if data, err := fs.ReadFile(s.web, name); err == nil {
				if strings.HasPrefix(name, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				} else {
					w.Header().Set("Cache-Control", "no-cache")
				}
				serveBytes(w, r, name, data)
				return
			}
			if strings.HasPrefix(name, "assets/") || path.Ext(name) != "" {
				http.NotFound(w, r)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-cache")
		serveBytes(w, r, "index.html", index)
	})
}

func serveBytes(w http.ResponseWriter, r *http.Request, name string, data []byte) {
	if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}
