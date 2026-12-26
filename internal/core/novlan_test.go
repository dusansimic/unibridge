// SPDX-License-Identifier: BSD-2-Clause

package core_test

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/davidlukac/escp-go/escptest"

	"github.com/dusansimic/unibridge/internal/core"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/redact"
	"github.com/dusansimic/unibridge/internal/store"
)

// blockAll returns cfg with every VLAN blocked on the port.
func blockAll(cfg string, port int) string {
	return regexp.MustCompile(fmt.Sprintf(`(?m)^(switch\.vlan\.\d+\.port\.%d\.mode)=.*$`, port)).ReplaceAllString(cfg, "$1=exclude")
}

// pushAndApprove pushes cfg, approves the plan if the gate holds it, and waits until the unit reports the version.
func (h *harness) pushAndApprove(ver, cfg string) {
	h.t.Helper()
	h.ctl.push(ver, cfg)
	waitFor(h.t, ver+" reported", func() bool {
		id := h.unit().HeldPlanID
		// The plan of an older push can still be the held one for a short time.
		if slices.ContainsFunc(h.plans(store.PlanHeld), func(p store.Plan) bool { return p.ID == id && p.CfgVersion == ver }) {
			if err := h.e.ApprovePlan(h.t.Context(), id, "alice"); err != nil {
				h.t.Fatal(err)
			}
		}
		return h.ctl.reported() == ver
	})
}

// freshConfig returns the settings that the device has now. A collect that runs already can have read the ports before the
// last push, so this waits for the second new snapshot.
func (h *harness) freshConfig() *modelv1.SwitchConfig {
	h.t.Helper()
	var snap *modelv1.SwitchSnapshot
	since := time.Now()
	for range 2 {
		waitFor(h.t, "a new snapshot", func() bool {
			snap = h.unit().Snapshot
			return snap != nil && snap.GetAt().AsTime().After(since)
		})
		since = snap.GetAt().AsTime()
	}
	return snap.GetConfig()
}

// wantRefused checks that the admin and the controller see that the push did not change the key. The admin sees it in
// the plan, or in the event of a push that has nothing to change.
func (h *harness) wantRefused(ver, key string) {
	h.t.Helper()
	// The engine reports the cfgversion before it saves the event.
	waitFor(h.t, "a plan or an event that names "+key, func() bool {
		if slices.ContainsFunc(h.plans(""), func(p store.Plan) bool {
			return p.CfgVersion == ver && slices.ContainsFunc(p.CommitErrors, func(e store.CommitError) bool { return strings.HasPrefix(e.Key, key) })
		}) {
			return true
		}
		evs, err := h.st.ListEvents(h.t.Context(), "lab/1", 100, 0)
		if err != nil {
			h.t.Fatal(err)
		}
		return slices.ContainsFunc(evs, func(e store.Event) bool {
			return e.Kind == core.EventPlanApplied && e.Data["cfgversion"] == ver &&
				strings.Contains(fmt.Sprint(redact.Map(e.Data)["refused"]), key)
		})
	})
	if l, _ := h.ctl.LastInform(); !strings.Contains(fmt.Sprint(l.Fields["commit_errors"]), key) {
		h.t.Fatalf("commit_errors must name %s: %v", key, l.Fields["commit_errors"])
	}
}

func TestBlockAllVLANs(t *testing.T) { inBothModes(t, testBlockAllVLANs) }

func testBlockAllVLANs(t *testing.T, h *harness) {
	h.waitConnected()
	h.pushAndApprove("v1", demoCfg(t))

	// Port 3 is only in VLAN 10, so the change is small.
	cfg := blockAll(demoCfg(t), 3)
	h.ctl.push("v2", cfg)
	waitFor(t, "v2 reported", func() bool { return h.ctl.reported() == "v2" })
	auto := h.plans(store.PlanAutoApplied)
	if len(auto) != 1 || auto[0].CfgVersion != "v2" || h.unit().HeldPlanID != 0 {
		t.Fatalf("auto plans %+v", auto)
	}
	wantNoVLAN(t, h.sim().Config().Ports[2])
	if l, _ := h.ctl.LastInform(); strings.Contains(fmt.Sprint(l.Fields["commit_errors"]), "switch.port.3") {
		t.Fatalf("commit errors: %v", l.Fields["commit_errors"])
	}

	// Port 2 is in the management VLAN.
	h.ctl.push("v3", blockAll(cfg, 2))
	waitFor(t, "held", func() bool { return h.unit().HeldPlanID != 0 })
	held := h.plans(store.PlanHeld)
	if len(held) != 1 || !slices.Contains(held[0].GateReasons, "mgmt-path") {
		t.Fatalf("held plans %+v", held)
	}
	if pc := h.sim().Config().Ports[1]; !slices.Equal(pc.GetUntagged(), []int32{1}) {
		t.Fatalf("a held plan must not change port 2: %v", pc)
	}
	h.pushAndApprove("v3", blockAll(cfg, 2))
	wantNoVLAN(t, h.sim().Config().Ports[1])

	// And back.
	h.pushAndApprove("v4", demoCfg(t))
	for i, vlan := range map[int]int32{1: 1, 2: 10} {
		if pc := h.sim().Config().Ports[i]; pc.GetNoVlan() || pc.GetPvid() != vlan || !slices.Equal(pc.GetUntagged(), []int32{vlan}) {
			t.Fatalf("port %d must be in VLAN %d again: %v", i+1, vlan, pc)
		}
	}
}

func wantNoVLAN(t *testing.T, pc *modelv1.PortConfig) {
	t.Helper()
	if !pc.GetNoVlan() || pc.GetTagAll() || pc.Pvid != nil || len(pc.GetUntagged())+len(pc.GetTagged()) != 0 {
		t.Fatalf("the port must be in no VLAN: %v", pc)
	}
}

// UniFi sends this when a user disables a port, and also when a user blocks all VLANs of a port.
func disableWithoutLines(cfg string, port int) string {
	cfg = strings.Replace(cfg, fmt.Sprintf("switch.port.%d.status=enabled", port), fmt.Sprintf("switch.port.%d.status=disabled", port), 1)
	return withoutLines(cfg, port)
}

// withoutLines returns cfg without the VLAN lines of the port.
func withoutLines(cfg string, port int) string {
	return regexp.MustCompile(fmt.Sprintf(`(?m)^switch\.(vlan\.\d+\.port\.%d\.mode|port\.%d\.pvid)=.*\n`, port, port)).ReplaceAllString(cfg, "")
}

func TestDisabledPort(t *testing.T) { inBothModes(t, testDisabledPort) }

func testDisabledPort(t *testing.T, h *harness) {
	h.waitConnected()
	h.pushAndApprove("v1", demoCfg(t))

	// Port 3 is only in VLAN 10.
	cfg := disableWithoutLines(demoCfg(t), 3)
	h.ctl.push("v2", cfg)
	h.wantApplied("v2")
	pc := h.sim().Config().Ports[2]
	wantNoVLAN(t, pc)
	if pc.GetEnabled() {
		t.Fatal("port 3 must be disabled")
	}

	// Port 4 is in the management VLAN.
	h.ctl.push("v3", disableWithoutLines(cfg, 4))
	h.wantHeld("v3", "mgmt-path")
	if !h.sim().Config().Ports[3].GetEnabled() {
		t.Fatal("a held plan must not disable port 4")
	}
	// The same with VLAN lines: only the enable changes.
	h.ctl.push("v4", strings.Replace(cfg, "switch.port.4.status=enabled", "switch.port.4.status=disabled", 1))
	h.wantHeld("v4", "mgmt-path")
}

func TestRefusedLAGAddsNoVLAN(t *testing.T) { inBothModes(t, testRefusedLAGAddsNoVLAN) }

func testRefusedLAGAddsNoVLAN(t *testing.T, h *harness) {
	h.waitConnected()
	h.pushAndApprove("v1", demoCfg(t))
	before := h.sim().Config().Ports[3]

	// An aggregate of one port is refused by each driver. UniFi sends no VLAN lines for an aggregate with all VLANs.
	lag := strings.Replace(demoCfg(t), "switch.port.4.opmode=switch", "switch.port.4.opmode=aggregate\nswitch.port.4.lag=1", 1)
	lag = withoutLines(lag, 4)
	h.pushAndApprove("v2", lag+vlan30)
	if after := h.sim().Config().Ports[3]; !proto.Equal(before, after) {
		t.Fatalf("port 4 is %v, want %v", after, before)
	}
	h.wantRefused("v2", "switch.port.4.") // .lag or .opmode: the bridge knows no aggregates
}

// mirrorPort returns cfg with the port as the destination of a mirror session, in the way that UniFi sends it: without
// VLAN lines. An empty source gives no mirror_port key.
func mirrorPort(cfg string, port int, source string) string {
	opmode := fmt.Sprintf("switch.port.%d.opmode=", port)
	lines := opmode + "mirror"
	if source != "" {
		lines += fmt.Sprintf("\nswitch.port.%d.mirror_port=%s", port, source)
	}
	return withoutLines(strings.Replace(cfg, opmode+"switch", lines, 1), port)
}

const vlan30 = "switch.vlan.4.id=30\nswitch.vlan.4.mode=tagged\nswitch.vlan.4.status=enabled\n"

// refusedMirrors are pushes with a mirror session on port 3 that each driver refuses. Port 1 is protected.
func refusedMirrors(t *testing.T) map[string]string {
	return map[string]string{
		"protected source": mirrorPort(demoCfg(t), 3, "1"),
		"no source":        mirrorPort(demoCfg(t), 3, ""),
		"own port":         mirrorPort(demoCfg(t), 3, "3"),
		"unknown source":   mirrorPort(demoCfg(t), 3, "99"),
		"second session":   mirrorPort(mirrorPort(demoCfg(t), 2, "4"), 3, "5"),
	}
}

func TestRefusedMirrorAddsNoVLAN(t *testing.T) { inBothModes(t, testRefusedMirrorAddsNoVLAN) }

func testRefusedMirrorAddsNoVLAN(t *testing.T, h *harness) {
	h.waitConnected()
	h.pushAndApprove("v1", demoCfg(t))
	before := h.sim().Config().Ports[2]
	if !slices.Equal(before.GetUntagged(), []int32{10}) {
		t.Fatalf("port 3 is %v", before)
	}
	for name, cfg := range refusedMirrors(t) {
		ver := strings.ReplaceAll(name, " ", "-")
		h.pushAndApprove(ver, cfg+vlan30)
		if after := h.sim().Config().Ports[2]; !proto.Equal(before, after) {
			t.Fatalf("%s: port 3 is %v, want %v", name, after, before)
		}
		h.wantRefused(ver, "switch.port.3.") // .mirror_port or .opmode: the bridge knows no mirror
	}
}

func TestMirrorPortIsInNoVLAN(t *testing.T) {
	h := start(t)
	h.waitConnected()
	h.pushAndApprove("v1", demoCfg(t))
	h.ctl.push("v2", mirrorPort(demoCfg(t), 3, "5"))
	h.wantApplied("v2")
	cfg := h.sim().Config()
	if m := cfg.GetMirror(); m.GetDestination() != 3 || !slices.Equal(m.GetSources(), []int32{5}) {
		t.Fatalf("mirror %v", m)
	}
	wantNoVLAN(t, cfg.Ports[2])

	// Without the session, the port gets its VLANs again.
	h.ctl.push("v3", demoCfg(t))
	h.wantApplied("v3")
	cfg = h.sim().Config()
	if pc := cfg.Ports[2]; cfg.GetMirror().GetDestination() != 0 || pc.GetNoVlan() || pc.GetPvid() != 10 || !slices.Equal(pc.GetUntagged(), []int32{10}) {
		t.Fatalf("mirror %v, port 3 %v", cfg.GetMirror(), pc)
	}

	// Port 4 is in the management VLAN, and a mirror port leaves it.
	h.ctl.push("v4", mirrorPort(demoCfg(t), 4, "5"))
	h.wantHeld("v4", "mgmt-path")
}

// The TL-SG108E driver cannot put a port in no VLAN. A mirror port, accepted or refused, keeps its VLANs.
func TestMirrorOnTPLinkESS(t *testing.T) {
	sw := escptest.Start(t)
	h := newTPLinkHarness(t, sw)
	h.launch()
	h.waitConnected()
	h.pushAndApprove("v1", demoCfg(t))
	config := h.freshConfig
	wantPort3 := func(name string, cfg *modelv1.SwitchConfig) {
		t.Helper()
		if pc := cfg.GetPorts()[2]; pc.GetPvid() != 10 || !slices.Equal(pc.GetUntagged(), []int32{10}) || len(pc.GetTagged()) != 0 {
			t.Fatalf("%s: port 3 must be only in VLAN 10: %v", name, pc)
		}
	}
	for name, push := range refusedMirrors(t) {
		ver := strings.ReplaceAll(name, " ", "-")
		h.pushAndApprove(ver, push+vlan30)
		wantPort3(name, config())
		h.wantRefused(ver, "switch.port.3.")
	}

	h.pushAndApprove("v2", mirrorPort(demoCfg(t), 3, "5")+vlan30)
	cfg := config()
	if m := cfg.GetMirror(); m.GetDestination() != 3 || !slices.Equal(m.GetSources(), []int32{5}) {
		t.Fatalf("mirror %v", m)
	}
	wantPort3("accepted", cfg)

	// Only the mirror changes on a port that has the management VLAN 1 as a tagged VLAN. The gate must see it.
	trunk := strings.NewReplacer("switch.vlan.1.port.4.mode=untagged", "switch.vlan.1.port.4.mode=tagged",
		"switch.vlan.2.port.4.mode=exclude", "switch.vlan.2.port.4.mode=untagged").Replace(demoCfg(t))
	h.pushAndApprove("v3", trunk)
	writes := sw.WriteCount()
	h.ctl.push("v4", mirrorPort(trunk, 4, "5"))
	h.wantHeld("v4", "mgmt-path")
	if n := sw.WriteCount() - writes; n != 0 {
		t.Fatalf("%d writes for a held plan", n)
	}
}

// The port of the refused LAG has no change of its own, so only the delete of the VLAN shows the danger.
func TestDeleteOfTheMgmtVLANIsHeld(t *testing.T) {
	h, d := startDevice(t, "20", nil)
	h.cfg.Targets[0].Units[0].Gate.AutoApprove = []string{"vlan-removal"}
	h = h.restart()
	cfg := strings.Replace(mgmtCfg(t, "20"), "switch.port.5.opmode=switch", "switch.port.5.opmode=aggregate\nswitch.port.5.lag=1", 1)
	cfg = regexp.MustCompile(`(?m)^switch\.vlan\.3\..*\n`).ReplaceAllString(cfg, "")
	h.ctl.push("v2", withoutLines(cfg, 5))
	h.wantHeld("v2", "mgmt-path")
	if pc := d.Config().Ports[4]; !slices.Equal(pc.GetUntagged(), []int32{20}) {
		t.Fatalf("port 5 must stay in VLAN 20: %v", pc)
	}
}

// oldDriver is a driver that was made before no_vlan: when old is set, it does not list the capability and does not
// know the field.
type oldDriver struct {
	switchDevice
	old     atomic.Bool
	planErr atomic.Bool
}

type switchDevice interface {
	testDevice
	SwitchInfo(context.Context, int32) (*modelv1.SwitchInfo, error)
	CollectPorts(context.Context, int32) (*modelv1.SwitchSnapshot, error)
	PlanPorts(context.Context, int32, *modelv1.SwitchConfig) (*modelv1.SwitchPlan, error)
	ApplyPorts(context.Context, int32, *modelv1.SwitchPlan) (*modelv1.ApplyResult, error)
	CurrentSystem(context.Context, int32) (*modelv1.SystemConfig, error)
	PlanSystem(context.Context, int32, *modelv1.SystemConfig) (*modelv1.SystemPlan, error)
	ApplySystem(context.Context, int32, *modelv1.SystemPlan) (*modelv1.ApplyResult, error)
}

func (d *oldDriver) SwitchInfo(ctx context.Context, unit int32) (*modelv1.SwitchInfo, error) {
	info, err := d.switchDevice.SwitchInfo(ctx, unit)
	if err == nil && d.old.Load() {
		info.Caps.PortNoVlan = false
	}
	return info, err
}

func (d *oldDriver) PlanPorts(ctx context.Context, unit int32, desired *modelv1.SwitchConfig) (*modelv1.SwitchPlan, error) {
	if d.planErr.Load() {
		return nil, errors.New("plan failed")
	}
	if d.old.Load() {
		desired = proto.Clone(desired).(*modelv1.SwitchConfig)
		for _, pc := range desired.GetPorts() {
			pc.NoVlan = false
		}
	}
	return d.switchDevice.PlanPorts(ctx, unit, desired)
}

func TestBlockAllVLANsWithOldRemoteDriver(t *testing.T) {
	for _, tc := range []struct {
		name    string
		replace bool // the old driver starts while unibridge runs
	}{{"from the start", false}, {"after a downgrade", true}} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			side := startSidecar(t)
			dev := &oldDriver{switchDevice: side.dev.(switchDevice)}
			dev.old.Store(!tc.replace)
			side.stop()
			side.dev = dev
			side.start()
			h.useSidecar(side)
			h.launch()
			h.waitConnected()
			h.pushAndApprove("v1", demoCfg(t))
			if tc.replace {
				side.stop()
				dev.old.Store(true)
				side.start()
			}
			before, applies := dev.Config(), dev.Applies()
			h.pushAndApprove("v2", blockAll(demoCfg(t), 3))
			h.wantRefused("v2", "switch.port.3.vlan")
			if !proto.Equal(before, dev.Config()) || dev.Applies() != applies {
				t.Fatal("the push must not write to the device")
			}
		})
	}
}

// A plan for a newer driver is not for an older one.
func TestApprovalAfterDowngradeOfTheDriver(t *testing.T) {
	h := newHarness(t)
	side := startSidecar(t)
	dev := &oldDriver{switchDevice: side.dev.(switchDevice)}
	side.stop()
	side.dev = dev
	side.start()
	h.useSidecar(side)
	h.launch()
	h.waitConnected()
	h.pushAndApprove("v1", demoCfg(t))
	h.ctl.push("v2", blockAll(demoCfg(t), 2))
	h.wantHeld("v2", "mgmt-path")
	id := h.unit().HeldPlanID

	dev.old.Store(true)
	dev.planErr.Store(true) // the push cannot be planned again for some time, so the old plan stays held
	before, applies := dev.Config(), dev.Applies()
	for i := range 2 {
		if err := h.e.ApprovePlan(t.Context(), id, "alice"); !errors.Is(err, core.ErrStalePlan) {
			t.Fatalf("approval %d: %v", i+1, err)
		}
	}
	dev.planErr.Store(false)
	waitFor(t, "v2 reported", func() bool { return h.ctl.reported() == "v2" })
	h.wantRefused("v2", "switch.port.2.vlan")
	if !proto.Equal(before, dev.Config()) || dev.Applies() != applies {
		t.Fatal("the plan must not write to the device")
	}
}

// The TL-SG108E driver cannot put a port in no VLAN, so the push is reported and the switch stays as it is.
func TestBlockAllVLANsOnTPLinkESS(t *testing.T) {
	sw := escptest.Start(t)
	h := newTPLinkHarness(t, sw)
	h.launch()
	h.waitConnected()
	h.pushAndApprove("v1", demoCfg(t))
	before := sw.WriteCount()
	if before == 0 {
		t.Fatal("the first push must write to the switch")
	}
	h.pushAndApprove("v2", blockAll(demoCfg(t), 3))
	h.wantRefused("v2", "switch.port.3.vlan")
	if writes := sw.WriteCount() - before; writes != 0 {
		t.Fatalf("%d writes for a push that is refused", writes)
	}
	snap := h.unit().Snapshot
	if pc := snap.GetConfig().GetPorts()[2]; pc.GetPvid() != 10 || !slices.Equal(pc.GetUntagged(), []int32{10}) {
		t.Fatalf("port 3 must stay in VLAN 10: %v", pc)
	}

	// The refusal is only for port 3: another port of the same push changes.
	h.ctl.push("v2a", strings.Replace(blockAll(demoCfg(t), 3), "switch.port.5.status=enabled", "switch.port.5.status=disabled", 1))
	h.wantApplied("v2a")
	h.wantRefused("v2a", "switch.port.3.vlan")
	waitFor(t, "port 5 disabled", func() bool { return !h.unit().Snapshot.GetConfig().GetPorts()[4].GetEnabled() })

	// A disabled port keeps its VLANs, and a port of VLAN 1 is not disabled without approval.
	h.ctl.push("v2b", disableWithoutLines(demoCfg(t), 3))
	h.wantApplied("v2b")
	waitFor(t, "port 3 disabled", func() bool { return !h.unit().Snapshot.GetConfig().GetPorts()[2].GetEnabled() })
	if pc := h.unit().Snapshot.GetConfig().GetPorts()[2]; !slices.Equal(pc.GetUntagged(), []int32{10}) || len(pc.GetTagged()) != 0 {
		t.Fatalf("port 3 must keep its VLANs: %v", pc)
	}
	// Port 3 still has VLAN 10. A push that blocks it must not open the port again.
	writes := sw.WriteCount()
	h.ctl.push("v2b2", blockAll(demoCfg(t), 3))
	h.wantApplied("v2b2")
	h.wantRefused("v2b2", "switch.port.3.vlan")
	if n := sw.WriteCount() - writes; n != 0 {
		t.Fatalf("%d writes for a disabled port that must stay disabled", n)
	}
	h.ctl.push("v2c", disableWithoutLines(demoCfg(t), 4))
	h.wantHeld("v2c", "mgmt-path")
	h.pushAndApprove("v2d", demoCfg(t))

	// UniFi deletes network 10, and port 3 has no other VLAN. The switch must keep both.
	del := blockAll(demoCfg(t), 3)
	del = regexp.MustCompile(`(?m)^switch\.vlan\.2\..*\n`).ReplaceAllString(del, "")
	h.ctl.push("v3", del)
	waitFor(t, "held", func() bool { return h.unit().HeldPlanID != 0 })
	id := h.unit().HeldPlanID
	if err := h.e.ApprovePlan(t.Context(), id, "alice"); err != nil {
		t.Fatal(err)
	}
	var p store.Plan
	waitFor(t, "a result of the plan", func() bool {
		var err error
		if p, err = h.st.GetPlan(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		return p.Status != store.PlanHeld && len(p.Result.GetResults()) > 0
	})
	if !slices.ContainsFunc(p.Result.GetResults(), func(r *modelv1.ChangeResult) bool {
		return !r.GetOk() && strings.Contains(r.GetError(), "port 3 would be in no VLAN")
	}) {
		t.Fatalf("results %v", p.Result.GetResults())
	}
}
