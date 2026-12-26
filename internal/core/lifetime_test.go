// SPDX-License-Identifier: BSD-2-Clause

package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/gate"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/redact"
	"github.com/dusansimic/unibridge/internal/store"
)

// These tests end a held plan or an apply in an unusual way: the controller goes back to the applied push, the store
// fails, or the request of the admin ends. As in content_test.go, the loops of the unit do not run.

// failStore is a store whose plan writes fail while an error is set.
type failStore struct {
	store.Store
	create, status, errs, supersede error
	onSupersede                     func() // called one time
}

func (f *failStore) CreatePlan(ctx context.Context, p store.Plan) (store.Plan, error) {
	if f.create != nil {
		return store.Plan{}, f.create
	}
	return f.Store.CreatePlan(ctx, p)
}

func (f *failStore) SetPlanStatus(ctx context.Context, id int64, s store.PlanStatus, by string, r *modelv1.ApplyResult) error {
	if f.status != nil {
		return f.status
	}
	return f.Store.SetPlanStatus(ctx, id, s, by, r)
}

func (f *failStore) SetPlanCommitErrors(ctx context.Context, id int64, errs []store.CommitError) error {
	if f.errs != nil {
		return f.errs
	}
	return f.Store.SetPlanCommitErrors(ctx, id, errs)
}

func (f *failStore) SupersedeHeld(ctx context.Context, unitID string) (int64, error) {
	callOnce(&f.onSupersede)
	if f.supersede != nil {
		return 0, f.supersede
	}
	return f.Store.SupersedeHeld(ctx, unitID)
}

var errDisk = errors.New("disk full")

// failing replaces the store of the engine.
func (p *pushUnit) failing() *failStore {
	f := &failStore{Store: p.e.st}
	p.e.st = f
	return f
}

// firstPushDone applies the demo config as v1.
func (p *pushUnit) firstPushDone() string {
	p.t.Helper()
	cfg := demoWith(p.t, "")
	p.push("v1", cfg)
	p.reconcileWoken()
	p.approvePlan(p.heldPlan().ID)
	p.wantLive("v1", cfg)
	return cfg
}

func (p *pushUnit) wantNoHeld() {
	p.t.Helper()
	held, err := p.e.st.ListPlans(p.t.Context(), store.PlanFilter{UnitID: p.id, Status: store.PlanHeld})
	if err != nil || len(held) != 0 || p.status().HeldPlanID != 0 {
		p.t.Fatalf("want no held plan, got %+v %v (unit: %d)", held, err, p.status().HeldPlanID)
	}
}

// The controller goes back to the applied push while a plan is held: the plan must go away.
func TestBackToAppliedDropsHeldPlan(t *testing.T) {
	t.Parallel()
	for _, restart := range []bool{false, true} {
		t.Run(map[bool]string{false: "running", true: "restart before the clean-up"}[restart], func(t *testing.T) {
			p := newPushUnit(t)
			applied := p.firstPushDone()
			p.push("v2", demoWith(t, "", 4, 5, 6))
			p.reconcileWoken()
			held := p.heldPlan()

			events, unsubscribe := p.e.Subscribe()
			defer unsubscribe()
			p.push("v1", applied)
			if restart {
				p.restart()
				p.wakeForPending() // as in reconcileLoop
				events, unsubscribe = p.e.Subscribe()
				defer unsubscribe()
			}
			p.reconcileWoken()
			p.wantStatus(held.ID, store.PlanSuperseded)
			p.wantNoHeld()
			p.wantLive("v1", applied)
			if !p.portEnabled(4) {
				t.Fatal("the dropped push is on the device")
			}
			if ev := <-events; ev.Kind != EventPlanSuperseded {
				t.Fatalf("want a %s event, got %+v", EventPlanSuperseded, ev)
			}
			if err := p.e.ApprovePlan(t.Context(), held.ID, "alice"); !errors.Is(err, store.ErrConflict) {
				t.Fatalf("want ErrConflict, got %v", err)
			}
		})
	}
}

// The controller goes back to the applied push during an apply. The device has the newer config, so the unit reports that
// one, and the applied push is planned again and goes through the gate.
func TestBackToAppliedDuringApply(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		off  []int                      // the ports that the newer push switches off. Port 5 is not in the management VLAN
		more func(p *pushUnit) []string // more pushes before the controller goes back: version, content
		// after: go back only after the apply, when the newest content is held
		after, restart bool
		same           bool // all pushes have the version of the applied push
	}{
		{name: "automatic apply with the applied version", off: []int{5}, same: true},
		{name: "approved apply with the applied version", off: []int{4, 5, 6}, same: true},
		{
			name: "back after the apply, all with the applied version", off: []int{4, 5, 6}, after: true, same: true,
			more: func(p *pushUnit) []string { return []string{"v1", demoWith(p.t, "", 2, 3, 8)} },
		},
		{name: "automatic apply", off: []int{5}},
		{name: "approved apply", off: []int{4, 5, 6}},
		{name: "other content with the same version in between", off: []int{4, 5, 6}, more: func(p *pushUnit) []string { return []string{"v2", demoWith(p.t, "", 2, 3, 4)} }},
		{name: "a newer version in between", off: []int{4, 5, 6}, more: func(p *pushUnit) []string { return []string{"v3", demoWith(p.t, "", 2, 3, 4)} }},
		{
			name: "back after the apply, same version held", off: []int{4, 5, 6}, after: true,
			more: func(p *pushUnit) []string { return []string{"v2", demoWith(p.t, "", 2, 3, 8)} },
		},
		{
			name: "back after the apply and a restart, same version held", off: []int{4, 5, 6}, after: true, restart: true,
			more: func(p *pushUnit) []string { return []string{"v2", demoWith(p.t, "", 2, 3, 8)} },
		},
		{
			name: "back after the apply, newer version held", off: []int{4, 5, 6}, after: true,
			more: func(p *pushUnit) []string { return []string{"v3", demoWith(p.t, "", 2, 3, 8)} },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPushUnit(t)
			applied := p.firstPushDone()
			newer := demoWith(t, "", tc.off...)
			real := p.sw
			ver, reported := "v2", "v2"
			if tc.same {
				ver, reported = "v1", "0" // with v1 the controller would take the way back as done
			}
			p.push(ver, newer)
			back := func() { p.push("v1", applied) }
			during := func() {
				if tc.more != nil {
					m := tc.more(p)
					p.push(m[0], m[1])
				}
				if !tc.after {
					back()
				}
			}
			p.sw = &hookSwitch{SwitchFacet: real, apply: during}
			p.reconcileWoken()
			if len(tc.off) > 2 {
				p.approvePlan(p.heldPlan().ID)
			}
			p.sw = real
			if p.portEnabled(5) {
				t.Fatal("the newer push did not reach the device")
			}
			if tc.after {
				p.reconcileWoken()
				p.heldPlan()
				if tc.restart {
					p.restart()
					p.sw = real // the switch does not restart
				}
				back()
			}
			// The device has the newer push and the unit does not report v1, until the applied push is on the device again.
			p.wantPending("v1", applied, reported)
			p.reconcileWoken()
			if len(tc.off) > 2 { // more ports than the gate allows
				p.wantPending("v1", applied, reported)
				plan := p.heldPlan()
				if p.portEnabled(5) || !slices.Contains(plan.GateReasons, "wide-change") {
					t.Fatalf("the gate must hold the way back: %+v", plan)
				}
				p.approvePlan(plan.ID)
			}
			p.wantNoHeld()
			p.wantLive("v1", applied)
			for _, port := range []int{4, 5, 6} {
				if !p.portEnabled(port) {
					t.Fatalf("port %d still has the newer config", port)
				}
			}
		})
	}
}

// The way back survives a restart of unibridge: the held plan of the applied push can still be approved.
func TestBackToAppliedDuringApplyThenRestart(t *testing.T) {
	p := newPushUnit(t)
	applied := p.firstPushDone()
	p.push("v2", demoWith(t, "", 4, 5, 6))
	p.reconcileWoken()
	p.sw = &hookSwitch{SwitchFacet: p.sw, apply: func() { p.push("v1", applied) }}
	p.approvePlan(p.heldPlan().ID)
	p.restart()
	p.wantPending("v1", applied, "v2")
}

// A forget during an apply is not a way back: the unit must stay without a push.
func TestForgetDuringApply(t *testing.T) {
	p := newPushUnit(t)
	p.firstPushDone()
	p.push("v2", demoWith(t, "", 5))
	p.sw = &hookSwitch{SwitchFacet: p.sw, apply: func() { p.answer(map[string]any{"_type": "setdefault"}) }}
	p.reconcileWoken()
	p.unitRT.t.wg.Wait() // onForgotten
	st := p.runner.SessionState()
	if _, _, ok := p.runner.Pending(); ok || st.Adopted || st.CfgVersion != "0" || st.SystemCfg != "" {
		t.Fatalf("the forgotten unit has a push: %+v", st)
	}
	p.wantNoHeld()
}

// The result of an apply cannot be saved. The push is not marked as applied before the result is in the store.
func TestResultIsSavedBeforeTheMark(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		off  []int
		fail func(f *failStore, err error)
		want store.PlanStatus
	}{
		{name: "status of an approved plan", off: []int{4, 5, 6}, fail: func(f *failStore, err error) { f.status = err }, want: store.PlanApplied},
		{name: "commit errors of an approved plan", off: []int{4, 5, 6}, fail: func(f *failStore, err error) { f.errs = err }, want: store.PlanApplied},
		{name: "automatic plan", off: []int{5}, fail: func(f *failStore, err error) { f.create = err }, want: store.PlanAutoApplied},
	} {
		for _, end := range []string{"retry", "shutdown", "forget"} {
			t.Run(tc.name+", then "+end, func(t *testing.T) {
				p := newPushUnit(t)
				p.firstPushDone()
				st := p.failing()
				cfg := demoWith(t, "", tc.off...)
				p.push("v2", cfg)
				if len(tc.off) > 2 {
					p.reconcileWoken()
					id := p.heldPlan().ID
					tc.fail(st, errDisk)
					if err := p.e.ApprovePlan(t.Context(), id, "alice"); !errors.Is(err, errDisk) {
						t.Fatalf("want the store error, got %v", err)
					}
				} else {
					tc.fail(st, errDisk)
				}
				p.woken()
				if !p.reconcile(t.Context()) {
					t.Fatal("the result must be saved again later")
				}
				p.wantPending("v2", cfg, "v1")

				tc.fail(st, nil)
				switch end {
				case "retry":
					if p.reconcile(t.Context()) {
						t.Fatal("the store works again")
					}
					p.wantLive("v2", cfg)
				case "shutdown":
					_ = p.e.Close()
					p.wantLive("v2", cfg)
				case "forget":
					p.answer(map[string]any{"_type": "setdefault"})
					p.unitRT.t.wg.Wait() // onForgotten
				}
				p.wantNoHeld()
				plans, err := st.ListPlans(t.Context(), store.PlanFilter{UnitID: p.id})
				if err != nil || len(plans) != 2 || plans[0].Status != tc.want || plans[0].Result == nil {
					t.Fatalf("the plan has not its real result: %+v %v", plans, err)
				}
				if p.portEnabled(5) {
					t.Fatal("the push is not on the device")
				}
			})
		}
	}
}

// A push that supersedes a held plan is not marked, and not applied, while the store still says that the old plan is held.
func TestSupersedeFailsBeforeTheMark(t *testing.T) {
	t.Parallel()
	for name, cfg := range map[string]func(t *testing.T) string{
		"no changes":       func(t *testing.T) string { return demoWith(t, "# again\n") },
		"small change":     func(t *testing.T) string { return demoWith(t, "", 3) },
		"cannot be parsed": func(*testing.T) string { return "x=" + strings.Repeat("y", 5<<20) },
		"back to applied":  nil,
	} {
		t.Run(name, func(t *testing.T) {
			p := newPushUnit(t)
			applied := p.firstPushDone()
			st := p.failing()
			p.push("v2", demoWith(t, "", 4, 5, 6))
			p.reconcileWoken()
			held := p.heldPlan()

			ver, next := "v1", applied
			if cfg != nil {
				ver, next = "v3", cfg(t)
			}
			p.push(ver, next)
			st.supersede = errDisk
			p.woken()
			if !p.reconcile(t.Context()) {
				t.Fatal("the held plan must be superseded later")
			}
			if cfg != nil {
				p.wantPending(ver, next, "v1")
			}
			if !p.portEnabled(3) {
				t.Fatal("the push is on the device")
			}
			st.supersede = nil
			if p.reconcile(t.Context()) {
				t.Fatal("the store works again")
			}
			p.wantStatus(held.ID, store.PlanSuperseded)
			p.wantNoHeld()
			p.wantLive(ver, next)
		})
	}
}

// An edit of the target does not lose a result that is not saved yet: it fails, and the restarted unit saves the result.
func TestReplaceKeepsUnsavedResult(t *testing.T) {
	p := newPushUnit(t)
	p.firstPushDone()
	st := p.failing()
	p.push("v2", demoWith(t, "", 4, 5, 6))
	p.reconcileWoken()
	id := p.heldPlan().ID
	st.status = errDisk
	if err := p.e.ApprovePlan(t.Context(), id, "alice"); !errors.Is(err, errDisk) {
		t.Fatalf("want the store error, got %v", err)
	}

	cfg, commits := p.unitRT.t.cfg, 0
	commit := func() error { commits++; return nil }
	if err := p.e.ReplaceTarget(cfg.Name, cfg, commit); !errors.Is(err, ErrUnsaved) || commits != 0 {
		t.Fatalf("want ErrUnsaved, got %v after %d commits", err, commits)
	}
	if u, _ := p.e.unit(p.id); u == p.unitRT {
		t.Fatal("the old config must start again")
	} else {
		p.unitRT = u
	}
	p.woken() // the reconciler of the new unit saves the result
	p.wantStatus(id, store.PlanHeld)

	st.status = nil
	if err := p.e.ReplaceTarget(cfg.Name, nil, commit); err != nil || commits != 1 {
		t.Fatalf("the store works again: %v, %d commits", err, commits)
	}
	if got, err := st.GetPlan(t.Context(), id); err != nil || got.Status != store.PlanApplied || got.DecidedBy != "alice" || got.Result == nil {
		t.Fatalf("the plan has not its real result: %+v %v", got, err)
	}
}

// A new held plan is stored, but the old one cannot be superseded. The old one must not stay held.
func TestOldHeldPlanIsDroppedLater(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"retry", "approval"} {
		t.Run(how, func(t *testing.T) {
			p := newPushUnit(t)
			p.firstPushDone()
			st := p.failing()
			p.push("v2", demoWith(t, "", 4, 5, 6))
			p.reconcileWoken()
			old := p.heldPlan()
			cfg := demoWith(t, "", 2, 3, 4)
			p.push("v3", cfg)
			st.status = errDisk
			p.woken()
			if !p.reconcile(t.Context()) {
				t.Fatal("the old plan must be superseded later")
			}
			st.status = nil
			next := p.status().HeldPlanID
			if next == old.ID {
				t.Fatal("the new push has no plan")
			}
			if how == "retry" {
				if p.reconcile(t.Context()) {
					t.Fatal("the store works again")
				}
				if got := p.heldPlan().ID; got != next {
					t.Fatalf("plan %d is held, want %d", got, next)
				}
			} else {
				p.approvePlan(next)
				p.wantNoHeld()
				p.wantLive("v3", cfg)
			}
			p.wantStatus(old.ID, store.PlanSuperseded)
		})
	}
}

// An apply stops in the middle: the shutdown interrupts it, or the process is killed. After the restart the controller goes
// back to the applied push. The device has a part of the newer push, so it needs the applied push again.
func TestBackToAppliedAfterInterruptedApply(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		killed       bool // no result
		before, held bool // the controller goes back before the restart; the rest is held again after the restart
		again        bool // the controller sends the newer push again after it went back
	}{
		{name: "interrupted, then back"},
		{name: "interrupted, held again, then back", held: true},
		{name: "back, then interrupted", before: true},
		{name: "interrupted, back, and the newer push again", again: true},
		{name: "back, interrupted, and the newer push again", before: true, again: true},
		{name: "killed, back, and the newer push again", killed: true, again: true},
		{name: "killed, then back", killed: true},
		{name: "killed, held again, then back", killed: true, held: true},
		{name: "back, then killed", killed: true, before: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPushUnit(t)
			applied := p.firstPushDone()
			newer := demoWith(t, "", 2, 3, 4, 5, 6)
			p.push("v2", newer)
			p.reconcileWoken()
			id := p.heldPlan().ID
			back := func() { p.push("v1", applied) }
			stop := func() {
				if tc.before {
					back()
				}
				p.e.stopApply()
			}
			p.sw = &partSwitch{SwitchFacet: p.sw, stop: stop}
			st := p.e.st
			if tc.killed {
				// No later write of this process reaches the database.
				p.sw = &partSwitch{SwitchFacet: p.sw.(*partSwitch).SwitchFacet, stop: func() {
					stop()
					p.e.st = deadStore{st}
				}}
			}
			_ = p.e.ApprovePlan(t.Context(), id, "alice")
			dev := p.sw.(*partSwitch).SwitchFacet
			p.restart()
			p.sw = dev // the switch does not restart
			p.wakeForPending()
			if tc.held {
				p.reconcileWoken()
				p.heldPlan()
			}
			if !tc.before {
				back()
			}
			p.wantPending("v1", applied, "0") // the device has no complete push
			if tc.again {                     // before the way back is planned
				p.push("v2", newer)
				p.wantPending("v2", newer, "0")
				p.push("v1", applied)
			}
			p.reconcileWoken()
			for _, port := range []int{2, 3, 4, 5, 6} {
				if !p.portEnabled(port) {
					t.Fatalf("port %d still has the newer config", port)
				}
			}
			p.wantNoHeld()
			p.wantLive("v1", applied)
		})
	}
}

// partSwitch writes only the first change, and then the apply stops.
type partSwitch struct {
	driver.SwitchFacet
	stop func()
}

func (s *partSwitch) ApplyPorts(ctx context.Context, unit int32, p *modelv1.SwitchPlan) (*modelv1.ApplyResult, error) {
	if _, err := s.SwitchFacet.ApplyPorts(ctx, unit, &modelv1.SwitchPlan{Changes: p.GetChanges()[:1], Opaque: p.GetOpaque()}); err != nil {
		return nil, err
	}
	s.stop()
	return nil, context.Canceled
}

// deadStore is the store of a killed process.
type deadStore struct{ store.Store }

func (deadStore) CreatePlan(context.Context, store.Plan) (store.Plan, error) {
	return store.Plan{}, errDisk
}

func (deadStore) SetPlanStatus(context.Context, int64, store.PlanStatus, string, *modelv1.ApplyResult) error {
	return errDisk
}
func (deadStore) SaveSessionState(context.Context, string, string) error { return errDisk }

// The device gets nothing when the start of the write cannot be saved.
func TestNoWriteWithoutMark(t *testing.T) {
	p := newPushUnit(t)
	p.firstPushDone()
	cfg := demoWith(t, "", 4, 5, 6)
	p.push("v2", cfg)
	p.reconcileWoken()
	id, st := p.heldPlan().ID, p.e.st
	p.e.st = deadStore{st}
	if err := p.e.ApprovePlan(t.Context(), id, "alice"); !errors.Is(err, errDisk) {
		t.Fatalf("want the store error, got %v", err)
	}
	p.e.st = st
	if !p.portEnabled(4) || p.heldPlan().ID != id {
		t.Fatal("the apply has started")
	}
	p.wantPending("v2", cfg, "v1")
	p.approvePlan(id)
	p.wantLive("v2", cfg)
}

// noSession is a store that cannot save the session state.
type noSession struct{ store.Store }

func (noSession) SaveSessionState(context.Context, string, string) error { return errDisk }

func (p *pushUnit) errorEvents() (out []string) {
	p.t.Helper()
	evs, err := p.e.st.ListEvents(p.t.Context(), p.id, 100, 0)
	if err != nil {
		p.t.Fatal(err)
	}
	for _, e := range evs {
		if e.Kind == EventError {
			out = append(out, e.Message)
		}
	}
	return out
}

// An automatic apply that cannot start is tried again, and an admin sees one event for it.
func TestAutomaticApplyDoesNotStart(t *testing.T) {
	p := newPushUnit(t)
	p.firstPushDone()
	cfg := demoWith(t, "", 5)
	p.push("v2", cfg)
	st := p.e.st
	p.e.st = noSession{st}
	p.woken()
	for range 3 {
		if !p.reconcile(t.Context()) {
			t.Fatal("the apply must be tried again")
		}
	}
	if got := p.errorEvents(); len(got) != 1 || !strings.Contains(got[0], "does not start") || !p.portEnabled(5) {
		t.Fatalf("events %q, port 5 enabled: %v", got, p.portEnabled(5))
	}
	// Now the apply runs, but its result cannot be saved. That does not use the grown delay.
	p.e.st = &failStore{Store: st, create: errDisk}
	for range 2 {
		if !p.reconcile(t.Context()) || p.retry.delay != p.e.tun.retryDelay {
			t.Fatalf("the next try comes after %v", p.retry.delay)
		}
	}
	p.e.st = st
	if p.reconcile(t.Context()) {
		t.Fatal("the store works again")
	}
	p.wantLive("v2", cfg)
}

// A shutdown between the planning and the store of the held plan is not an error.
func TestShutdownBeforeTheHeldPlanIsStored(t *testing.T) {
	p := newPushUnit(t)
	cfg := demoWith(t, "")
	p.push("v1", cfg)
	ctx, cancel := context.WithCancel(t.Context())
	p.sys = &afterSystem{SystemFacet: p.sys, after: cancel}
	p.woken()
	if p.reconcile(ctx) {
		t.Fatal("a unit that stops does not try again")
	}
	if ctx.Err() == nil || len(p.errorEvents()) != 0 {
		t.Fatalf("context %v, events %q", ctx.Err(), p.errorEvents())
	}
	p.wantPending("v1", cfg, "c0")
}

// afterSystem calls after when a plan is ready.
type afterSystem struct {
	driver.SystemFacet
	after func()
}

func (s *afterSystem) PlanSystem(ctx context.Context, unit int32, c *modelv1.SystemConfig) (*modelv1.SystemPlan, error) {
	p, err := s.SystemFacet.PlanSystem(ctx, unit, c)
	s.after()
	return p, err
}

// The controller forgets the unit during an apply, adopts it again and sends the next first push, all before the end of
// the apply. That push needs its own approval.
func TestFirstPushAfterForgetDuringApply(t *testing.T) {
	t.Parallel()
	for _, same := range []bool{false, true} {
		t.Run(fmt.Sprintf("same push=%v", same), func(t *testing.T) {
			p := newPushUnit(t)
			p.firstPushDone()
			ver, cfg := "v2", demoWith(t, "", 5)
			p.push(ver, cfg)
			next := cfg
			if !same {
				ver, next = "v3", demoWith(t, "", 3, 5)
			}
			p.sw = &hookSwitch{SwitchFacet: p.sw, apply: func() {
				p.readopt()
				p.push(ver, next)
				p.woken()
				p.wakeUp()
			}}
			p.woken()
			p.reconcile(t.Context()) // onForgotten waits for the lock and can come before or after the next round
			p.wantPending(ver, next, "c0")
			p.reconcile(t.Context())
			p.unitRT.t.wg.Wait()
			p.reconcile(t.Context())
			if !p.portEnabled(3) {
				t.Fatal("the first push is on the device without an approval")
			}
			if same { // the device has it already
				p.wantLive(ver, next)
				return
			}
			p.wantPending(ver, next, "c0")
			if plan := p.heldPlan(); !slices.Contains(plan.GateReasons, "first-push") {
				t.Fatalf("bad plan %+v", plan)
			}
		})
	}
}

// readopt forgets the unit and adopts it again.
func (p *pushUnit) readopt() {
	p.answer(map[string]any{"_type": "setdefault"})
	p.adopt()
}

func (p *pushUnit) adopt() {
	p.answer(map[string]any{"_type": "setparam", "mgmt_cfg": "authkey=" + redact.Mask + "\ncfgversion=c0"})
}

// The controller forgets the unit while the reconciler works on a push that does not write anything. The next first push
// is held, also after a restart.
func TestFirstPushAfterForgetDuringPlan(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		hook func(p *pushUnit)
	}{
		{"during the plan", func(p *pushUnit) { p.sw = &hookSwitch{SwitchFacet: p.sw, plan: p.readopt} }},
		{"during the store calls", func(p *pushUnit) { p.failing().onSupersede = p.readopt }},
	} {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, restart=%v", tc.name, restart), func(t *testing.T) {
				p := newPushUnit(t)
				p.firstPushDone()
				p.push("v2", demoWith(t, "# again\n"))
				tc.hook(p)
				p.reconcileWoken()
				p.unitRT.t.wg.Wait() // onForgotten
				if restart {
					dev := p.sw
					p.restart()
					p.sw = dev
				}
				p.push("v3", demoWith(t, "", 4))
				p.reconcileWoken()
				if plan := p.heldPlan(); !p.portEnabled(4) || !slices.Contains(plan.GateReasons, "first-push") {
					t.Fatalf("bad plan %+v", plan)
				}
			})
		}
	}
}

// A push of the old adoption is not written after a forget, also when the gate would allow it.
func TestNoWriteAfterForget(t *testing.T) {
	t.Parallel()
	for name, hook := range map[string]func(p *pushUnit, forget func()){
		"during the plan":        func(p *pushUnit, forget func()) { p.sw = &hookSwitch{SwitchFacet: p.sw, plan: forget} },
		"during the store calls": func(p *pushUnit, forget func()) { p.failing().onSupersede = forget },
	} {
		for _, again := range []bool{false, true} { // the controller sends the same push after the new adoption
			t.Run(fmt.Sprintf("%s, again=%v", name, again), func(t *testing.T) {
				p := newPushUnit(t)
				p.firstPushDone()
				p.gateCfg.AutoApprove = append(p.gateCfg.AutoApprove, gate.FirstPush)
				cfg := demoWith(t, "", 5)
				p.push("v2", cfg)
				hook(p, func() {
					p.readopt()
					if again {
						p.push("v2", cfg)
					}
				})
				p.woken()
				p.reconcile(t.Context())
				p.unitRT.t.wg.Wait() // onForgotten
				if !p.portEnabled(5) {
					t.Fatal("the push of the old adoption is on the device")
				}
				if again {
					p.reconcileWoken()
					p.wantLive("v2", cfg)
				}
			})
		}
	}
}

// After a restart an approval plans the push again. A push that the controller has withdrawn in the meantime is not written.
func TestApprovalOfWithdrawnPush(t *testing.T) {
	t.Parallel()
	for name, withdraw := range map[string]func(p *pushUnit, applied, cfg string){
		"back to applied": func(p *pushUnit, applied, _ string) { p.push("v1", applied) },
		"other content":   func(p *pushUnit, _, _ string) { p.push("v2", demoWith(p.t, "", 3, 5, 6)) },
		"forget":          func(p *pushUnit, _, _ string) { p.readopt() },
		"forget and the same push": func(p *pushUnit, _, cfg string) {
			p.readopt()
			p.push("v2", cfg)
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPushUnit(t)
			applied, cfg := p.firstPushDone(), demoWith(t, "", 4, 5, 6)
			p.push("v2", cfg)
			p.reconcileWoken()
			id, dev := p.heldPlan().ID, p.sw
			p.restart()
			p.sw = &hookSwitch{SwitchFacet: dev, plan: func() { withdraw(p, applied, cfg) }}
			if err := p.e.ApprovePlan(t.Context(), id, "alice"); !errors.Is(err, ErrStalePlan) {
				t.Fatalf("want ErrStalePlan, got %v", err)
			}
			p.unitRT.t.wg.Wait() // onForgotten
			if !p.portEnabled(5) {
				t.Fatal("the withdrawn push is on the device")
			}
			p.reconcileWoken()
			p.wantStatus(id, store.PlanSuperseded)
		})
	}
}

// Each state that is saved on the way back after an interrupted apply is enough for a restart.
func TestKillOnTheWayBack(t *testing.T) {
	p := newPushUnit(t)
	applied := p.firstPushDone()
	p.push("v2", demoWith(t, "", 4, 5, 6))
	p.reconcileWoken()
	p.sw = &partSwitch{SwitchFacet: p.sw, stop: p.e.stopApply}
	_ = p.e.ApprovePlan(t.Context(), p.heldPlan().ID, "alice")
	st := p.e.st
	log := &sessionLog{Store: st}
	p.e.st = log
	p.push("v1", applied)
	p.wantPending("v1", applied, "0")
	if len(log.states) == 0 {
		t.Fatal("the way back is not saved")
	}
	for i, s := range log.states {
		if err := st.SaveSessionState(t.Context(), p.id, s); err != nil {
			t.Fatal(err)
		}
		p.restart()
		t.Logf("state %d of %d", i+1, len(log.states))
		p.wantPending("v1", applied, "0")
	}
}

// sessionLog keeps the saved session states.
type sessionLog struct {
	store.Store
	states []string
}

func (s *sessionLog) SaveSessionState(ctx context.Context, id, state string) error {
	s.states = append(s.states, state)
	return s.Store.SaveSessionState(ctx, id, state)
}

// The process ends after the save of the forgotten session and before the save of the first-push mark.
func TestFirstPushMarkNeedsAdoption(t *testing.T) {
	p := newPushUnit(t)
	p.firstPushDone()
	p.answer(map[string]any{"_type": "setdefault"})
	p.unitRT.t.wg.Wait() // onForgotten
	adopted := false
	if err := p.e.st.SetRuntimeState(t.Context(), p.id, true, &adopted, "default"); err != nil {
		t.Fatal(err)
	}
	dev := p.sw
	p.restart()
	p.sw = dev
	p.adopt()
	p.push("v3", demoWith(t, "", 4))
	p.reconcileWoken()
	if plan := p.heldPlan(); !slices.Contains(plan.GateReasons, "first-push") {
		t.Fatalf("bad plan %+v", plan)
	}
}

// A shutdown does not wait for an approval that has not written anything yet.
func TestShutdownEndsPlanningOfApproval(t *testing.T) {
	p := newPushUnit(t)
	p.push("v1", demoWith(t, ""))
	p.reconcileWoken()
	id := p.heldPlan().ID
	p.restart() // the approval plans again
	planning := make(chan struct{})
	p.sw = &slowPlan{SwitchFacet: p.sw, started: planning}
	approved := make(chan error, 2)
	for range 2 {
		go func() { approved <- p.e.ApprovePlan(context.Background(), id, "alice") }()
	}
	<-planning
	start := time.Now()
	_ = p.e.Close()
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("the shutdown took %v", d)
	}
	for range 2 {
		if err := <-approved; err == nil {
			t.Fatal("the approval must fail")
		}
	}
	p.wantStatus(id, store.PlanHeld)
}

// slowPlan plans until its context ends, but not longer than 10 seconds.
type slowPlan struct {
	driver.SwitchFacet
	started chan struct{}
	once    sync.Once
}

func (s *slowPlan) PlanPorts(ctx context.Context, _ int32, _ *modelv1.SwitchConfig) (*modelv1.SwitchPlan, error) {
	s.once.Do(func() { close(s.started) })
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(10 * time.Second):
		return nil, errors.New("too slow")
	}
}

// ctxSwitch gives the context of ApplyPorts to a test.
type ctxSwitch struct {
	hookSwitch
	seen func(ctx context.Context)
}

func (c *ctxSwitch) ApplyPorts(ctx context.Context, unit int32, p *modelv1.SwitchPlan) (*modelv1.ApplyResult, error) {
	c.seen(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.SwitchFacet.ApplyPorts(ctx, unit, p)
}

// A request that ends before the apply starts must not start it.
func TestApproveEndedRequest(t *testing.T) {
	p := newPushUnit(t)
	p.push("v1", demoWith(t, ""))
	p.reconcileWoken()
	id := p.heldPlan().ID
	p.restart() // the approval plans again
	ctx, cancel := context.WithCancel(t.Context())
	p.sw = &hookSwitch{SwitchFacet: p.sw, plan: cancel}
	if err := p.e.ApprovePlan(ctx, id, "alice"); !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
	if !p.portEnabled(7) || p.heldPlan().ID != id {
		t.Fatal("the plan of an ended request was applied")
	}
}

// The engine stops in the middle of an automatic apply: the apply ends normally and its result is saved.
func TestLoopEndsDuringApply(t *testing.T) {
	p := newPushUnit(t)
	p.firstPushDone()
	cfg := demoWith(t, "", 5)
	p.push("v2", cfg)
	p.woken()
	ctx, cancel := context.WithCancel(t.Context())
	p.sw = &ctxSwitch{hookSwitch: hookSwitch{SwitchFacet: p.sw}, seen: func(context.Context) { cancel() }}
	if p.reconcile(ctx) {
		t.Fatal("the apply failed")
	}
	p.wantLive("v2", cfg)
	if got := newestPlan(t, p.unitRT, 1); got == nil || got.Status != store.PlanAutoApplied {
		t.Fatalf("bad plan %+v", got)
	}
}
