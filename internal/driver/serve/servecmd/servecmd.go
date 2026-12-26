// SPDX-License-Identifier: BSD-2-Clause

// Package servecmd is the command "driver serve" and "driver list". The unibridge binary and the small
// unibridge-agent binary use it, so it must not depend on the database, the web UI or the inform session.
package servecmd

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	iofs "io/fs"
	"log/slog"
	"os"
	"strconv"
	"strings"

	"github.com/dusansimic/unibridge/internal/config"
	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/serve"
)

// optionFlag collects repeated --option key=value flags. A flag without a key gets the key "", because the flag package
// writes the full value into its error, and the value can be a token.
type optionFlag map[string]string

func (o optionFlag) String() string { return fmt.Sprint(map[string]string(o)) }

func (o optionFlag) Set(v string) error {
	k, val, ok := strings.Cut(v, "=")
	if !ok {
		k = ""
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
		return "", fmt.Errorf("%w (--%s)", config.EnvNotSet(name), flagName)
	}
	return v, nil
}

// fileToken reads the token from a file. Its error does not have the name: a user can give the token there by mistake.
func fileToken(name string) (string, error) {
	data, err := os.ReadFile(name) //nolint:gosec // the user names the file
	if pe := (*iofs.PathError)(nil); errors.As(err, &pe) {
		err = pe.Err
	}
	if err != nil {
		return "", fmt.Errorf("--token-file: %w", err)
	}
	return strings.TrimSpace(string(data)), nil
}

// Serve adds the flags of "driver serve" to fs. Parse fs, then call the returned function. It serves one local
// driver target to a remote unibridge over ConnectRPC. addSecrets gets each value that no log line may show.
func Serve(fs *flag.FlagSet, addSecrets func(...string)) func(context.Context) error {
	name := fs.String("driver", "", "driver to serve (see `driver list`)")
	listen := fs.String("listen", "", "unix:///path/to.sock or host:port")
	address := fs.String("address", "", "device address for the driver")
	userEnv := fs.String("username-env", "", "environment variable with the device user name")
	passEnv := fs.String("password-env", "", "environment variable with the device password")
	protected := fs.String("protected", "", "comma separated device ports that must never change")
	tokenEnv := fs.String("token-env", "", "environment variable with the bearer token (TCP needs a token)")
	tokenFile := fs.String("token-file", "", "file with the bearer token, in place of --token-env")
	tlsCert := fs.String("tls-cert", "", "TLS certificate file (PEM)")
	tlsKey := fs.String("tls-key", "", "TLS key file (PEM)")
	opts := optionFlag{}
	fs.Var(opts, "option", "driver option key=value (repeatable)")

	return func(ctx context.Context) error {
		if _, bad := opts[""]; bad {
			return errors.New("--option needs the form NAME=VALUE")
		}
		addSecrets(config.SecretOptions(opts)...)
		if err := config.CheckAddress(*address); err != nil {
			return fmt.Errorf("--address %w. Use --username-env and --password-env", err)
		}
		if *name == "" || *listen == "" {
			return errors.New("--driver and --listen are required")
		}
		isUnix := strings.HasPrefix(*listen, "unix://")
		token, err := envValue("token-env", *tokenEnv)
		if err != nil {
			return err
		}
		if *tokenFile != "" {
			if *tokenEnv != "" {
				return errors.New("give --token-env or --token-file, not the two")
			}
			if token, err = fileToken(*tokenFile); err != nil {
				return err
			}
		}
		if !isUnix && token == "" {
			return errors.New("a TCP listener needs --token-env with a non-empty token, or --token-file")
		}
		user, err := envValue("username-env", *userEnv)
		if err != nil {
			return err
		}
		pass, err := envValue("password-env", *passEnv)
		if err != nil {
			return err
		}
		addSecrets(token, pass)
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
			Target: tg, Logger: slog.Default().With("target", *name, "driver", *name),
		})
	}
}

// List writes the registered drivers.
func List(w io.Writer) error {
	list := driver.List()
	if len(list) == 0 {
		_, _ = fmt.Fprintln(w, "no drivers registered")
		return nil
	}
	for _, d := range list {
		_, _ = fmt.Fprintf(w, "%-16s %s\n", d.Name, d.Description)
	}
	return nil
}
