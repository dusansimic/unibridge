// SPDX-License-Identifier: BSD-2-Clause

package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/dusansimic/unibridge/internal/config"
	"github.com/dusansimic/unibridge/internal/core"
	"github.com/dusansimic/unibridge/internal/devctl"
	"github.com/dusansimic/unibridge/internal/store"
)

// runMainEnv makes the test binary run main() with its arguments, so a test can start
// unibridge as a child process without a separate build.
const runMainEnv = "UB_TEST_RUN_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) != "" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// startChild starts `unibridge driver serve` for a sim device as a child process and waits until
// the socket accepts connections. The returned function kills the child with SIGKILL.
func startChild(t *testing.T, sock string) (kill func()) {
	t.Helper()
	exe, err := os.Executable() // absolute: the test changes the working directory
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "driver", "serve", "--driver", "sim", "--listen", "unix://"+sock, //nolint:gosec // this test binary
		"--option", "ports=8", "--option", "seed=1", "--option", "link_flap=0", "--protected", "1")
	cmd.Env = append(os.Environ(), runMainEnv+"=1")
	cmd.Stderr = t.Output()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	killed := false
	kill = func() {
		if killed {
			return
		}
		killed = true
		if err := cmd.Process.Kill(); err != nil {
			t.Errorf("kill the sidecar: %v", err)
		}
		_ = cmd.Wait() // "signal: killed"
	}
	t.Cleanup(kill)
	waitUntil(t, "the sidecar listens", func() bool {
		c, err := net.Dial("unix", sock)
		if err != nil {
			return false
		}
		_ = c.Close()
		return true
	})
	return kill
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timeout waiting until %s", what)
}

// A crash of the driver process stops the informs, and a new process on the same socket brings
// the unit back. Unlike a clean stop, SIGKILL leaves the socket file behind.
func TestSIGKILLOfDriverServeMakesUnitUnhealthy(t *testing.T) {
	dir := t.TempDir()
	// A relative path keeps below the length limit of socket paths (104 to 108 bytes) in any TMPDIR.
	t.Chdir(dir)
	const sock = "driver.sock"
	kill := startChild(t, sock)

	ctl, err := devctl.New(devctl.Options{Interval: 15 * time.Millisecond, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(ctl.Handler())
	t.Cleanup(srv.Close)
	informs := func() int {
		if s := ctl.States(); len(s) == 1 {
			return s[0].Informs
		}
		return 0
	}

	cfg, err := config.Parse([]byte(fmt.Sprintf(`
controller:
  inform_url: %s/inform
targets:
  - name: lab
    driver: remote
    address: unix://%s
    units:
      - model: US8
`, srv.URL, sock)), func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	cfg.Targets[0].Poll = 40 * time.Millisecond
	st, err := store.OpenSQLite(t.Context(), filepath.Join(dir, "u.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	e, err := core.New(t.Context(), cfg, st, slog.New(slog.DiscardHandler), core.WithInformInterval(15*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = e.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	connected := func() bool {
		u := e.Units()[0]
		return u.Health == core.HealthHealthy && u.Inform == core.InformConnected
	}
	waitUntil(t, "the unit is connected", connected)

	kill()
	if _, err := os.Stat(sock); err != nil {
		t.Fatalf("SIGKILL must leave the socket file: %v", err)
	}
	waitUntil(t, "the unit is unhealthy and paused", func() bool {
		u := e.Units()[0]
		return u.Health == core.HealthUnhealthy && u.Inform == core.InformPaused
	})
	// One inform can be in flight at the pause.
	n := informs()
	time.Sleep(300 * time.Millisecond)
	if c := informs(); c > n+1 {
		t.Fatalf("informs while unhealthy: %d -> %d", n, c)
	}

	n = informs()
	startChild(t, sock)
	waitUntil(t, "the unit is connected again", connected)
	waitUntil(t, "the unit informs again", func() bool { return informs() > n+1 })
}
