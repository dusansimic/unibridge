// SPDX-License-Identifier: BSD-2-Clause

package serve

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/dusansimic/unibridge/internal/driver"
)

// Options configures Run.
type Options struct {
	// Listen is "unix:///path.sock" or "host:port".
	Listen string
	// Token is the bearer token. It is required for TCP listeners.
	Token string
	// TLSCert and TLSKey are PEM file paths. When set, the TCP listener uses TLS.
	TLSCert, TLSKey string
	Target          driver.Target
	Logger          *slog.Logger
}

const unixPrefix = "unix://"

// Run serves o.Target until ctx ends, then shuts down gracefully.
// Plain TCP and unix sockets speak HTTP/1.1 and h2c; TLS speaks HTTP/1.1 and h2.
func Run(ctx context.Context, o Options) error {
	if o.Target == nil {
		return errors.New("serve: no target")
	}
	log := o.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if (o.TLSCert == "") != (o.TLSKey == "") {
		return errors.New("serve: TLS needs both a certificate and a key")
	}
	isUnix := strings.HasPrefix(o.Listen, unixPrefix)
	if !isUnix && o.Token == "" {
		return errors.New("serve: a TCP listener needs a token")
	}
	if isUnix && o.TLSCert != "" {
		return errors.New("serve: TLS is not used on a unix socket")
	}

	if !isUnix && o.TLSCert == "" {
		log.Warn("TCP without TLS: the token and the Wi-Fi keys go over the network in clear text")
	}

	ln, cleanup, err := listen(o.Listen, isUnix)
	if err != nil {
		return err
	}
	defer cleanup()

	var protos http.Protocols
	protos.SetHTTP1(true)
	if o.TLSCert == "" {
		protos.SetUnencryptedHTTP2(true)
	} else {
		protos.SetHTTP2(true)
	}
	srv := &http.Server{
		Handler:           NewHandler(o.Target, o.Token),
		Protocols:         &protos,
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Info("driver server listening", "listen", o.Listen, "tls", o.TLSCert != "", "auth", o.Token != "")

	errc := make(chan error, 1)
	go func() {
		if o.TLSCert != "" {
			errc <- srv.ServeTLS(ln, o.TLSCert, o.TLSKey)
		} else {
			errc <- srv.Serve(ln)
		}
	}()
	select {
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		_ = srv.Close()
	}
	if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Warn("driver server stopped with an error", "error", err)
	}
	return nil
}

func listen(addr string, isUnix bool) (net.Listener, func(), error) {
	if !isUnix {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return nil, nil, fmt.Errorf("serve: listen %s: %w", addr, err)
		}
		return ln, func() {}, nil
	}
	path := strings.TrimPrefix(addr, unixPrefix)
	if path == "" {
		return nil, nil, errors.New("serve: empty unix socket path")
	}
	// Remove a stale socket only. Never remove a regular file or a live socket.
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, nil, fmt.Errorf("serve: %s exists and is not a socket", path)
		}
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			_ = c.Close()
			return nil, nil, fmt.Errorf("serve: %s is in use by another process", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, nil, fmt.Errorf("serve: remove stale socket: %w", err)
		}
	}
	// The socket mode is 0600 after the bind. Use a token too if the parent directory is open.
	ln, err := listenUnix(path)
	if err != nil {
		return nil, nil, err
	}
	return ln, func() { _ = os.Remove(path) }, nil
}
