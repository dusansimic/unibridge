// SPDX-License-Identifier: BSD-2-Clause

package core_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"oddparts.dev/unifi-emu/inform"
	"oddparts.dev/unifi-emu/informtest"

	"github.com/dusansimic/unibridge/internal/config"
	"github.com/dusansimic/unibridge/internal/core"
	"github.com/dusansimic/unibridge/internal/redact"
	"github.com/dusansimic/unibridge/internal/store"
)

// startProbe runs an engine with the targets on the driver "probe". change can edit the harness before the start.
func startProbe(t *testing.T, change func(*harness), targets ...config.Target) (*harness, *probe) {
	t.Helper()
	p := newProbe(t)
	h := newHarness(t)
	h.cfg.Targets = targets
	if change != nil {
		change(h)
	}
	h.launch()
	return h, p
}

// startAdopted runs one adopted unit "lab/1".
func startAdopted(t *testing.T) (*harness, *probe) {
	t.Helper()
	h, p := startProbe(t, nil, probeTargetCfg("lab", 1))
	h.waitConnected()
	return h, p
}

// pushed is the demo config with a key that unibridge does not handle. Its counter shows each planning of the push.
func pushed(t *testing.T) string {
	t.Helper()
	return "weird.thing.1=on\n" + demoCfg(t)
}

func (h *harness) plannings() int64 {
	h.t.Helper()
	keys, err := h.st.ListUnhandledKeys(h.t.Context(), "lab/1")
	if err != nil {
		h.t.Fatal(err)
	}
	for _, k := range keys {
		if strings.HasPrefix(k.Key, "weird.") {
			return k.Count
		}
	}
	return 0
}

// heldRow stores a held plan for a unit that did not make one itself.
func (h *harness) heldRow(unitID string) store.Plan {
	h.t.Helper()
	if _, err := h.st.GetUnit(h.t.Context(), unitID); errors.Is(err, store.ErrNotFound) {
		if err := h.st.UpsertUnit(h.t.Context(), store.Unit{ID: unitID}); err != nil {
			h.t.Fatal(err)
		}
	}
	p, err := h.st.CreatePlan(h.t.Context(), store.Plan{UnitID: unitID, CfgVersion: "v1", Status: store.PlanHeld})
	if err != nil {
		h.t.Fatal(err)
	}
	return p
}

func (h *harness) holdPush(ver, cfg string) int64 {
	h.t.Helper()
	h.ctl.push(ver, cfg)
	waitFor(h.t, ver+" held", func() bool {
		p := h.plans(store.PlanHeld)
		return len(p) == 1 && p[0].CfgVersion == ver && h.unit().HeldPlanID == p[0].ID
	})
	return h.unit().HeldPlanID
}

// firstPush applies the demo config as the approved first push "v1".
func (h *harness) firstPush() {
	h.t.Helper()
	id := h.holdPush("v1", demoCfg(h.t))
	if err := h.e.ApprovePlan(h.t.Context(), id, "alice"); err != nil {
		h.t.Fatal(err)
	}
	waitFor(h.t, "v1 reported", func() bool { return h.ctl.reported() == "v1" })
}

func (h *harness) replace(next config.Target, commit func() error) {
	h.t.Helper()
	if err := h.e.ReplaceTarget(next.Name, &next, commit); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) row() store.Unit {
	h.t.Helper()
	row, err := h.st.GetUnit(h.t.Context(), "lab/1")
	if err != nil {
		h.t.Fatal(err)
	}
	return row
}

func (h *harness) moreInforms() {
	h.t.Helper()
	n := h.ctl.Count()
	waitFor(h.t, "more informs", func() bool { return h.ctl.Count() > n+3 })
}

func unitIDs(e *core.Engine) []string {
	var out []string
	for _, u := range e.Units() {
		out = append(out, u.ID)
	}
	return out
}

// async runs f and returns its result later.
func async(f func() error) <-chan error {
	ch := make(chan error, 1)
	go func() { ch <- f() }()
	return ch
}

func result(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(20 * time.Second):
		t.Fatal("the call did not return")
		return nil
	}
}

func stillRuns(t *testing.T, ch <-chan error, what string) {
	t.Helper()
	select {
	case err := <-ch:
		t.Fatalf("%s returned too early: %v", what, err)
	case <-time.After(150 * time.Millisecond):
	}
}

func TestReplaceKeepsAdoption(t *testing.T) {
	h, p := startAdopted(t)
	h.firstPush()
	before, sent := h.row(), h.ctl.Count()

	h.replace(probeTargetCfg("lab", 1, 3), nil)
	h.waitConnected()
	h.moreInforms()

	for _, in := range h.ctl.Informs()[sent:] {
		if in.Key == inform.DefaultKey {
			t.Fatal("the unit must keep its adoption")
		}
	}
	row := h.row()
	if key(t, row) != key(t, before) || !row.FirstPushDone || row.MAC != before.MAC {
		t.Fatalf("the unit state changed: %+v", row)
	}
	if h.ctl.reported() != "v1" || h.count(core.EventAdopted) != 1 || h.count(core.EventForgotten) != 0 {
		t.Fatalf("cfgversion %v, events %v", h.ctl.reported(), h.kinds())
	}
	if p.count(p.opens, "lab") != 2 || p.count(p.closes, "lab") != 1 || p.overlapped() {
		t.Fatalf("opens %d, closes %d", p.count(p.opens, "lab"), p.count(p.closes, "lab"))
	}

	// The new protected port reaches the driver and the port map.
	if got := p.protected("lab"); !slices.Equal(got, []int32{1, 3}) {
		t.Fatalf("driver protected ports %v", got)
	}
	if got := h.unit().PortMap.Protected; !slices.Equal(got, []int32{1, 3}) {
		t.Fatalf("port map protected ports %v", got)
	}
	// The device of the test is new after the replace, so the push changes it again, but not port 3.
	id := h.holdPush("v2", demoCfg(t))
	if err := h.e.ApprovePlan(t.Context(), id, "alice"); err != nil {
		t.Fatal(err)
	}
	cfg := p.dev("lab").Config()
	if cfg.Ports[2].GetPvid() != 1 || cfg.Ports[4].GetPvid() != 20 {
		t.Fatalf("port 3 must not change, port 5 must: %v", cfg.Ports)
	}
}

// key returns the stored inform key.
func key(t *testing.T, row store.Unit) string {
	t.Helper()
	var s inform.SessionState
	if err := json.Unmarshal([]byte(row.SessionState), &s); err != nil {
		t.Fatalf("session state %q: %v", row.SessionState, err)
	}
	return s.Key
}

func TestReplaceLeavesOtherTargetsAlone(t *testing.T) {
	ctl := newInformCounter(t)
	h, p := startProbe(t, func(h *harness) { h.cfg.Controller.InformURL = ctl.url },
		probeTargetCfg("lab", 1), probeTargetCfg("other", 1))
	var mac string
	waitFor(t, "both units inform", func() bool {
		u, _ := h.e.Unit("other/1")
		mac = u.MAC
		return ctl.count(u.MAC) > 0 && ctl.count(h.unit().MAC) > 0
	})
	h.replace(probeTargetCfg("lab", 1, 3), func() error {
		// lab is stopped here. The other target runs on.
		n := ctl.count(mac)
		waitFor(t, "informs of the other unit", func() bool { return ctl.count(mac) > n+3 })
		return nil
	})
	if p.count(p.opens, "other") != 1 || p.count(p.closes, "other") != 0 {
		t.Fatalf("the other target restarted: %d opens, %d closes", p.count(p.opens, "other"), p.count(p.closes, "other"))
	}
	if got := unitIDs(h.e); !slices.Equal(got, []string{"lab/1", "other/1"}) {
		t.Fatalf("order %v", got)
	}
}

func TestReplaceAddAndRemove(t *testing.T) {
	ctl := newInformCounter(t)
	h, p := startProbe(t, func(h *harness) { h.cfg.Controller.InformURL = ctl.url }, probeTargetCfg("lab", 1))
	informing := func(id string) {
		t.Helper()
		waitFor(t, id+" informs", func() bool {
			u, ok := h.e.Unit(id)
			return ok && u.Health == core.HealthHealthy && ctl.count(u.MAC) > 0
		})
	}
	informing("lab/1")
	h.replace(probeTargetCfg("b", 1), nil)
	h.replace(probeTargetCfg("c", 1), nil)
	informing("b/1")
	h.replace(probeTargetCfg("b", 1, 2), nil)
	if got := unitIDs(h.e); !slices.Equal(got, []string{"lab/1", "b/1", "c/1"}) {
		t.Fatalf("order %v", got)
	}
	informing("b/1")

	u, _ := h.e.Unit("b/1")
	held, err := h.st.CreatePlan(t.Context(), store.Plan{UnitID: "b/1", CfgVersion: "v1", Status: store.PlanHeld})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.e.ReplaceTarget("b", nil, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond) // the server can count an inform that the stop cut only now
	n := ctl.count(u.MAC)
	if _, ok := h.e.Unit("b/1"); ok || !slices.Equal(unitIDs(h.e), []string{"lab/1", "c/1"}) {
		t.Fatalf("b is still there: %v", unitIDs(h.e))
	}
	if p.count(p.opens, "b") != 2 || p.count(p.closes, "b") != 2 {
		t.Fatalf("closes of b: %d", p.count(p.closes, "b"))
	}
	if err := h.e.ApprovePlan(t.Context(), held.ID, "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("approve of a removed unit: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if ctl.count(u.MAC) != n {
		t.Fatal("a removed unit still informs")
	}
	called := false
	if err := h.e.ReplaceTarget("nope", nil, func() error { called = true; return nil }); err != nil || !called {
		t.Fatalf("delete of an unknown target: %v, commit called %v", err, called)
	}
	// An add that fails leaves no target behind.
	next := probeTargetCfg("d", 1)
	if err := h.e.ReplaceTarget("d", &next, func() error { return errCommit }); !errors.Is(err, errCommit) {
		t.Fatalf("want the commit error, got %v", err)
	}
	if len(h.e.Units()) != 2 || p.count(p.opens, "d") != 0 {
		t.Fatalf("d was added: %v", unitIDs(h.e))
	}
}

func TestReplaceRejectsBadTargetBeforeTheStop(t *testing.T) {
	h, p := startAdopted(t)
	model, problem, renamed := probeTargetCfg("lab", 1), probeTargetCfg("lab", 1), probeTargetCfg("new", 1)
	model.Units[0].Model = "NO-SUCH-MODEL"
	problem.Problem = errors.New("the stored password cannot be read")
	for name, next := range map[string]config.Target{"model": model, "problem": problem, "name": renamed} {
		err := h.e.ReplaceTarget("lab", &next, func() error {
			t.Errorf("%s: commit must not run", name)
			return nil
		})
		if err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if p.count(p.opens, "lab") != 1 || p.count(p.closes, "lab") != 0 {
		t.Fatal("the old target must not stop")
	}
	h.moreInforms()
}

func TestReplaceCommitErrorRestartsTheOldConfig(t *testing.T) {
	h, p := startAdopted(t)
	h.firstPush()
	next := probeTargetCfg("lab", 1, 3)
	err := h.e.ReplaceTarget("lab", &next, func() error {
		if p.count(p.closes, "lab") != 1 {
			t.Error("the old target must be closed before the commit")
		}
		return errCommit
	})
	if !errors.Is(err, errCommit) {
		t.Fatalf("want the commit error, got %v", err)
	}
	h.waitConnected()
	if got := h.unit().PortMap.Protected; !slices.Equal(got, []int32{1}) || !slices.Equal(p.protected("lab"), []int32{1}) {
		t.Fatalf("the old protected ports: %v %v", got, p.protected("lab"))
	}
	if p.count(p.opens, "lab") != 2 || p.overlapped() || !h.row().FirstPushDone {
		t.Fatalf("opens %d, row %+v", p.count(p.opens, "lab"), h.row())
	}
}

// What the commit clears stays cleared: no write of the old unit comes after it.
func TestReplaceKeepsTheResetOfTheCommit(t *testing.T) {
	h, _ := startAdopted(t)
	h.firstPush()
	h.replace(probeTargetCfg("lab", 1, 3), func() error {
		_, err := h.st.SaveTarget(t.Context(), store.Target{Name: "lab", Spec: "{}"}, "", store.UnitReset{FirstPush: []string{"lab/1"}})
		return err
	})
	h.waitConnected()
	h.moreInforms()
	if h.row().FirstPushDone {
		t.Fatal("the first-push mark came back")
	}
	h.holdPush("v2", strings.ReplaceAll(demoCfg(t), "switch.port.5.status=enabled", "switch.port.5.status=disabled"))
	// Without the reset this one-port change would be applied.
	if got := h.plans(store.PlanHeld)[0].GateReasons; !slices.Contains(got, "first-push") {
		t.Fatalf("reasons %v", got)
	}
}

// An edit that comes while a push is applied waits for the apply: it is not cut.
func TestReplaceWaitsForAnAutomaticApply(t *testing.T) {
	h, p := startAdopted(t)
	h.firstPush()
	g := newGate()
	p.set(func() { p.applyGate = g })
	h.ctl.push("v2", strings.ReplaceAll(demoCfg(t), "switch.port.5.status=enabled", "switch.port.5.status=disabled"))
	g.awaitEntry(t)

	next := probeTargetCfg("lab", 1, 3)
	done := async(func() error {
		return h.e.ReplaceTarget("lab", &next, func() error {
			if n := len(h.plans(store.PlanAutoApplied)); n != 1 {
				t.Errorf("the apply must be recorded before the commit: %d plans", n)
			}
			return nil
		})
	})
	stillRuns(t, done, "ReplaceTarget")
	if p.count(p.closes, "lab") != 0 {
		t.Fatal("the driver target closed during the apply")
	}
	g.Release()
	if err := result(t, done); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ctxErr != nil || !slices.Equal(p.log, []string{"apply-end", "close"}) {
		t.Fatalf("apply context %v, order %v", p.ctxErr, p.log)
	}
}

func TestReplaceWaitsForAnApprove(t *testing.T) {
	h, p := startAdopted(t)
	id := h.holdPush("v1", demoCfg(t))
	g := newGate()
	p.set(func() { p.applyGate = g })
	approved := async(func() error { return h.e.ApprovePlan(t.Context(), id, "alice") })
	g.awaitEntry(t)

	next := probeTargetCfg("lab", 1, 3)
	done := async(func() error { return h.e.ReplaceTarget("lab", &next, nil) })
	stillRuns(t, done, "ReplaceTarget")
	g.Release()
	if err := result(t, approved); err != nil {
		t.Fatal(err)
	}
	if err := result(t, done); err != nil {
		t.Fatal(err)
	}
	if plan, err := h.st.GetPlan(t.Context(), id); err != nil || plan.Status != store.PlanApplied {
		t.Fatalf("plan %+v %v", plan, err)
	}
	if !h.row().FirstPushDone || p.overlapped() {
		t.Fatal("the approved first push must count")
	}
}

func TestApproveDuringTheStop(t *testing.T) {
	h, p := startAdopted(t)
	id := h.holdPush("v1", demoCfg(t))
	dev := p.dev("lab")
	h.replace(probeTargetCfg("lab", 1), func() error {
		err := h.e.ApprovePlan(t.Context(), id, "alice")
		if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "try again") {
			t.Errorf("want a conflict, got %v", err)
		}
		return nil
	})
	if dev.Applies() != 0 || len(h.plans(store.PlanHeld)) != 1 {
		t.Fatal("nothing may be written")
	}
}

// A forget that arrives during the stop is not lost.
func TestForgetDuringTheStop(t *testing.T) {
	h, p := startAdopted(t)
	h.firstPush()
	g := newGate()
	p.set(func() { p.applyGate = g })
	h.ctl.push("v2", strings.ReplaceAll(demoCfg(t), "switch.port.5.status=enabled", "switch.port.5.status=disabled"))
	g.awaitEntry(t)

	next := probeTargetCfg("lab", 1)
	done := async(func() error {
		return h.e.ReplaceTarget("lab", &next, func() error {
			if h.row().FirstPushDone {
				t.Error("the forget is lost: the first-push mark is set")
			}
			return nil
		})
	})
	stillRuns(t, done, "ReplaceTarget")
	h.ctl.Forget(informtest.ForgetNetwork11())
	waitFor(t, "forgotten", func() bool { return h.count(core.EventForgotten) > 0 })
	g.Release()
	if err := result(t, done); err != nil {
		t.Fatal(err)
	}
	if h.row().FirstPushDone {
		t.Fatal("the first-push mark must stay clear")
	}
}

// disabledGate is the lab target without a safety gate.
func disabledGate(protected ...int32) config.Target {
	tc := probeTargetCfg("lab", protected...)
	off := false
	tc.Units[0].Gate.Enabled = &off
	return tc
}

func TestHeldPlanStaysHeldWithoutGate(t *testing.T) {
	h, p := startAdopted(t)
	id := h.holdPush("v1", pushed(t))

	n := h.plannings()
	h.replace(disabledGate(1), nil)
	h.waitConnected()
	waitFor(t, "v1 planned again", func() bool { return h.plannings() > n })
	h.moreInforms()
	if got := h.plans(store.PlanHeld); len(got) != 1 || got[0].ID != id || h.unit().HeldPlanID != id {
		t.Fatalf("held plans %+v", got)
	}
	if p.dev("lab").Applies() != 0 || h.ctl.reported() != "c0" {
		t.Fatalf("the push must wait: cfgversion %v", h.ctl.reported())
	}

	// An edit that changes the plan makes a new held plan with the stored reasons.
	h.replace(disabledGate(1, 3), nil)
	waitFor(t, "a new held plan", func() bool {
		got := h.plans(store.PlanHeld)
		return len(got) == 1 && got[0].ID != id
	})
	now := h.plans(store.PlanHeld)[0]
	old, err := h.st.GetPlan(t.Context(), id)
	if err != nil || old.Status != store.PlanSuperseded || !slices.Equal(now.GateReasons, old.GateReasons) {
		t.Fatalf("old %+v, new %+v, %v", old, now, err)
	}
	if p.dev("lab").Applies() != 0 {
		t.Fatal("nothing may be written while held")
	}
	waitFor(t, "the unit shows the new plan", func() bool { return h.unit().HeldPlanID == now.ID })
	if err := h.e.ApprovePlan(t.Context(), now.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "v1 reported", func() bool { return h.ctl.reported() == "v1" })
}

func TestHeldPlanStaysHeldAfterRestartWithoutGate(t *testing.T) {
	h, p := startAdopted(t)
	id := h.holdPush("v1", pushed(t))
	h.shutdown()

	h.cfg.Targets = []config.Target{disabledGate(1)}
	n := h.plannings()
	h2 := &harness{t: t, ctl: h.ctl, dir: h.dir, cfg: h.cfg, st: h.st, opts: h.opts}
	h2.launch()
	h2.waitConnected()
	waitFor(t, "v1 planned again", func() bool { return h2.plannings() > n })
	h2.moreInforms()
	if got := h2.plans(store.PlanHeld); len(got) != 1 || got[0].ID != id {
		t.Fatalf("held plans %+v", got)
	}
	if p.dev("lab").Applies() != 0 || h2.ctl.reported() != "c0" {
		t.Fatalf("the push must wait: cfgversion %v", h2.ctl.reported())
	}
}

func TestNewMACResetsTheAdoption(t *testing.T) {
	h, p := startAdopted(t)
	h.firstPush()
	const mac = "02:11:22:33:44:55"
	next := probeTargetCfg("lab", 1)
	next.Units[0].MAC = mac
	h.replace(next, nil)

	waitFor(t, "forgotten", func() bool { return h.count(core.EventForgotten) > 0 })
	waitFor(t, "the first push held again", func() bool {
		return h.unit().Inform == core.InformConnected && h.unit().HeldPlanID != 0
	})
	row := h.row()
	if row.MAC != mac || row.FirstPushDone || key(t, row) != testKey2 {
		t.Fatalf("row %+v", row)
	}
	if got := h.plans(store.PlanHeld); len(got) != 1 || !slices.Contains(got[0].GateReasons, "first-push") {
		t.Fatalf("held %+v", got)
	}
	if p.dev("lab").Applies() != 0 {
		t.Fatal("nothing may be written")
	}
	h.evMu.Lock()
	defer h.evMu.Unlock()
	i := slices.IndexFunc(h.evs, func(e core.Event) bool { return e.Kind == core.EventForgotten })
	if h.evs[i].Data["reason"] != core.ForgetNewMAC {
		t.Fatalf("event %+v", h.evs[i])
	}
}

// A driver that reports no MAC: the unit keeps the MAC that the controller knows, and so its adoption.
func TestMissingDeviceMACKeepsTheIdentity(t *testing.T) {
	h, p := startAdopted(t)
	h.firstPush()
	reported := h.row().MAC
	same := func(mac string) {
		t.Helper()
		h.waitConnected()
		if row := h.row(); row.MAC != mac || !row.FirstPushDone || h.count(core.EventForgotten) != 0 {
			t.Fatalf("row %+v", row)
		}
	}
	p.set(func() { p.noMAC = true })
	h.replace(probeTargetCfg("lab", 1), nil)
	same(reported)
	// Also after a delete, and when the device reports its MAC again.
	if err := h.e.ReplaceTarget("lab", nil, nil); err != nil {
		t.Fatal(err)
	}
	h.replace(probeTargetCfg("lab", 1), nil)
	same(reported)
	p.set(func() { p.noMAC = false })
	h.replace(probeTargetCfg("lab", 1), nil)
	same(reported)
}

func TestRemovedMACKeepsTheIdentity(t *testing.T) {
	first := probeTargetCfg("lab", 1)
	first.Units[0].MAC = "02:11:22:33:44:55"
	h, _ := startProbe(t, func(*harness) { probeNow.Load().set(func() { probeNow.Load().noMAC = true }) }, first)
	h.waitConnected()
	h.firstPush()
	h.replace(probeTargetCfg("lab", 1), nil)
	h.waitConnected()
	h.moreInforms()
	if row := h.row(); row.MAC != first.Units[0].MAC || !row.FirstPushDone || h.count(core.EventForgotten) != 0 {
		t.Fatalf("row %+v", row)
	}
}

// A held plan shows the reasons and the device state of now, not those from before an edit.
func TestHeldPlanGetsNewReasons(t *testing.T) {
	h, _ := startAdopted(t)
	h.firstPush()
	h.replace(probeTargetCfg("lab", 1), nil) // a new sim device: the config is not on it, so the next push has changes
	h.waitConnected()
	id := h.holdPush("v2", demoCfg(t)+"# again\n")
	before, err := h.st.GetPlan(t.Context(), id)
	if err != nil || slices.Contains(before.GateReasons, "first-push") {
		t.Fatalf("%+v %v", before, err)
	}
	h.replace(probeTargetCfg("lab", 1), func() error {
		_, err := h.st.SaveTarget(t.Context(), store.Target{Name: "lab", Spec: "{}"}, "", store.UnitReset{FirstPush: []string{"lab/1"}})
		return err
	})
	waitFor(t, "a plan with the new reasons", func() bool {
		held := h.plans(store.PlanHeld)
		return len(held) == 1 && held[0].ID != id && slices.Contains(held[0].GateReasons, "first-push")
	})
}

// The MAC of a deleted unit went to another unit. When the old unit comes back, it must not take it again.
func TestMissingDeviceMACOfAnotherUnit(t *testing.T) {
	const mac = "02:11:22:33:44:55"
	first := probeTargetCfg("lab", 1)
	first.Units[0].MAC = mac
	ctl := newInformCounter(t)
	h, _ := startProbe(t, func(h *harness) {
		h.cfg.Controller.InformURL = ctl.url
		probeNow.Load().set(func() { probeNow.Load().noMAC = true })
	}, first)
	waitFor(t, "informs", func() bool { return ctl.count(mac) > 0 })
	if err := h.e.ReplaceTarget("lab", nil, nil); err != nil {
		t.Fatal(err)
	}
	renamed := probeTargetCfg("office", 1)
	renamed.Units[0].MAC = mac
	h.replace(renamed, nil)
	h.replace(probeTargetCfg("lab", 1), nil)
	waitFor(t, "informs with another MAC", func() bool { u := h.unit(); return u.MAC != mac && ctl.count(u.MAC) > 0 })
	if u, _ := h.e.Unit("office/1"); u.MAC != mac || h.row().MAC == mac {
		t.Fatalf("office %s, lab %s", u.MAC, h.row().MAC)
	}
}

// After an edit of the device, the old plan must not be approved before it is made again.
func TestApproveOfAnOldView(t *testing.T) {
	h, p := startAdopted(t)
	h.firstPush()
	h.replace(probeTargetCfg("lab", 1), nil)
	h.waitConnected()
	id := h.holdPush("v2", demoCfg(t)+"# again\n")
	applies := p.dev("lab").Applies()
	p.set(func() { p.planErr = errors.New("busy") })
	h.replace(probeTargetCfg("lab", 1), func() error {
		_, err := h.st.SaveTarget(t.Context(), store.Target{Name: "lab", Spec: "{}"}, "", store.UnitReset{FirstPush: []string{"lab/1"}})
		return err
	})
	h.waitConnected()
	n := h.count(core.EventError)
	waitFor(t, "the planning fails", func() bool { return h.count(core.EventError) >= max(n, 1) })
	p.set(func() { p.planErr = nil })
	if err := h.e.ApprovePlan(t.Context(), id, "alice"); !errors.Is(err, core.ErrStalePlan) && !errors.Is(err, store.ErrConflict) {
		t.Fatalf("approve: %v", err)
	}
	waitFor(t, "the new plan", func() bool {
		held := h.plans(store.PlanHeld)
		return len(held) == 1 && held[0].ID != id && slices.Contains(held[0].GateReasons, "first-push")
	})
	if got := p.dev("lab").Applies(); got > applies {
		t.Fatalf("applied %d times", got)
	}
}

func TestBrokenManagedTargetDoesNotStopNew(t *testing.T) {
	ctl := newInformCounter(t)
	drv, model, stored, env := probeTargetCfg("drv", 1), probeTargetCfg("model", 1), probeTargetCfg("stored", 1), probeTargetCfg("env", 1)
	drv.Driver = "nonexistent"
	model.Units[0].Model = "NO-SUCH-MODEL"
	stored.Problem = errors.New("the key file is missing")
	env.Credentials.PasswordEnv = "UNIBRIDGE_TEST_NOT_SET"
	want := map[string]string{
		"drv/1": "nonexistent", "model/1": "NO-SUCH-MODEL", "stored/1": "key file", "env/1": "UNIBRIDGE_TEST_NOT_SET",
	}
	log := &lockedBuffer{}
	h, p := startProbe(t, func(h *harness) {
		h.cfg.Controller.InformURL = ctl.url
		h.log = slog.NewTextHandler(log, nil)
	}, probeTargetCfg("lab", 1), drv, model, stored, env)
	waitFor(t, "lab informs", func() bool { return ctl.count(h.unit().MAC) > 0 })

	for id, text := range want {
		u, ok := h.e.Unit(id)
		if !ok || !strings.Contains(u.LastError, text) || u.Health != core.HealthStarting {
			t.Fatalf("%s: %+v", id, u)
		}
		held := h.heldRow(id)
		if err := h.e.ApprovePlan(t.Context(), held.ID, "alice"); !errors.Is(err, store.ErrConflict) {
			t.Fatalf("%s: approve: %v", id, err)
		}
	}
	if len(h.e.Units()) != 5 {
		t.Fatalf("units %v", unitIDs(h.e))
	}
	if n := strings.Count(log.String(), "target cannot start"); n != len(want) {
		t.Fatalf("%d log lines, want %d", n, len(want))
	}
	for _, name := range []string{"model", "stored", "env"} {
		if p.count(p.opens, name) != 0 {
			t.Fatalf("%s must not open", name)
		}
	}

	// A commit error brings the broken config back.
	fixed := probeTargetCfg("model", 1)
	if err := h.e.ReplaceTarget("model", &fixed, func() error { return errCommit }); !errors.Is(err, errCommit) {
		t.Fatal(err)
	}
	if u, _ := h.e.Unit("model/1"); !strings.Contains(u.LastError, "NO-SUCH-MODEL") {
		t.Fatalf("model: %+v", u)
	}
	h.replace(fixed, nil)
	waitFor(t, "model runs", func() bool {
		u, _ := h.e.Unit("model/1")
		return u.Health == core.HealthHealthy && u.LastError == "" && ctl.count(u.MAC) > 0
	})

	// A target that is not managed still stops New.
	bad := drv
	bad.Managed = false
	cfg := *h.cfg
	cfg.Targets = []config.Target{bad}
	if _, err := core.New(t.Context(), &cfg, h.st, slog.New(slog.DiscardHandler)); err == nil {
		t.Fatal("want an error")
	}
}

func TestReplaceDuringTheOpenBackoff(t *testing.T) {
	h, p := startProbe(t, func(*harness) {
		probeNow.Load().set(func() { probeNow.Load().openErr = errors.New("device not reachable") })
	}, probeTargetCfg("lab", 1))
	waitFor(t, "open error", func() bool { return h.unit().LastError != "" })
	// The old loop ends with the stop. Only then can the device answer.
	h.replace(probeTargetCfg("lab", 1, 3), func() error {
		p.set(func() { p.openErr = nil })
		return nil
	})
	h.waitConnected()
	n := p.count(p.opens, "lab")
	time.Sleep(150 * time.Millisecond)
	if p.count(p.opens, "lab") != n || !slices.Equal(p.protected("lab"), []int32{1, 3}) || p.overlapped() {
		t.Fatalf("opens %d -> %d, protected %v", n, p.count(p.opens, "lab"), p.protected("lab"))
	}
}

// A driver that ignores its context makes the edit wait: a second target of the same device must not open.
func TestReplaceWaitsForASlowOpen(t *testing.T) {
	g := newGate()
	h, p := startProbe(t, func(*harness) {
		probeNow.Load().set(func() { probeNow.Load().openGate = g })
	}, probeTargetCfg("lab", 1))
	g.awaitEntry(t)
	next := probeTargetCfg("lab", 1, 3)
	committed := false
	done := async(func() error {
		return h.e.ReplaceTarget("lab", &next, func() error { committed = true; return nil })
	})
	stillRuns(t, done, "ReplaceTarget")
	if p.count(p.opens, "lab") != 1 {
		t.Fatal("a second target opened")
	}
	g.Release()
	if err := result(t, done); err != nil || !committed {
		t.Fatal(err)
	}
	h.waitConnected()
	if p.count(p.closes, "lab") != 1 || p.overlapped() || !slices.Equal(p.protected("lab"), []int32{1, 3}) {
		t.Fatalf("closes %d, protected %v", p.count(p.closes, "lab"), p.protected("lab"))
	}
}

// A driver that ignores its context does not block the edits of the other targets for ever. Nothing takes its place
// before it ends.
func TestReplaceWithAStuckDriver(t *testing.T) {
	g := newGate()
	h, p := startProbe(t, func(h *harness) {
		h.opts = append(h.opts, core.WithTimeouts(50*time.Millisecond, 100*time.Millisecond))
		probeNow.Load().set(func() { probeNow.Load().openGate = g })
	}, probeTargetCfg("lab", 1))
	g.awaitEntry(t)
	next := probeTargetCfg("lab", 1, 3)
	for range 2 {
		err := h.e.ReplaceTarget("lab", &next, func() error { t.Error("commit must not run"); return nil })
		if !errors.Is(err, core.ErrDriverStuck) {
			t.Fatal(err)
		}
	}
	if !errors.Is(h.e.TargetProblem("lab"), core.ErrDriverStuck) || h.unit().LastError != core.ErrDriverStuck.Error() || p.count(p.opens, "lab") != 1 {
		t.Fatalf("problem %v, unit %+v", h.e.TargetProblem("lab"), h.unit())
	}
	// Another target can be edited. It does not open, because the fake controller is for one device.
	p.set(func() { p.openErr = errors.New("no such device") })
	h.replace(probeTargetCfg("other", 1), nil)
	if err := h.e.ReplaceTarget("other", nil, nil); err != nil {
		t.Fatal(err)
	}
	p.set(func() { p.openErr = nil })

	// The old config starts again by itself.
	g.Release()
	h.waitConnected()
	if err := h.e.TargetProblem("lab"); err != nil || !slices.Equal(p.protected("lab"), []int32{1}) {
		t.Fatalf("problem %v, protected %v", err, p.protected("lab"))
	}
	h.replace(next, nil)
	waitFor(t, "the new config", func() bool { return slices.Equal(p.protected("lab"), []int32{1, 3}) })
	if err := h.e.TargetProblem("lab"); err != nil || p.overlapped() {
		t.Fatalf("problem %v, overlap %v", err, p.overlapped())
	}
}

// The shutdown does not wait for a stuck driver, also not when an edit waits for it.
func TestCloseWithAStuckDriver(t *testing.T) {
	g, log := newGate(), &lockedBuffer{}
	healthy := probeTargetCfg("other", 1)
	healthy.Options["ports"] = "no number" // it never opens, so it can stop at once
	h, _ := startProbe(t, func(h *harness) {
		h.opts = append(h.opts, core.WithTimeouts(150*time.Millisecond, 150*time.Millisecond))
		h.log = slog.NewTextHandler(log, nil)
		probeNow.Load().set(func() { probeNow.Load().openGate = g })
	}, probeTargetCfg("lab", 1))
	g.awaitEntry(t)
	h.replace(healthy, nil)
	next := probeTargetCfg("lab", 1)
	edit := async(func() error { return h.e.ReplaceTarget("lab", &next, nil) })
	if err := result(t, async(h.e.Close)); err != nil {
		t.Fatal(err)
	}
	if err := result(t, edit); err == nil {
		t.Fatal("the edit must fail")
	}
	for line := range strings.Lines(log.String()) {
		if strings.Contains(line, "does not stop") && strings.Contains(line, "target=other") {
			t.Fatalf("a healthy target is reported: %s", line)
		}
	}
	g.Release()
}

func TestCloseDuringReplace(t *testing.T) {
	h, p := startAdopted(t)
	next := probeTargetCfg("lab", 1, 3)
	var closed <-chan error
	err := h.e.ReplaceTarget("lab", &next, func() error {
		closed = async(h.e.Close)
		stillRuns(t, closed, "Close")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := result(t, closed); err != nil {
		t.Fatal(err)
	}
	p.checkClosed(t)
	if p.count(p.opens, "lab") != 1 {
		t.Fatal("a closed engine must not start a target")
	}
	if err := h.e.ReplaceTarget("lab", &next, nil); !errors.Is(err, core.ErrClosed) {
		t.Fatalf("want ErrClosed, got %v", err)
	}
}

// Before Run, a replace only swaps the targets.
func TestReplaceBeforeRun(t *testing.T) {
	p := newProbe(t)
	h := newHarness(t)
	h.cfg.Targets = []config.Target{probeTargetCfg("lab", 1)}
	e, err := core.New(t.Context(), h.cfg, h.st, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	next := probeTargetCfg("lab", 1, 3)
	if err := e.ReplaceTarget("lab", &next, nil); err != nil {
		t.Fatal(err)
	}
	if p.count(p.opens, "lab") != 0 {
		t.Fatal("nothing may open before Run")
	}
	done := async(func() error { return e.Run(t.Context()) })
	waitFor(t, "open", func() bool { return p.count(p.opens, "lab") == 1 && p.dev("lab") != nil })
	if !slices.Equal(p.protected("lab"), []int32{1, 3}) {
		t.Fatalf("protected %v", p.protected("lab"))
	}
	_ = e.Close()
	_ = result(t, done)
	p.checkClosed(t)
}

// Run, ReplaceTarget, ApprovePlan and Close at the same time. No driver target stays open and no name has two.
func TestReplaceRaces(t *testing.T) {
	p := newProbe(t)
	ctl := newInformCounter(t)
	h := newHarness(t)
	h.cfg.Controller.InformURL = ctl.url
	h.cfg.Targets = []config.Target{probeTargetCfg("lab", 1)}
	for i := range 30 {
		e, err := core.New(t.Context(), h.cfg, h.st, slog.New(slog.DiscardHandler), h.opts...)
		if err != nil {
			t.Fatal(err)
		}
		held := h.heldRow("lab/1")
		var wg sync.WaitGroup
		wg.Go(func() { _ = e.Run(t.Context()) })
		wg.Go(func() {
			for j, next := range []config.Target{probeTargetCfg("lab", 1, 3), probeTargetCfg("b", 1), probeTargetCfg("lab", 1)} {
				err := e.ReplaceTarget(next.Name, &next, func() error {
					if (i+j)%3 == 0 {
						return errCommit
					}
					return nil
				})
				if err != nil && !errors.Is(err, core.ErrClosed) && !errors.Is(err, errCommit) {
					t.Error(err)
				}
			}
			if err := e.ReplaceTarget("b", nil, nil); err != nil && !errors.Is(err, core.ErrClosed) {
				t.Error(err)
			}
		})
		wg.Go(func() {
			for range 3 {
				e.Units()
				_ = e.ApprovePlan(t.Context(), held.ID, "alice") // never succeeds: nothing is pending
			}
		})
		wg.Go(func() {
			time.Sleep(time.Duration(i%10) * time.Millisecond)
			_ = e.Close()
		})
		wg.Wait()
		p.checkClosed(t)
		if t.Failed() {
			return
		}
	}
}

func TestDriverErrorsAreMasked(t *testing.T) {
	const password, token, extra, urlPass = "pass-word-value", "token-value-1234", "extra-value-5678", "url%-pass-value"
	const odd = `odd"value\zq91`
	leak := func(where string) error {
		return fmt.Errorf("%s failed for %s with %s, %s, %s, %s and %q", where, password, token, extra, urlPass, odd, odd)
	}
	secret := probeTargetCfg("lab", 1)
	secret.Credentials.Password = password
	secret.Options["token"] = token
	secret.Options["odd"] = odd
	secret.Options["extra"] = extra
	secret.SecretNames = []string{"extra", "odd"}
	secret.Address = "http://admin:" + urlPass + "@192.0.2.1"

	log := &lockedBuffer{}
	var seen []string
	h, p := startProbe(t, func(h *harness) {
		probeNow.Load().set(func() { probeNow.Load().openErr = leak("open") })
		h.log = slog.NewTextHandler(log, nil)
	}, secret)
	lastError := func(where string) {
		t.Helper()
		waitFor(t, where+" error", func() bool {
			return strings.HasPrefix(h.unit().LastError, where) || strings.Contains(h.unit().LastError, where+" failed")
		})
		seen = append(seen, h.unit().LastError)
	}
	lastError("open")
	p.set(func() { p.openErr = nil })
	h.waitConnected()

	p.set(func() { p.collectErr = leak("collect") })
	waitFor(t, "unhealthy", func() bool { return h.unit().Health == core.HealthUnhealthy })
	lastError("collect")
	p.set(func() { p.collectErr, p.planErr = nil, leak("plan") })
	h.waitConnected()

	errorsBefore := h.count(core.EventError)
	h.ctl.push("v1", demoCfg(t))
	waitFor(t, "planning error", func() bool { return h.count(core.EventError) > errorsBefore })
	errorsBefore = h.count(core.EventError)
	p.set(func() { p.planErr, p.infoErr = nil, leak("info") })
	h.ctl.push("v1b", demoCfg(t))
	waitFor(t, "switch info error", func() bool { return h.count(core.EventError) > errorsBefore })
	p.set(func() { p.infoErr = nil })
	waitFor(t, "held", func() bool { return h.unit().HeldPlanID != 0 })

	p.set(func() { p.applyErr = leak("apply") })
	if err := h.e.ApprovePlan(t.Context(), h.unit().HeldPlanID, "alice"); err != nil {
		t.Fatal(err)
	}
	p.set(func() { p.applyErr, p.changeErr = nil, leak("change").Error() })
	id := h.holdPush("v2", demoCfg(t)+"# again\n")
	if err := h.e.ApprovePlan(t.Context(), id, "alice"); err != nil {
		t.Fatal(err)
	}

	plans, err := h.st.ListPlans(t.Context(), store.PlanFilter{Status: store.PlanFailed})
	if err != nil || len(plans) != 2 {
		t.Fatalf("failed plans %+v %v", plans, err)
	}
	for _, plan := range plans {
		seen = append(seen, fmt.Sprint(plan.Result, plan.CommitErrors))
	}
	evs, err := h.st.ListEvents(t.Context(), "", 500, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		seen = append(seen, ev.Message+fmt.Sprint(ev.Data))
	}
	h.moreInforms()
	l, _ := h.ctl.LastInform()
	seen = append(seen, fmt.Sprint(l.Fields["commit_errors"]), log.String())

	all := strings.Join(seen, "\n")
	for _, v := range []string{password, token, extra, urlPass, "zq91"} {
		if strings.Contains(all, v) {
			t.Errorf("the secret %q is shown", v)
		}
	}
	for _, want := range []string{"collect failed for " + redact.Mask, "plan failed for " + redact.Mask, "apply failed for " + redact.Mask} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q", want)
		}
	}
}

func TestPublish(t *testing.T) {
	h, _ := startAdopted(t)
	ev, err := h.st.InsertEvent(t.Context(), store.Event{Kind: core.EventConfigUpdated, Message: "alice changed lab"})
	if err != nil {
		t.Fatal(err)
	}
	h.e.Publish(ev)
	waitFor(t, "the event", func() bool { return h.count(core.EventConfigUpdated) == 1 })
	evs, err := h.st.ListEvents(t.Context(), "", 500, 0)
	n := 0
	for _, e := range evs {
		if e.Kind == core.EventConfigUpdated {
			n++
		}
	}
	if err != nil || n != 1 {
		t.Fatalf("stored %d times: %v", n, err)
	}
}

func TestCheckTarget(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*config.Target)
		want   string
	}{
		"ok":           {func(*config.Target) {}, ""},
		"driver":       {func(c *config.Target) { c.Driver = "nonexistent" }, "nonexistent"},
		"model":        {func(c *config.Target) { c.Units[0].Model = "NOPE" }, "units[0].model"},
		"gateway":      {func(c *config.Target) { c.Units[0].Model = "UGW3" }, "units[0].model"},
		"access point": {func(c *config.Target) { c.Units[0].Model = "UAL6"; c.Units[0].Ports = config.Ports{} }, ""},
		"access point with ports": {func(c *config.Target) {
			c.Units[0].Model, c.Units[0].Ports = "UAL6", config.Ports{Uplink: 8}
		}, "units[0].ports"},
		"env":        {func(c *config.Target) { c.Credentials.UsernameEnv = "UNIBRIDGE_TEST_NOT_SET" }, "username_env"},
		"same index": {func(c *config.Target) { c.Units = append(c.Units, c.Units[0]) }, "units[1].index"},
	} {
		c := probeTargetCfg("lab", 1)
		tc.change(&c)
		if err := core.CheckTarget(&c); (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

func TestCheckTargetPorts(t *testing.T) {
	for name, tc := range map[string]struct {
		ports config.Ports
		want  []string
	}{
		"ok":              {config.Ports{Uplink: 8, Protected: []int32{1, 8}}, nil},
		"default uplink":  {config.Ports{}, nil},
		"ok map":          {config.Ports{Uplink: 2, Map: map[int32]int32{1: 2, 2: 1}}, nil},
		"uplink":          {config.Ports{Uplink: 9}, []string{"units[0].ports.uplink: port 9"}},
		"protected":       {config.Ports{Protected: []int32{1, 12}}, []string{"units[0].ports.protected: port 12"}},
		"map key":         {config.Ports{Map: map[int32]int32{1: 1, 9: 2}}, []string{"units[0].ports.map: port 9"}},
		"map uplink":      {config.Ports{Map: map[int32]int32{2: 2}}, []string{"uplink port 1 has no entry"}},
		"map device port": {config.Ports{Map: map[int32]int32{1: 1, 2: 3, 4: 3}}, []string{"ports 2 and 4 both use device port 3"}},
	} {
		c := probeTargetCfg("lab")
		c.Units[0].Ports = tc.ports
		c.ApplyDefaults()
		err := core.CheckTargetPorts(&c)
		if (err == nil) != (tc.want == nil) {
			t.Errorf("%s: %v", name, err)
			continue
		}
		for _, w := range tc.want {
			if !strings.Contains(err.Error(), w) || strings.Count(err.Error(), "\n") != 0 {
				t.Errorf("%s: %v, want only %q", name, err, w)
			}
		}
	}
}
