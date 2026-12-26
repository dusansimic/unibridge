// SPDX-License-Identifier: BSD-2-Clause

package core

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dusansimic/unibridge/internal/gate"
	"github.com/dusansimic/unibridge/internal/store"
)

// As in content_test.go, the loops of the unit do not run.

func (p *pushUnit) seed(ctx context.Context, fn func(context.Context, SeedUnit) error) error {
	return p.beforeFirstPush(ctx, fn)
}

func (p *pushUnit) wantNotSeedable(reason string) {
	p.t.Helper()
	err := p.seed(p.t.Context(), func(context.Context, SeedUnit) error {
		p.t.Fatal("fn must not run")
		return nil
	})
	var not *NotSeedableError
	if !errors.As(err, &not) || !strings.Contains(not.Reason, reason) {
		p.t.Fatalf("want %q, got %v", reason, err)
	}
}

func TestBeforeFirstPush(t *testing.T) {
	p := newPushUnit(t)
	err := p.seed(t.Context(), func(ctx context.Context, u SeedUnit) error {
		if u.ID != p.id || u.MAC != p.status().MAC || u.MAC == "" || u.Caps.GetVlan_8021Q() != true || len(u.Protected) == 0 ||
			len(u.PortMap.ToDevice) != 8 || u.PortMap.Uplink != 1 || len(u.Config.GetPorts()) != 8 {
			t.Errorf("%+v", u)
		}
		if _, limited := ctx.Deadline(); !limited {
			t.Error("the call has no time limit")
		}
		u.Config.Ports[1].Tagged = []int32{99} // a copy
		return errDisk
	})
	if !errors.Is(err, errDisk) {
		t.Fatal(err)
	}
	snap, err := p.sw.CollectPorts(t.Context(), p.index)
	if err != nil || len(snap.GetConfig().GetPorts()[1].GetTagged()) != 0 {
		t.Fatal("the config of the device changed", err)
	}
	if p.status().FirstPushDone {
		t.Fatal("a seed is not a first push")
	}
	if err := p.e.BeforeFirstPush(t.Context(), "nothing/1", nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}

	p.firstPushDone()
	if !p.status().FirstPushDone {
		t.Fatal("the status does not say that the first push is done")
	}
	p.wantNotSeedable("the first push is on the device already")

	p.answer(map[string]any{"_type": "setdefault"})
	p.wantNotSeedable("not adopted")
}

func TestSeedKnowsTheGate(t *testing.T) {
	p := newPushUnit(t)
	for _, c := range []struct {
		cfg   gate.Config
		holds bool
	}{
		{gate.Config{Enabled: true, MaxPorts: 2}, true},
		{gate.Config{Enabled: true, MaxPorts: 2, AutoApprove: []gate.Rule{gate.FirstPush}}, false},
		{gate.Config{}, false},
	} {
		p.gateCfg = c.cfg
		err := p.seed(t.Context(), func(_ context.Context, u SeedUnit) error {
			if u.HoldsFirstPush != c.holds {
				t.Errorf("%+v: %v", c.cfg, u.HoldsFirstPush)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// A push that arrives during a seed waits. After the seed its plan is held, as each first push.
func TestPushDuringSeed(t *testing.T) {
	p := newPushUnit(t)
	p.push("v1", demoWith(t, "", 4, 5, 6))
	p.reconcileWoken()
	old := p.heldPlan()

	done := make(chan struct{})
	err := p.seed(t.Context(), func(context.Context, SeedUnit) error {
		p.push("v2", demoWith(t, "", 4))
		p.woken()
		go func() {
			defer close(done)
			p.reconcile(t.Context())
		}()
		select {
		case <-done:
			t.Error("the push is planned during the seed")
		case <-time.After(100 * time.Millisecond):
		}
		if !p.portEnabled(4) {
			t.Error("the push is applied during the seed")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	<-done
	if held := p.heldPlan(); held.ID == old.ID || held.CfgVersion != "v2" {
		t.Fatalf("want a new held plan, got %+v", held)
	}
	p.wantStatus(old.ID, store.PlanSuperseded)
	if !p.portEnabled(4) || p.status().FirstPushDone {
		t.Fatal("the first push must stay held")
	}
}

// The writes do not end with the request. No write starts after the start of a shutdown, and the one that runs ends
// with the stop grace.
func TestSeedWriteContext(t *testing.T) {
	p := newPushUnit(t)
	ctx, cancel := context.WithCancel(t.Context())
	err := p.seed(ctx, func(ctx context.Context, u SeedUnit) error {
		cancel()
		writes, err := u.Write()
		if err != nil || writes.Err() != nil || ctx.Err() == nil {
			t.Fatal(err, writes.Err(), ctx.Err())
		}
		if _, limited := writes.Deadline(); !limited {
			t.Error("the writes have no time limit")
		}
		p.e.stopping() // as the start of a shutdown
		if _, err := u.Write(); err == nil || err.Error() != "unibridge is stopping" {
			t.Errorf("a write starts during a shutdown: %v", err)
		}
		if writes.Err() != nil {
			t.Error("the running write ends before the stop grace")
		}
		p.e.stopApply()
		<-writes.Done()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	p.wantNotSeedable("stopping")
}

func TestSeedEnds(t *testing.T) {
	p := newPushUnit(t)
	p.e.tun.applyTimeout = 50 * time.Millisecond
	err := p.seed(t.Context(), func(ctx context.Context, u SeedUnit) error {
		<-ctx.Done()
		if _, err := u.Write(); err == nil {
			t.Error("a write starts after the time limit")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// The controller forgets the unit during the seed.
	p.e.tun.applyTimeout = time.Minute
	err = p.seed(t.Context(), func(_ context.Context, u SeedUnit) error {
		p.answer(map[string]any{"_type": "setdefault"})
		if _, err := u.Write(); err == nil {
			t.Error("a write starts for a forgotten unit")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	p.unitRT.t.wg.Wait() // onForgotten

	p.stopped = true
	p.wantNotSeedable("restarts")
}
