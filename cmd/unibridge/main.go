// SPDX-License-Identifier: BSD-2-Clause

// Command unibridge presents non-Ubiquiti devices to a UniFi controller.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"syscall"
)

// Set with -ldflags "-X main.version=... -X main.commit=...".
var (
	version = "dev"
	commit  = "none"
)

const usage = `unibridge - UniFi bridge for non-Ubiquiti devices

Usage:
  unibridge run --config FILE
  unibridge config check --config FILE
  unibridge user create --config FILE --username NAME [--admin]
  unibridge db backup --config FILE --out FILE
  unibridge db migrate --config FILE
  unibridge driver list
  unibridge driver serve --driver NAME --listen unix:///PATH.sock|HOST:PORT [--address A] [--username-env V] [--password-env V]
                         [--option K=V]... [--protected 1,2] [--token-env V] [--tls-cert F --tls-key F]
  unibridge dev fake-controller [--listen ADDR] [--scenario demo|none|FILE] [--interval DURATION]
  unibridge version
`

var errUsage = errors.New("usage")

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := dispatch(ctx, os.Args[1:], os.Stdin, os.Stdout)
	if err == nil {
		return
	}
	if errors.Is(err, errUsage) {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	slog.Error("unibridge failed", "error", err)
	os.Exit(1)
}

func dispatch(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	rest := args[1:]
	switch args[0] {
	case "run":
		return cmdRun(ctx, rest)
	case "config":
		return sub(rest, map[string]func([]string) error{"check": func(a []string) error { return cmdConfigCheck(a, stdout) }})
	case "user":
		return sub(rest, map[string]func([]string) error{"create": func(a []string) error { return cmdUserCreate(ctx, a, stdin, stdout) }})
	case "db":
		return sub(rest, map[string]func([]string) error{
			"backup":  func(a []string) error { return cmdDBBackup(ctx, a, stdout) },
			"migrate": func(a []string) error { return cmdDBMigrate(ctx, a, stdout) },
		})
	case "driver":
		return sub(rest, map[string]func([]string) error{
			"list":  func([]string) error { return cmdDriverList(stdout) },
			"serve": func(a []string) error { return cmdDriverServe(ctx, a) },
		})
	case "dev":
		return sub(rest, map[string]func([]string) error{
			"fake-controller": func(a []string) error { return cmdDevFakeController(ctx, a) },
		})
	case "version", "--version":
		_, _ = fmt.Fprintf(stdout, "unibridge %s (commit %s, %s/%s, %s)\n", version, commit, runtime.GOOS, runtime.GOARCH, runtime.Version())
		return nil
	case "help", "-h", "--help":
		_, _ = fmt.Fprint(stdout, usage)
		return nil
	default:
		return errUsage
	}
}

func sub(args []string, cmds map[string]func([]string) error) error {
	if len(args) == 0 {
		return errUsage
	}
	f, ok := cmds[args[0]]
	if !ok {
		return errUsage
	}
	return f(args[1:])
}

// newFlagSet returns a flag set that reports errors to the caller.
func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	return fs
}
