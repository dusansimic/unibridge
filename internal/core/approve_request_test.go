// SPDX-License-Identifier: BSD-2-Clause

package core_test

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/dusansimic/unibridge/internal/admin"
	"github.com/dusansimic/unibridge/internal/admin/auth"
	"github.com/dusansimic/unibridge/internal/core"
	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/sim"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	"github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1/adminv1connect"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/store"
)

// slowDevice is a sim switch whose ApplyPorts waits for release. As a real driver, it stops when its context ends.
type slowDevice struct {
	*sim.Sim
	started, release chan struct{}
	once             sync.Once
}

func (d *slowDevice) ApplyPorts(ctx context.Context, unit int32, p *modelv1.SwitchPlan) (*modelv1.ApplyResult, error) {
	d.once.Do(func() { close(d.started) })
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-d.release:
		return d.Sim.ApplyPorts(ctx, unit, p)
	}
}

var (
	slowMu   sync.Mutex
	slowLast *slowDevice
)

func init() {
	driver.Register("simslow", "sim device with a slow apply", func(context.Context, driver.TargetConfig) (driver.Target, error) {
		slowMu.Lock()
		defer slowMu.Unlock()
		return slowLast, nil
	})
}

// startSlow runs an engine with a slow device until the first push is held.
func startSlow(t *testing.T, opts ...core.Option) (*harness, *slowDevice) {
	t.Helper()
	h := newHarness(t)
	h.opts = append(h.opts, opts...)
	h.cfg = testConfig(t, h.ctl.URL(), filepath.Join(h.dir, "fail"))
	h.cfg.Targets[0].Driver = "simslow"
	s, err := sim.New(driver.TargetConfig{
		Name: "lab", ProtectedPorts: []int32{1}, Options: map[string]string{"seed": "1", "link_flap": "0"},
	})
	if err != nil {
		t.Fatal(err)
	}
	d := &slowDevice{Sim: s, started: make(chan struct{}), release: make(chan struct{})}
	slowMu.Lock()
	slowLast = d
	slowMu.Unlock()
	h.launch()
	h.waitConnected()
	h.ctl.push("v1", demoCfg(t))
	waitFor(t, "held", func() bool { return h.unit().HeldPlanID != 0 })
	return h, d
}

// planClient logs in to the real admin API of the engine.
func planClient(t *testing.T, h *harness) adminv1connect.PlanServiceClient {
	t.Helper()
	const password = "correct horse battery"
	hash, err := auth.Hash(password)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.CreateUser(t.Context(), "alice", hash, true); err != nil {
		t.Fatal(err)
	}
	srv, err := admin.New(admin.Options{Store: h.st, Runtime: h.e})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	hc := &http.Client{Jar: jar}
	login := connect.NewRequest(&adminv1.LoginRequest{Username: "alice", Password: password})
	if _, err := adminv1connect.NewAuthServiceClient(hc, ts.URL).Login(t.Context(), login); err != nil {
		t.Fatal(err)
	}
	return adminv1connect.NewPlanServiceClient(hc, ts.URL)
}

// The browser closes the request, or the request times out, in the middle of the apply.
func TestClosedRequestDoesNotStopApply(t *testing.T) {
	for _, tc := range []struct {
		name string
		ctx  func(ctx context.Context) (context.Context, context.CancelFunc)
	}{
		{"closed", context.WithCancel},
		{"timeout", func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, time.Second)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, d := startSlow(t)
			plans, id := planClient(t, h), h.unit().HeldPlanID
			ctx, cancel := tc.ctx(t.Context())
			defer cancel()
			ended := make(chan error, 1)
			go func() {
				_, err := plans.ApprovePlan(ctx, connect.NewRequest(&adminv1.ApprovePlanRequest{Id: id}))
				ended <- err
			}()
			select {
			case <-d.started:
			case err := <-ended:
				t.Fatalf("the request ended before the apply: %v", err)
			}
			if tc.name == "closed" {
				cancel()
			}
			if err := <-ended; err == nil {
				t.Fatal("the request must end before the apply")
			}
			time.Sleep(100 * time.Millisecond) // the server sees the end of the request a moment later
			close(d.release)

			waitFor(t, "v1 reported", func() bool { return h.ctl.reported() == "v1" })
			h.waitCount(core.EventPlanApplied, 1)
			p, err := h.st.GetPlan(t.Context(), id)
			if err != nil || p.Status != store.PlanApplied || p.DecidedBy != "alice" || len(p.Result.GetResults()) != len(p.Changes) {
				t.Fatalf("the plan has not its real result: %+v %v", p, err)
			}
			if d.Config().Ports[2].GetPvid() != 10 || h.unit().HeldPlanID != 0 || h.count(core.EventPlanFailed) != 0 {
				t.Fatalf("the plan is not applied: %v", d.Config())
			}
		})
	}
}

// The engine stops during an approved apply. It waits for the apply, but not longer than the grace time.
func TestShutdownDuringApprovedApply(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second) // only a limit for the test
	defer cancel()
	t.Run("the apply ends in time", func(t *testing.T) {
		h, d := startSlow(t)
		id, approved, stopped := h.unit().HeldPlanID, make(chan error, 1), make(chan struct{})
		go func() { approved <- h.e.ApprovePlan(ctx, id, "alice") }()
		<-d.started
		go func() { h.shutdown(); close(stopped) }()
		select {
		case <-stopped:
			t.Fatal("the engine stopped during the apply")
		case <-time.After(100 * time.Millisecond):
		}
		close(d.release)
		<-stopped
		if err := <-approved; err != nil {
			t.Fatal(err)
		}
		if p, err := h.st.GetPlan(t.Context(), id); err != nil || p.Status != store.PlanApplied {
			t.Fatalf("bad plan %+v %v", p, err)
		}
		if err := h.e.ApprovePlan(context.Background(), id, "alice"); err == nil {
			t.Fatal("a stopped engine must refuse an approval")
		}
	})
	t.Run("the apply is too slow", func(t *testing.T) {
		h, d := startSlow(t, core.WithStopGrace(50*time.Millisecond))
		id, approved := h.unit().HeldPlanID, make(chan error, 1)
		go func() { approved <- h.e.ApprovePlan(ctx, id, "alice") }()
		<-d.started
		h.shutdown()
		if err := <-approved; err != nil {
			t.Fatal(err)
		}
		p, err := h.st.GetPlan(t.Context(), id)
		if err != nil || p.Status != store.PlanFailed || len(p.Result.GetResults()) != len(p.Changes) {
			t.Fatalf("bad plan %+v %v", p, err)
		}
		// The push did not reach the device, so it is not marked as applied: the next start plans it again.
		close(d.release)
		h2 := &harness{t: t, ctl: h.ctl, dir: h.dir, cfg: h.cfg, st: h.st, opts: h.opts}
		h2.launch()
		waitFor(t, "a new held plan", func() bool { next := h2.unit().HeldPlanID; return next != 0 && next != id })
		if h.ctl.reported() != "c0" {
			t.Fatalf("the stopped push is reported as applied: %v", h.ctl.reported())
		}
		if err := h2.e.ApprovePlan(t.Context(), h2.unit().HeldPlanID, "alice"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "v1 reported", func() bool { return h.ctl.reported() == "v1" })
	})
}
