// SPDX-License-Identifier: BSD-2-Clause

package core_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/davidlukac/escp-go/escptest"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// taggedOnly returns the demo config with native network "none" on port 3 and VLAN 20 as its only tagged VLAN. In the demo
// config, port 3 is an access port of VLAN 10.
func taggedOnly(t *testing.T) string {
	t.Helper()
	return strings.NewReplacer("switch.port.3.pvid=10\n", "",
		"switch.vlan.2.port.3.mode=untagged", "switch.vlan.2.port.3.mode=exclude",
		"switch.vlan.3.port.3.mode=exclude", "switch.vlan.3.port.3.mode=tagged").Replace(demoCfg(t))
}

func (h *harness) commitErrors() string {
	l, _ := h.ctl.LastInform()
	return fmt.Sprint(l.Fields["commit_errors"])
}

func wantTaggedOnly(t *testing.T, pc *modelv1.PortConfig) {
	t.Helper()
	if len(pc.GetUntagged()) != 0 || !slices.Equal(pc.GetTagged(), []int32{20}) {
		t.Fatalf("port 3 must be only a tagged port of VLAN 20: %v", pc)
	}
}

func TestTaggedOnlyPort(t *testing.T) { inBothModes(t, testTaggedOnlyPort) }

func testTaggedOnlyPort(t *testing.T, h *harness) {
	h.waitConnected()
	h.pushAndApprove("v1", demoCfg(t))
	h.pushAndApprove("v2", taggedOnly(t))
	pc := h.sim().Config().Ports[2]
	wantTaggedOnly(t, pc)
	if pc.Pvid != nil {
		t.Fatalf("untagged frames get into VLAN %d", pc.GetPvid())
	}
	if e := h.commitErrors(); strings.Contains(e, "switch.port.3") {
		t.Fatalf("commit errors: %s", e)
	}
	h.pushAndApprove("v3", demoCfg(t))
	if pc := h.sim().Config().Ports[2]; pc.GetPvid() != 10 || !slices.Equal(pc.GetUntagged(), []int32{10}) {
		t.Fatalf("port 3 must be in VLAN 10 again: %v", pc)
	}
}

// It is not known if the TL-SG108E drops the untagged frames of such a port. So the push has an error for it, and all that
// the switch can do is done.
func TestTaggedOnlyPortOnTPLinkESS(t *testing.T) {
	sw := escptest.Start(t)
	h := newTPLinkHarness(t, sw)
	h.launch()
	h.waitConnected()
	h.pushAndApprove("v1", demoCfg(t))
	// The snapshot can be older than the apply, so wait for the state and do not read it once.
	waitPort := func(port int, what string, ok func(*modelv1.PortConfig) bool) {
		t.Helper()
		waitFor(t, fmt.Sprintf("port %d: %s", port, what), func() bool {
			ports := h.unit().Snapshot.GetConfig().GetPorts()
			return len(ports) >= port && ok(ports[port-1])
		})
	}
	trunk := func(vlans ...int32) func(*modelv1.PortConfig) bool {
		return func(pc *modelv1.PortConfig) bool {
			return pc.GetEnabled() && len(pc.GetUntagged()) == 0 && slices.Equal(pc.GetTagged(), vlans)
		}
	}

	// Port 5 changes in the same push.
	cfg := strings.Replace(taggedOnly(t), "switch.port.5.status=enabled", "switch.port.5.status=disabled", 1)
	h.pushAndApprove("v2", cfg)
	h.wantRefused("v2", "switch.port.3.pvid")
	waitPort(3, "only tagged in VLAN 20", trunk(20))
	waitPort(5, "disabled, the error of port 3 must not stop this", func(pc *modelv1.PortConfig) bool { return !pc.GetEnabled() })

	// The same settings again: nothing to write, and the error stays.
	writes := sw.WriteCount()
	h.pushAndApprove("v3", cfg+"# again\n")
	h.wantRefused("v3", "switch.port.3.pvid")
	if n := sw.WriteCount() - writes; n != 0 || h.unit().HeldPlanID != 0 {
		t.Fatalf("%d writes, held plan %d", n, h.unit().HeldPlanID)
	}

	// The port still works as a trunk: it can be disabled and enabled, and its tagged VLANs change.
	h.pushAndApprove("v4", strings.Replace(cfg, "switch.port.3.status=enabled", "switch.port.3.status=disabled", 1))
	waitPort(3, "disabled", func(pc *modelv1.PortConfig) bool { return !pc.GetEnabled() })
	if e := h.commitErrors(); strings.Contains(e, "switch.port.3") {
		t.Fatalf("a disabled port drops all frames: %s", e)
	}
	h.pushAndApprove("v5", strings.Replace(cfg, "switch.vlan.2.port.3.mode=exclude", "switch.vlan.2.port.3.mode=tagged", 1))
	h.wantRefused("v5", "switch.port.3.pvid")
	waitPort(3, "enabled and tagged in the VLANs 10 and 20", trunk(10, 20))

	// With a native network, the error is gone.
	h.pushAndApprove("v6", demoCfg(t))
	waitPort(3, "an access port of VLAN 10", func(pc *modelv1.PortConfig) bool {
		return pc.GetPvid() == 10 && slices.Equal(pc.GetUntagged(), []int32{10}) && len(pc.GetTagged()) == 0
	})
	if e := h.commitErrors(); strings.Contains(e, "switch.port.3") {
		t.Fatalf("commit errors: %s", e)
	}
}

// oldTaggedDriver was made before port_tagged_only.
type oldTaggedDriver struct{ switchDevice }

func (d oldTaggedDriver) SwitchInfo(ctx context.Context, unit int32) (*modelv1.SwitchInfo, error) {
	info, err := d.switchDevice.SwitchInfo(ctx, unit)
	if err == nil {
		info.Caps.PortTaggedOnly = false
	}
	return info, err
}

// An older driver server can keep the PVID, so the push must not be silent.
func TestTaggedOnlyPortWithOldRemoteDriver(t *testing.T) {
	h := newHarness(t)
	side := startSidecar(t)
	side.stop()
	side.dev = oldTaggedDriver{side.dev.(switchDevice)}
	side.start()
	h.useSidecar(side)
	h.launch()
	h.waitConnected()
	h.pushAndApprove("v1", demoCfg(t))
	h.pushAndApprove("v2", taggedOnly(t))
	h.wantRefused("v2", "switch.port.3.pvid")
	wantTaggedOnly(t, h.sim().Config().Ports[2])
}
