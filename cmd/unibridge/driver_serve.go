// SPDX-License-Identifier: BSD-2-Clause

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"

	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/serve"
)

// optionFlag collects repeated --option key=value flags.
type optionFlag map[string]string

func (o optionFlag) String() string { return fmt.Sprint(map[string]string(o)) }

func (o optionFlag) Set(v string) error {
	k, val, ok := strings.Cut(v, "=")
	if !ok || strings.TrimSpace(k) == "" {
		return fmt.Errorf("option %q must be key=value", v)
	}
	o[strings.TrimSpace(k)] = val
	return nil
}

// parsePorts parses "1,2,3" into device port numbers.
func parsePorts(s string) ([]int32, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	var out []int32
	for _, f := range strings.Split(s, ",") {
		n, err := strconv.ParseInt(strings.TrimSpace(f), 10, 32)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("--protected: invalid port %q", f)
		}
		out = append(out, int32(n))
	}
	return out, nil
}

func envValue(flagName, name string) (string, error) {
	if name == "" {
		return "", nil
	}
	v, ok := os.LookupEnv(name)
	if !ok {
		return "", fmt.Errorf("--%s: environment variable %s is not set", flagName, name)
	}
	return v, nil
}

// cmdDriverServe serves one local driver target to a remote unibridge over ConnectRPC.
func cmdDriverServe(ctx context.Context, args []string) error {
	fs := newFlagSet("driver serve")
	name := fs.String("driver", "", "driver to serve (see `unibridge driver list`)")
	listen := fs.String("listen", "", "unix:///path/to.sock or host:port")
	address := fs.String("address", "", "device address for the driver")
	userEnv := fs.String("username-env", "", "environment variable with the device user name")
	passEnv := fs.String("password-env", "", "environment variable with the device password")
	protected := fs.String("protected", "", "comma separated device ports that must never change")
	tokenEnv := fs.String("token-env", "", "environment variable with the bearer token (required for TCP)")
	tlsCert := fs.String("tls-cert", "", "TLS certificate file (PEM)")
	tlsKey := fs.String("tls-key", "", "TLS key file (PEM)")
	opts := optionFlag{}
	fs.Var(opts, "option", "driver option key=value (repeatable)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *name == "" || *listen == "" {
		return errors.New("--driver and --listen are required")
	}
	isUnix := strings.HasPrefix(*listen, "unix://")
	token, err := envValue("token-env", *tokenEnv)
	if err != nil {
		return err
	}
	if !isUnix && token == "" {
		return errors.New("a TCP listener needs --token-env with a non-empty token")
	}
	user, err := envValue("username-env", *userEnv)
	if err != nil {
		return err
	}
	pass, err := envValue("password-env", *passEnv)
	if err != nil {
		return err
	}
	ports, err := parsePorts(*protected)
	if err != nil {
		return err
	}
	factory, err := driver.Lookup(*name)
	if err != nil {
		return err
	}
	tg, err := factory(ctx, driver.TargetConfig{
		Name: *name, Driver: *name, Address: *address, Username: user, Password: pass,
		Options: opts, ProtectedPorts: ports,
	})
	if err != nil {
		return fmt.Errorf("open driver %s: %w", *name, err)
	}
	defer func() { _ = tg.Close() }()
	return serve.Run(ctx, serve.Options{
		Listen: *listen, Token: token, TLSCert: *tlsCert, TLSKey: *tlsKey,
		Target: tg, Logger: slog.Default(),
	})
}
