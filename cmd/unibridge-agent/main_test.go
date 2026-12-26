// SPDX-License-Identifier: BSD-2-Clause

package main

import (
	"bytes"
	"io"
	"os/exec"
	"strings"
	"testing"

	"github.com/dusansimic/unibridge/internal/logging"
)

func TestCommands(t *testing.T) {
	logs := logging.New(io.Discard)
	output := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := dispatch(t.Context(), logs, args, &out)
		return out.String(), err
	}
	list, err := output("driver", "list")
	if err != nil || len(strings.Split(strings.TrimSpace(list), "\n")) != 2 ||
		!strings.Contains(list, "openwrt") || !strings.Contains(list, "linux-bridge") {
		t.Fatalf("driver list: %v\n%s", err, list)
	}
	if out, err := output("version"); err != nil || !strings.HasPrefix(out, "unibridge-agent ") {
		t.Fatalf("version: %v %q", err, out)
	}
	for _, args := range [][]string{
		{},
		{"run"},
		{"driver", "serve"},
		{"driver", "serve", "--driver", "sim", "--listen", "unix:///x"},
		{"driver", "serve", "--driver", "openwrt", "--listen", "127.0.0.1:0"}, // TCP without a token
	} {
		if _, err := output(args...); err == nil {
			t.Errorf("%q: want an error", args)
		}
	}
}

// The agent must stay small: no database, web UI or inform session.
func TestDependencies(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", ".").Output()
	if err != nil {
		t.Skipf("no go command: %v", err)
	}
	for _, bad := range []string{"modernc.org/", "/internal/store", "/internal/admin", "/internal/core", "/internal/frontend"} {
		if strings.Contains(string(out), bad) {
			t.Errorf("unibridge-agent depends on %s", bad)
		}
	}
}
