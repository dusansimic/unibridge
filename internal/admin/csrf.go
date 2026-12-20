// SPDX-License-Identifier: BSD-2-Clause

package admin

import (
	"net/http"
	"net/url"
	"strings"
)

// csrfGuard rejects cross-origin requests and non-RPC POSTs. The session cookie is
// SameSite=Strict; this is a second layer.
func (s *Server) csrfGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || !strings.EqualFold(u.Host, r.Host) {
				http.Error(w, "cross-origin request rejected", http.StatusForbidden)
				return
			}
		}
		if r.Method == http.MethodPost && !rpcContentType(r) {
			http.Error(w, "unsupported content type", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func rpcContentType(r *http.Request) bool {
	if r.Header.Get("Connect-Protocol-Version") != "" {
		return true
	}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	for _, p := range []string{"application/proto", "application/json", "application/connect+"} {
		if strings.HasPrefix(ct, p) {
			return true
		}
	}
	return false
}
