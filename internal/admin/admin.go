// SPDX-License-Identifier: BSD-2-Clause

// Package admin implements the unibridge admin API (ConnectRPC) and serves the SPA.
package admin

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"connectrpc.com/connect"

	"github.com/dusansimic/unibridge/internal/admin/webdist"
	"github.com/dusansimic/unibridge/internal/core"
	"github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1/adminv1connect"
	"github.com/dusansimic/unibridge/internal/store"
)

// Default session lifetimes.
const (
	DefaultSessionTTL = 7 * 24 * time.Hour
	DefaultIdleTTL    = 24 * time.Hour
)

// Options configures the admin server.
type Options struct {
	Store   store.Store
	Runtime core.Runtime
	// Config changes the targets. Nil: ConfigService answers unimplemented.
	Config ConfigManager
	// Controller owns the connection to the controller API. Nil: ControllerService answers unimplemented.
	Controller ControllerManager
	// Seeds copies the port config of devices into the controller. Nil: SeedService answers unimplemented.
	Seeds SeedManager
	// SessionTTL is the absolute session lifetime. Default 7 days.
	SessionTTL time.Duration
	// IdleTTL is the maximum time between two requests of a session. Default 24 hours.
	IdleTTL       time.Duration
	SecureCookies bool
	Logger        *slog.Logger
	Version       string

	// WebFS overrides the embedded SPA files (tests). Nil means webdist.FS().
	WebFS fs.FS
	// Now overrides the clock (tests).
	Now func() time.Time
}

// Server is the admin HTTP API.
type Server struct {
	store      store.Store
	runtime    core.Runtime
	config     ConfigManager
	controller ControllerManager
	seeds      SeedManager
	log        *slog.Logger
	version    string
	secure     bool
	now        func() time.Time
	sessions   *sessionManager
	throttle   *throttle
	web        fs.FS
}

// New builds an admin server.
func New(opts Options) (*Server, error) {
	if opts.Store == nil {
		return nil, errors.New("admin: store is required")
	}
	if opts.Runtime == nil {
		return nil, errors.New("admin: runtime is required")
	}
	if opts.SessionTTL <= 0 {
		opts.SessionTTL = DefaultSessionTTL
	}
	if opts.IdleTTL <= 0 {
		opts.IdleTTL = DefaultIdleTTL
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.WebFS == nil {
		opts.WebFS = webdist.FS()
	}
	s := &Server{
		store:      opts.Store,
		runtime:    opts.Runtime,
		config:     opts.Config,
		controller: opts.Controller,
		seeds:      opts.Seeds,
		log:        opts.Logger,
		version:    opts.Version,
		secure:     opts.SecureCookies,
		now:        opts.Now,
		web:        opts.WebFS,
		throttle:   newThrottle(opts.Now),
	}
	s.sessions = &sessionManager{
		store: opts.Store, now: opts.Now, ttl: opts.SessionTTL, idle: opts.IdleTTL,
	}
	return s, nil
}

// Handler returns the HTTP handler: RPC services, /healthz and the SPA.
//
// To serve HTTP/2 without TLS (h2c), set Protocols.SetUnencryptedHTTP2(true) on the http.Server.
// Server streaming also works over HTTP/1.1.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	icpt := connect.WithInterceptors(s.authInterceptor())

	mux.Handle(adminv1connect.NewAuthServiceHandler(&authService{s: s}, icpt))
	mux.Handle(adminv1connect.NewUserServiceHandler(&userService{s: s}, icpt))
	mux.Handle(adminv1connect.NewUnitServiceHandler(&unitService{s: s}, icpt))
	mux.Handle(adminv1connect.NewPlanServiceHandler(&planService{s: s}, icpt))
	mux.Handle(adminv1connect.NewEventServiceHandler(&eventService{s: s}, icpt))
	mux.Handle(adminv1connect.NewConfigServiceHandler(&configService{s: s}, icpt))
	mux.Handle(adminv1connect.NewControllerServiceHandler(&controllerService{s: s}, icpt))
	mux.Handle(adminv1connect.NewSeedServiceHandler(&seedService{s: s}, icpt))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = fmt.Fprintf(w, "ok %s\n", s.version)
	})
	mux.Handle("/", s.spaHandler())

	return securityHeaders(s.csrfGuard(mux))
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; "+
			"frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}
