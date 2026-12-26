// SPDX-License-Identifier: BSD-2-Clause

package class

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// A push enables port 3, which is disabled, in each combination of its mode, its VLAN lines and the capabilities of the
// device. The port may be open after the push only when UniFi allows each VLAN that it has then. Else it stays
// disabled, and it has a commit error that says so.
func TestPushNeverOpensAPortWithBlockedVLANs(t *testing.T) {
	const refused = "refused"
	const oldDriver = "old driver" // it cannot set the VLANs of a LAG with "Allow All"
	modes := []struct {
		name, kind string // of the setting: "", "aggregate", "mirror", oldDriver or refused
		lines      []string
		change     func(*UnitContext)
	}{
		{name: "switch"},
		{name: "LAG", kind: "aggregate", lines: []string{"3.opmode=aggregate", "3.lag=1", "4.opmode=aggregate", "4.lag=1"}},
		{name: "LAG with an old driver", kind: oldDriver, lines: []string{"3.opmode=aggregate", "3.lag=1", "4.opmode=aggregate", "4.lag=1"}, change: func(uc *UnitContext) { uc.Caps.LagVlans = false }},
		{name: "LAG not supported", kind: refused, lines: []string{"3.opmode=aggregate", "3.lag=1", "4.opmode=aggregate", "4.lag=1"}, change: func(uc *UnitContext) { uc.Caps.LagStatic = false }},
		{name: "LAG without id", kind: refused, lines: []string{"3.opmode=aggregate"}},
		{name: "LAG of one port", kind: refused, lines: []string{"3.opmode=aggregate", "3.lag=1"}},
		{name: "LAG with a protected port", kind: refused, lines: []string{"3.opmode=aggregate", "3.lag=1", "8.opmode=aggregate", "8.lag=1"}},
		{name: "mirror", kind: "mirror", lines: []string{"3.opmode=mirror", "3.mirror_port=4"}},
		{name: "mirror not supported", kind: refused, lines: []string{"3.opmode=mirror", "3.mirror_port=4"}, change: func(uc *UnitContext) { uc.Caps.Mirror = false }},
		{name: "mirror without source", kind: refused, lines: []string{"3.opmode=mirror"}},
		{name: "mirror of itself", kind: refused, lines: []string{"3.opmode=mirror", "3.mirror_port=3"}},
		{name: "mirror of an unknown port", kind: refused, lines: []string{"3.opmode=mirror", "3.mirror_port=99"}},
		{name: "second mirror", kind: refused, lines: []string{"2.opmode=mirror", "2.mirror_port=4", "3.opmode=mirror", "3.mirror_port=5"}},
		{name: "mirror of a protected port", kind: refused, lines: []string{"3.opmode=mirror", "3.mirror_port=8"}},
	}
	// The VLAN lines of port 3. Slot 1 is VLAN 1 and slot 2 is VLAN 20. VLAN 10 is only on the device.
	vlanLines := []struct {
		name    string
		modes   map[int]string
		allowed []int32
	}{
		{name: "no lines", allowed: []int32{1, 20}},
		{name: "all blocked", modes: map[int]string{1: "exclude", 2: "exclude"}},
		{name: "only refused", modes: map[int]string{1: "sideways", 9: "tagged"}},
		{name: "blocked and refused", modes: map[int]string{1: "exclude", 9: "tagged"}},
		{name: "VLAN 1", modes: map[int]string{1: "untagged", 2: "exclude"}, allowed: []int32{1}},
		{name: "VLAN 20", modes: map[int]string{1: "exclude", 2: "tagged"}, allowed: []int32{20}},
	}
	devices := []struct {
		name string
		caps func(*modelv1.Capabilities)
		have []int32 // the VLANs of port 3 before the push
	}{
		{"keeps VLAN 10", func(*modelv1.Capabilities) {}, []int32{10}},
		{"keeps VLAN 20", func(*modelv1.Capabilities) {}, []int32{20}},
		{"port_no_vlan", func(c *modelv1.Capabilities) { c.PortNoVlan = true }, []int32{10}},
		{"no 802.1Q", func(c *modelv1.Capabilities) { c.Vlan_8021Q, c.Pvid = false, false }, []int32{1}},
	}
	opened, closed := 0, 0
	for _, dev := range devices {
		for _, mode := range modes {
			for _, vl := range vlanLines {
				for _, status := range []string{"enabled", "disabled"} {
					name := strings.Join([]string{dev.name, mode.name, vl.name, status}, "/")
					uc := ctx8()
					uc.PortMap.Protected = []int32{8}
					dev.caps(uc.Caps)
					if mode.change != nil {
						mode.change(&uc)
					}
					push := []string{
						"switch.vlan.1.id=1", "switch.vlan.1.mode=untagged", "switch.vlan.2.id=20", "switch.vlan.2.mode=tagged",
						"switch.port.3.status=" + status,
					}
					for _, l := range mode.lines {
						push = append(push, "switch.port."+l)
					}
					for slot, m := range vl.modes {
						push = append(push, fmt.Sprintf("switch.vlan.%d.port.3.mode=%s", slot, m))
					}
					p := parse(t, uc, push...)
					cur := []*modelv1.PortConfig{{Index: 3, Enabled: ptr(false), Untagged: dev.have}}
					errs := KeepClosed(p.Switch, snapOf(cur...), uc)
					pc := portOf(t, p.Switch, 3)
					if pc.Enabled == nil && !NeedsCurrentPorts(p.Switch, uc) {
						t.Errorf("%s: core would not ask for the reason", name)
					}

					allowed := vl.allowed
					if mode.kind == refused || mode.kind == "mirror" && vl.modes == nil {
						allowed = nil // UniFi did not say which VLANs the port has without the setting; a mirror port needs none
					}
					after := dev.have
					switch {
					case pc.GetNoVlan():
						after = nil
					case pc.GetTagAll():
						after = []int32{1, 20}
					case !membershipUnset(pc):
						after = slices.Concat(pc.GetUntagged(), pc.GetTagged())
					}
					extra := slices.ContainsFunc(after, func(id int32) bool { return !slices.Contains(allowed, id) })
					reported := slices.ContainsFunc(errs, func(e CommitError) bool { return e.Key == "switch.port.3.status" })
					switch {
					case status == "disabled":
						if pc.Enabled == nil || pc.GetEnabled() || len(errs) != 0 {
							t.Errorf("%s: the push must only disable the port: %v, %v", name, pc, errs)
						}
					case pc.GetEnabled():
						opened++
						if extra {
							t.Errorf("%s: the port is open with the VLANs %v, UniFi allows %v", name, after, allowed)
						}
						if reported {
							t.Errorf("%s: an open port is reported as closed: %v", name, errs)
						}
					default:
						closed++
						if !reported || len(errs) != 1 {
							t.Errorf("%s: the port stays closed, errors %v", name, errs)
						}
						if !extra && mode.kind != refused && vl.name != "only refused" && (mode.kind != oldDriver || vl.modes != nil) {
							t.Errorf("%s: a normal enable must work: %v", name, p.Rejected)
						}
					}

					// A port that is open now stays open, and there is nothing to report.
					cur[0].Enabled = ptr(true)
					if errs := KeepClosed(parse(t, uc, push...).Switch, snapOf(cur...), uc); len(errs) != 0 {
						t.Errorf("%s: errors for an open port: %v", name, errs)
					}
				}
			}
		}
	}
	if opened == 0 || closed == 0 {
		t.Fatalf("%d opened, %d closed", opened, closed)
	}
}

// snapOf is a device with the VLANs 1, 10 and 20.
func snapOf(ports ...*modelv1.PortConfig) *modelv1.SwitchSnapshot {
	return &modelv1.SwitchSnapshot{Config: &modelv1.SwitchConfig{Vlans: []*modelv1.Vlan{{Id: 1}, {Id: 10}, {Id: 20}}, Ports: ports}}
}

// A driver can report only in the port state that a port is disabled.
func TestKeepClosedReadsThePortState(t *testing.T) {
	uc := ctx8()
	for _, enabled := range []bool{false, true} {
		snap := snapOf(&modelv1.PortConfig{Index: 3})
		snap.Ports = []*modelv1.PortState{{Index: 2}, {Index: 3, Enabled: enabled}}
		errs := KeepClosed(parse(t, uc, "switch.vlan.1.id=1", "switch.port.3.opmode=aggregate").Switch, snap, uc)
		if (len(errs) == 0) != enabled {
			t.Errorf("enabled %v: %v", enabled, errs)
		}
	}
}

func TestKeepClosedReasons(t *testing.T) {
	vlans := []string{"switch.vlan.1.id=1", "switch.vlan.1.mode=untagged", "switch.vlan.2.id=20", "switch.vlan.2.mode=tagged"}
	lag := []string{"switch.port.3.opmode=aggregate", "switch.port.3.lag=1", "switch.port.4.opmode=aggregate", "switch.port.4.lag=1"}
	for _, tc := range []struct {
		name  string
		lines []string
		have  *modelv1.PortConfig
		want  string // part of the message, empty: the push enables the port
	}{
		{"refused", lag[:1], &modelv1.PortConfig{Untagged: []int32{10}}, "see the other errors"},
		{"mirror", []string{"switch.port.3.opmode=mirror", "switch.port.3.mirror_port=4"}, &modelv1.PortConfig{Untagged: []int32{10}}, "make it a mirror port"},
		// The push sets the VLANs of a port of an accepted aggregate, so it does not matter which ones the port has.
		{"LAG, VLAN is not in UniFi", lag, &modelv1.PortConfig{Untagged: []int32{1}, Tagged: []int32{10}}, ""},
		{"LAG, PVID is not in UniFi", lag, &modelv1.PortConfig{Tagged: []int32{20}, Pvid: ptr(int32(10))}, ""},
		{"LAG, VLANs not known", lag, &modelv1.PortConfig{}, ""},
		{"LAG, VLANs are in UniFi", lag, &modelv1.PortConfig{Untagged: []int32{1}, Tagged: []int32{20}, Pvid: ptr(int32(1))}, ""},
		{"LAG, VLANs of the device are not in UniFi", lag, &modelv1.PortConfig{Untagged: []int32{1}, TagAll: true}, ""},
		{"LAG, no VLAN", lag, &modelv1.PortConfig{NoVlan: true}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uc := ctx8()
			// UniFi port 3 is device port 5.
			uc.PortMap.ToDevice[3], uc.PortMap.ToDevice[5] = 5, 3
			desired := parse(t, uc, append(slices.Clone(vlans), tc.lines...)...).Switch
			tc.have.Index, tc.have.Enabled = 5, ptr(false)
			errs := KeepClosed(desired, snapOf(&modelv1.PortConfig{Index: 3, Enabled: ptr(true)}, tc.have), uc)
			if tc.want == "" {
				if pc := portOf(t, desired, 5); len(errs) != 0 || !pc.GetEnabled() || !pc.GetTagAll() {
					t.Fatalf("the push must enable the port: %v, %v", portOf(t, desired, 5), errs)
				}
				return
			}
			if len(errs) != 1 || errs[0].Key != "switch.port.3.status" || !strings.Contains(errs[0].Message, tc.want) {
				t.Fatalf("errors %v", errs)
			}
			if pc := portOf(t, desired, 5); pc.Enabled != nil {
				t.Fatalf("the push must not enable the port: %v", pc)
			}
		})
	}
}

// "Disable it instead" is no help when UniFi disables the port already, or when the device cannot do it.
func TestBlockedVLANsMessage(t *testing.T) {
	for _, dot1q := range []bool{true, false} {
		for _, tc := range []struct {
			status string
			enable bool
			hint   bool
		}{{"enabled", true, true}, {"disabled", true, false}, {"enabled", false, false}} {
			uc := ctx8()
			uc.Caps.Vlan_8021Q, uc.Caps.PortEnable = dot1q, tc.enable
			p := parse(t, uc, "switch.vlan.1.id=1", "switch.vlan.1.port.3.mode=exclude", "switch.port.3.status="+tc.status)
			if len(p.Rejected) != 1 || p.Rejected[0].Key != "switch.port.3.vlan" || strings.Contains(p.Rejected[0].Message, "instead") != tc.hint {
				t.Errorf("802.1Q %v, status %s, port_enable %v: %v", dot1q, tc.status, tc.enable, p.Rejected)
			}
		}
	}
}
