// SPDX-License-Identifier: BSD-2-Clause

package core_test

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/davidlukac/escp-go/escptest"

	"github.com/dusansimic/unibridge/internal/core"
	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/remote"
	"github.com/dusansimic/unibridge/internal/driver/serve"
	"github.com/dusansimic/unibridge/internal/driver/sim"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// lagPort returns cfg with the port in the aggregate, in the way that UniFi sends it for "Allow All": without VLAN lines.
func lagPort(cfg string, port, lag int) string {
	opmode := fmt.Sprintf("switch.port.%d.opmode=", port)
	return withoutLines(strings.Replace(cfg, opmode+"switch", fmt.Sprintf("%saggregate\nswitch.port.%d.lag=%d", opmode, port, lag), 1), port)
}

func disablePort(cfg string, port int) string {
	key := fmt.Sprintf("switch.port.%d.status=", port)
	return strings.Replace(cfg, key+"enabled", key+"disabled", 1)
}

// refusedEnables are pushes that enable port 3 with a setting that each driver refuses. Port 1 is protected.
func refusedEnables(t *testing.T) map[string]string {
	cfg := demoCfg(t)
	out := map[string]string{
		"lag of one port":       lagPort(cfg, 3, 1),
		"lag without id":        lagPort(cfg, 3, 0),
		"lag with uplink":       lagPort(lagPort(cfg, 1, 1), 3, 1),
		"lag with vlan lines":   strings.Replace(cfg, "switch.port.3.opmode=switch", "switch.port.3.opmode=aggregate", 1),
		"only refused vlans":    withoutLines(cfg, 3) + "switch.vlan.9.port.3.mode=tagged\n",
		"only a bad vlan value": withoutLines(cfg, 3) + "switch.vlan.1.port.3.mode=sideways\n",
	}
	for name, push := range refusedMirrors(t) {
		out["mirror, "+name] = push
	}
	return out
}

// wantStaysClosed sends pushes while port 3 is disabled in VLAN 10. None of them may change it, and each one must say why.
// Then it sends a normal enable.
func (h *harness) wantStaysClosed(pushes map[string]string, config func() *modelv1.SwitchConfig) {
	h.t.Helper()
	before := config().GetPorts()[2]
	if before.GetEnabled() || !slices.Equal(before.GetUntagged(), []int32{10}) {
		h.t.Fatalf("port 3 must be disabled in VLAN 10: %v", before)
	}
	for name, push := range pushes {
		ver := strings.NewReplacer(" ", "-", ",", "").Replace(name)
		h.pushAndApprove(ver, push)
		if after := config().GetPorts()[2]; !proto.Equal(before, after) {
			h.t.Fatalf("%s: port 3 is %v, want %v", name, after, before)
		}
		h.wantRefused(ver, "switch.port.3.status")
	}
	h.pushAndApprove("normal", demoCfg(h.t))
	if pc := config().GetPorts()[2]; !pc.GetEnabled() || !slices.Equal(pc.GetUntagged(), []int32{10}) || pc.GetPvid() != 10 {
		h.t.Fatalf("a normal enable must work: %v", pc)
	}
	if l, _ := h.ctl.LastInform(); strings.Contains(fmt.Sprint(l.Fields["commit_errors"]), "switch.port.3.") {
		h.t.Fatalf("commit errors: %v", l.Fields["commit_errors"])
	}
}

func TestRefusedSettingKeepsPortClosed(t *testing.T) {
	inBothModes(t, testRefusedSettingKeepsPortClosed)
}

func testRefusedSettingKeepsPortClosed(t *testing.T, h *harness) {
	h.waitConnected()
	h.pushAndApprove("v1", disablePort(demoCfg(t), 3))
	h.wantStaysClosed(refusedEnables(t), h.sim().Config)

	// The refusal does not close a port that is open.
	h.pushAndApprove("v3", lagPort(demoCfg(t), 3, 1))
	if !h.sim().Config().Ports[2].GetEnabled() {
		t.Fatal("port 3 must stay enabled")
	}
	h.wantRefused("v3", "switch.port.3.")
	if l, _ := h.ctl.LastInform(); strings.Contains(fmt.Sprint(l.Fields["commit_errors"]), "switch.port.3.status") {
		t.Fatalf("an open port is not closed: %v", l.Fields["commit_errors"])
	}
}

// The TL-SG108E keeps the VLANs of a port that UniFi blocks, so the port can have them for a long time.
func TestPortStaysClosedOnTPLinkESS(t *testing.T) {
	h := newTPLinkHarness(t, escptest.Start(t))
	h.launch()
	h.waitConnected()
	config := h.freshConfig
	h.pushAndApprove("v1", demoCfg(t))
	h.pushAndApprove("v2", disableWithoutLines(demoCfg(t), 3))
	pushes := refusedEnables(t)
	pushes["all blocked"] = blockAll(demoCfg(t), 3)
	pushes["accepted mirror"] = mirrorPort(demoCfg(t), 3, "5")
	h.wantStaysClosed(pushes, config)

	// The way out that the message names: a normal port first, and then the mirror port.
	h.pushAndApprove("v3", mirrorPort(demoCfg(t), 3, "5"))
	cfg := config()
	if pc := cfg.GetPorts()[2]; !pc.GetEnabled() || cfg.GetMirror().GetDestination() != 3 {
		t.Fatalf("port 3 %v, mirror %v", pc, cfg.GetMirror())
	}
	if l, _ := h.ctl.LastInform(); strings.Contains(fmt.Sprint(l.Fields["commit_errors"]), "switch.port.3.") {
		t.Fatalf("commit errors: %v", l.Fields["commit_errors"])
	}

	// An accepted aggregate with "Allow All" enables its ports when UniFi has all their VLANs.
	disabled := disableWithoutLines(demoCfg(t), 3)
	lag := lagPort(lagPort(demoCfg(t), 3, 1), 4, 1)
	h.pushAndApprove("v4", disabled)
	h.pushAndApprove("v5", lag)
	if cfg := config(); !cfg.GetPorts()[2].GetEnabled() || len(cfg.GetLags()) != 1 {
		t.Fatalf("port 3 %v, aggregates %v", cfg.GetPorts()[2], cfg.GetLags())
	}

	// UniFi deletes network 10. The switch keeps it for port 3, so the aggregate must not open the port.
	h.pushAndApprove("v5a", demoCfg(t))
	h.pushAndApprove("v6", disabled)
	h.pushAndApprove("v7", regexp.MustCompile(`(?m)^switch\.vlan\.2\..*\n`).ReplaceAllString(lag, ""))
	if pc := config().GetPorts()[2]; pc.GetEnabled() || !slices.Equal(pc.GetUntagged(), []int32{10}) {
		t.Fatalf("port 3 must stay disabled in VLAN 10: %v", pc)
	}
	h.wantRefused("v7", "switch.port.3.status")
}

// Core must know if a port is disabled before it can report it. Until it does, the push waits.
func TestFailedPortReadHoldsUpThePlan(t *testing.T) {
	h := newHarness(t)
	s, err := sim.New(driver.TargetConfig{Name: "lab", ProtectedPorts: []int32{1}, Options: map[string]string{"seed": "1", "link_flap": "0"}})
	if err != nil {
		t.Fatal(err)
	}
	d := &unreadable{Sim: s}
	srv := httptest.NewServer(serve.NewHandler(d, ""))
	t.Cleanup(srv.Close)
	tc := &h.cfg.Targets[0]
	tc.Driver, tc.Address, tc.Options = remote.Name, srv.URL, nil
	tc.UnhealthyAfter = 1 << 20 // the unit must stay connected
	h.launch()
	h.waitConnected()
	h.pushAndApprove("v1", disablePort(demoCfg(t), 3))
	applies := d.Applies()

	d.fail.Store(true)
	h.ctl.push("v2", lagPort(demoCfg(t), 3, 1))
	h.waitCount(core.EventError, 1)
	if h.ctl.reported() != "v1" || d.Applies() != applies {
		t.Fatalf("the push must wait: reported %v", h.ctl.reported())
	}
	d.fail.Store(false)
	waitFor(t, "v2 reported", func() bool { return h.ctl.reported() == "v2" })
	h.wantRefused("v2", "switch.port.3.status")
	if d.Config().Ports[2].GetEnabled() {
		t.Fatal("port 3 must stay disabled")
	}
}

// unreadable is a sim switch that can fail to read its ports.
type unreadable struct {
	*sim.Sim
	fail atomic.Bool
}

func (d *unreadable) CollectPorts(ctx context.Context, unit int32) (*modelv1.SwitchSnapshot, error) {
	if d.fail.Load() {
		return nil, errors.New("the ports cannot be read")
	}
	return d.Sim.CollectPorts(ctx, unit)
}

// On a device that can remove the VLANs of a port, a disabled port can become a mirror port or a port of an aggregate.
func TestAcceptedSettingOpensPort(t *testing.T) {
	h := start(t)
	h.waitConnected()
	h.pushAndApprove("v1", disablePort(demoCfg(t), 3))
	h.pushAndApprove("v2", mirrorPort(demoCfg(t), 3, "5"))
	pc := h.sim().Config().Ports[2]
	wantNoVLAN(t, pc)
	if !pc.GetEnabled() {
		t.Fatal("the mirror port must be enabled")
	}
	h.pushAndApprove("v3", disablePort(demoCfg(t), 3))
	h.pushAndApprove("v4", lagPort(lagPort(demoCfg(t), 3, 1), 4, 1))
	if cfg := h.sim().Config(); !cfg.Ports[2].GetEnabled() || len(cfg.GetLags()) != 1 {
		t.Fatalf("port 3 %v, aggregates %v", cfg.Ports[2], cfg.GetLags())
	}
}
