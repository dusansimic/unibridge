// SPDX-License-Identifier: BSD-2-Clause

package core_test

import (
	"context"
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
	if errs := fmt.Sprint(l.Fields["commit_errors"]); strings.Contains(errs, "switch.port.3") || strings.Contains(errs, "switch.port.4") || strings.Contains(errs, "switch.lag") {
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
	h.wantUnchanged("v3", lag+vlan30, "switch.lag", dev.Config)
	h.pushAndApprove("v4", disablePort(demoCfg(t), 3))
	h.wantUnchanged("v5", lag, "switch.port.3.status", dev.Config)
}

// The switch refuses a LAG with other speeds when it is written, and the driver refuses a LAG that does not exist in the plan.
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
	h.wantRefused("v2", "switch.lag")
	noGroup := strings.NewReplacer("switch.port.3.lag=1", "switch.port.3.lag=3", "switch.port.4.lag=1", "switch.port.4.lag=3").Replace(lag)
	h.wantUnchanged("v3", noGroup, "switch", h.freshConfig)

	// The cause goes away, so the LAG is made and gets all networks.
	h.pushAndApprove("v4", lag)
	if cfg := h.freshConfig(); len(cfg.GetLags()) != 1 || !slices.Equal(carried(cfg, 3), []int32{1, 10, 20, 30}) {
		t.Fatalf("LAGs %v, port 3 %v", cfg.GetLags(), cfg.GetPorts()[2])
	}
	h.noPortErrors()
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
