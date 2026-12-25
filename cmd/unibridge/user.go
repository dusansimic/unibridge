// SPDX-License-Identifier: BSD-2-Clause

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/dusansimic/unibridge/internal/admin/auth"
	"github.com/dusansimic/unibridge/internal/store"
)

const minPasswordLen = 8

func cmdUserCreate(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	fs := newFlagSet("user create")
	path := fs.String("config", "", "path to the config file")
	username := fs.String("username", "", "user name")
	admin := fs.Bool("admin", false, "create an admin user")
	cfg, err := loadConfig(fs, path, args)
	if err != nil {
		return err
	}
	if strings.TrimSpace(*username) == "" {
		return errors.New("--username is required")
	}
	password, err := readPassword(stdin)
	if err != nil {
		return err
	}
	if len(password) < minPasswordLen {
		return fmt.Errorf("password must have at least %d characters", minPasswordLen)
	}
	hash, err := auth.Hash(password)
	if err != nil {
		return err
	}
	st, err := store.OpenSQLite(ctx, cfg.Database.Path)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() { _ = st.Close() }()
	u, err := st.CreateUser(ctx, *username, hash, *admin)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return fmt.Errorf("user %q already exists", *username)
		}
		return err
	}
	_, _ = fmt.Fprintf(stdout, "created user %q (id %d, admin %v)\n", u.Username, u.ID, u.IsAdmin)
	return nil
}

// readPassword prompts on a terminal (no echo, with confirmation) or reads one line from a pipe.
func readPassword(stdin io.Reader) (string, error) {
	if f, ok := stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) { //nolint:gosec // fd fits int
		fmt.Fprint(os.Stderr, "Password: ")
		p1, err := term.ReadPassword(int(f.Fd())) //nolint:gosec // fd fits int
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", fmt.Errorf("cannot read the password from the input: %w", err)
		}
		fmt.Fprint(os.Stderr, "Repeat password: ")
		p2, err := term.ReadPassword(int(f.Fd())) //nolint:gosec // fd fits int
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", fmt.Errorf("cannot read the password from the input: %w", err)
		}
		if string(p1) != string(p2) {
			return "", errors.New("passwords do not match")
		}
		return string(p1), nil
	}
	line, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("cannot read the password from the input: %w", err)
	}
	return strings.TrimRight(line, "\r\n"), nil
}
