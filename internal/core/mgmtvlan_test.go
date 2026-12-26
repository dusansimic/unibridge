// SPDX-License-Identifier: BSD-2-Clause

package core_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dusansimic/unibridge/internal/core"
	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/sim"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/store"
)

// device is a sim switch that keeps its state when the engine restarts, as a real switch does.
type device struct {
	*sim.Sim
	readErr   atomic.Pointer[error] // what CurrentSystem returns instead of the settings
	failed    atomic.Int32          // CurrentSystem calls that returned readErr
	noMgmtCap atomic.Bool           // report no mgmt_vlan capability
	noUnitSys atomic.Bool           // the unit does not list the system facet, the target does
}

func (d *device) Describe(ctx context.Context) (*modelv1.TargetInfo, error) {
	info, err := d.Sim.Describe(ctx)
	if err == nil && d.noUnitSys.Load() {
		info.Units[0].Facets = []modelv1.Facet{modelv1.Facet_FACET_SWITCH}
	}
	return info, err
}

func (d *device) SwitchInfo(ctx context.Context, unit int32) (*modelv1.SwitchInfo, error) {
	info, err := d.Sim.SwitchInfo(ctx, unit)
	if err == nil && d.noMgmtCap.Load() {
		info.Caps.MgmtVlan = false
	}
	return info, err
}

func (d *device) CurrentSystem(ctx context.Context, unit int32) (*modelv1.SystemConfig, error) {
	if err := d.readErr.Load(); err != nil {
		d.failed.Add(1)
		return nil, *err
	}
	return d.Sim.CurrentSystem(ctx, unit)
}

func (d *device) failRead(err error) { d.readErr.Store(&err) }

// simDevice is the device that the driver "simdevice" opens, with or without its system facet.
var (
	simDevice     atomic.Pointer[device]
	driverNoFacet atomic.Bool
)

func init() {
	driver.Register("simdevice", "sim device that outlives the engine", func(context.Context, driver.TargetConfig) (driver.Target, error) {
		d := simDevice.Load()
		if driverNoFacet.Load() {
			return noSystem{Target: d, SwitchFacet: d}, nil
		}
		return d, nil
	})
}

// startDevice runs an engine with a new device and applies the demo config with the given
// management VLAN as the first push "v1".
func startDevice(t *testing.T, mgmtVLAN string, readErr error) (*harness, *device) {
	t.Helper()
	h := &harness{t: t, ctl: newPushController(t), dir: t.TempDir()}
	h.cfg = testConfig(t, h.ctl.URL(), filepath.Join(h.dir, "fail"))
	h.cfg.Targets[0].Driver = "simdevice"
	s, err := sim.New(driver.TargetConfig{
		Name: "lab", ProtectedPorts: []int32{1}, Options: map[string]string{"seed": "1", "link_flap": "0"},
	})
	if err != nil {
		t.Fatal(err)
	}
	d := &device{Sim: s}
	if readErr != nil {
		d.failRead(readErr)
	}
	simDevice.Store(d)
	if h.st, err = store.OpenSQLite(t.Context(), filepath.Join(h.dir, "u.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.st.Close() })
	h.opts = []core.Option{core.WithInformInterval(15 * time.Millisecond), core.WithRetryDelay(50 * time.Millisecond)}
	h.launch()
	h.waitConnected()

	h.ctl.push("v1", mgmtCfg(t, mgmtVLAN))
	waitFor(t, "first push held", func() bool { return h.unit().HeldPlanID != 0 })
	if err := h.e.ApprovePlan(t.Context(), h.unit().HeldPlanID, "alice"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "v1 reported", func() bool { return h.ctl.reported() == "v1" })
	return h, d
}

// restart stops the engine and starts a new one with the same database and device.
func (h *harness) restart() *harness {
	h.t.Helper()
	h.shutdown()
	h2 := &harness{t: h.t, ctl: h.ctl, dir: h.dir, cfg: h.cfg, st: h.st, opts: h.opts, side: h.side}
	h2.launch()
	h2.waitConnected()
	return h2
}

// waitDecided waits until the push ver is held or applied. An older plan can still be held at that time: a restart
// does not release it.
func (h *harness) waitDecided(ver string) {
	h.t.Helper()
	waitFor(h.t, ver+" decided", func() bool {
		return h.ctl.reported() == ver ||
			slices.ContainsFunc(h.plans(store.PlanHeld), func(p store.Plan) bool { return p.CfgVersion == ver })
	})
}

// wantHeld waits for the held plan of a push and checks the gate reasons.
func (h *harness) wantHeld(ver string, reasons ...string) {
	h.t.Helper()
	h.waitDecided(ver)
	// The new plan is stored before the old one is dropped, and the unit shows its ID after that.
	var held []store.Plan
	waitFor(h.t, ver+": one held plan", func() bool {
		held = h.plans(store.PlanHeld)
		return len(held) == 0 || len(held) == 1 && h.unit().HeldPlanID == held[0].ID
	})
	if len(held) != 1 || held[0].CfgVersion != ver || !slices.Equal(held[0].GateReasons, reasons) {
		h.t.Fatalf("push %s: want a held plan with reasons %v, got %+v", ver, reasons, held)
	}
}

// wantApplied waits until a push is applied without a hold.
func (h *harness) wantApplied(ver string) {
	h.t.Helper()
	h.waitDecided(ver)
	if held := h.plans(store.PlanHeld); len(held) != 0 {
		h.t.Fatalf("push %s must not be held: %+v", ver, held)
	}
}

// mgmtCfg is the demo config with another management VLAN and replaced lines (old, new, ...).
func mgmtCfg(t *testing.T, mgmtVLAN string, oldnew ...string) string {
	t.Helper()
	r := append([]string{"switch.managementvlan=1\n", "switch.managementvlan=" + mgmtVLAN + "\n"}, oldnew...)
	return strings.NewReplacer(r...).Replace(demoCfg(t))
}

// Port 4 is an untagged port of VLAN 1. Two of these changes add one tagged VLAN to it. Port 5 is only in VLAN 20, and
// port 7 is disabled.
var (
	addVLAN10 = []string{"switch.vlan.2.port.4.mode=exclude", "switch.vlan.2.port.4.mode=tagged"}
	addVLAN20 = []string{"switch.vlan.3.port.4.mode=exclude", "switch.vlan.3.port.4.mode=tagged"}
	disable5  = []string{"switch.port.5.status=enabled", "switch.port.5.status=disabled"}
	enable7   = []string{"switch.port.7.status=disabled", "switch.port.7.status=enabled"}
)

func TestRestartKeepsMgmtVLAN(t *testing.T) {
	h, d := startDevice(t, "20", nil)
	if v := d.SystemConfig().GetMgmtVlan(); v != 20 {
		t.Fatalf("management VLAN on the device: %d", v)
	}
	h = h.restart()
	// This must be the first push after the restart: an applied push could set the value again.
	h.ctl.push("v2", mgmtCfg(t, "20", addVLAN20...))
	h.wantHeld("v2", "mgmt-path")
	// A VLAN that is not the management VLAN stays a small change.
	h.ctl.push("v3", mgmtCfg(t, "20", addVLAN10...))
	waitFor(t, "v3 reported", func() bool { return h.ctl.reported() == "v3" })
	if n := len(h.plans(store.PlanHeld)); n != 0 {
		t.Fatalf("v3 must not be held: %d held plans", n)
	}
}

// The target lists the system facet and the switch unit does not. The driver also says that it cannot set the management
// VLAN: this does not mean that it is VLAN 1.
func TestUnitWithoutSystemFacetHoldsVLANChanges(t *testing.T) {
	h, d := startDevice(t, "20", nil)
	d.noUnitSys.Store(true)
	d.noMgmtCap.Store(true)
	h = h.restart()
	h.ctl.push("v2", mgmtCfg(t, "20", addVLAN20...))
	h.wantHeld("v2", "mgmt-path")
}

// A target that has a management VLAN but no facet to read it: the gate must not assume VLAN 1.
func TestMissingSystemFacetHoldsVLANChanges(t *testing.T) {
	h, d := startDevice(t, "20", nil)
	driverNoFacet.Store(true)
	t.Cleanup(func() { driverNoFacet.Store(false) })
	h = h.restart()
	h.ctl.push("v2", mgmtCfg(t, "20", addVLAN20...))
	h.wantHeld("v2", "mgmt-path")

	// A driver that declares no management VLAN setting (as tplink-ess) keeps VLAN 1.
	d.noMgmtCap.Store(true)
	h = h.restart()
	h.ctl.push("v3", mgmtCfg(t, "1", addVLAN10...))
	h.wantApplied("v3")
}

// Someone can change the switch while unibridge runs. The gate uses the value of the device.
func TestMgmtVLANChangedOnTheDevice(t *testing.T) {
	h, d := startDevice(t, "1", nil)
	p, err := d.PlanSystem(t.Context(), 1, &modelv1.SystemConfig{MgmtVlan: 20})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.ApplySystem(t.Context(), 1, p); err != nil {
		t.Fatal(err)
	}
	// The push has no management VLAN, so only the membership change can hold it.
	h.ctl.push("v2", strings.Replace(mgmtCfg(t, "1", addVLAN20...), "switch.managementvlan=1\n", "", 1))
	h.wantHeld("v2", "mgmt-path")
}

// A driver without the read must not make the gate assume VLAN 1.
func TestUnsupportedMgmtVLANReadHoldsVLANChanges(t *testing.T) {
	h, _ := startDevice(t, "20", errors.ErrUnsupported)
	h.ctl.push("v2", mgmtCfg(t, "20", enable7...))
	h.wantApplied("v2")
	h.ctl.push("v3", mgmtCfg(t, "20", append(slices.Clone(enable7), addVLAN10...)...))
	h.wantHeld("v3", "mgmt-path")
	h.ctl.push("v4", mgmtCfg(t, "20", append(slices.Clone(enable7), disable5...)...))
	h.wantHeld("v4", "mgmt-path")
}

// A failed read stops the plan, also right after a restart. The push is tried again later.
func TestFailedMgmtVLANReadRetriesThePush(t *testing.T) {
	h, d := startDevice(t, "20", nil)
	applies := d.Applies()
	d.failRead(errors.New("device is busy"))
	h = h.restart()
	h.ctl.push("v2", mgmtCfg(t, "20", addVLAN20...))
	n := d.failed.Load()
	waitFor(t, "more failed attempts", func() bool { return h.count(core.EventError) >= 1 && d.failed.Load() >= n+3 })
	h.waitCount(core.EventError, 1)
	if h.ctl.reported() != "v1" || h.unit().HeldPlanID != 0 || d.Applies() != applies {
		t.Fatalf("the push must wait: reported %v, applies %d", h.ctl.reported(), d.Applies())
	}
	d.readErr.Store(nil)
	h.wantHeld("v2", "mgmt-path")
}

// Without the current ports, the gate does not know which VLANs a disabled port carries. It must hold the plan.
func TestFailedPortReadHoldsPortDisable(t *testing.T) {
	tc := probeTargetCfg("lab", 1)
	tc.UnhealthyAfter = 1 << 20
	h, p := startProbe(t, nil, tc)
	h.waitConnected()
	h.firstPush()
	p.mu.Lock()
	p.collectErr = errors.New("device is busy")
	p.mu.Unlock()
	h.ctl.push("v2", mgmtCfg(t, "1", disable5...))
	h.wantHeld("v2", "mgmt-path")

	// Port 5 is not in the management VLAN, so the same push is a small change when the read works.
	p.mu.Lock()
	p.collectErr = nil
	p.mu.Unlock()
	h.ctl.push("v3", mgmtCfg(t, "1", disable5...))
	h.wantApplied("v3")
}
