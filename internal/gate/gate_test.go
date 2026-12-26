// SPDX-License-Identifier: BSD-2-Clause

package gate

import (
	"slices"
	"testing"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
)

func ch(kind modelv1.ChangeKind, port, vlan int32, oldV, newV string, tags ...string) *modelv1.Change {
	return &modelv1.Change{Kind: kind, Port: port, Vlan: vlan, OldValue: oldV, NewValue: newV, Tags: tags}
}

const (
	kEnable = modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE
	kPVID   = modelv1.ChangeKind_CHANGE_KIND_PORT_PVID
	kMember = modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP
	kName   = modelv1.ChangeKind_CHANGE_KIND_PORT_NAME
	kDelete = modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE
	kCreate = modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE
	kMirror = modelv1.ChangeKind_CHANGE_KIND_MIRROR
	kLAG    = modelv1.ChangeKind_CHANGE_KIND_LAG
	kMgmt   = modelv1.ChangeKind_CHANGE_KIND_SYSTEM_MGMT_VLAN
	kOther  = modelv1.ChangeKind_CHANGE_KIND_SYSTEM_OTHER
)

func sw(cs ...*modelv1.Change) *modelv1.SwitchPlan  { return &modelv1.SwitchPlan{Changes: cs} }
func sys(cs ...*modelv1.Change) *modelv1.SystemPlan { return &modelv1.SystemPlan{Changes: cs} }
func wl(cs ...*modelv1.Change) *modelv1.WirelessPlan {
	return &modelv1.WirelessPlan{Changes: cs}
}

func enables(ports ...int32) []*modelv1.Change {
	var out []*modelv1.Change
	for _, p := range ports {
		out = append(out, ch(kEnable, p, 0, "enabled", "disabled"))
	}
	return out
}

func port1(pc *modelv1.PortConfig) []*modelv1.PortConfig {
	pc.Index = 1
	return []*modelv1.PortConfig{pc}
}

func TestDefaultConfig(t *testing.T) {
	c := DefaultConfig()
	if !c.Enabled || c.MaxPorts != 2 || len(c.AutoApprove) != 0 {
		t.Fatalf("defaults = %+v", c)
	}
}

func TestEvaluate(t *testing.T) {
	def := DefaultConfig()
	with := func(f func(*Config)) Config {
		c := DefaultConfig()
		f(&c)
		return c
	}
	cases := []struct {
		name string
		cfg  Config
		in   Input
		want []Rule
	}{
		{name: "empty plan", cfg: def, in: Input{}},
		{name: "wireless change without a tag applies", cfg: def, in: Input{Wireless: wl(
			&modelv1.Change{Kind: modelv1.ChangeKind_CHANGE_KIND_WLAN_CREATE, Radio: 1, Wlan: "a"},
			&modelv1.Change{Kind: modelv1.ChangeKind_CHANGE_KIND_WLAN_CREATE, Radio: 2, Wlan: "a"},
			&modelv1.Change{Kind: modelv1.ChangeKind_CHANGE_KIND_WLAN_DELETE, Radio: 1, Wlan: "b"})}},
		{name: "mgmt-path tag", cfg: def, in: Input{MgmtVLAN: 1, Wireless: wl(
			&modelv1.Change{Kind: modelv1.ChangeKind_CHANGE_KIND_WLAN_DELETE, Radio: 1, Tags: []string{diff.TagMgmtPath}},
		)}, want: []Rule{MgmtPath}},
		{name: "country comes last", cfg: def, in: Input{FirstPush: true, Wireless: wl(
			&modelv1.Change{Kind: modelv1.ChangeKind_CHANGE_KIND_WIFI_COUNTRY, Tags: []string{diff.TagMgmtPath}},
		)}, want: []Rule{FirstPush, MgmtPath, Country}},
		{name: "auto_approve cannot skip country", cfg: with(func(c *Config) { c.AutoApprove = []Rule{Country} }), in: Input{Wireless: wl(
			&modelv1.Change{Kind: modelv1.ChangeKind_CHANGE_KIND_WIFI_COUNTRY},
		)}, want: []Rule{Country}},
		{name: "nil plans", cfg: def, in: Input{Switch: nil, System: nil, MgmtVLAN: 1}},
		{name: "small change auto-applies", cfg: def, in: Input{Switch: sw(enables(1, 2)...), MgmtVLAN: 1}},
		{name: "first push", cfg: def, in: Input{FirstPush: true}, want: []Rule{FirstPush}},
		{name: "first push holds even a small plan", cfg: def, in: Input{MgmtVLAN: 1, FirstPush: true, Switch: sw(enables(1)...)}, want: []Rule{FirstPush}},
		{name: "wide change over max", cfg: def, in: Input{MgmtVLAN: 1, Switch: sw(enables(1, 2, 3)...)}, want: []Rule{WideChange}},
		{name: "wide change at max is fine", cfg: with(func(c *Config) { c.MaxPorts = 3 }), in: Input{MgmtVLAN: 1, Switch: sw(enables(1, 2, 3)...)}},
		{name: "same port many fields is one port", cfg: def, in: Input{MgmtVLAN: 1, Switch: sw(
			ch(kEnable, 1, 0, "enabled", "disabled"), ch(kName, 1, 0, "a", "b"), ch(kPVID, 1, 0, "5", "6"),
			ch(kEnable, 2, 0, "enabled", "disabled"))}},
		{name: "max ports zero holds any port change", cfg: with(func(c *Config) { c.MaxPorts = 0 }), in: Input{MgmtVLAN: 1, Switch: sw(enables(1)...)}, want: []Rule{WideChange}},
		{name: "max ports zero ignores system changes", cfg: with(func(c *Config) { c.MaxPorts = 0 }), in: Input{System: sys(ch(kOther, 0, 0, "a", "b"))}},
		{name: "system changes do not count as ports", cfg: def, in: Input{
			MgmtVLAN: 1,
			Switch:   sw(enables(1, 2)...), System: sys(ch(kOther, 0, 0, "a", "b"), ch(kOther, 0, 0, "c", "d")),
		}},
		{name: "mirror counts destination and sources", cfg: def, in: Input{
			MgmtVLAN: 10, Ports: []*modelv1.PortConfig{{Index: 4, Untagged: []int32{5}}},
			Switch: sw(ch(kMirror, 4, 0, "off", "dst=4 src=1,2")),
		}, want: []Rule{WideChange}},
		{name: "LAG counts members", cfg: def, in: Input{
			MgmtVLAN: 1, Ports: []*modelv1.PortConfig{{Index: 2, Untagged: []int32{5}}, {Index: 3, Untagged: []int32{5}}, {Index: 4, Untagged: []int32{5}}},
			Switch: sw(ch(kLAG, 2, 0, "none", "ports=2,3,4")),
		}, want: []Rule{WideChange}},
		{name: "ports across switch changes are distinct", cfg: def, in: Input{
			MgmtVLAN: 1,
			Switch:   sw(append(enables(1, 2), ch(kLAG, 2, 0, "none", "ports=2,3"))...),
		}, want: []Rule{WideChange}},
		{name: "VLAN create alone is quiet", cfg: def, in: Input{Switch: sw(ch(kCreate, 0, 10, "", "10")), MgmtVLAN: 1}},

		{name: "mgmt pvid change (old)", cfg: def, in: Input{MgmtVLAN: 10, Switch: sw(ch(kPVID, 1, 0, "10", "20"))}, want: []Rule{MgmtPath}},
		{name: "mgmt pvid change (new)", cfg: def, in: Input{MgmtVLAN: 10, Switch: sw(ch(kPVID, 1, 0, "1", "10"))}, want: []Rule{MgmtPath}},
		{name: "other pvid change", cfg: def, in: Input{MgmtVLAN: 10, Switch: sw(ch(kPVID, 1, 0, "1", "20"))}},
		{name: "pvid change by vlan field", cfg: def, in: Input{MgmtVLAN: 10, Switch: sw(ch(kPVID, 1, 10, "", ""))}, want: []Rule{MgmtPath}},
		{name: "mgmt membership leaves", cfg: def, in: Input{MgmtVLAN: 10, Switch: sw(ch(kMember, 1, 0, "U:1 T:10", "U:1"))}, want: []Rule{MgmtPath}},
		{name: "mgmt membership tagged to untagged", cfg: def, in: Input{MgmtVLAN: 10, Switch: sw(ch(kMember, 1, 0, "U:1 T:10", "U:10"))}, want: []Rule{MgmtPath}},
		{name: "mgmt membership via tag all", cfg: def, in: Input{MgmtVLAN: 10, Switch: sw(ch(kMember, 1, 0, "U:1", "U:1 T:*"))}, want: []Rule{MgmtPath}},
		{name: "mgmt membership to no VLAN", cfg: def, in: Input{MgmtVLAN: 10, Switch: sw(ch(kMember, 1, 0, "U:1 T:10", "none"))}, want: []Rule{MgmtPath}},
		{name: "mgmt membership from tag all to no VLAN", cfg: def, in: Input{MgmtVLAN: 10, Switch: sw(ch(kMember, 1, 0, "U:1 T:*", "none"))}, want: []Rule{MgmtPath}},
		{name: "no VLAN with unknown mgmt VLAN", cfg: def, in: Input{MgmtVLAN: 0, Switch: sw(ch(kMember, 1, 0, "U:20", "none"))}, want: []Rule{MgmtPath}},
		{name: "no VLAN on a port without mgmt", cfg: def, in: Input{MgmtVLAN: 10, Switch: sw(ch(kMember, 1, 0, "U:20", "none"))}},
		{name: "membership change that keeps mgmt", cfg: def, in: Input{MgmtVLAN: 10, Switch: sw(ch(kMember, 1, 0, "U:1 T:10", "U:1 T:10,20"))}},
		{name: "membership change by vlan field", cfg: def, in: Input{MgmtVLAN: 10, Switch: sw(ch(kMember, 1, 10, "", ""))}, want: []Rule{MgmtPath}},
		{name: "membership with unknown mgmt VLAN", cfg: def, in: Input{MgmtVLAN: 0, Switch: sw(ch(kMember, 1, 0, "U:1", "U:2"))}, want: []Rule{MgmtPath}},
		{name: "pvid with unknown mgmt VLAN", cfg: def, in: Input{MgmtVLAN: 0, Switch: sw(ch(kPVID, 1, 0, "1", "2"))}, want: []Rule{MgmtPath}},
		{name: "disable with unknown mgmt VLAN", cfg: def, in: Input{MgmtVLAN: 0, Switch: sw(enables(1)...)}, want: []Rule{MgmtPath}},
		{name: "enable with unknown mgmt VLAN", cfg: def, in: Input{MgmtVLAN: 0, Switch: sw(ch(kEnable, 1, 0, "disabled", "enabled"))}},
		{name: "disable an untagged port of mgmt", cfg: def, in: Input{MgmtVLAN: 10, Ports: port1(&modelv1.PortConfig{Untagged: []int32{10}}), Switch: sw(enables(1)...)}, want: []Rule{MgmtPath}},
		{name: "disable a tagged port of mgmt", cfg: def, in: Input{MgmtVLAN: 10, Ports: port1(&modelv1.PortConfig{Untagged: []int32{1}, Tagged: []int32{10}}), Switch: sw(enables(1)...)}, want: []Rule{MgmtPath}},
		{name: "disable a port with mgmt as PVID only", cfg: def, in: Input{MgmtVLAN: 10, Ports: port1(&modelv1.PortConfig{Pvid: ptr(int32(10)), Tagged: []int32{20}}), Switch: sw(enables(1)...)}, want: []Rule{MgmtPath}},
		{name: "disable a port with all VLANs", cfg: def, in: Input{MgmtVLAN: 10, Ports: port1(&modelv1.PortConfig{TagAll: true, Untagged: []int32{1}}), Switch: sw(enables(1)...)}, want: []Rule{MgmtPath}},
		{name: "disable a port with unknown VLANs", cfg: def, in: Input{MgmtVLAN: 10, Ports: port1(&modelv1.PortConfig{}), Switch: sw(enables(1)...)}, want: []Rule{MgmtPath}},
		{name: "disable a port that is not listed", cfg: def, in: Input{MgmtVLAN: 10, Ports: []*modelv1.PortConfig{{Index: 2, Untagged: []int32{5}}}, Switch: sw(enables(1)...)}, want: []Rule{MgmtPath}},
		{name: "disable a port in no VLAN", cfg: def, in: Input{MgmtVLAN: 10, Ports: port1(&modelv1.PortConfig{NoVlan: true}), Switch: sw(enables(1)...)}},
		{name: "disable a port without mgmt", cfg: def, in: Input{MgmtVLAN: 10, Ports: port1(&modelv1.PortConfig{Untagged: []int32{20}, Pvid: ptr(int32(20))}), Switch: sw(enables(1)...)}},
		{name: "mirror to a port of mgmt", cfg: def, in: Input{MgmtVLAN: 10, Ports: port1(&modelv1.PortConfig{Untagged: []int32{1}, Tagged: []int32{10}}), Switch: sw(ch(kMirror, 1, 0, "off", "dst=1 src=2"))}, want: []Rule{MgmtPath}},
		{name: "mirror moves to a port of mgmt", cfg: with(func(c *Config) { c.MaxPorts = 3 }), in: Input{MgmtVLAN: 10, Ports: port1(&modelv1.PortConfig{Untagged: []int32{10}}), Switch: sw(ch(kMirror, 1, 0, "dst=11 src=2", "dst=1 src=2"))}, want: []Rule{MgmtPath}},
		{name: "mirror with unknown mgmt VLAN", cfg: def, in: Input{MgmtVLAN: 0, Switch: sw(ch(kMirror, 1, 0, "off", "dst=1 src=2"))}, want: []Rule{MgmtPath}},
		{name: "mirror to a port with unknown VLANs", cfg: def, in: Input{MgmtVLAN: 10, Ports: port1(&modelv1.PortConfig{}), Switch: sw(ch(kMirror, 1, 0, "off", "dst=1 src=2"))}, want: []Rule{MgmtPath}},
		{name: "mirror to a port that is not listed", cfg: def, in: Input{MgmtVLAN: 10, Ports: []*modelv1.PortConfig{{Index: 2, Untagged: []int32{5}}}, Switch: sw(ch(kMirror, 1, 0, "off", "dst=1 src=2"))}, want: []Rule{MgmtPath}},
		{name: "mirror to a port without mgmt", cfg: def, in: Input{MgmtVLAN: 10, Ports: port1(&modelv1.PortConfig{Untagged: []int32{20}}), Switch: sw(ch(kMirror, 1, 0, "off", "dst=1 src=2"))}},
		{name: "mirror gets another source", cfg: with(func(c *Config) { c.MaxPorts = 3 }), in: Input{MgmtVLAN: 0, Switch: sw(ch(kMirror, 1, 0, "dst=1 src=2", "dst=1 src=3"))}},
		{name: "mirror off", cfg: def, in: Input{MgmtVLAN: 0, Switch: sw(ch(kMirror, 1, 0, "dst=1 src=2", "off"))}},
		{name: "system mgmt vlan change", cfg: def, in: Input{System: sys(ch(kMgmt, 0, 20, "1", "20"))}, want: []Rule{MgmtPath}},
		{name: "system mgmt vlan change with mgmt unknown", cfg: def, in: Input{MgmtVLAN: 0, System: sys(ch(kMgmt, 0, 20, "", "20"))}, want: []Rule{MgmtPath}},
		{name: "system other change", cfg: def, in: Input{MgmtVLAN: 1, System: sys(ch(kOther, 0, 0, "UTC", "CET"))}},

		{name: "vlan removal in use", cfg: def, in: Input{MgmtVLAN: 1, Switch: sw(ch(kDelete, 0, 20, "20", "", "vlan-in-use"))}, want: []Rule{VLANRemoval}},
		{name: "removal of the mgmt vlan", cfg: def, in: Input{MgmtVLAN: 20, Switch: sw(ch(kDelete, 0, 20, "20", ""))}, want: []Rule{MgmtPath}},
		{name: "vlan removal in use with mgmt unknown", cfg: def, in: Input{Switch: sw(ch(kDelete, 0, 20, "20", "", "vlan-in-use"))}, want: []Rule{MgmtPath, VLANRemoval}},
		{name: "vlan removal unused", cfg: def, in: Input{Switch: sw(ch(kDelete, 0, 20, "20", ""))}},
		{name: "vlan removal with other tag", cfg: def, in: Input{Switch: sw(ch(kDelete, 0, 20, "20", "", "protected-port"))}},
		{name: "in-use tag on a non-delete is ignored", cfg: def, in: Input{Switch: sw(ch(kCreate, 0, 20, "", "20", "vlan-in-use"))}},

		{
			name: "all rules in a fixed order", cfg: def, in: Input{
				FirstPush: true, MgmtVLAN: 10,
				Switch: sw(append(enables(1, 2, 3), ch(kMember, 4, 0, "U:10", "U:1"), ch(kDelete, 0, 20, "20", "", "vlan-in-use"))...),
			},
			want: []Rule{FirstPush, WideChange, MgmtPath, VLANRemoval},
		},

		{name: "auto approve skips a rule", cfg: with(func(c *Config) { c.AutoApprove = []Rule{FirstPush} }), in: Input{FirstPush: true}},
		{
			name: "auto approve skips only listed rules", cfg: with(func(c *Config) { c.AutoApprove = []Rule{FirstPush, WideChange} }), in: Input{
				FirstPush: true, MgmtVLAN: 10, Switch: sw(append(enables(1, 2, 3), ch(kPVID, 1, 0, "10", "1"))...),
			},
			want: []Rule{MgmtPath},
		},
		{name: "auto approve of every rule", cfg: with(func(c *Config) {
			c.AutoApprove = []Rule{FirstPush, WideChange, MgmtPath, VLANRemoval}
		}), in: Input{FirstPush: true, MgmtVLAN: 10, Switch: sw(append(enables(1, 2, 3), ch(kDelete, 0, 20, "20", "", "vlan-in-use"))...), System: sys(ch(kMgmt, 0, 1, "", "1"))}},
		{name: "unknown rule in auto approve is harmless", cfg: with(func(c *Config) { c.AutoApprove = []Rule{"nonsense"} }), in: Input{FirstPush: true}, want: []Rule{FirstPush}},

		{name: "vlan mode change holds", cfg: def, in: Input{System: sys(ch(kOther, 0, 0, "mtu", "802.1q", "vlan-mode-change"))}, want: []Rule{VLANMode}},
		{name: "vlan mode change in the switch plan holds", cfg: def, in: Input{Switch: sw(ch(kOther, 0, 0, "mtu", "802.1q", TagVLANModeChange))}, want: []Rule{VLANMode}},
		{name: "vlan mode change cannot be auto approved", cfg: with(func(c *Config) {
			c.AutoApprove = []Rule{FirstPush, WideChange, MgmtPath, VLANRemoval, VLANMode}
		}), in: Input{System: sys(ch(kOther, 0, 0, "mtu", "802.1q", TagVLANModeChange))}, want: []Rule{VLANMode}},
		{name: "vlan mode comes after the other rules", cfg: def, in: Input{
			FirstPush: true, System: sys(ch(kOther, 0, 0, "mtu", "802.1q", TagVLANModeChange)),
		}, want: []Rule{FirstPush, VLANMode}},
		{name: "other system change without the tag", cfg: def, in: Input{System: sys(ch(kOther, 0, 0, "a", "b", "other"))}},

		{name: "disabled gate never holds", cfg: Config{Enabled: false, MaxPorts: 0}, in: Input{
			FirstPush: true, MgmtVLAN: 10, Switch: sw(append(enables(1, 2, 3), ch(kDelete, 0, 20, "20", "", "vlan-in-use"))...), System: sys(ch(kMgmt, 0, 1, "", "1")),
		}},
		{name: "zero value config is disabled", cfg: Config{}, in: Input{FirstPush: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.in.Ports == nil {
				tc.in.Ports = []*modelv1.PortConfig{{Index: 1, Untagged: []int32{5}}, {Index: 2, Untagged: []int32{5}}, {Index: 3, Untagged: []int32{5}}}
			}
			got := Evaluate(tc.cfg, tc.in)
			if !slices.Equal(got.Reasons, tc.want) {
				t.Fatalf("reasons = %v, want %v", got.Reasons, tc.want)
			}
			if got.Hold != (len(tc.want) > 0) {
				t.Fatalf("hold = %v with reasons %v", got.Hold, got.Reasons)
			}
		})
	}
}

// Ports 1 and 2 carry the management VLAN 10, ports 3 to 6 do not, and the VLANs of port 7 are not known.
func TestEvaluateLAG(t *testing.T) {
	ports := []*modelv1.PortConfig{
		{Index: 1, Untagged: []int32{10}},
		{Index: 2, Untagged: []int32{5}, Tagged: []int32{10}},
		{Index: 3, Untagged: []int32{5}},
		{Index: 4, Pvid: ptr(int32(5))},
		{Index: 5, Untagged: []int32{5}},
		{Index: 6, NoVlan: true},
		{Index: 7},
	}
	lags := func(ls ...*modelv1.Lag) *modelv1.SwitchConfig { return &modelv1.SwitchConfig{Ports: ports, Lags: ls} }
	lag := func(id int32, ports ...int32) *modelv1.Lag { return &modelv1.Lag{Id: id, Ports: ports} }
	hold := []Rule{MgmtPath}
	for _, tc := range []struct {
		name     string
		cur, des *modelv1.SwitchConfig
		mgmt     int32
		want     []Rule
	}{
		{"new", lags(), lags(lag(1, 1, 2)), 10, hold},
		{"new, one port in the VLAN", lags(), lags(lag(1, 2, 3)), 10, hold},
		{"removed", lags(lag(1, 1, 2)), lags(), 10, hold},
		{"a port of the VLAN joins", lags(lag(1, 3, 4)), lags(lag(1, 2, 3, 4)), 10, hold},
		{"a port of the VLAN leaves", lags(lag(1, 2, 3, 4)), lags(lag(1, 3, 4)), 10, hold},
		{"a port of the VLAN stays", lags(lag(1, 2, 3)), lags(lag(1, 2, 3, 4)), 10, hold},
		{"the LAG gets another id", lags(lag(1, 2, 3)), lags(lag(2, 2, 3)), 10, hold},
		{"the second LAG", lags(), lags(lag(1, 3, 4), lag(2, 1, 5)), 10, hold},
		{"a port with unknown VLANs", lags(), lags(lag(1, 3, 7)), 10, hold},
		{"a port that is not listed", lags(), lags(lag(1, 3, 8)), 10, hold},
		{"new, unknown management VLAN", lags(), lags(lag(1, 3, 4)), 0, hold},
		{"removed, unknown management VLAN", lags(lag(1, 3, 4)), lags(), 0, hold},

		{"new, other VLANs", lags(), lags(lag(1, 3, 4)), 10, nil},
		{"changed, other VLANs", lags(lag(1, 3, 4)), lags(lag(1, 3, 4, 5, 6)), 10, nil},
		{"removed, other VLANs", lags(lag(1, 3, 4)), lags(), 10, nil},
		{"in place", lags(lag(1, 1, 2)), lags(lag(1, 2, 1)), 10, nil},
		{"in place, unknown management VLAN", lags(lag(1, 1, 2)), lags(lag(1, 1, 2)), 0, nil},
		{
			"a port gets the VLAN in the same plan", lags(),
			&modelv1.SwitchConfig{Ports: []*modelv1.PortConfig{{Index: 3, Untagged: []int32{5}, Tagged: []int32{10}}}, Lags: []*modelv1.Lag{lag(1, 3, 5)}},
			10, hold,
		},
		{
			"in place, another VLAN change", lags(lag(1, 1, 2)),
			&modelv1.SwitchConfig{Ports: []*modelv1.PortConfig{{Index: 3, Untagged: []int32{6}}}, Lags: []*modelv1.Lag{lag(1, 1, 2)}},
			10, nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{Enabled: true, MaxPorts: 8}
			plan := sw(diff.Switch(tc.cur, tc.des)...)
			if got := Evaluate(cfg, Input{Switch: plan, MgmtVLAN: tc.mgmt, Ports: ports}); !slices.Equal(got.Reasons, tc.want) {
				t.Errorf("reasons = %v, want %v: %v", got.Reasons, tc.want, plan)
			}
			cfg.AutoApprove = []Rule{MgmtPath}
			if got := Evaluate(cfg, Input{Switch: plan, MgmtVLAN: tc.mgmt, Ports: ports}); got.Hold {
				t.Errorf("auto_approve must skip the rule: %v", got.Reasons)
			}
		})
	}

	// A driver can write the change itself. When the ports cannot be read, any port can be in the LAG.
	for _, values := range [][2]string{{"", ""}, {"none", "none"}, {"", "ports=3,4"}, {"none", "3,4"}, {"none", "ports=3-5"}, {"none", "ports=3,4 lacp"}, {"none", "ports=3,0"}} {
		in := Input{MgmtVLAN: 10, Ports: ports, Switch: sw(ch(kLAG, 3, 0, values[0], values[1]))}
		if got := Evaluate(DefaultConfig(), in); !slices.Equal(got.Reasons, hold) {
			t.Errorf("%q: reasons = %v", values, got.Reasons)
		}
	}
	for _, tc := range []struct {
		name string
		ch   *modelv1.Change
		want []Rule
	}{
		// The driver refuses the removal, now and with each later push.
		{"a LAG of a protected port is removed", ch(kLAG, 1, 0, "ports=1,2", "none", diff.TagProtected), nil},
		// The person who made the old LAG can remove it before the apply. Then the driver makes the new one.
		{"a LAG of a protected port gets other ports", ch(kLAG, 1, 0, "ports=1,3", "ports=2,3", diff.TagProtected), hold},
		{"a LAG without ports is removed", ch(kLAG, 0, 0, "ports=", "none"), nil},
		{"a LAG without ports gets ports", ch(kLAG, 3, 0, "ports=", "ports=3,4"), nil},
		{"the port of the change is not in the values", ch(kLAG, 1, 0, "none", "ports=3,4"), hold},
	} {
		in := Input{MgmtVLAN: 10, Ports: ports, Switch: sw(tc.ch)}
		if got := Evaluate(Config{Enabled: true, MaxPorts: 8}, in); !slices.Equal(got.Reasons, tc.want) {
			t.Errorf("%s: reasons = %v, want %v", tc.name, got.Reasons, tc.want)
		}
	}
}

func TestNeedsPorts(t *testing.T) {
	for _, tc := range []struct {
		name string
		plan *modelv1.SwitchPlan
		want bool
	}{
		{"nothing", nil, false},
		{"VLANs", sw(ch(kPVID, 1, 0, "1", "2"), ch(kMember, 1, 0, "U:1", "U:2")), false},
		{"disable", sw(enables(1)...), true},
		{"mirror", sw(ch(kMirror, 1, 0, "off", "dst=1 src=2")), true},
		{"LAG", sw(ch(kPVID, 1, 0, "1", "2"), ch(kLAG, 2, 0, "none", "ports=2,3")), true},
		{"LAG of a protected port is removed", sw(ch(kLAG, 1, 0, "ports=1,2", "none", diff.TagProtected)), false},
	} {
		if got := NeedsPorts(tc.plan); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestEvaluateOnDiffOutput checks that the gate reads what diff.Switch writes.
func TestEvaluateOnDiffOutput(t *testing.T) {
	cur := &modelv1.SwitchConfig{
		Vlans: []*modelv1.Vlan{{Id: 1}, {Id: 10}, {Id: 20}},
		Ports: []*modelv1.PortConfig{
			{Index: 1, Untagged: []int32{1}, Tagged: []int32{10, 20}, Pvid: ptr(int32(1))},
			{Index: 2, Untagged: []int32{10}, Pvid: ptr(int32(10))},
		},
	}
	t.Run("removing management VLAN from a trunk", func(t *testing.T) {
		des := &modelv1.SwitchConfig{
			Vlans: []*modelv1.Vlan{{Id: 1}, {Id: 10}, {Id: 20}},
			Ports: []*modelv1.PortConfig{{Index: 1, Untagged: []int32{1}, Tagged: []int32{20}, Pvid: ptr(int32(1))}},
		}
		d := Evaluate(DefaultConfig(), Input{Switch: &modelv1.SwitchPlan{Changes: diff.Switch(cur, des)}, MgmtVLAN: 10})
		if !d.Hold || !slices.Equal(d.Reasons, []Rule{MgmtPath}) {
			t.Fatalf("decision = %+v", d)
		}
	})
	t.Run("blocking all VLANs on a port of the management VLAN", func(t *testing.T) {
		des := &modelv1.SwitchConfig{Ports: []*modelv1.PortConfig{{Index: 2, NoVlan: true}}}
		d := Evaluate(DefaultConfig(), Input{Switch: &modelv1.SwitchPlan{Changes: diff.Switch(cur, des)}, MgmtVLAN: 10})
		if !slices.Equal(d.Reasons, []Rule{MgmtPath}) {
			t.Fatalf("decision = %+v", d)
		}
	})
	t.Run("deleting a VLAN a port uses", func(t *testing.T) {
		des := &modelv1.SwitchConfig{Vlans: []*modelv1.Vlan{{Id: 1}, {Id: 10}}}
		d := Evaluate(DefaultConfig(), Input{Switch: &modelv1.SwitchPlan{Changes: diff.Switch(cur, des)}, MgmtVLAN: 1})
		if !slices.Equal(d.Reasons, []Rule{VLANRemoval}) {
			t.Fatalf("decision = %+v", d)
		}
	})
	t.Run("renaming ports on many ports", func(t *testing.T) {
		des := &modelv1.SwitchConfig{Ports: []*modelv1.PortConfig{{Index: 1, Name: "a"}, {Index: 2, Name: "b"}, {Index: 3, Name: "c"}}}
		d := Evaluate(DefaultConfig(), Input{Switch: &modelv1.SwitchPlan{Changes: diff.Switch(cur, des)}})
		if !slices.Equal(d.Reasons, []Rule{WideChange}) {
			t.Fatalf("decision = %+v", d)
		}
	})
	t.Run("no change no hold", func(t *testing.T) {
		d := Evaluate(DefaultConfig(), Input{Switch: &modelv1.SwitchPlan{Changes: diff.Switch(cur, cur)}, MgmtVLAN: 10})
		if d.Hold {
			t.Fatalf("decision = %+v", d)
		}
	})
}

func ptr[T any](v T) *T { return &v }
