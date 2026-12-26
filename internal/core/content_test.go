// SPDX-License-Identifier: BSD-2-Clause

package core

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/dusansimic/unibridge/internal/driver"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/record"
	"github.com/dusansimic/unibridge/internal/redact"
	"github.com/dusansimic/unibridge/internal/store"
	devctldata "github.com/dusansimic/unibridge/testdata/devctl"
)

// These tests send other content with the cfgversion of an earlier push. The loops of the unit do not run, so each
// test decides what comes first: the new content, the plan or the approval.

// pushUnit is an adopted unit on a sim switch.
type pushUnit struct {
	*unitRT
	t   *testing.T
	ctl *replayController
	new func() *unitRT
}

func newPushUnit(t *testing.T) *pushUnit {
	t.Helper()
	t.Parallel()
	ctl := &replayController{t: t}
	first := record.File{Sent: map[string]any{"inform_url": "http://192.0.2.1:8080/inform"}}
	p := &pushUnit{t: t, ctl: ctl, new: replayUnits(t, replaySet{ForgetAfter: 5}, first, ctl)}
	p.restart()
	p.answer(map[string]any{"_type": "setparam", "mgmt_cfg": "authkey=" + redact.Mask + "\ncfgversion=c0"})
	return p
}

func (p *pushUnit) restart() { p.unitRT = p.new() }

func (p *pushUnit) answer(reply map[string]any) {
	p.ctl.reply(record.File{Status: 200, Reply: reply})
	p.runner.InformOnce(context.Background())
}

func (p *pushUnit) push(ver, cfg string) {
	p.answer(map[string]any{"_type": "setparam", "cfgversion": ver, "system_cfg": cfg})
}

// woken checks that the reconcile loop has a reason to run.
func (p *pushUnit) woken() {
	p.t.Helper()
	select {
	case <-p.wake:
	default:
		p.t.Fatal("the reconcile loop does not run for the pending push")
	}
}

// reconcileWoken does one round of the reconcile loop. The loop must have a reason to run.
func (p *pushUnit) reconcileWoken() {
	p.t.Helper()
	p.woken()
	if p.reconcile(p.t.Context()) {
		p.t.Fatal("planning failed")
	}
}

// heldPlan returns the one held plan.
func (p *pushUnit) heldPlan() store.Plan {
	p.t.Helper()
	held, err := p.e.st.ListPlans(p.t.Context(), store.PlanFilter{UnitID: p.id, Status: store.PlanHeld})
	if err != nil {
		p.t.Fatal(err)
	}
	if len(held) != 1 || p.status().HeldPlanID != held[0].ID {
		p.t.Fatalf("want one held plan, got %+v (unit: %d)", held, p.status().HeldPlanID)
	}
	return held[0]
}

func (p *pushUnit) wantStatus(id int64, want store.PlanStatus) {
	p.t.Helper()
	if got, err := p.e.st.GetPlan(p.t.Context(), id); err != nil || got.Status != want {
		p.t.Fatalf("plan %d is %q (%v), want %q", id, got.Status, err, want)
	}
}

func (p *pushUnit) approvePlan(id int64) {
	p.t.Helper()
	if err := p.e.ApprovePlan(p.t.Context(), id, "alice"); err != nil {
		p.t.Fatal(err)
	}
}

// wantPending checks that a push waits and that the unit does not report its cfgversion.
func (p *pushUnit) wantPending(ver, cfg, reported string) {
	p.t.Helper()
	v, got, ok := p.runner.Pending()
	if !ok || v != ver || got != cfg {
		p.t.Fatalf("the push %q must wait: pending %v, cfgversion %q", ver, ok, v)
	}
	if r := p.runner.SessionState().CfgVersion; r != reported {
		p.t.Fatalf("the unit reports cfgversion %q, want %q", r, reported)
	}
}

// wantLive checks that no push waits and that the unit has this content.
func (p *pushUnit) wantLive(ver, cfg string) {
	p.t.Helper()
	st := p.runner.SessionState()
	if _, _, ok := p.runner.Pending(); ok || st.CfgVersion != ver || st.SystemCfg != cfg {
		p.t.Fatalf("the push %q must be applied: pending %v, cfgversion %q", ver, ok, st.CfgVersion)
	}
}

func (p *pushUnit) portEnabled(port int) bool {
	p.t.Helper()
	snap, err := p.sw.CollectPorts(p.t.Context(), p.index)
	if err != nil {
		p.t.Fatal(err)
	}
	return snap.GetConfig().GetPorts()[port-1].GetEnabled()
}

// demoWith is the demo config with these ports switched off, and with more lines.
func demoWith(t *testing.T, more string, off ...int) string {
	t.Helper()
	b, err := fs.ReadFile(devctldata.FS, "demo.cfg")
	if err != nil {
		t.Fatal(err)
	}
	cfg := string(b)
	for _, port := range off {
		on := fmt.Sprintf("switch.port.%d.status=enabled", port)
		if !strings.Contains(cfg, on) {
			t.Fatalf("port %d is not enabled in the demo config", port)
		}
		cfg = strings.Replace(cfg, on, fmt.Sprintf("switch.port.%d.status=disabled", port), 1)
	}
	return cfg + more
}

func TestApproveComparesContent(t *testing.T) {
	t.Parallel()
	refused := "switch.stp.status=enabled\n"
	for _, tc := range []struct {
		name    string
		more    string // the difference between the two contents
		off     []int
		restart bool // between the new content and the approval
	}{
		{name: "other changes", off: []int{4}},
		{name: "other changes after a restart", off: []int{4}, restart: true},
		{name: "same changes and another refused setting", more: refused},
		{name: "same changes and another refused setting after a restart", more: refused, restart: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPushUnit(t)
			oldCfg, newCfg := demoWith(t, ""), demoWith(t, tc.more, tc.off...)
			p.push("v1", oldCfg)
			p.reconcileWoken()
			seen := p.heldPlan()

			p.push("v1", newCfg)
			if tc.restart {
				p.restart()
			} else {
				<-p.wake // the reconcile loop is not ready yet
			}
			if err := p.e.ApprovePlan(t.Context(), seen.ID, "alice"); !errors.Is(err, ErrStalePlan) {
				t.Fatalf("want ErrStalePlan, got %v", err)
			}
			if !p.portEnabled(7) {
				t.Fatal("a stale plan must not write to the device")
			}
			p.wantPending("v1", newCfg, "c0")

			// The approval wakes the reconcile loop: the owner gets a plan for the new content.
			p.reconcileWoken()
			p.wantStatus(seen.ID, store.PlanSuperseded)
			next := p.heldPlan()
			if next.ID == seen.ID || next.SystemCfgSHA256 != cfgSHA(newCfg) || !slices.Contains(next.GateReasons, "first-push") {
				t.Fatalf("bad plan for the new content: %+v", next)
			}
			isRefused := slices.ContainsFunc(next.CommitErrors, func(e store.CommitError) bool { return e.Key == "switch.stp.status" })
			if isRefused != (tc.more != "") {
				t.Fatalf("the new plan shows the refused settings %v", next.CommitErrors)
			}
			p.approvePlan(next.ID)
			p.wantLive("v1", newCfg)
			if p.portEnabled(7) || p.portEnabled(4) != (len(tc.off) == 0) {
				t.Fatal("the new content is not on the device")
			}
		})
	}
}

// A restart does not change the content, so the held plan stays valid.
func TestApproveSameContentAfterRestart(t *testing.T) {
	for _, reconciled := range []bool{false, true} {
		t.Run(fmt.Sprintf("reconciled=%v", reconciled), func(t *testing.T) {
			p := newPushUnit(t)
			cfg := demoWith(t, "")
			p.push("v1", cfg)
			p.reconcileWoken()
			seen := p.heldPlan()
			p.restart()
			if reconciled {
				p.wakeForPending()
				p.reconcileWoken()
			}
			if got := p.heldPlan(); got.ID != seen.ID {
				t.Fatalf("the plan %d became %d", seen.ID, got.ID)
			}
			p.approvePlan(seen.ID)
			p.wantLive("v1", cfg)
		})
	}
}

// hookSwitch and hookSystem call their function one time, just before the driver works.
type hookSwitch struct {
	driver.SwitchFacet
	plan, apply func()
}

func (h *hookSwitch) PlanPorts(ctx context.Context, unit int32, c *modelv1.SwitchConfig) (*modelv1.SwitchPlan, error) {
	callOnce(&h.plan)
	return h.SwitchFacet.PlanPorts(ctx, unit, c)
}

func (h *hookSwitch) ApplyPorts(ctx context.Context, unit int32, p *modelv1.SwitchPlan) (*modelv1.ApplyResult, error) {
	callOnce(&h.apply)
	return h.SwitchFacet.ApplyPorts(ctx, unit, p)
}

type hookSystem struct {
	driver.SystemFacet
	read func()
}

func (h *hookSystem) CurrentSystem(ctx context.Context, unit int32) (*modelv1.SystemConfig, error) {
	callOnce(&h.read)
	return h.SystemFacet.CurrentSystem(ctx, unit)
}

func callOnce(f *func()) {
	if g := *f; g != nil {
		*f = nil
		g()
	}
}

// The content changes while unibridge works on the old one. The new content waits for its own decision.
func TestContentChangesDuringWork(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		old  func(t *testing.T) string
		// work starts the work on the old content and calls change in the middle of it.
		work func(p *pushUnit, change func())
		want store.PlanStatus // of the old content, "" for no plan
	}{
		{
			name: "approved apply",
			old:  func(t *testing.T) string { return demoWith(t, "", 2, 3, 4) },
			work: func(p *pushUnit, change func()) {
				p.reconcileWoken()
				id := p.heldPlan().ID
				p.sw = &hookSwitch{SwitchFacet: p.sw, apply: change}
				p.approvePlan(id)
			},
			want: store.PlanApplied,
		},
		{
			name: "automatic apply",
			old:  func(t *testing.T) string { return demoWith(t, "", 3) },
			work: func(p *pushUnit, change func()) {
				p.sw = &hookSwitch{SwitchFacet: p.sw, apply: change}
				p.reconcileWoken()
			},
			want: store.PlanAutoApplied,
		},
		{
			name: "push without changes",
			old:  func(t *testing.T) string { return demoWith(t, "# again\n") },
			work: func(p *pushUnit, change func()) {
				p.sw = &hookSwitch{SwitchFacet: p.sw, plan: change}
				p.reconcileWoken()
			},
		},
		{
			name: "push that is too large",
			old:  func(*testing.T) string { return "x=" + strings.Repeat("y", 5<<20) },
			work: func(p *pushUnit, change func()) {
				p.sys = &hookSystem{SystemFacet: p.sys, read: change}
				p.reconcileWoken()
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPushUnit(t)
			p.push("v1", demoWith(t, ""))
			p.reconcileWoken()
			first := p.heldPlan().ID
			p.approvePlan(first)
			p.wantLive("v1", demoWith(t, ""))

			oldCfg, newCfg := tc.old(t), demoWith(t, "", 4, 5, 6)
			p.push("v2", oldCfg)
			tc.work(p, func() { p.push("v2", newCfg) })
			p.wantPending("v2", newCfg, "v1")
			if !p.portEnabled(5) {
				t.Fatal("the new content is on the device without a decision")
			}
			if tc.want != "" {
				got := newestPlan(t, p.unitRT, first)
				if got == nil || got.Status != tc.want || got.SystemCfgSHA256 != cfgSHA(oldCfg) {
					t.Fatalf("bad plan of the old content: %+v", got)
				}
			}

			p.reconcileWoken()
			next := p.heldPlan()
			if next.SystemCfgSHA256 != cfgSHA(newCfg) || !slices.Contains(next.GateReasons, "wide-change") {
				t.Fatalf("bad plan for the new content: %+v", next)
			}
			p.approvePlan(next.ID)
			p.wantLive("v2", newCfg)
			if p.portEnabled(4) || p.portEnabled(5) || p.portEnabled(6) {
				t.Fatal("the new content is not on the device")
			}
		})
	}
}
