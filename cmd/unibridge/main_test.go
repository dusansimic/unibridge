// SPDX-License-Identifier: BSD-2-Clause

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dusansimic/unibridge/internal/store"
)

func writeConfig(t *testing.T) (cfgPath, dbPath string) {
	t.Helper()
	dir := t.TempDir()
	dbPath = filepath.Join(dir, "ub.db")
	cfg := "controller:\n  inform_url: http://127.0.0.1:8080/inform\ndatabase:\n  path: " + dbPath +
		"\ntargets:\n  - name: lab\n    driver: sim\n    units:\n      - model: US8\n"
	cfgPath = filepath.Join(dir, "unibridge.yaml")
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfgPath, dbPath
}

func run(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := dispatch(context.Background(), args, strings.NewReader(stdin), &out)
	return out.String(), err
}

func TestVersionAndUsage(t *testing.T) {
	out, err := run(t, "", "version")
	if err != nil || !strings.Contains(out, "unibridge dev") {
		t.Fatalf("version: %q %v", out, err)
	}
	if _, err := run(t, ""); !errors.Is(err, errUsage) {
		t.Fatalf("no args: want usage, got %v", err)
	}
	if _, err := run(t, "", "bogus"); !errors.Is(err, errUsage) {
		t.Fatalf("unknown: want usage, got %v", err)
	}
}

func TestConfigCheck(t *testing.T) {
	cfg, _ := writeConfig(t)
	out, err := run(t, "", "config", "check", "--config", cfg)
	if err != nil || !strings.Contains(out, "1 targets") {
		t.Fatalf("config check: %q %v", out, err)
	}
	if _, err := run(t, "", "config", "check"); err == nil {
		t.Fatal("missing --config must fail")
	}
}

func TestUserCreateAndBackup(t *testing.T) {
	cfg, db := writeConfig(t)
	if _, err := run(t, "short\n", "user", "create", "--config", cfg, "--username", "alice", "--admin"); err == nil {
		t.Fatal("short password must fail")
	}
	// The web UI does not send a login outside these limits, so the command must not create such a user.
	if _, err := run(t, strings.Repeat("x", 257)+"\n", "user", "create", "--config", cfg, "--username", "alice"); err == nil {
		t.Fatal("password over 256 bytes must fail")
	}
	if _, err := run(t, "longenough-pw\n", "user", "create", "--config", cfg, "--username", "two words"); err == nil {
		t.Fatal("username with a space must fail")
	}
	out, err := run(t, "longenough-pw\n", "user", "create", "--config", cfg, "--username", " alice ", "--admin")
	if err != nil || !strings.Contains(out, "alice") {
		t.Fatalf("user create: %q %v", out, err)
	}
	if _, err := run(t, "longenough-pw\n", "user", "create", "--config", cfg, "--username", "alice"); err == nil {
		t.Fatal("duplicate user must fail")
	}
	st, err := store.OpenSQLite(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	u, err := st.GetUserByUsername(context.Background(), "alice")
	_ = st.Close()
	if err != nil || !u.IsAdmin || !strings.HasPrefix(u.PasswordHash, "$argon2id$") {
		t.Fatalf("stored user: %+v %v", u, err)
	}
	dest := filepath.Join(t.TempDir(), "b.db")
	if _, err := run(t, "", "db", "backup", "--config", cfg, "--out", dest); err != nil {
		t.Fatalf("backup: %v", err)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Fatal(err)
	}
}
