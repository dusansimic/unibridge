// SPDX-License-Identifier: BSD-2-Clause

package core_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/dusansimic/unibridge/internal/config"
	"github.com/dusansimic/unibridge/internal/driver/mikrotik"
	"github.com/dusansimic/unibridge/internal/driver/mikrotik/mikrotiktest"
	"github.com/dusansimic/unibridge/internal/store"
)

// TestMikroTikPush runs the engine with the mikrotik driver and a fake device: a held first push is approved and
// written, and the same push again makes no new plan. Then UniFi blocks all VLANs of one port and disables another one.
func TestMikroTikPush(t *testing.T) {
	d := mikrotiktest.Start(t)
	d.DefaultLayout()
	t.Setenv("UB_TEST_ROS_USER", d.Username)
	t.Setenv("UB_TEST_ROS_PASS", d.Password)

	h := newHarness(t)
	tc := &h.cfg.Targets[0]
	tc.Driver, tc.Address, tc.Options = mikrotik.Name, d.URL(), nil
	tc.Credentials = config.Credentials{UsernameEnv: "UB_TEST_ROS_USER", PasswordEnv: "UB_TEST_ROS_PASS"}
	h.launch()
	h.waitConnected()

	h.ctl.push("v1", demoCfg(t))
	waitFor(t, "held plan", func() bool { return h.unit().HeldPlanID != 0 })
	held := h.plans(store.PlanHeld)
	if len(held) != 1 || !contains(held[0].GateReasons, "first-push") {
		t.Fatalf("held plans %+v", held)
	}
	if w := d.Writes(); len(w) != 0 {
		t.Fatalf("writes while held: %v", w)
	}
	if err := h.e.ApprovePlan(t.Context(), held[0].ID, "alice"); err != nil {
		t.Fatal(err)
	}
	got, err := h.st.GetPlan(t.Context(), held[0].ID)
	if err != nil || got.Status != store.PlanApplied {
		t.Fatalf("plan %+v %v", got, err)
	}

	for vlan, port := range map[int]string{10: "ether3", 20: "ether5"} {
		if _, ok := d.Row(vlan); !ok {
			t.Fatalf("no VLAN table entry %d", vlan)
		}
		if p, _ := d.Port(port); p.PVID != vlan {
			t.Fatalf("%s: %+v, want PVID %d", port, p, vlan)
		}
	}
	if p, _ := d.Port("ether7"); !p.Disabled {
		t.Fatal("port 7 is not disabled")
	}
	// The push tags the uplink with VLANs 10 and 20, but it is protected. VLAN 99 is the device's own.
	if p, _ := d.Port("ether1"); p.PVID != 1 || p.Disabled {
		t.Fatalf("protected port changed: %+v", p)
	}
	for _, r := range d.Rows() {
		if r.VLANIDs != "99" && slices.Contains(r.Tagged, "ether1") {
			t.Fatalf("the protected port is in %+v", r)
		}
	}
	if r, ok := d.Row(99); !ok || !slices.Equal(r.Tagged, []string{"bridge", "ether1"}) || len(r.Untagged) != 0 {
		t.Fatalf("VLAN 99 changed: %+v", r)
	}
	waitFor(t, "v1 reported", func() bool { return h.ctl.reported() == "v1" })

	d.ResetWrites()
	plans := len(h.plans(""))
	h.ctl.push("v2", demoCfg(t)+"# the same push again\n")
	waitFor(t, "v2 reported", func() bool { return h.ctl.reported() == "v2" })
	if h.unit().HeldPlanID != 0 || len(h.plans("")) != plans || len(d.Writes()) != 0 {
		t.Fatalf("the same push again: held %d, plans %d, writes %v", h.unit().HeldPlanID, len(h.plans("")), d.Writes())
	}

	h.pushAndApprove("v3", disableWithoutLines(blockAll(demoCfg(t), 3), 5))
	for _, port := range []string{"ether3", "ether5"} {
		if p, _ := d.Port(port); p.FrameTypes != "admit-only-vlan-tagged" || !p.IngressFiltering || p.Disabled != (port == "ether5") {
			t.Fatalf("%s: %+v, want no VLAN", port, p)
		}
		for _, r := range d.Rows() {
			if slices.Contains(r.Tagged, port) || slices.Contains(r.Untagged, port) {
				t.Fatalf("%s is still in %+v", port, r)
			}
		}
	}
	if l, _ := h.ctl.LastInform(); strings.Contains(fmt.Sprint(l.Fields["commit_errors"]), "switch.port.3") {
		t.Fatalf("commit errors: %v", l.Fields["commit_errors"])
	}
	h.pushAndApprove("v3a", taggedOnly(t))
	if p, _ := d.Port("ether3"); p.FrameTypes != "admit-only-vlan-tagged" || strings.Contains(h.commitErrors(), "switch.port.3") {
		t.Fatalf("ether3 must drop untagged frames: %+v, commit errors %s", p, h.commitErrors())
	}
	h.pushAndApprove("v4", demoCfg(t))
	for port, vlan := range map[string]int{"ether3": 10, "ether5": 20} {
		if p, _ := d.Port(port); p.PVID != vlan || p.FrameTypes != "admit-all" || p.Disabled {
			t.Fatalf("%s: %+v, want PVID %d", port, p, vlan)
		}
	}
}
