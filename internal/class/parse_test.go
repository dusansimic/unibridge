// SPDX-License-Identifier: BSD-2-Clause

package class

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// parsedJSON renders a Parsed value as the golden JSON.
func parsedJSON(t *testing.T, p *Parsed) []byte {
	t.Helper()
	out := map[string]any{}
	if p.Switch != nil {
		out["switch"] = normalize(t, p.Switch)
	}
	if p.System != nil {
		out["system"] = normalize(t, p.System)
	}
	if len(p.Unhandled) > 0 {
		out["unhandled"] = p.Unhandled
	}
	if len(p.Rejected) > 0 {
		rej := make([]map[string]string, 0, len(p.Rejected))
		for _, r := range p.Rejected {
			rej = append(rej, map[string]string{"key": r.Key, "message": r.Message})
		}
		out["rejected"] = rej
	}
	return toJSON(t, out)
}

func TestParseSystemCfgGolden(t *testing.T) {
	fiveOnEight := func() UnitContext {
		uc := ctx8()
		uc.PortMap = PortMap{ProfilePorts: 8, ToDevice: map[int32]int32{1: 1, 2: 2, 3: 3, 4: 4, 5: 5}, Uplink: 1}
		return uc
	}
	cases := []struct {
		name string
		file string
		ctx  func() UnitContext
	}{
		{"first push default", "first-push-default", ctx8},
		{"VLAN trunk and access ports", "vlan-trunk-access", ctx8},
		{"Allow All with an added VLAN", "allow-all", ctx8},
		{"port disable and forced speed", "port-disable-speed", ctx8},
		{"mirror", "mirror", ctx8},
		{"LAG", "lag", ctx8},
		{"protected uplink change", "protected-uplink", func() UnitContext {
			uc := ctx8()
			uc.PortMap.Protected = []int32{8}
			return uc
		}},
		{"unsupported STP and 802.1X keys", "unsupported-features", ctx8},
		{"VLAN over the device limit", "vlan-over-limit", func() UnitContext {
			uc := ctx8()
			uc.Caps.VlanMax = 4
			return uc
		}},
		{"unknown keys are collapsed", "unknown-keys", ctx8},
		{"five port device on an eight port profile", "five-port-on-eight", fiveOnEight},
		{"management VLAN, timezone and syslog", "mgmt-vlan-syslog", ctx8},
		{"no capabilities", "vlan-trunk-access", func() UnitContext {
			uc := ctx8()
			uc.Caps = &modelv1.Capabilities{}
			return uc
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := readFile(t, "systemcfg/"+tc.file+".txt")
			p, err := ParseSystemCfg(raw, tc.ctx())
			if err != nil {
				t.Fatal(err)
			}
			slug := strings.NewReplacer(" ", "-", ",", "", ".", "").Replace(strings.ToLower(tc.name))
			checkGolden(t, "systemcfg/golden/"+slug+".json", parsedJSON(t, p))
		})
	}
}

func parse(t *testing.T, uc UnitContext, lines ...string) *Parsed {
	t.Helper()
	p, err := ParseSystemCfg(strings.Join(lines, "\n"), uc)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func portOf(t *testing.T, cfg *modelv1.SwitchConfig, idx int32) *modelv1.PortConfig {
	t.Helper()
	for _, p := range cfg.GetPorts() {
		if p.GetIndex() == idx {
			return p
		}
	}
	t.Fatalf("port %d not in desired config", idx)
	return nil
}

func rejectedKeys(p *Parsed) []string {
	var out []string
	for _, r := range p.Rejected {
		out = append(out, r.Key)
	}
	return out
}

func TestParseEmptyAndNoSwitchKeys(t *testing.T) {
	p := parse(t, ctx8(), "", "# only a comment", "unifi.version=1")
	if p.Switch != nil || p.System != nil || len(p.Unhandled) != 0 || len(p.Rejected) != 0 {
		t.Fatalf("expected an empty result, got %+v", p)
	}
	p = parse(t, ctx8(), "switch.mtu=9216", "switch.jumboframes=disabled")
	if p.Switch != nil {
		t.Fatal("ignored switch keys must not produce a switch config")
	}
}

func TestParseSystemCfgTooLarge(t *testing.T) {
	if _, err := ParseSystemCfg(strings.Repeat("a=b\n", maxCfgBytes/4+10), ctx8()); err == nil {
		t.Fatal("expected an error for an oversized input")
	}
}

func TestParseLineHandling(t *testing.T) {
	uc := ctx8()
	// CRLF, duplicate key (last wins), no equals sign, empty key.
	p := parse(t, uc,
		"switch.vlan.1.id=1\r", "switch.vlan.1.mode=untagged", "switch.vlan.1.status=enabled",
		"switch.port.2.status=enabled", "switch.port.2.status=disabled",
		"garbage line", "=novalue")
	if got := portOf(t, p.Switch, 2).GetEnabled(); got {
		t.Fatal("last duplicate must win: port 2 should be disabled")
	}
	if len(p.Unhandled) != 0 {
		t.Fatalf("unexpected unhandled %v", p.Unhandled)
	}
}

func TestUnhandledNeverHoldsValues(t *testing.T) {
	p := parse(t, ctx8(), "power.1.secret=hunter2", "power.2.secret=hunter3", "switch.port.4.zzz=abc")
	want := []string{"power.*.secret", "switch.port.*.zzz"}
	if !slices.Equal(p.Unhandled, want) {
		t.Fatalf("unhandled = %v, want %v", p.Unhandled, want)
	}
	for _, u := range p.Unhandled {
		if strings.Contains(u, "hunter") || strings.Contains(u, "abc") {
			t.Fatalf("value leaked into %q", u)
		}
	}
}

func TestCollapseKey(t *testing.T) {
	for in, want := range map[string]string{
		"switch.port.3.foo":                  "switch.port.*.foo",
		"switch.vlan.12.port.3.mode":         "switch.vlan.*.port.*.mode",
		"ntpclient.1.server":                 "ntpclient.*.server",
		"system.timezone":                    "system.timezone",
		"switch.port.3a.foo":                 "switch.port.3a.foo",
		"switch.routing_interface.2.ip":      "switch.routing_interface.*.ip",
		"":                                   "",
		"switch.stp.status":                  "switch.stp.status",
		"switch.port.10.port-security.mac.2": "switch.port.*.port-security.mac.*",
	} {
		if got := CollapseKey(in); got != want {
			t.Errorf("CollapseKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAllowAllDefaultsAndPVIDKey(t *testing.T) {
	uc := ctx8()
	base := []string{
		"switch.vlan.1.id=1", "switch.vlan.1.mode=untagged",
		"switch.vlan.2.id=20", "switch.vlan.2.mode=tagged",
	}
	// No lines for any port: every port is Allow All with VLAN 1 untagged.
	p := parse(t, uc, append(base, "switch.port.1.opmode=switch")...)
	if len(p.Switch.Ports) != 8 {
		t.Fatalf("desired must hold all 8 mapped ports, got %d", len(p.Switch.Ports))
	}
	for _, pc := range p.Switch.Ports {
		if !pc.GetTagAll() || !slices.Equal(pc.GetUntagged(), []int32{1}) || pc.GetPvid() != 1 || !pc.GetEnabled() || pc.GetSpeedMbps() != 0 {
			t.Fatalf("port %d is not the default: %+v", pc.GetIndex(), pc)
		}
	}
	// The pvid key moves the native VLAN of an Allow All port.
	p = parse(t, uc, append(base, "switch.port.3.pvid=20")...)
	pc := portOf(t, p.Switch, 3)
	if !pc.GetTagAll() || !slices.Equal(pc.GetUntagged(), []int32{20}) || pc.GetPvid() != 20 {
		t.Fatalf("pvid key ignored: %+v", pc)
	}
	// The matrix is authoritative over a pvid key.
	p = parse(t, uc, append(base, "switch.port.3.pvid=20", "switch.vlan.1.port.3.mode=untagged", "switch.vlan.2.port.3.mode=tagged")...)
	pc = portOf(t, p.Switch, 3)
	if pc.GetTagAll() || !slices.Equal(pc.GetUntagged(), []int32{1}) || pc.GetPvid() != 1 || !slices.Equal(pc.GetTagged(), []int32{20}) {
		t.Fatalf("matrix must win over pvid: %+v", pc)
	}
	// A pvid for an unknown VLAN is rejected and the default stays.
	p = parse(t, uc, append(base, "switch.port.3.pvid=99")...)
	if !slices.Equal(rejectedKeys(p), []string{"switch.port.3.pvid"}) || portOf(t, p.Switch, 3).GetPvid() != 1 {
		t.Fatalf("unknown pvid: rejected=%v", p.Rejected)
	}
}

func TestMatrixAllExcludeAndInvalidMode(t *testing.T) {
	uc := ctx8()
	uc.Caps.PortNoVlan = true
	p := parse(t, uc,
		"switch.vlan.1.id=1", "switch.vlan.1.mode=untagged",
		"switch.vlan.2.id=20", "switch.vlan.2.mode=tagged",
		"switch.vlan.1.port.2.mode=exclude", "switch.vlan.2.port.2.mode=exclude",
		"switch.vlan.1.port.3.mode=sideways", "switch.vlan.2.port.3.mode=tagged",
		"switch.vlan.9.port.4.mode=tagged")
	pc := portOf(t, p.Switch, 2)
	if !pc.GetNoVlan() || !membershipUnset(pc) {
		t.Fatalf("all-exclude port must carry nothing: %+v", pc)
	}
	// A VLAN line that is refused is not "Allow All".
	if pc := portOf(t, p.Switch, 4); pc.GetNoVlan() || !membershipUnset(pc) {
		t.Fatalf("a port with only a refused VLAN line must keep its VLANs: %+v", pc)
	}
	want := []string{"switch.port.3.pvid", "switch.vlan.1.port.3.mode", "switch.vlan.9.port.4.mode"} // port 3 has no native VLAN now
	if !slices.Equal(rejectedKeys(p), want) {
		t.Fatalf("rejected = %v, want %v", rejectedKeys(p), want)
	}
}

// membershipUnset reports whether pc names no VLAN.
func membershipUnset(pc *modelv1.PortConfig) bool {
	return !pc.GetTagAll() && len(pc.GetUntagged()) == 0 && len(pc.GetTagged()) == 0 && pc.Pvid == nil
}

// UniFi sends this for a port with native network "none" that allows one network, after that network is deleted.
func TestAllVLANsBlocked(t *testing.T) {
	lines := []string{
		"switch.vlan.1.id=1", "switch.vlan.1.mode=untagged", "switch.vlan.2.id=20", "switch.vlan.2.mode=tagged",
		"switch.port.3.pvid=1", "switch.vlan.1.port.3.mode=exclude", "switch.vlan.2.port.3.mode=exclude",
	}
	uc := ctx8()
	p := parse(t, uc, lines...)
	if pc := portOf(t, p.Switch, 3); pc.GetNoVlan() || !membershipUnset(pc) {
		t.Fatalf("without the capability, the port must stay as it is: %+v", pc)
	}
	if !slices.Equal(rejectedKeys(p), []string{"switch.port.3.vlan"}) {
		t.Fatalf("a driver that does not know no_vlan needs a commit error: %v", p.Rejected)
	}
	// The port keeps blocked VLANs, so the push must not open it when it is disabled. It can still disable it.
	if pc := portOf(t, p.Switch, 3); pc.Enabled != nil {
		t.Fatalf("the push must not enable the port: %+v", pc)
	}
	if pc := portOf(t, parse(t, uc, append(lines, "switch.port.3.status=disabled")...).Switch, 3); pc.Enabled == nil || pc.GetEnabled() {
		t.Fatalf("the push must disable the port: %+v", pc)
	}

	uc.Caps.PortNoVlan = true
	p = parse(t, uc, lines...)
	if pc := portOf(t, p.Switch, 3); !pc.GetNoVlan() || !membershipUnset(pc) {
		t.Fatalf("the port must be in no VLAN: %+v", pc)
	}
	if len(p.Rejected) != 0 {
		t.Fatalf("rejected = %v", p.Rejected)
	}

	uc.PortMap.Protected = []int32{3}
	p = parse(t, uc, lines...)
	if !slices.Equal(rejectedKeys(p), []string{"switch.port.3"}) {
		t.Fatalf("a protected port that blocks all VLANs must be reported: %v", p.Rejected)
	}
}

// Native network "none" with tagged VLANs. The port gets them on each device. When the device cannot drop untagged frames,
// the push needs a commit error.
func TestPortWithOnlyTaggedVLANs(t *testing.T) {
	vlans := []string{"switch.vlan.1.id=1", "switch.vlan.1.mode=untagged", "switch.vlan.2.id=20", "switch.vlan.2.mode=tagged"}
	lines := append(slices.Clone(vlans), "switch.vlan.1.port.3.mode=exclude", "switch.vlan.2.port.3.mode=tagged")
	noNative := []string{"switch.vlan.2.id=20", "switch.vlan.2.mode=tagged"} // "Allow All" without a native VLAN
	aggregate := append(slices.Clone(lines), "switch.port.3.opmode=aggregate", "switch.port.3.lag=1", "switch.port.4.opmode=aggregate", "switch.port.4.lag=1")
	for _, tc := range []struct {
		name  string
		lines []string
		want  bool // an error for port 3
	}{
		{"tagged", lines, true},
		{"tagged in an aggregate", aggregate, true},
		{"native VLAN is refused", append(slices.Clone(lines), "switch.vlan.9.port.3.mode=untagged"), true},
		{"Allow All without a native VLAN", noNative, true},
		{"disabled", append(slices.Clone(lines), "switch.port.3.status=disabled"), false},
		{"native VLAN", append(slices.Clone(vlans), "switch.vlan.1.port.3.mode=untagged", "switch.vlan.2.port.3.mode=tagged"), false},
		{"Allow All", vlans, false},
		{"refused aggregate", append(slices.Clone(lines), "switch.port.3.opmode=aggregate"), false}, // it has its own error
	} {
		for _, can := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/port_tagged_only=%v", tc.name, can), func(t *testing.T) {
				uc := ctx8()
				uc.Caps.PortTaggedOnly = can
				p := parse(t, uc, tc.lines...)
				if got := slices.Contains(rejectedKeys(p), "switch.port.3.pvid"); got != (tc.want && !can) {
					t.Errorf("rejected = %v", p.Rejected)
				}
				if pc := portOf(t, p.Switch, 3); tc.want && (pc.Pvid != nil || len(pc.GetUntagged()) != 0 || !pc.GetTagAll() && !slices.Equal(pc.GetTagged(), []int32{20}) || !pc.GetEnabled()) {
					t.Errorf("the port must get its tagged VLANs only: %+v", pc)
				}
			})
		}
	}
	// Without 802.1Q, the port is always untagged in VLAN 1.
	for lines, want := range map[string]bool{
		"switch.vlan.1.port.3.mode=tagged":                                   true,
		"switch.vlan.1.port.3.mode=tagged\nswitch.port.3.status=disabled":    false,
		"switch.vlan.1.port.3.mode=untagged":                                 false,
		"switch.vlan.1.port.3.mode=tagged\nswitch.vlan.2.port.3.mode=tagged": true,
		"switch.port.3.status=enabled":                                       false,
	} {
		uc := ctx8()
		uc.Caps.Vlan_8021Q = false
		p := parse(t, uc, append(slices.Clone(vlans), lines)...)
		if got := slices.Contains(rejectedKeys(p), "switch.port.3.pvid"); got != want || slices.Contains(rejectedKeys(p), "switch.port.3.vlan") {
			t.Errorf("no 802.1Q, %q: rejected = %v", lines, p.Rejected)
		}
		if pc := portOf(t, p.Switch, 3); !membershipUnset(pc) || pc.Enabled == nil {
			t.Errorf("no 802.1Q, %q: %+v", lines, pc)
		}
	}
	// A device that cannot disable the port leaves it open.
	uc := ctx8()
	uc.Caps.PortEnable = false
	if p := parse(t, uc, append(slices.Clone(lines), "switch.port.3.status=disabled")...); !slices.Equal(rejectedKeys(p), []string{"switch.port.3.pvid", "switch.port.3.status"}) {
		t.Errorf("rejected = %v", p.Rejected)
	}
}

// UniFi sends a port that blocks everything as a disabled port without VLAN lines. That is not "Allow All".
func TestDisabledPortGetsNoVLANs(t *testing.T) {
	lines := []string{"switch.vlan.1.id=1", "switch.vlan.1.mode=untagged", "switch.vlan.2.id=20", "switch.port.3.status=disabled"}
	uc := ctx8()
	uc.Caps.PortEnable = false
	p := parse(t, uc, lines...)
	if pc := portOf(t, p.Switch, 3); !membershipUnset(pc) {
		t.Fatalf("a port that cannot be disabled must not get all VLANs: %+v", pc)
	}
	enable := ctx8()
	if pc := portOf(t, parse(t, enable, lines...).Switch, 3); pc.GetEnabled() || pc.GetNoVlan() || !membershipUnset(pc) {
		t.Fatalf("without the capability, the port must keep its VLANs: %+v", pc)
	}
	enable.Caps.PortNoVlan = true
	if pc := portOf(t, parse(t, enable, lines...).Switch, 3); pc.GetEnabled() || !pc.GetNoVlan() || !membershipUnset(pc) {
		t.Fatalf("the port must be in no VLAN: %+v", pc)
	}
	if pc := portOf(t, parse(t, enable, append(lines, "switch.vlan.2.port.3.mode=untagged")...).Switch, 3); pc.GetNoVlan() || !slices.Equal(pc.GetUntagged(), []int32{20}) {
		t.Fatalf("VLAN lines win: %+v", pc)
	}
	if !slices.Equal(rejectedKeys(p), []string{"switch.port.3.status"}) {
		t.Fatalf("rejected = %v", p.Rejected)
	}
}

// UniFi sends no VLAN lines for an aggregate that allows all VLANs, so a new network must reach its ports.
func TestAcceptedLAG(t *testing.T) {
	vlans := []string{"switch.vlan.1.id=1", "switch.vlan.1.mode=untagged", "switch.vlan.2.id=20", "switch.vlan.2.mode=tagged"}
	lag := []string{"switch.port.3.opmode=aggregate", "switch.port.3.lag=1", "switch.port.4.opmode=aggregate", "switch.port.4.lag=1"}
	allowAll := &modelv1.PortConfig{Enabled: ptr(true), TagAll: true, Untagged: []int32{1}, Pvid: ptr(int32(1))}
	unset := &modelv1.PortConfig{}
	for _, tc := range []struct {
		name  string
		caps  func(*modelv1.Capabilities)
		lines []string
		port3 *modelv1.PortConfig
		port4 *modelv1.PortConfig
		want  []string
	}{
		{"no lines", nil, slices.Concat(vlans, lag), allowAll, allowAll, nil},
		{
			"lines", nil, slices.Concat(vlans, lag, []string{"switch.vlan.1.port.3.mode=exclude", "switch.vlan.2.port.3.mode=untagged", "switch.vlan.1.port.4.mode=exclude", "switch.vlan.2.port.4.mode=untagged"}),
			&modelv1.PortConfig{Enabled: ptr(true), Untagged: []int32{20}, Pvid: ptr(int32(20))}, &modelv1.PortConfig{Enabled: ptr(true), Untagged: []int32{20}, Pvid: ptr(int32(20))}, nil,
		},
		{"disabled port", nil, slices.Concat(vlans, lag, []string{"switch.port.3.status=disabled"}), &modelv1.PortConfig{Enabled: ptr(false)}, allowAll, nil},
		{
			"disabled port, port_no_vlan", func(c *modelv1.Capabilities) { c.PortNoVlan = true },
			slices.Concat(vlans, lag, []string{"switch.port.3.status=disabled"}), &modelv1.PortConfig{Enabled: ptr(false), NoVlan: true}, allowAll, nil,
		},
		{"no VLANs in the push", func(c *modelv1.Capabilities) { c.PortTaggedOnly = true }, lag, unset, unset, nil},
		{"driver without lag_vlans", func(c *modelv1.Capabilities) { c.LagVlans = false }, slices.Concat(vlans, lag), unset, unset, []string{"switch.port.3.vlan", "switch.port.4.vlan"}},
		{
			"driver without lag_vlans, lines", func(c *modelv1.Capabilities) { c.LagVlans = false },
			slices.Concat(vlans, lag, []string{"switch.vlan.1.port.3.mode=exclude", "switch.vlan.2.port.3.mode=untagged"}), unset, unset,
			[]string{"switch.port.3.vlan", "switch.port.4.vlan"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uc := ctx8()
			if tc.caps != nil {
				tc.caps(uc.Caps)
			}
			p := parse(t, uc, tc.lines...)
			if len(p.Switch.GetLags()) != 1 || !slices.Equal(rejectedKeys(p), tc.want) {
				t.Fatalf("lags %v, rejected %v", p.Switch.GetLags(), p.Rejected)
			}
			for n, want := range map[int32]*modelv1.PortConfig{3: tc.port3, 4: tc.port4} {
				want = proto.CloneOf(want)
				want.Index, want.SpeedMbps = n, ptr(int32(0))
				if pc := portOf(t, p.Switch, n); !proto.Equal(pc, want) {
					t.Errorf("port %d: %v, want %v", n, pc, want)
				}
			}
		})
	}
}

// Without its aggregate, a port must not get VLANs from the push: no lines are not "Allow All", and lines are about the
// aggregate.
func TestRefusedLAGKeepsVLANs(t *testing.T) {
	base := []string{
		"switch.vlan.1.id=1", "switch.vlan.1.mode=untagged", "switch.vlan.2.id=20", "switch.vlan.2.mode=tagged",
		"switch.port.3.opmode=aggregate",
	}
	pair := append(slices.Clone(base), "switch.port.3.lag=1", "switch.port.4.opmode=aggregate", "switch.port.4.lag=1")
	blocked := []string{
		"switch.vlan.1.port.3.mode=exclude", "switch.vlan.2.port.3.mode=untagged",
		"switch.vlan.1.port.4.mode=exclude", "switch.vlan.2.port.4.mode=untagged",
	}
	noLAG := func(uc *UnitContext) { uc.Caps.LagStatic = false }
	protected := func(uc *UnitContext) { uc.PortMap.Protected = []int32{4} }
	for _, tc := range []struct {
		name   string
		change func(*UnitContext)
		lines  []string
		ports  []int32
		want   []string
	}{
		{"no support", noLAG, pair, []int32{3, 4}, []string{"switch.port.3.opmode", "switch.port.4.opmode"}},
		{"no support, with VLAN lines", noLAG, append(slices.Clone(pair), blocked...), []int32{3, 4}, []string{"switch.port.3.opmode", "switch.port.4.opmode"}},
		{"one port", nil, append(slices.Clone(base), "switch.port.3.lag=1"), []int32{3}, []string{"switch.port.3.lag"}},
		{"no aggregate id", nil, base, []int32{3}, []string{"switch.port.3.lag"}},
		{"protected member", protected, pair, []int32{3}, []string{"switch.port.3.lag", "switch.port.4"}},
		{"protected member, with VLAN lines", protected, append(slices.Clone(pair), blocked...), []int32{3}, []string{"switch.port.3.lag", "switch.port.4"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uc := ctx8()
			if tc.change != nil {
				tc.change(&uc)
			}
			p := parse(t, uc, tc.lines...)
			if len(p.Switch.GetLags()) != 0 {
				t.Fatalf("lags = %v", p.Switch.GetLags())
			}
			for _, n := range tc.ports {
				if pc := portOf(t, p.Switch, n); pc.GetNoVlan() || !membershipUnset(pc) {
					t.Errorf("port %d must keep its VLANs: %+v", n, pc)
				}
			}
			if !slices.Equal(rejectedKeys(p), tc.want) {
				t.Errorf("rejected = %v, want %v", p.Rejected, tc.want)
			}
		})
	}
}

// The same for a mirror session. UniFi never sends VLAN lines for a mirror port.
func TestRefusedMirrorKeepsVLANs(t *testing.T) {
	base := []string{
		"switch.vlan.1.id=1", "switch.vlan.1.mode=untagged", "switch.vlan.2.id=20", "switch.vlan.2.mode=tagged",
		"switch.port.3.opmode=mirror",
	}
	with := func(lines ...string) []string { return append(slices.Clone(base), lines...) }
	protected := func(n int32) func(*UnitContext) {
		return func(uc *UnitContext) { uc.PortMap.Protected = []int32{n} }
	}
	for _, tc := range []struct {
		name   string
		change func(*UnitContext)
		lines  []string
		want   []string
		dst    int32 // of the session that stays
	}{
		{"no support", func(uc *UnitContext) { uc.Caps.Mirror = false }, with("switch.port.3.mirror_port=4"), []string{"switch.port.3.opmode"}, 0},
		{"no support, no VLANs", func(uc *UnitContext) { uc.Caps = &modelv1.Capabilities{} }, with("switch.port.3.mirror_port=4"), []string{"switch.port.3.opmode", "switch.vlan.2.id"}, 0},
		{"no source", nil, base, []string{"switch.port.3.mirror_port"}, 0},
		{"source is not a number", nil, with("switch.port.3.mirror_port=x"), []string{"switch.port.3.mirror_port"}, 0},
		{"source is the port", nil, with("switch.port.3.mirror_port=3"), []string{"switch.port.3.mirror_port"}, 0},
		{"source does not exist", nil, with("switch.port.3.mirror_port=99"), []string{"switch.port.3.mirror_port"}, 0},
		{"second session", nil, with("switch.port.3.mirror_port=4", "switch.port.2.opmode=mirror", "switch.port.2.mirror_port=5"), []string{"switch.port.3.opmode"}, 2},
		{"protected source", protected(4), with("switch.port.3.mirror_port=4"), []string{"switch.port.3.mirror_port", "switch.port.4"}, 0},
		{"protected source, with VLAN lines", protected(4), with("switch.port.3.mirror_port=4", "switch.vlan.2.port.3.mode=untagged"), []string{"switch.port.3.mirror_port", "switch.port.4"}, 0},
		{"no support, with VLAN lines", func(uc *UnitContext) { uc.Caps.Mirror = false }, with("switch.port.3.mirror_port=4", "switch.vlan.2.port.3.mode=untagged"), []string{"switch.port.3.opmode"}, 0},
	} {
		for _, noVLAN := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/port_no_vlan=%v", tc.name, noVLAN), func(t *testing.T) {
				uc := ctx8()
				if tc.change != nil {
					tc.change(&uc)
				}
				uc.Caps.PortNoVlan = noVLAN
				p := parse(t, uc, tc.lines...)
				if m := p.Switch.GetMirror(); m.GetDestination() != tc.dst {
					t.Errorf("mirror = %v", m)
				}
				if pc := portOf(t, p.Switch, 3); pc.GetNoVlan() || !membershipUnset(pc) {
					t.Errorf("port 3 must keep its VLANs: %+v", pc)
				}
				if !slices.Equal(rejectedKeys(p), tc.want) {
					t.Errorf("rejected = %v, want %v", p.Rejected, tc.want)
				}
			})
		}
	}

	t.Run("protected destination", func(t *testing.T) {
		uc := ctx8()
		uc.PortMap.Protected = []int32{3}
		p := parse(t, uc, with("switch.port.3.mirror_port=4")...)
		if p.Switch.GetMirror() != nil || len(p.Switch.GetPorts()) != 7 || !slices.Equal(rejectedKeys(p), []string{"switch.port.3"}) {
			t.Fatalf("mirror %v, %d ports, rejected %v", p.Switch.GetMirror(), len(p.Switch.GetPorts()), p.Rejected)
		}
		if pc := portOf(t, p.Switch, 4); !pc.GetTagAll() {
			t.Fatalf("the source port has its own config: %+v", pc)
		}
	})
}

// The port of an accepted session needs no VLAN: it only sends copies of frames.
func TestMirrorPortGetsNoVLANs(t *testing.T) {
	lines := []string{
		"switch.vlan.1.id=1", "switch.vlan.1.mode=untagged", "switch.vlan.2.id=20", "switch.vlan.2.mode=tagged",
		"switch.port.3.opmode=mirror", "switch.port.3.mirror_port=4",
	}
	for _, noVLAN := range []bool{false, true} {
		uc := ctx8()
		uc.Caps.PortNoVlan = noVLAN
		p := parse(t, uc, lines...)
		if m := p.Switch.GetMirror(); m.GetDestination() != 3 || !slices.Equal(m.GetSources(), []int32{4}) || len(p.Rejected) != 0 {
			t.Fatalf("mirror %v, rejected %v", m, p.Rejected)
		}
		if pc := portOf(t, p.Switch, 3); pc.GetNoVlan() != noVLAN || !membershipUnset(pc) || pc.GetEnabled() != noVLAN {
			t.Fatalf("port_no_vlan=%v: %+v", noVLAN, pc)
		}
		if pc := portOf(t, p.Switch, 4); !pc.GetTagAll() {
			t.Fatalf("the source port has its own config: %+v", pc)
		}
		if pc := portOf(t, parse(t, uc, append(slices.Clone(lines), "switch.vlan.2.port.3.mode=untagged")...).Switch, 3); pc.GetNoVlan() || !slices.Equal(pc.GetUntagged(), []int32{20}) {
			t.Fatalf("VLAN lines win: %+v", pc)
		}
	}
}

func TestVLANValidation(t *testing.T) {
	uc := ctx8()
	uc.Caps.VlanIdMax = 2000
	p := parse(t, uc,
		"switch.vlan.1.id=1", "switch.vlan.1.mode=untagged",
		"switch.vlan.2.id=0", "switch.vlan.3.id=4095", "switch.vlan.4.id=abc",
		"switch.vlan.5.id=3000", "switch.vlan.6.id=10", "switch.vlan.7.id=10",
		"switch.vlan.8.id=11", "switch.vlan.8.status=disabled", "switch.vlan.9.mode=tagged")
	var ids []int32
	for _, v := range p.Switch.Vlans {
		ids = append(ids, v.GetId())
	}
	if !slices.Equal(ids, []int32{1, 10}) {
		t.Fatalf("vlans = %v, want [1 10]", ids)
	}
	want := []string{"switch.vlan.2.id", "switch.vlan.3.id", "switch.vlan.4.id", "switch.vlan.5.id", "switch.vlan.7.id"}
	if !slices.Equal(rejectedKeys(p), want) {
		t.Fatalf("rejected = %v, want %v", rejectedKeys(p), want)
	}
}

func TestVLANMaxKeepsLowestIDs(t *testing.T) {
	uc := ctx8()
	uc.Caps.VlanMax = 2
	p := parse(t, uc,
		"switch.vlan.1.id=1", "switch.vlan.1.mode=untagged",
		"switch.vlan.2.id=300", "switch.vlan.3.id=20", "switch.vlan.4.id=40")
	var ids []int32
	for _, v := range p.Switch.Vlans {
		ids = append(ids, v.GetId())
	}
	if !slices.Equal(ids, []int32{1, 20}) {
		t.Fatalf("vlans = %v", ids)
	}
	if !slices.Equal(rejectedKeys(p), []string{"switch.vlan.2.id", "switch.vlan.4.id"}) {
		t.Fatalf("rejected = %v", rejectedKeys(p))
	}
	// Membership of a rejected VLAN is rejected too.
	p = parse(t, uc, "switch.vlan.1.id=1", "switch.vlan.2.id=20", "switch.vlan.3.id=30", "switch.vlan.3.port.2.mode=tagged")
	if !slices.Contains(rejectedKeys(p), "switch.vlan.3.port.2.mode") {
		t.Fatalf("rejected = %v", rejectedKeys(p))
	}
}

func TestNoVLANSupport(t *testing.T) {
	uc := ctx8()
	uc.Caps = &modelv1.Capabilities{PortEnable: true}
	p := parse(t, uc,
		"switch.vlan.1.id=1", "switch.vlan.1.mode=untagged", "switch.vlan.2.id=10",
		"switch.vlan.2.port.3.mode=tagged", "switch.port.3.pvid=10")
	if len(p.Switch.Vlans) != 0 {
		t.Fatalf("no VLANs expected: %v", p.Switch.Vlans)
	}
	pc := portOf(t, p.Switch, 3)
	if pc.GetTagAll() || len(pc.GetUntagged()) != 0 || len(pc.GetTagged()) != 0 || pc.Pvid != nil {
		t.Fatalf("membership must stay unset: %+v", pc)
	}
	// UniFi does not allow VLAN 1 on port 3, and the device cannot remove it.
	if !slices.Equal(rejectedKeys(p), []string{"switch.port.3.vlan", "switch.vlan.2.id"}) {
		t.Fatalf("rejected = %v", rejectedKeys(p))
	}
}

func TestAllVLANsBlockedWithoutVLANSupport(t *testing.T) {
	uc := ctx8()
	uc.Caps = &modelv1.Capabilities{PortEnable: true}
	p := parse(t, uc,
		"switch.vlan.1.id=1", "switch.vlan.1.mode=untagged",
		"switch.vlan.1.port.3.mode=exclude", "switch.vlan.1.port.4.mode=untagged",
		// A line of a VLAN that is not in use does not allow anything.
		"switch.vlan.2.id=20", "switch.vlan.2.status=disabled",
		"switch.vlan.1.port.5.mode=exclude", "switch.vlan.2.port.5.mode=tagged",
		"switch.vlan.2.port.6.mode=tagged",
		"switch.vlan.1.port.7.mode=untagged", "switch.vlan.2.port.7.mode=exclude")
	if !slices.Equal(rejectedKeys(p), []string{"switch.port.3.vlan", "switch.port.5.vlan", "switch.port.6.vlan"}) {
		t.Fatalf("rejected = %v", p.Rejected)
	}
	if a, b := portOf(t, p.Switch, 3), portOf(t, p.Switch, 4); a.Enabled != nil || !b.GetEnabled() {
		t.Fatalf("only a port without blocked VLANs can be enabled: %v, %v", a, b)
	}
}

func TestPortKeysGatedByCaps(t *testing.T) {
	lines := []string{
		"switch.vlan.1.id=1", "switch.vlan.1.mode=untagged",
		"switch.port.1.status=disabled",
		"switch.port.2.autoneg=disabled", "switch.port.2.speed=100",
		"switch.port.3.opmode=mirror", "switch.port.3.mirror_port=4",
		"switch.port.5.opmode=aggregate", "switch.port.5.lag=1",
		"switch.port.6.opmode=aggregate", "switch.port.6.lag=1",
		"switch.port.7.pvid=1", "switch.port.7.name=Nope",
		"switch.managementvlan=30",
	}
	uc := ctx8()
	uc.Caps = &modelv1.Capabilities{Vlan_8021Q: true, VlanMax: 4}
	p := parse(t, uc, lines...)
	want := []string{
		"switch.managementvlan", "switch.port.1.status", "switch.port.2.autoneg", "switch.port.3.opmode",
		"switch.port.5.opmode", "switch.port.6.opmode", "switch.port.7.pvid",
	}
	if !slices.Equal(rejectedKeys(p), want) {
		t.Fatalf("rejected = %v, want %v", rejectedKeys(p), want)
	}
	if p.Switch.Mirror != nil || len(p.Switch.Lags) != 0 {
		t.Fatalf("mirror/lag must not be set: %+v %+v", p.Switch.Mirror, p.Switch.Lags)
	}
	for _, pc := range p.Switch.Ports {
		if pc.Enabled != nil || pc.SpeedMbps != nil || pc.GetName() != "" || pc.Pvid != nil {
			t.Fatalf("port %d has gated fields: %+v", pc.GetIndex(), pc)
		}
	}
	if p.System == nil || p.System.GetMgmtVlan() != 0 {
		t.Fatalf("system = %+v", p.System)
	}
	// The default management VLAN is not an error without support.
	uc.Caps = &modelv1.Capabilities{}
	p = parse(t, uc, "switch.managementvlan=1")
	if len(p.Rejected) != 0 {
		t.Fatalf("unexpected rejection %v", p.Rejected)
	}
	// Neither is the VLAN that the device uses now.
	uc.MgmtVLAN = 99
	p = parse(t, uc, "switch.managementvlan=99")
	if len(p.Rejected) != 0 {
		t.Fatalf("unexpected rejection %v", p.Rejected)
	}
}

func TestSpeedParsing(t *testing.T) {
	uc := ctx8()
	uc.Caps.PortTaggedOnly = true // these pushes have no VLANs
	p := parse(t, uc,
		"switch.port.1.autoneg=disabled", "switch.port.1.speed=100", "switch.port.1.duplex=disabled",
		"switch.port.2.autoneg=disabled", "switch.port.2.speed=1000",
		"switch.port.3.autoneg=disabled",
		"switch.port.4.autoneg=maybe",
		"switch.port.5.speed=100",
		"switch.port.6.autoneg=disabled", "switch.port.6.speed=10", "switch.port.6.duplex=weird",
		"switch.port.7.status=weird")
	p1 := portOf(t, p.Switch, 1)
	if p1.GetSpeedMbps() != 100 || p1.GetFullDuplex() {
		t.Fatalf("port 1: %+v", p1)
	}
	p2 := portOf(t, p.Switch, 2)
	if p2.GetSpeedMbps() != 1000 || !p2.GetFullDuplex() {
		t.Fatalf("port 2: %+v", p2)
	}
	for _, i := range []int32{3, 4, 5, 6} {
		pc := portOf(t, p.Switch, i)
		if pc.SpeedMbps == nil || pc.GetSpeedMbps() != 0 || pc.FullDuplex != nil {
			t.Fatalf("port %d must be auto: %+v", i, pc)
		}
	}
	want := []string{"switch.port.3.speed", "switch.port.4.autoneg", "switch.port.6.duplex", "switch.port.7.status"}
	if !slices.Equal(rejectedKeys(p), want) {
		t.Fatalf("rejected = %v, want %v", rejectedKeys(p), want)
	}
}

func TestMirrorAndLAGEdgeCases(t *testing.T) {
	uc := ctx8()
	uc.Caps.PortTaggedOnly = true // these pushes have no VLANs
	p := parse(t, uc,
		"switch.port.1.opmode=mirror", "switch.port.1.mirror_port=1",
		"switch.port.2.opmode=mirror", "switch.port.2.mirror_port=99",
		"switch.port.3.opmode=mirror",
		"switch.port.4.opmode=mirror", "switch.port.4.mirror_port=5",
		"switch.port.6.opmode=mirror", "switch.port.6.mirror_port=7",
		"switch.port.8.opmode=bogus")
	if m := p.Switch.Mirror; m.GetDestination() != 4 || !slices.Equal(m.GetSources(), []int32{5}) {
		t.Fatalf("mirror = %+v", m)
	}
	want := []string{"switch.port.1.mirror_port", "switch.port.2.mirror_port", "switch.port.3.mirror_port", "switch.port.6.opmode"}
	if !slices.Equal(rejectedKeys(p), want) {
		t.Fatalf("rejected = %v, want %v", rejectedKeys(p), want)
	}

	// Supported mirroring with no mirror port means off.
	p = parse(t, uc, "switch.port.1.opmode=switch")
	if p.Switch.Mirror == nil || p.Switch.Mirror.GetDestination() != 0 {
		t.Fatalf("mirror should be off: %+v", p.Switch.Mirror)
	}

	// LAGs: one valid, one with a single port, one without id.
	p = parse(t, uc,
		"switch.port.1.opmode=aggregate", "switch.port.1.lag=2",
		"switch.port.2.opmode=aggregate", "switch.port.2.lag=2",
		"switch.port.3.opmode=aggregate", "switch.port.3.lag=3",
		"switch.port.4.opmode=aggregate")
	if len(p.Switch.Lags) != 1 || p.Switch.Lags[0].GetId() != 2 || !slices.Equal(p.Switch.Lags[0].GetPorts(), []int32{1, 2}) {
		t.Fatalf("lags = %+v", p.Switch.Lags)
	}
	want = []string{"switch.port.3.lag", "switch.port.4.lag"}
	if !slices.Equal(rejectedKeys(p), want) {
		t.Fatalf("rejected = %v, want %v", rejectedKeys(p), want)
	}
	// Port 3 (rejected LAG) is a normal Allow All port; port 1 (member) has no membership, because the push has no VLANs.
	if !portOf(t, p.Switch, 3).GetTagAll() && portOf(t, p.Switch, 3).GetUntagged() != nil {
		t.Fatalf("port 3 should stay default")
	}
	if m := portOf(t, p.Switch, 1); m.GetTagAll() || len(m.GetUntagged()) != 0 {
		t.Fatalf("LAG member must not get Allow All: %+v", m)
	}
}

func TestOutOfProfileAndUnmappedPorts(t *testing.T) {
	uc := ctx8()
	uc.PortMap = PortMap{ProfilePorts: 8, ToDevice: map[int32]int32{1: 3, 2: 4}, Uplink: 1}
	p := parse(t, uc, "switch.port.2.status=disabled", "switch.port.7.status=disabled", "switch.port.12.status=disabled",
		"switch.vlan.1.id=1", "switch.vlan.1.port.12.mode=tagged")
	if len(p.Switch.Ports) != 2 || p.Switch.Ports[0].GetIndex() != 3 || p.Switch.Ports[1].GetIndex() != 4 {
		t.Fatalf("ports must be in device indices: %+v", p.Switch.Ports)
	}
	if portOf(t, p.Switch, 4).GetEnabled() {
		t.Fatal("UniFi port 2 maps to device port 4 and must be disabled")
	}
	want := []string{"switch.port.12", "switch.vlan.*.port.12.mode"}
	if !slices.Equal(rejectedKeys(p), want) {
		t.Fatalf("rejected = %v, want %v", rejectedKeys(p), want)
	}
}

func TestUnsupportedFeatureValues(t *testing.T) {
	uc := ctx8()
	neutral := []string{
		"switch.stp.status=disabled", "switch.port.1.stp.port_mode=enabled", "switch.port.1.stp.edge=auto",
		"switch.port.1.stp.bpdu_guard=disabled", "switch.port.1.keepalive=disabled", "switch.port.1.fec=disabled",
		"switch.port.1.egress_rate_limit_kbps=0", "switch.dot1x.status=disabled", "switch.port.1.dot1x.mode=force_authorized",
		"switch.dhcp_snoop.status=disabled", "switch.routing_enabled=false", "switch.vlan.1.igmp_snooping=false",
		"switch.port.1.lldpmed.opmode=disabled", "switch.stp.priority=4096",
	}
	if p := parse(t, uc, neutral...); len(p.Rejected) != 0 || len(p.Unhandled) != 0 {
		t.Fatalf("neutral values must be silent: %+v", p)
	}
	active := []string{
		"switch.stp.status=enabled", "switch.port.1.stp.port_mode=disabled", "switch.port.1.stp.edge=enabled",
		"switch.port.1.stp.bpdu_guard=enabled", "switch.port.1.keepalive=enabled", "switch.port.1.fec=cl-91",
		"switch.port.1.egress_rate_limit_kbps=500", "switch.dot1x.status=enabled", "switch.port.1.dot1x.mode=auto",
		"switch.dhcp_snoop.status=enabled", "switch.routing_enabled=true", "switch.vlan.1.igmp_snooping=true",
		"switch.jumboframes=enabled", "switch.snmp.status=enabled", "switch.port.1.isolation=enabled",
		"switch.port.1.port-security=enabled", "switch.port.1.stormctrl.status=enabled", "switch.port.1.ld_mode=enabled",
	}
	p := parse(t, uc, active...)
	if len(p.Rejected) != len(active) {
		t.Fatalf("expected %d rejections, got %d: %v", len(active), len(p.Rejected), rejectedKeys(p))
	}
	for _, r := range p.Rejected {
		if r.Message == "" || strings.Contains(r.Message, "=") {
			t.Fatalf("bad message %q", r.Message)
		}
	}
	// A device with IGMP support accepts the IGMP key as a no-op.
	uc.Caps.IgmpGlobal = true
	if p := parse(t, uc, "switch.vlan.1.igmp_snooping=true"); len(p.Rejected) != 0 {
		t.Fatalf("IGMP must be accepted: %v", p.Rejected)
	}
}

func TestSystemParsing(t *testing.T) {
	uc := ctx8()
	p := parse(t, uc,
		"switch.managementvlan=20", "system.timezone= PST8PDT ", "locale.timezone=UTC",
		"ntpclient.2.server=b.example", "ntpclient.2.status=enabled",
		"ntpclient.1.server=a.example", "ntpclient.1.status=enabled",
		"ntpclient.3.server=off.example", "ntpclient.3.status=disabled",
		"ntpclient.4.status=enabled",
		"syslog.remote.status=enabled", "syslog.remote.ip=192.0.2.9", "syslog.remote.port=514")
	got := p.System
	if got.GetMgmtVlan() != 20 || got.GetTimezone() != "PST8PDT" ||
		!slices.Equal(got.GetNtpServers(), []string{"a.example", "b.example"}) ||
		!slices.Equal(got.GetSyslogHosts(), []string{"192.0.2.9"}) {
		t.Fatalf("system = %+v", got)
	}
	if p.Switch != nil {
		t.Fatal("no switch keys, no switch config")
	}
	// locale.timezone is the fallback.
	p = parse(t, uc, "locale.timezone=UTC", "syslog.remote.status=disabled", "syslog.remote.ip=192.0.2.9")
	if p.System.GetTimezone() != "UTC" || len(p.System.GetSyslogHosts()) != 0 {
		t.Fatalf("system = %+v", p.System)
	}
	// Invalid management VLAN.
	p = parse(t, uc, "switch.managementvlan=5000")
	if !slices.Equal(rejectedKeys(p), []string{"switch.managementvlan"}) || p.System.GetMgmtVlan() != 0 {
		t.Fatalf("rejected = %v", p.Rejected)
	}
}

func TestParseIsDeterministic(t *testing.T) {
	raw := readFile(t, "systemcfg/unsupported-features.txt")
	first, _ := ParseSystemCfg(raw, ctx8())
	for i := 0; i < 5; i++ {
		again, _ := ParseSystemCfg(raw, ctx8())
		if string(parsedJSON(t, first)) != string(parsedJSON(t, again)) {
			t.Fatal("parse is not deterministic")
		}
	}
}

func TestFilterProtected(t *testing.T) {
	uc := ctx8()
	uc.PortMap.Protected = []int32{7, 8, 42}
	desired := &modelv1.SwitchConfig{
		Vlans: []*modelv1.Vlan{{Id: 1}, {Id: 10}},
		Ports: []*modelv1.PortConfig{
			{Index: 1, TagAll: true, Untagged: []int32{1}},
			{Index: 7, TagAll: true, Untagged: []int32{1}, Enabled: ptr(true), SpeedMbps: ptr(int32(0)), Name: "Cosmetic"},
			{Index: 8, Enabled: ptr(false)},
		},
		Lags:   []*modelv1.Lag{{Id: 1, Ports: []int32{2, 3}}, {Id: 2, Ports: []int32{4, 7}}},
		Mirror: &modelv1.Mirror{Destination: 5, Sources: []int32{8}},
	}
	before := desired.String()
	out, errs := FilterProtected(desired, uc)
	if desired.String() != before {
		t.Fatal("FilterProtected changed its argument")
	}
	if len(out.Ports) != 1 || out.Ports[0].GetIndex() != 1 {
		t.Fatalf("ports = %+v", out.Ports)
	}
	if len(out.Lags) != 1 || out.Lags[0].GetId() != 1 {
		t.Fatalf("lags = %+v", out.Lags)
	}
	if out.Mirror != nil {
		t.Fatalf("mirror = %+v", out.Mirror)
	}
	var keys []string
	for _, e := range errs {
		keys = append(keys, e.Key)
	}
	// Port 7 is rejected through its LAG, also for port 4; port 8 through disable and the mirror, also for port 5.
	if !slices.Equal(keys, []string{"switch.port.4.lag", "switch.port.5.mirror_port", "switch.port.7", "switch.port.8"}) {
		t.Fatalf("errs = %v", errs)
	}

	// Nothing protected: same pointer, no errors. nil desired is fine.
	uc.PortMap.Protected = nil
	if out2, errs2 := FilterProtected(desired, uc); out2 != desired || errs2 != nil {
		t.Fatal("expected the input back")
	}
	if out3, errs3 := FilterProtected(nil, uc); out3 != nil || errs3 != nil {
		t.Fatal("nil in, nil out")
	}
}

func TestFilterProtectedDefaultPortIsSilent(t *testing.T) {
	uc := ctx8()
	uc.PortMap.Protected = []int32{8}
	p := parse(t, uc, "switch.vlan.1.id=1", "switch.vlan.1.mode=untagged", "switch.port.8.opmode=switch")
	if len(p.Rejected) != 0 {
		t.Fatalf("default config of a protected port must be silent: %v", p.Rejected)
	}
	for _, pc := range p.Switch.Ports {
		if pc.GetIndex() == 8 {
			t.Fatal("protected port 8 must not be in desired")
		}
	}
}

func TestFilterProtectedTouchedConditions(t *testing.T) {
	cases := map[string]*modelv1.PortConfig{
		"disabled":     {Enabled: ptr(false)},
		"forced speed": {SpeedMbps: ptr(int32(100))},
		"duplex":       {FullDuplex: ptr(false)},
		"tagged list":  {Tagged: []int32{10}},
		"explicit":     {Untagged: []int32{10}},
		"two untagged": {TagAll: true, Untagged: []int32{1, 2}},
		"allow all":    {TagAll: true, Untagged: []int32{1}, Enabled: ptr(true)},
		"empty":        {},
		"name only":    {Name: "x"},
		"lag member":   {},
		"no VLAN":      {NoVlan: true},
	}
	want := map[string]bool{"disabled": true, "forced speed": true, "duplex": true, "tagged list": true, "explicit": true, "two untagged": true, "no VLAN": true}
	for name, pc := range cases {
		if got := portTouched(pc); got != want[name] {
			t.Errorf("%s: touched = %v, want %v", name, got, want[name])
		}
	}
}

func TestPortNamesUseCaps(t *testing.T) {
	p := parse(t, ctx8(), "switch.port.2.name=Server Rack", "switch.port.1.opmode=switch")
	if portOf(t, p.Switch, 2).GetName() != "Server Rack" {
		t.Fatal("name lost")
	}
	uc := ctx8()
	uc.Caps.PortNames = false
	p = parse(t, uc, "switch.vlan.1.id=1", "switch.port.2.name=Server Rack")
	if portOf(t, p.Switch, 2).GetName() != "" || len(p.Rejected) != 0 {
		t.Fatalf("name must be ignored silently: %+v", p.Rejected)
	}
}

func TestNaturalLess(t *testing.T) {
	keys := []string{"switch.port.10.x", "switch.port.2.x", "switch.port.2", "switch.port.2.a", "switch.vlan.1"}
	got := slices.Clone(keys)
	slices.SortFunc(got, func(a, b string) int {
		switch {
		case naturalLess(a, b):
			return -1
		case naturalLess(b, a):
			return 1
		}
		return 0
	})
	want := []string{"switch.port.2", "switch.port.2.a", "switch.port.2.x", "switch.port.10.x", "switch.vlan.1"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}
