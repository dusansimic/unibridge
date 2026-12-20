// SPDX-License-Identifier: BSD-2-Clause

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/dusansimic/unibridge/internal/admin"
	"github.com/dusansimic/unibridge/internal/config"
	"github.com/dusansimic/unibridge/internal/core"
	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/store"
)

func loadConfig(fs *flag.FlagSet, configPath *string, args []string) (*config.Config, error) {
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if *configPath == "" {
		return nil, errors.New("--config is required")
	}
	return config.Load(*configPath)
}

func cmdRun(ctx context.Context, args []string) error {
	fs := newFlagSet("run")
	path := fs.String("config", "", "path to the config file")
	cfg, err := loadConfig(fs, path, args)
	if err != nil {
		return err
	}

	st, err := store.OpenSQLite(ctx, cfg.Database.Path)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() { _ = st.Close() }()

	slog.Info("unibridge starting", "version", version, "commit", commit, "targets", len(cfg.Targets))

	eng, err := core.New(ctx, cfg, st, slog.Default())
	if err != nil {
		return fmt.Errorf("start runtime: %w", err)
	}
	engDone := make(chan error, 1)
	go func() { engDone <- eng.Run(ctx) }()
	defer func() { _ = eng.Close() }()

	adm, err := admin.New(admin.Options{
		Store:         st,
		Runtime:       eng,
		SessionTTL:    cfg.Admin.SessionTTL,
		IdleTTL:       cfg.Admin.IdleTTL,
		SecureCookies: secureCookies(),
		Logger:        slog.Default(),
		Version:       version,
	})
	if err != nil {
		return fmt.Errorf("admin server: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "ok\n")
	})
	mux.Handle("/", adm.Handler())
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	srv.Protocols = new(http.Protocols)
	srv.Protocols.SetHTTP1(true)
	srv.Protocols.SetUnencryptedHTTP2(true)
	ln, err := net.Listen("tcp", cfg.Admin.Listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.Admin.Listen, err)
	}
	slog.Info("admin server listening", "addr", ln.Addr().String())

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()

	select {
	case err := <-errc:
		return fmt.Errorf("admin server: %w", err)
	case <-ctx.Done():
	}
	slog.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	if err := eng.Close(); err != nil {
		return fmt.Errorf("stop runtime: %w", err)
	}
	return <-engDone
}

// secureCookies reports whether the admin session cookie gets the Secure flag. Set
// UNIBRIDGE_SECURE_COOKIES=true when a TLS proxy serves the admin UI.
func secureCookies() bool {
	v, _ := strconv.ParseBool(os.Getenv("UNIBRIDGE_SECURE_COOKIES"))
	return v
}

func cmdConfigCheck(args []string, stdout io.Writer) error {
	fs := newFlagSet("config check")
	path := fs.String("config", "", "path to the config file")
	cfg, err := loadConfig(fs, path, args)
	if err != nil {
		return err
	}
	units := 0
	for _, t := range cfg.Targets {
		units += len(t.Units)
	}
	_, _ = fmt.Fprintf(stdout, "config ok: %d targets, %d units, inform_url %s, admin %s\n",
		len(cfg.Targets), units, cfg.Controller.InformURL, cfg.Admin.Listen)
	return nil
}

func cmdDriverList(stdout io.Writer) error {
	list := driver.List()
	if len(list) == 0 {
		_, _ = fmt.Fprintln(stdout, "no drivers registered")
		return nil
	}
	for _, d := range list {
		_, _ = fmt.Fprintf(stdout, "%-16s %s\n", d.Name, d.Description)
	}
	return nil
}
