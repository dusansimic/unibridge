// SPDX-License-Identifier: BSD-2-Clause

package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"
	"time"

	"github.com/dusansimic/unibridge/internal/devctl"
)

// cmdDevFakeController runs the fake UniFi controller for development and demos.
func cmdDevFakeController(ctx context.Context, args []string) error {
	fs := newFlagSet("dev fake-controller")
	listen := fs.String("listen", "127.0.0.1:8080", "address to listen on (the inform endpoint is /inform)")
	scenario := fs.String("scenario", "demo", "built-in scenario ("+strings.Join(devctl.Scenarios(), ", ")+") or the path of a system_cfg file")
	interval := fs.Duration("interval", 10*time.Second, "inform interval announced to devices")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	o := devctl.Options{Scenario: *scenario, Interval: *interval, Logger: slog.Default()}
	if _, err := os.Stat(*scenario); err == nil {
		b, err := os.ReadFile(*scenario) //nolint:gosec // path comes from the CLI
		if err != nil {
			return fmt.Errorf("read scenario file: %w", err)
		}
		o.Scenario, o.SystemCfg = "", string(b)
	}
	srv, err := devctl.New(o)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", *listen, err)
	}
	slog.Info("fake controller listening (development only)", "addr", ln.Addr().String(), "scenario", *scenario, "state", "http://"+ln.Addr().String()+"/devctl/state")
	return srv.Serve(ctx, ln)
}
