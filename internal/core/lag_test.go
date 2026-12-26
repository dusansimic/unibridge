// SPDX-License-Identifier: BSD-2-Clause

package core_test

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/davidlukac/escp-go/escptest"

	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/sim"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/store"
)

// carried returns the VLANs of a port, also of one with "Allow All".
func carried(cfg *modelv1.SwitchConfig, port int32) []int32 {
	pc := cfg.GetPorts()[port-1]
	ids := slices.Concat(pc.GetUntagged(), pc.GetTagged())
	if pc.GetTagAll() {
		for _, v := range cfg.GetVlans() {
			ids = append(ids, v.GetId())
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// lagHarnesses are the drivers with LAG support.
func lagHarnesses(t *testing.T, test func(t *testing.T, h *harness, config func() *modelv1.SwitchConfig)) {
	t.Run("sim", func(t *testing.T) {
		h := start(t)
		test(t, h, func() *modelv1.SwitchConfig { return h.sim().Config() })
	})
	t.Run("remote", func(t *testing.T) {
		h := newRemoteHarness(t)
		h.launch()
		test(t, h, h.side.dev.Config)
	})
	t.Run("tplink-ess", func(t *testing.T) {
		h := newTPLinkHarness(t, escptest.Start(t))
		h.launch()
		test(t, h, h.freshConfig)
	})
}

// noPortErrors checks that the last push has no commit error for the ports 3 and 4 and for a LAG.
func (h *harness) noPortErrors() {
	h.t.Helper()
	l, _ := h.ctl.LastInform()
	if errs := fmt.Sprint(l.Fields["commit_errors"]); strings.Contains(errs, "switch.port.3") || strings.Contains(errs, "switch.port.4") {
		h.t.Fatalf("commit errors: %v", errs)
	}
}

// A LAG without VLAN limits has all networks: also a new one, and no deleted one.
func TestNetworksOfAnAllowAllLAG(t *testing.T) { lagHarnesses(t, testNetworksOfAnAllowAllLAG) }

func testNetworksOfAnAllowAllLAG(t *testing.T, h *harness, config func() *modelv1.SwitchConfig) {
	h.waitConnected()
	h.pushAndApprove("v1", demoCfg(t))
	want := func(lags int, ids ...int32) {
		t.Helper()
		cfg := config()
		for _, p := range []int32{3, 4} {
			if got := carried(cfg, p); !slices.Equal(got, ids) || cfg.GetPorts()[p-1].GetPvid() != 1 {
				t.Fatalf("port %d has the VLANs %v, want %v: %v", p, got, ids, cfg.GetPorts()[p-1])
			}
		}
		if len(cfg.GetLags()) != lags {
			t.Fatalf("LAGs %v, want %d", cfg.GetLags(), lags)
		}
		h.noPortErrors()
	}
	lag := lagPort(lagPort(demoCfg(t), 3, 1), 4, 1)
	h.pushAndApprove("v2", lag)
	want(1, 1, 10, 20)
	h.pushAndApprove("v3", lag+vlan30)
	want(1, 1, 10, 20, 30)
	h.pushAndApprove("v4", regexp.MustCompile(`(?m)^switch\.vlan\.2\..*\n`).ReplaceAllString(lag+vlan30, ""))
	want(1, 1, 20, 30)
	// The LAG goes away: the ports are normal ports with "Allow All", and then with their own VLANs.
	h.pushAndApprove("v5", withoutLines(withoutLines(demoCfg(t), 3), 4))
	want(0, 1, 10, 20)
	h.pushAndApprove("v6", demoCfg(t))
	if cfg := config(); !slices.Equal(carried(cfg, 3), []int32{10}) || !slices.Equal(carried(cfg, 4), []int32{1}) {
		t.Fatalf("ports 3 and 4: %v %v", cfg.GetPorts()[2], cfg.GetPorts()[3])
	}
}

// wantUnchanged pushes cfg and checks that the ports 3 and 4 stay as they are.
func (h *harness) wantUnchanged(ver, cfg, key string, config func() *modelv1.SwitchConfig) {
	h.t.Helper()
	before := config()
	h.pushAndApprove(ver, cfg)
	after := config()
	for _, i := range []int{2, 3} {
		was, is := proto.CloneOf(before.Ports[i]), proto.CloneOf(after.Ports[i])
		was.SpeedMbps, is.SpeedMbps, was.FullDuplex, is.FullDuplex = nil, nil, nil, nil
		if !proto.Equal(was, is) {
			h.t.Fatalf("%s: port %d is %v, want %v", ver, i+1, is, was)
		}
	}
	h.wantRefused(ver, key)
}

// The driver refuses the LAG after core accepted it. Port 4 of the driver server is protected, and core does not know it.
func TestLAGRefusedByTheDriverServer(t *testing.T) {
	h := newHarness(t)
	dev, err := sim.New(driver.TargetConfig{
		Name: "lab", ProtectedPorts: []int32{1, 4}, Options: map[string]string{"ports": "8", "seed": "1", "link_flap": "0"},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.useSidecar(serveSidecar(t, dev))
	h.launch()
	h.waitConnected()
	h.pushAndApprove("v1", demoCfg(t))
	lag := lagPort(lagPort(demoCfg(t), 3, 1), 4, 1)
	h.wantUnchanged("v2", lag, "switch.port.3.vlan", dev.Config)
	h.wantUnchanged("v3", lag+vlan30, "switch.port.3.lag", dev.Config)
	h.pushAndApprove("v4", disablePort(demoCfg(t), 3))
	h.wantUnchanged("v5", lag, "switch.port.3.status", dev.Config)
}

// The switch refuses a LAG with other speeds when it is written, and the driver refuses a LAG that no group of the switch can have.
func TestLAGRefusedByTPLinkESS(t *testing.T) {
	h := newTPLinkHarness(t, escptest.Start(t))
	h.launch()
	h.waitConnected()
	h.pushAndApprove("v1", demoCfg(t))
	lag := lagPort(lagPort(demoCfg(t), 3, 1), 4, 1) + vlan30
	forced := strings.Replace(lag, "switch.port.4.autoneg=enabled", "switch.port.4.autoneg=disabled\nswitch.port.4.speed=100\nswitch.port.4.duplex=enabled", 1)
	if forced == lag {
		forced = lag + "switch.port.4.autoneg=disabled\nswitch.port.4.speed=100\nswitch.port.4.duplex=enabled\n"
	}
	h.wantUnchanged("v2", forced, "switch.port.3.vlan", h.freshConfig)
	h.wantRefused("v2", "switch.port.3.lag")
	h.wantUnchanged("v3", lagPort(lag, 5, 1), "switch.port.3.lag", h.freshConfig) // ports 3 to 5 are in both groups

	// The cause goes away, so the LAG is made and gets all networks.
	h.pushAndApprove("v4", lag)
	if cfg := h.freshConfig(); len(cfg.GetLags()) != 1 || !slices.Equal(carried(cfg, 3), []int32{1, 10, 20, 30}) {
		t.Fatalf("LAGs %v, port 3 %v", cfg.GetLags(), cfg.GetPorts()[2])
	}
	h.noPortErrors()
}

// UniFi numbers the LAGs, and the ports of a LAG give its group on the switch. A LAG that the switch cannot make must not
// stop the other settings of the push.
func TestLAGGroupsOfTPLinkESS(t *testing.T) {
	h := newTPLinkHarness(t, escptest.Start(t))
	h.launch()
	h.waitConnected()
	h.pushAndApprove("v1", demoCfg(t))
	lags := func(want string) {
		t.Helper()
		var got []string
		for _, l := range h.freshConfig().GetLags() {
			got = append(got, fmt.Sprintf("%d:%v", l.GetId(), l.GetPorts()))
		}
		if fmt.Sprint(got) != want {
			t.Fatalf("LAGs %v, want %v", got, want)
		}
	}
	first := lagPort(lagPort(demoCfg(t), 5, 1), 6, 1)
	h.pushAndApprove("v2", first)
	lags("[2:[5 6]]")
	if got := carried(h.freshConfig(), 5); !slices.Equal(got, []int32{1, 10, 20}) {
		t.Fatalf("port 5 has the VLANs %v", got)
	}
	// The same config again: no plan, and no error.
	plans := len(h.plans(""))
	h.pushAndApprove("v3", first)
	if n := len(h.plans("")); n != plans {
		t.Fatalf("the same config made a plan: %d plans, want %d", n, plans)
	}
	if errs := h.commitErrors(); strings.Contains(errs, "switch.port.5") || strings.Contains(errs, "switch.port.6") {
		t.Fatalf("commit errors: %v", errs)
	}
	// The second LAG gets the ID 2 and ports 3 and 4.
	h.pushAndApprove("v4", lagPort(lagPort(first, 3, 2), 4, 2))
	lags("[1:[3 4] 2:[5 6]]")
	h.noPortErrors()

	// A LAG in ports 4 and 5 is in no group. The new network of the same push is made all the same.
	h.pushAndApprove("v5", demoCfg(t))
	lags("[]")
	h.wantUnchanged("v6", withoutLines(lagPort(lagPort(demoCfg(t), 4, 1), 5, 1), 6)+vlan30, "switch.port.4.lag", h.freshConfig)
	lags("[]")
	if got := carried(h.freshConfig(), 6); !slices.Contains(got, 30) {
		t.Fatalf("the rest of the push is not applied: port 6 has the VLANs %v", got)
	}
}

// The driver knows the ports of the device. The errors must name the ports of UniFi.
func TestErrorOfALAGNamesTheUniFiPorts(t *testing.T) {
	h := newTPLinkHarness(t, escptest.Start(t))
	h.cfg.Targets[0].Units[0].Ports.Map = map[int32]int32{1: 1, 2: 4, 3: 5, 4: 2, 5: 3, 6: 6, 7: 7, 8: 8}
	h.launch()
	h.waitConnected()
	h.pushAndApprove("v1", demoCfg(t))
	h.pushAndApprove("v2", lagPort(lagPort(demoCfg(t), 2, 1), 3, 1))
	h.wantRefused("v2", "switch.port.2.lag")
	l, _ := h.ctl.LastInform()
	const want = "aggregate of the UniFi ports 2,3 (ports 4,5 of the device): refused: the LAG of the ports 4,5 is not made: "
	if errs := fmt.Sprint(l.Fields["commit_errors"]); !strings.Contains(errs, want) {
		t.Fatalf("commit errors: %v", errs)
	}
}

// noLAGVLANs is a driver server that was made before lag_vlans.
type noLAGVLANs struct{ *sim.Sim }

func (d noLAGVLANs) SwitchInfo(ctx context.Context, unit int32) (*modelv1.SwitchInfo, error) {
	info, err := d.Sim.SwitchInfo(ctx, unit)
	if err == nil {
		info.Caps.LagVlans = false
	}
	return info, err
}

// An old driver server can give the VLANs to the ports of a LAG that it refuses. So the ports keep their VLANs, with an error.
func TestLAGWithOldRemoteDriver(t *testing.T) {
	h := newHarness(t)
	dev, err := sim.New(driver.TargetConfig{
		Name: "lab", ProtectedPorts: []int32{1}, Options: map[string]string{"ports": "8", "seed": "1", "link_flap": "0"},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.useSidecar(serveSidecar(t, noLAGVLANs{dev}))
	h.launch()
	h.waitConnected()
	h.pushAndApprove("v1", demoCfg(t))
	h.wantUnchanged("v2", lagPort(lagPort(demoCfg(t), 3, 1), 4, 1)+vlan30, "switch.port.3.vlan", dev.Config)
	limited := strings.Join([]string{
		"switch.vlan.1.port.3.mode=exclude", "switch.vlan.2.port.3.mode=untagged", "switch.vlan.1.port.4.mode=exclude", "switch.vlan.2.port.4.mode=untagged",
	}, "\n") + "\n"
	h.wantUnchanged("v3", withoutLines(withoutLines(lagPort(lagPort(demoCfg(t), 3, 1), 4, 1), 3), 4)+limited, "switch.port.4.vlan", dev.Config)
	if len(dev.Config().GetLags()) != 1 {
		t.Fatal("the LAG must be made")
	}
}

// limitedLAG returns cfg with the ports in a LAG. They keep their VLAN lines.
func limitedLAG(cfg string, id int, ports ...int) string {
	for _, p := range ports {
		opmode := fmt.Sprintf("switch.port.%d.opmode=", p)
		cfg = strings.Replace(cfg, opmode+"switch", fmt.Sprintf("%saggregate\nswitch.port.%d.lag=%d", opmode, p, id), 1)
	}
	return cfg
}

// moved returns cfg with the port in VLAN 10 only. In the demo config, port 3 is in VLAN 10, port 5 in VLAN 20, and each other
// port in VLAN 1, which is the management VLAN.
func moved(cfg string, port int) string {
	return blockAll(cfg, port) + fmt.Sprintf("switch.port.%d.pvid=10\nswitch.vlan.2.port.%d.mode=untagged\n", port, port)
}

func wantLAG(t *testing.T, cfg *modelv1.SwitchConfig, ports ...int32) {
	t.Helper()
	var got []int32
	for _, l := range cfg.GetLags() {
		got = append(got, l.GetPorts()...)
	}
	if !slices.Equal(got, ports) {
		t.Fatalf("LAG ports %v, want %v", got, ports)
	}
}

func TestGateHoldsLAGOfTheMgmtVLAN(t *testing.T) { lagHarnesses(t, testGateHoldsLAGOfTheMgmtVLAN) }

func testGateHoldsLAGOfTheMgmtVLAN(t *testing.T, h *harness, config func() *modelv1.SwitchConfig) {
	h.waitConnected()
	base := moved(demoCfg(t), 2)
	h.pushAndApprove("v1", base)

	// No port of the LAG is in the management VLAN.
	h.ctl.push("v2", limitedLAG(base, 1, 2, 3))
	h.wantApplied("v2")
	wantLAG(t, config(), 2, 3)
	// Port 4 is, and three ports are also a wide change.
	h.ctl.push("v3", limitedLAG(base, 1, 2, 3, 4))
	h.wantHeld("v3", "wide-change", "mgmt-path")
	wantLAG(t, config(), 2, 3)
	h.ctl.push("v4", base)
	h.wantApplied("v4")
	wantLAG(t, config())

	made := limitedLAG(base, 1, 3, 4)
	h.ctl.push("v5", made)
	h.wantHeld("v5", "mgmt-path")
	wantLAG(t, config())
	h.approve(h.held("v5"))
	h.wantApplied("v5")
	wantLAG(t, config(), 3, 4)
	h.noPortErrors()
	// The LAG is in place: it holds no other change.
	h.ctl.push("v6", moved(made, 5))
	h.wantApplied("v6")
	wantLAG(t, config(), 3, 4)
	h.ctl.push("v7", moved(base, 5))
	h.wantHeld("v7", "mgmt-path")
	wantLAG(t, config(), 3, 4)
	h.approve(h.held("v7"))
	wantLAG(t, config())
}

// The switch refuses the LAG at the write. Each push tries it again, needs an approval, and ends.
func TestGateHoldsARefusedLAGWithEachPush(t *testing.T) {
	h := newTPLinkHarness(t, escptest.Start(t))
	h.launch()
	h.waitConnected()
	h.pushAndApprove("v1", demoCfg(t))
	lag := limitedLAG(demoCfg(t), 1, 3, 4)
	forced := lag + "switch.port.4.autoneg=disabled\nswitch.port.4.speed=100\nswitch.port.4.duplex=enabled\n"
	for i, cfg := range []string{forced, forced + vlan30} {
		ver := fmt.Sprintf("v2.%d", i)
		h.ctl.push(ver, cfg)
		h.wantHeld(ver, "mgmt-path")
		h.pushAndApprove(ver, cfg)
		wantLAG(t, h.freshConfig())
		h.wantRefused(ver, "switch.port.3.lag")
	}
	h.ctl.push("v3", lag)
	h.wantHeld("v3", "mgmt-path")
	h.pushAndApprove("v3", lag)
	wantLAG(t, h.freshConfig(), 3, 4)
}

// A LAG of the uplink that was made by hand is not in UniFi. The driver refuses to remove it, so it holds no push.
func TestGateIgnoresTheLAGOfAProtectedPort(t *testing.T) {
	sw := escptest.Start(t)
	h := newTPLinkHarness(t, sw)
	h.cfg.Targets[0].Units[0].Gate.MaxPorts = 3
	h.launch()
	h.waitConnected()
	h.pushAndApprove("v1", demoCfg(t))
	sw.EnableRows(escptest.TLVType(4608), []byte{1, 0, 0, 0, 0b11}, []byte{2, 0, 0, 0, 0}) // LAG 1: ports 1 and 2
	h.ctl.push("v2", moved(demoCfg(t), 5))
	h.wantApplied("v2")
	h.wantRefused("v2", "switch.port.1.lag")
	wantLAG(t, h.freshConfig(), 1, 2)
}

func TestHeldLAGAfterARestart(t *testing.T) {
	h, d := startDevice(t, "1", nil)
	lag := limitedLAG(pushed(t), 1, 3, 4)
	h.ctl.push("v2", lag)
	h.wantHeld("v2", "mgmt-path")
	held, n := h.held("v2"), h.plannings()
	h = h.restart()
	waitFor(t, "v2 planned again", func() bool { return h.plannings() > n })
	h.approve(held) // fails when the restart made another plan
	h.wantApplied("v2")
	wantLAG(t, d.Config(), 3, 4)

	// The controller goes back while the removal is held: nothing is left to do.
	h.ctl.push("v3", demoCfg(t))
	h.wantHeld("v3", "mgmt-path")
	h.ctl.push("v4", lag)
	h.wantApplied("v4")
	wantLAG(t, d.Config(), 3, 4)
}

func TestGateHoldsLAGWithUnknownMgmtVLAN(t *testing.T) {
	h, d := startDevice(t, "1", errors.ErrUnsupported)
	lag := limitedLAG(demoCfg(t), 1, 3, 4)
	h.ctl.push("v2", lag)
	h.wantHeld("v2", "mgmt-path")
	h.approve(h.held("v2"))
	h.ctl.push("v3", strings.NewReplacer(enable7...).Replace(lag))
	h.wantApplied("v3")
	wantLAG(t, d.Config(), 3, 4)
}

// Without the current ports, the gate does not know if the LAG carries the management VLAN.
func TestFailedPortReadHoldsLAG(t *testing.T) {
	tc := probeTargetCfg("lab", 1)
	tc.UnhealthyAfter = 1 << 20
	h, p := startProbe(t, nil, tc)
	h.waitConnected()
	base := moved(demoCfg(t), 2)
	h.pushAndApprove("v1", base)
	fail := func(err error) {
		p.mu.Lock()
		p.collectErr = err
		p.mu.Unlock()
	}
	fail(errors.New("device is busy"))
	h.ctl.push("v2", limitedLAG(base, 1, 2, 3))
	h.wantHeld("v2", "mgmt-path")
	fail(nil)
	h.ctl.push("v3", limitedLAG(base, 1, 2, 3))
	h.wantApplied("v3")
}

func TestAutoApproveOfALAG(t *testing.T) {
	h := newHarness(t)
	h.cfg.Targets[0].Units[0].Gate.AutoApprove = []string{"mgmt-path"}
	h.launch()
	h.waitConnected()
	h.pushAndApprove("v1", demoCfg(t))
	h.ctl.push("v2", limitedLAG(demoCfg(t), 1, 3, 4))
	h.wantApplied("v2")
	wantLAG(t, h.sim().Config(), 3, 4)
	if n := len(h.plans(store.PlanAutoApplied)); n != 1 {
		t.Fatalf("%d automatic plans, want 1", n)
	}
}
