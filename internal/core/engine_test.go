// SPDX-License-Identifier: BSD-2-Clause

package core_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dusansimic/unibridge/internal/core"
	"github.com/dusansimic/unibridge/internal/devctl"
	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/sim"
	"github.com/dusansimic/unibridge/internal/store"
)

var flakyOpens atomic.Int32

func init() {
	driver.Register("flaky", "sim driver that fails its first opens", func(_ context.Context, cfg driver.TargetConfig) (driver.Target, error) {
		if flakyOpens.Add(1) <= 3 {
			return nil, errors.New("device not reachable yet")
		}
		return sim.New(cfg)
	})
}

func TestTargetOpenRetriesWithBackoff(t *testing.T) {
	h := &harness{t: t, ctl: newPushController(t), dir: t.TempDir()}
	h.cfg = testConfig(t, h.ctl.URL(), filepath.Join(h.dir, "fail"))
	h.cfg.Targets[0].Driver = "flaky"
	flakyOpens.Store(0)
	st, err := store.OpenSQLite(t.Context(), filepath.Join(h.dir, "u.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h.st = st
	h.opts = []core.Option{
		core.WithInformInterval(15 * time.Millisecond),
		core.WithOpenBackoff(100*time.Millisecond, 100*time.Millisecond),
	}
	h.launch()
	u := h.unit()
	if u.Health != core.HealthStarting || u.Inform != core.InformDefault {
		t.Fatalf("a unit whose target is not open must be starting: %+v", u)
	}
	waitFor(t, "open error shown", func() bool { return h.unit().LastError != "" })
	h.waitConnected()
	if flakyOpens.Load() < 4 {
		t.Fatalf("want at least 4 open attempts, got %d", flakyOpens.Load())
	}
	if h.unit().LastError != "" {
		t.Fatal("the error must clear once the unit runs")
	}
}

func TestEventsPersisted(t *testing.T) {
	h := start(t)
	h.waitConnected()
	ev, err := h.st.ListEvents(t.Context(), "lab/1", 100, 0)
	if err != nil || len(ev) == 0 {
		t.Fatalf("events not persisted: %v %v", ev, err)
	}
	if ev[0].ID == 0 || ev[0].UnitID != "lab/1" {
		t.Fatalf("bad event %+v", ev[0])
	}
}

func TestCloseWithoutRunAndSubscribeAfterClose(t *testing.T) {
	h := start(t)
	h.shutdown()
	if err := h.e.Close(); err != nil {
		t.Fatal(err)
	}
	ch, unsub := h.e.Subscribe()
	defer unsub()
	if _, ok := <-ch; ok {
		t.Fatal("a closed engine must hand out closed channels")
	}

	cfg := h.cfg
	e, err := core.New(t.Context(), cfg, h.st, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
}

// openTargets counts the targets of the driver "counted" that are open now.
var openTargets atomic.Int32

type countedTarget struct{ *sim.Sim }

func (c countedTarget) Close() error {
	openTargets.Add(-1)
	return c.Sim.Close()
}

func init() {
	driver.Register("counted", "sim driver that counts its open targets", func(_ context.Context, cfg driver.TargetConfig) (driver.Target, error) {
		s, err := sim.New(cfg)
		if err != nil {
			return nil, err
		}
		openTargets.Add(1)
		return countedTarget{s}, nil
	})
}

// Close can come before Run or while Run starts. In both cases nothing may keep running.
func TestCloseWhileRunStarts(t *testing.T) {
	h := &harness{t: t, ctl: newPushController(t), dir: t.TempDir()}
	h.cfg = testConfig(t, h.ctl.URL(), filepath.Join(h.dir, "fail"))
	h.cfg.Targets[0].Driver = "counted"
	st, err := store.OpenSQLite(t.Context(), filepath.Join(h.dir, "u.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	openTargets.Store(0)

	run := func(closeFirst bool) {
		t.Helper()
		e, err := core.New(t.Context(), h.cfg, st, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		if closeFirst {
			_ = e.Close()
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = e.Run(t.Context()) // only Close can stop it
		}()
		_ = e.Close()
		if n := openTargets.Load(); n != 0 {
			t.Fatalf("%d targets are open after Close", n)
		}
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("Run did not return after Close")
		}
		if n := openTargets.Load(); n != 0 {
			t.Fatalf("%d targets are open after Run", n)
		}
	}
	run(true)
	for range 50 {
		run(false)
	}
}

func TestEventRetention(t *testing.T) {
	h := &harness{t: t, ctl: newPushController(t), dir: t.TempDir()}
	h.cfg = testConfig(t, h.ctl.URL(), filepath.Join(h.dir, "fail"))
	st, err := store.OpenSQLite(t.Context(), filepath.Join(h.dir, "u.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h.st = st
	old, _ := st.InsertEvent(t.Context(), store.Event{UnitID: "x", Kind: "error", Message: "old", At: time.Now().Add(-48 * time.Hour)})
	fresh, _ := st.InsertEvent(t.Context(), store.Event{UnitID: "x", Kind: "error", Message: "fresh", At: time.Now()})
	h.launch()
	waitFor(t, "old event deleted", func() bool {
		ev, _ := st.ListEvents(t.Context(), "x", 10, 0)
		return len(ev) == 1 && ev[0].ID == fresh.ID && ev[0].ID != old.ID
	})
}

// TestDevctlIntegration runs devctl, the engine, the sim driver and a temp SQLite database
// together: the unit ends up connected with a held plan.
func TestDevctlIntegration(t *testing.T) {
	ctl, err := devctl.New(devctl.Options{Scenario: "demo", Interval: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(ctl.Handler())
	t.Cleanup(ts.Close)

	h := &harness{t: t, dir: t.TempDir()}
	h.cfg = testConfig(t, ts.URL+"/inform", filepath.Join(h.dir, "fail"))
	st, err := store.OpenSQLite(t.Context(), filepath.Join(h.dir, "u.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h.st = st
	h.opts = []core.Option{core.WithInformInterval(15 * time.Millisecond)}
	h.launch()

	waitFor(t, "connected with held plan", func() bool {
		u := h.unit()
		return u.Inform == core.InformConnected && u.HeldPlanID != 0
	})
	held := h.plans(store.PlanHeld)
	if len(held) != 1 || !contains(held[0].GateReasons, "first-push") {
		t.Fatalf("held plans %+v", held)
	}
	states := ctl.States()
	if len(states) != 1 || !states[0].Adopted || states[0].PushApplied || states[0].LastCfgVersion == states[0].PushedVersion {
		t.Fatalf("devctl state %+v", states)
	}
	if err := h.e.ApprovePlan(t.Context(), held[0].ID, "dev"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "devctl sees the applied push", func() bool { return ctl.States()[0].PushApplied })
}
