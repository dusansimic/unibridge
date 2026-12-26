// SPDX-License-Identifier: BSD-2-Clause

// Command unibridge-agent serves the driver of a small device, an OpenWrt access point or a Linux switch, to a
// unibridge on another host. It is `unibridge driver serve` without the rest of unibridge, so it is small.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	_ "github.com/dusansimic/unibridge/internal/driver/linuxbridge"
	_ "github.com/dusansimic/unibridge/internal/driver/openwrt"
	"github.com/dusansimic/unibridge/internal/driver/serve/servecmd"
	"github.com/dusansimic/unibridge/internal/logging"
)

// Set with -ldflags "-X main.version=... -X main.commit=...".
var (
	version = "dev"
	commit  = "none"
)

const usage = `unibridge-agent - serve a driver of this device to unibridge

Usage:
  unibridge-agent driver list
  unibridge-agent driver serve --driver NAME --listen unix:///PATH.sock|HOST:PORT [--address A] [--username-env V] [--password-env V]
                               [--option K=V]... [--protected 1,2] [--token-env V | --token-file F] [--tls-cert F --tls-key F]
                               [--log-format json|text] [--log-level debug|info|warn|error]
  unibridge-agent version
`

var errUsage = errors.New("unknown or missing command, see `unibridge-agent help`")

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logs := logging.New(os.Stderr)
	slog.SetDefault(slog.New(logs.Handler()))
	log.SetFlags(0)
	log.SetOutput(logs.StdWriter())
	logs.AddEnv(os.Environ())
	if err := dispatch(ctx, logs, os.Args[1:], os.Stdout); err != nil {
		slog.Error("unibridge-agent failed", "error", err)
		os.Exit(1)
	}
}

func dispatch(ctx context.Context, logs *logging.Log, args []string, stdout io.Writer) error {
	switch {
	case len(args) == 1 && (args[0] == "version" || args[0] == "--version"):
		_, _ = fmt.Fprintf(stdout, "unibridge-agent %s (commit %s, %s/%s, %s)\n", version, commit, runtime.GOOS, runtime.GOARCH, runtime.Version())
		return nil
	case len(args) == 1 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help"):
		_, _ = fmt.Fprint(stdout, usage)
		return nil
	case len(args) == 2 && args[0] == "driver" && args[1] == "list":
		return servecmd.List(stdout)
	case len(args) >= 2 && args[0] == "driver" && args[1] == "serve":
		return serve(ctx, logs, args[2:], stdout)
	}
	return errUsage
}

func serve(ctx context.Context, logs *logging.Log, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("driver serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // the caller logs the error
	format := fs.String("log-format", os.Getenv("UNIBRIDGE_LOG_FORMAT"), "log format: json or text")
	level := fs.String("log-level", os.Getenv("UNIBRIDGE_LOG_LEVEL"), "log level: debug, info, warn or error")
	run := servecmd.Serve(fs, logs.AddSecrets)
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		fs.SetOutput(stdout)
		fs.Usage()
		return nil
	} else if err != nil {
		return err
	}
	if *format != "" {
		f, err := logging.ParseFormat(*format)
		if err != nil {
			return fmt.Errorf("--log-format: %w", err)
		}
		logs.SetFormat(f)
	}
	if *level != "" {
		l, err := logging.ParseLevel(*level)
		if err != nil {
			return fmt.Errorf("--log-level: %w", err)
		}
		logs.SetLevel(l)
	}
	return run(ctx)
}
