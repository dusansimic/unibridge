// SPDX-License-Identifier: BSD-2-Clause

package core_test

import (
	"context"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"oddparts.dev/unifi-emu/inform"

	"github.com/dusansimic/unibridge/internal/core"
	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/remote"
	"github.com/dusansimic/unibridge/internal/driver/serve"
	"github.com/dusansimic/unibridge/internal/driver/sim"
)

// sidecar is a driver server on a unix socket, as `unibridge driver serve` runs it. The device
// is not part of the server: it keeps its state when the server stops, as a real switch does.
type sidecar struct {
	t      *testing.T
	dev    *sim.Sim
	socket string
	cancel context.CancelFunc // nil: not running
	done   chan error
}

func startSidecar(t *testing.T) *sidecar {
	t.Helper()
	dev, err := sim.New(driver.TargetConfig{
		Name: "lab", ProtectedPorts: []int32{1}, Options: map[string]string{"ports": "8", "seed": "1", "link_flap": "0"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// A relative path keeps below the length limit of socket paths (104 to 108 bytes) in any TMPDIR.
	t.Chdir(t.TempDir())
	s := &sidecar{t: t, dev: dev, socket: "driver.sock"}
	t.Cleanup(s.stop)
	s.start()
	return s
}

// start serves the device and returns when the socket accepts connections.
func (s *sidecar) start() {
	s.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel, s.done = cancel, make(chan error, 1)
	go func(done chan<- error) {
		done <- serve.Run(ctx, serve.Options{Listen: "unix://" + s.socket, Target: s.dev})
	}(s.done)
	waitFor(s.t, "sidecar socket", func() bool {
		select {
		case err := <-s.done:
			s.cancel = nil
			s.t.Fatalf("the sidecar ended early: %v", err)
		default:
		}
		c, err := net.Dial("unix", s.socket)
		if err != nil {
			return false
		}
		_ = c.Close()
		return true
	})
}

// stop closes the listener and the server, and returns when both are gone.
func (s *sidecar) stop() {
	if s.cancel == nil {
		return
	}
	s.cancel()
	s.cancel = nil
	select {
	case err := <-s.done:
		if err != nil {
			s.t.Errorf("sidecar: %v", err)
		}
	case <-time.After(20 * time.Second):
		s.t.Error("the sidecar did not stop")
	}
}

// newRemoteHarness is newHarness with the driver "remote" and a sidecar that serves the device.
func newRemoteHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.side = startSidecar(t)
	tc := &h.cfg.Targets[0]
	tc.Driver, tc.Address, tc.Options = remote.Name, "unix://"+h.side.socket, nil
	return h
}

// inBothModes runs a test with the sim driver in the engine process, and with the same device
// behind the remote driver. A driver must behave the same in both.
func inBothModes(t *testing.T, test func(*testing.T, *harness)) {
	t.Helper()
	t.Run("sim", func(t *testing.T) { test(t, start(t)) })
	t.Run("remote", func(t *testing.T) {
		h := newRemoteHarness(t)
		h.launch()
		if d := h.unit().Driver; d != "remote" {
			t.Fatalf("the unit uses the driver %q", d)
		}
		test(t, h)
	})
}

// collectFailures is a log handler that records the health of the unit after each failed poll.
type collectFailures struct {
	slog.Handler
	health func() core.Health

	mu  sync.Mutex
	got []core.Health
}

func (c *collectFailures) Enabled(context.Context, slog.Level) bool { return true }
func (c *collectFailures) WithAttrs([]slog.Attr) slog.Handler       { return c }

func (c *collectFailures) Handle(_ context.Context, r slog.Record) error {
	if r.Message == "collect failed" {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.got = append(c.got, c.health())
	}
	return nil
}

func TestKilledSidecarMakesUnitUnhealthy(t *testing.T) {
	const unhealthyAfter = 3
	h := newRemoteHarness(t)
	h.cfg.Targets[0].UnhealthyAfter = unhealthyAfter
	polls := &collectFailures{Handler: slog.DiscardHandler, health: func() core.Health { return h.unit().Health }}
	h.log = polls
	h.launch()
	h.waitConnected()

	h.side.stop()
	waitFor(t, "unhealthy", func() bool { return h.unit().Health == core.HealthUnhealthy })
	waitFor(t, "paused", func() bool { return h.unit().Inform == core.InformPaused })
	if h.unit().LastError == "" {
		t.Fatal("want last error")
	}
	polls.mu.Lock()
	got := append([]core.Health(nil), polls.got...)
	polls.mu.Unlock()
	if len(got) < unhealthyAfter {
		t.Fatalf("unhealthy after %d failed polls, want %d", len(got), unhealthyAfter)
	}
	for i, health := range got {
		if want := i+1 >= unhealthyAfter; (health == core.HealthUnhealthy) != want {
			t.Fatalf("health after failed poll %d: %v (all: %v)", i+1, health, got)
		}
	}
	// One inform can be in flight at the pause. The interval is 15 ms, so a unit that still
	// informs sends many more in this time.
	n := h.ctl.Count()
	time.Sleep(300 * time.Millisecond)
	if c := h.ctl.Count(); c > n+1 {
		t.Fatalf("informs while unhealthy: %d -> %d", n, c)
	}

	n = h.ctl.Count()
	h.side.start()
	h.waitConnected()
	waitFor(t, "informing again", func() bool { return h.ctl.Count() > n+1 })
	for _, in := range h.ctl.Informs()[n:] {
		if in.Key == inform.DefaultKey {
			t.Fatal("the unit must keep its adoption")
		}
	}
	// The unit works again: a push reaches the device through the new server.
	h.ctl.push("v1", demoCfg(t))
	waitFor(t, "held plan", func() bool { return h.unit().HeldPlanID != 0 })
	if err := h.e.ApprovePlan(t.Context(), h.unit().HeldPlanID, "alice"); err != nil {
		t.Fatal(err)
	}
	if h.sim().Applies() == 0 {
		t.Fatal("the approved plan did not reach the device")
	}
}
