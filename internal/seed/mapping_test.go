// SPDX-License-Identifier: BSD-2-Clause

package seed

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/class"
	"github.com/dusansimic/unibridge/internal/core"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/unifiapi"
)

// testNetworks has the default network (as 10.6.109 sends it, without "enabled"), VLAN 10, 20 and 30,
// two networks with VLAN 40, and a WAN.
func testNetworks() []unifiapi.Network {
	vlan := func(id, name string, v int) unifiapi.Network {
		return unifiapi.Network{ID: id, Name: name, Purpose: "vlan-only", VLANEnabled: true, VLAN: unifiapi.VLANID(v)}
	}
	return []unifiapi.Network{
		{ID: "n1", Name: "Default", Purpose: "corporate"},
		vlan("n10", "ten", 10),
		vlan("n20", "twenty", 20),
		vlan("n30", "thirty", 30),
		vlan("n40a", "forty a", 40),
		vlan("n40b", "forty b", 40),
		{ID: "wan", Name: "Internet", Purpose: "wan"},
	}
}

func testCaps() *modelv1.Capabilities {
	return &modelv1.Capabilities{Vlan_8021Q: true, Pvid: true, PortEnable: true, PortSpeed: true}
}

// devPort is an enabled port with automatic speed. The first untagged VLAN is the PVID.
func devPort(index int32, untagged []int32, tagged ...int32) *modelv1.PortConfig {
	p := &modelv1.PortConfig{Index: index, Enabled: ptr(true), Untagged: untagged, Tagged: tagged, SpeedMbps: ptr(int32(0))}
	if len(untagged) > 0 {
		p.Pvid = ptr(untagged[0])
	}
	return p
}

func ids(v ...int32) []int32 { return v }

// testUnit is a switch with these ports. Port 1 is the uplink. UniFi ports and device ports are equal.
func testUnit(ports ...*modelv1.PortConfig) core.SeedUnit {
	pm := class.PortMap{ProfilePorts: int32(len(ports)), ToDevice: map[int32]int32{}, Uplink: 1, Protected: ids(1)}
	for _, p := range ports {
		pm.ToDevice[p.GetIndex()] = p.GetIndex()
	}
	vlans := map[int32]bool{1: true}
	for _, p := range ports {
		for _, v := range slices.Concat(p.GetUntagged(), p.GetTagged()) {
			vlans[v] = true
		}
	}
	cfg := &modelv1.SwitchConfig{Ports: ports}
	for v := range vlans {
		cfg.Vlans = append(cfg.Vlans, &modelv1.Vlan{Id: v})
	}
	return core.SeedUnit{ID: "sw/1", MAC: "02:00:00:00:00:01", PortMap: pm, Protected: ids(1), Caps: testCaps(), Config: cfg}
}

// over parses an override.
func over(t testing.TB, s string) unifiapi.Override {
	t.Helper()
	var o unifiapi.Override
	if err := json.Unmarshal([]byte(s), &o); err != nil {
		t.Fatal(err)
	}
	return o
}

func text1(o unifiapi.Override) string {
	b, err := json.Marshal(o)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func TestViewPort(t *testing.T) {
	table := newNetworkTable(testNetworks())
	cases := []struct {
		override string // "" is none
		want     string // untagged, tagged or "all", and more
		reason   string
	}{
		{override: "", want: "U[1] all"},
		{override: `{}`, want: "U[1] all"},
		{override: `{"native_networkconf_id":"n10","tagged_vlan_mgmt":"auto","forward":"all"}`, want: "U[10] all"},
		{override: `{"native_networkconf_id":"","forward":"all"}`, want: "U[] all"},
		{override: `{"native_networkconf_id":"n10","tagged_vlan_mgmt":"block_all","forward":"native"}`, want: "U[10] T[]"},
		{override: `{"native_networkconf_id":"n10","forward":"native"}`, want: "U[10] T[]"},
		{override: `{"tagged_vlan_mgmt":"block_all"}`, want: "U[1] T[]"},
		{
			override: `{"native_networkconf_id":"n10","tagged_vlan_mgmt":"custom","forward":"customize","excluded_networkconf_ids":["n20","gone"]}`,
			want:     "U[10] T[1 30 40]",
		},
		{override: `{"native_networkconf_id":"","tagged_vlan_mgmt":"custom","excluded_networkconf_ids":["n1","n40a"]}`, want: "U[] T[10 20 30 40]"},
		{
			override: `{"native_networkconf_id":"","tagged_vlan_mgmt":"custom","excluded_networkconf_ids":["n1","n10","n20","n30","n40a","n40b"]}`,
			want:     "U[] T[] off none",
		},
		{override: `{"native_networkconf_id":"","tagged_vlan_mgmt":"block_all","forward":"native"}`, want: "U[] T[] off none"},
		{override: `{"native_networkconf_id":"n10","forward":"disabled"}`, want: "U[] T[] off none"},
		{override: `{"forward":"customize"}`, want: "U[1] T[10 20 30 40]"},
		{override: `{"forward":"disabled","native_networkconf_id":"","tagged_vlan_mgmt":"block_all"}`, want: "U[] T[] off none"},
		{override: `{"autoneg":false,"speed":100,"full_duplex":true}`, want: "U[1] all 100 full"},
		{override: `{"autoneg":false,"speed":1000}`, want: "U[1] all 1000 full"},
		{override: `{"autoneg":true,"speed":100}`, want: "U[1] all"},
		{override: `{"portconf_id":"p1"}`, reason: "port profile"},
		{override: `{"voice_networkconf_id":"n20"}`, reason: "voice"},
		{override: `{"voice_networkconf_id":"","portconf_id":"","op_mode":"switch"}`, want: "U[1] all"},
		{override: `{"op_mode":"aggregate"}`, reason: "LAG or a mirror"},
		{override: `{"op_mode":"mirror"}`, reason: "LAG or a mirror"},
		{override: `{"native_networkconf_id":"gone"}`, reason: "membership not known"},
		{override: `{"forward":"something"}`, reason: "membership not known"},
		{override: `{"tagged_vlan_mgmt":5}`, reason: "membership not known"},
		{override: `{"autoneg":false,"speed":"fast"}`, reason: "membership not known"},
	}
	for _, c := range cases {
		var o unifiapi.Override
		if c.override != "" {
			o = over(t, c.override)
		}
		pc, reasons := viewPort(o, table)
		if c.reason != "" {
			if pc != nil || !strings.Contains(strings.Join(reasons, ";"), c.reason) {
				t.Errorf("%s: want the reason %q, got %v %v", c.override, c.reason, pc, reasons)
			}
			continue
		}
		if pc == nil {
			t.Errorf("%s: %v", c.override, reasons)
			continue
		}
		got := fmt.Sprintf("U%v T%v", pc.GetUntagged(), pc.GetTagged())
		if pc.GetTagAll() {
			got = fmt.Sprintf("U%v all", pc.GetUntagged())
		}
		if !pc.GetEnabled() {
			got += " off"
		}
		if pc.GetNoVlan() {
			got += " none"
		}
		if pc.GetSpeedMbps() != 0 {
			got += fmt.Sprintf(" %d full", pc.GetSpeedMbps())
		}
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.override, got, c.want)
		}
	}
}

// describe shows a port of a plan in one line.
func describe(p *plan, port int32) string {
	for _, w := range p.writes {
		if w.GetPort() == port {
			var f []string
			for _, x := range w.GetFields() {
				f = append(f, fmt.Sprintf("%s:%s>%s", x.GetName(), x.GetBefore(), x.GetAfter()))
			}
			return "write " + strings.Join(f, " ")
		}
	}
	for _, s := range p.skipped {
		if s.GetPort() == port {
			return "skip " + strings.Join(s.GetReasons(), "; ")
		}
	}
	return "equal"
}

func mustPlan(t testing.TB, in input) *plan {
	t.Helper()
	p, err := makePlan(in)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// Port 2 of a switch with the uplink on port 1, against each kind of override.
func TestPlanPort(t *testing.T) {
	access10 := devPort(2, ids(10))
	trunk := devPort(2, ids(10), 20)
	off := devPort(2, ids(10))
	off.Enabled = ptr(false)
	forced := devPort(2, ids(1))
	forced.SpeedMbps, forced.FullDuplex = ptr(int32(100)), ptr(true)
	half := proto.CloneOf(forced)
	half.FullDuplex = ptr(false)
	pvid := devPort(2, ids(10))
	pvid.Pvid = ptr(int32(20))

	// The default for device VLAN 1 untagged: U[1] with every network tagged is not the device.
	cases := []struct {
		name     string
		port     *modelv1.PortConfig
		override string
		mirror   *modelv1.Mirror
		lag      []*modelv1.Lag
		want     string
	}{
		{
			name: "access port", port: access10,
			want: "write native_networkconf_id:>ten tagged_vlan_mgmt:>block_all forward:>native",
		},
		{
			name: "access port that is equal", port: access10,
			override: `{"port_idx":2,"native_networkconf_id":"n10","tagged_vlan_mgmt":"block_all","forward":"native"}`, want: "equal",
		},
		{
			name: "trunk", port: trunk,
			want: "write native_networkconf_id:>ten tagged_vlan_mgmt:>custom forward:>customize " +
				"excluded_networkconf_ids:>Default, forty a, forty b, thirty",
		},
		{
			name: "tagged only", port: devPort(2, nil, 10, 20),
			want: "write native_networkconf_id:>none tagged_vlan_mgmt:>custom forward:>customize " +
				"excluded_networkconf_ids:>Default, forty a, forty b, thirty",
		},
		{
			name: "custom to access", port: access10,
			override: `{"port_idx":2,"native_networkconf_id":"n20","tagged_vlan_mgmt":"custom","forward":"customize","excluded_networkconf_ids":["n1","gone"]}`,
			want: "write native_networkconf_id:twenty>ten tagged_vlan_mgmt:custom>block_all forward:customize>native " +
				"excluded_networkconf_ids:Default, unknown network>",
		},
		{
			name: "disable", port: off,
			want: "write native_networkconf_id:>none tagged_vlan_mgmt:>block_all forward:>disabled",
		},
		{name: "two disabled ports", port: off, override: `{"port_idx":2,"forward":"disabled","native_networkconf_id":"n20"}`, want: "equal"},
		{
			name: "enable", port: access10,
			override: `{"port_idx":2,"native_networkconf_id":"","tagged_vlan_mgmt":"block_all","forward":"disabled"}`,
			want:     "write native_networkconf_id:none>ten forward:disabled>native",
		},
		{
			name: "forced speed", port: forced, override: `{"port_idx":2,"tagged_vlan_mgmt":"block_all","forward":"native"}`,
			want: "write autoneg:>false speed:>100 full_duplex:>true",
		},
		{
			name: "automatic speed", port: access10,
			override: `{"port_idx":2,"native_networkconf_id":"n10","tagged_vlan_mgmt":"block_all","forward":"native","autoneg":false,"speed":100,"full_duplex":true}`,
			want:     "write autoneg:false>true speed:100> full_duplex:true>",
		},
		{name: "half duplex", port: half, want: "skip UniFi does not support half duplex"},
		{name: "two untagged", port: devPort(2, ids(10, 20)), want: "skip more than one untagged VLAN"},
		{name: "PVID", port: pvid, want: "skip the PVID is not the untagged VLAN"},
		{name: "no VLAN", port: devPort(2, nil), want: "skip the port has no VLAN"},
		{
			// The controller disables a port without a VLAN, so UniFi cannot give an enabled one.
			name: "no VLAN on both sides", port: devPort(2, nil),
			override: `{"port_idx":2,"native_networkconf_id":"","tagged_vlan_mgmt":"block_all","forward":"native"}`,
			want:     "skip the port has no VLAN",
		},
		{
			name: "disabled and blocked in UniFi", port: off,
			override: `{"port_idx":2,"native_networkconf_id":"","tagged_vlan_mgmt":"block_all","forward":"native"}`, want: "equal",
		},
		{
			name: "blocked in UniFi", port: access10,
			override: `{"port_idx":2,"native_networkconf_id":"","tagged_vlan_mgmt":"block_all","forward":"native"}`,
			want:     "write native_networkconf_id:none>ten",
		},
		{name: "VLAN without network", port: devPort(2, ids(99), 98), want: "skip no UniFi network for VLAN 98, 99"},
		{name: "ambiguous VLAN", port: devPort(2, ids(40)), want: "skip VLAN 40: UniFi has more than one network with this VLAN"},
		{
			name: "mirror", port: access10, mirror: &modelv1.Mirror{Destination: 3, Sources: ids(2)},
			want: "skip the device uses this port for a mirror",
		},
		{name: "LAG", port: access10, lag: []*modelv1.Lag{{Id: 1, Ports: ids(2, 3)}}, want: "skip the device uses this port for a LAG"},
		{name: "port profile", port: access10, override: `{"port_idx":2,"portconf_id":"x"}`, want: "skip UniFi uses a port profile on this port"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := input{unit: testUnit(devPort(1, ids(1)), c.port), networks: testNetworks()}
			in.unit.Config.Mirror, in.unit.Config.Lags = c.mirror, c.lag
			if c.override != "" {
				in.overrides = []unifiapi.Override{over(t, c.override)}
			}
			p := mustPlan(t, in)
			if got := describe(p, 2); got != c.want {
				t.Errorf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}

func TestProtectedAndUnmappedPorts(t *testing.T) {
	unit := testUnit(devPort(1, ids(10)), devPort(2, ids(10)), devPort(3, ids(10)), devPort(4, ids(10)))
	// UniFi port 2 is protected, device port 3 by another unit, and port 4 has no UniFi port.
	unit.PortMap.Protected, unit.Protected = ids(1, 2), ids(3)
	delete(unit.PortMap.ToDevice, 4)
	p := mustPlan(t, input{unit: unit, networks: testNetworks()})
	if len(p.writes) != 0 || len(p.ports) != 0 {
		t.Fatalf("a protected port is written: %v", p.writes)
	}
	for port, want := range map[int32]string{1: "protected", 2: "protected", 3: "protected", 4: "not in the port map"} {
		if got := describe(p, port); !strings.Contains(got, want) {
			t.Errorf("port %d: %q", port, got)
		}
	}
}

// The plan uses UniFi port numbers for the overrides, and device port numbers for all else.
// UniFi replaces the id of a network that does not exist when it gets the override again, and a write sends all overrides.
func TestUnknownNetworkOfAnotherPort(t *testing.T) {
	unit := testUnit(devPort(1, ids(1)), devPort(2, ids(10)), devPort(3, ids(10)), devPort(4, ids(50)))
	for name, c := range map[string]struct {
		override string
		blocked  bool
	}{
		"native of the uplink":       {`{"port_idx":1,"native_networkconf_id":"gone"}`, true},
		"voice":                      {`{"port_idx":1,"voice_networkconf_id":"gone"}`, true},
		"excluded":                   {`{"port_idx":9,"tagged_vlan_mgmt":"custom","excluded_networkconf_ids":["n10","gone"]}`, true},
		"field we do not know":       {`{"port_idx":1,"some_networkconf_id":"gone"}`, true},
		"list we do not know":        {`{"port_idx":1,"some_networkconf_ids":["n10","gone"]}`, true},
		"known":                      {`{"port_idx":1,"native_networkconf_id":"n30","voice_networkconf_id":"","excluded_networkconf_ids":["wan"]}`, false},
		"a port that is overwritten": {`{"port_idx":3,"native_networkconf_id":"n10","forward":"customize","excluded_networkconf_ids":["gone"]}`, false},
	} {
		p := mustPlan(t, input{unit: unit, networks: testNetworks(), create: ids(50), overrides: []unifiapi.Override{over(t, c.override)}})
		if len(p.creates) != 1 || len(p.writes) < 1 || (len(p.writes) == 1) != c.blocked || len(p.ports) != len(p.writes)-1 {
			t.Errorf("%s: writes %v", name, p.writes)
		}
		if got := describe(p, 2); strings.Contains(got, "does not exist any more") != c.blocked {
			t.Errorf("%s: port 2 %q", name, got)
		}
	}
}

// Only the override of the first port of a LAG says which ports are in it.
func TestUniFiLAG(t *testing.T) {
	unit := testUnit(devPort(1, ids(1)), devPort(2, ids(10)), devPort(3, ids(10)), devPort(4, ids(10)))
	for _, o := range []string{
		`{"port_idx":2,"op_mode":"aggregate","aggregate_members":[2,3]}`,
		`{"port_idx":2,"op_mode":"aggregate","aggregate_num_ports":2}`,
	} {
		p := mustPlan(t, input{unit: unit, networks: testNetworks(), overrides: []unifiapi.Override{over(t, o)}})
		if !strings.Contains(describe(p, 2), "LAG") || !strings.Contains(describe(p, 3), "LAG") || !strings.HasPrefix(describe(p, 4), "write") {
			t.Errorf("%s: %q %q %q", o, describe(p, 2), describe(p, 3), describe(p, 4))
		}
	}
}

func TestPortMap(t *testing.T) {
	unit := testUnit(devPort(1, ids(1)), devPort(2, ids(20)))
	unit.PortMap = class.PortMap{ToDevice: map[int32]int32{5: 2, 8: 1}, Uplink: 8, Protected: ids(8)}
	p := mustPlan(t, input{unit: unit, networks: testNetworks(), overrides: []unifiapi.Override{
		over(t, `{"port_idx":2,"native_networkconf_id":"n20"}`), // UniFi port 2 is not device port 2
	}})
	var port []int32
	for _, w := range p.writes {
		port = append(port, w.GetUnifiPort(), w.GetPort())
	}
	if !slices.Equal(port, ids(5, 2)) || p.changes[len(p.changes)-1].GetPort() != 2 {
		t.Fatalf("%v %v", p.writes, p.changes)
	}
}

func TestMissingVLANs(t *testing.T) {
	unit := testUnit(devPort(1, ids(1)), devPort(2, ids(50), 40, 30), devPort(3, ids(60)))
	in := input{unit: unit, networks: testNetworks()}
	p := mustPlan(t, in)
	var got []string
	for _, m := range p.missing {
		got = append(got, fmt.Sprintf("%d %s %v %v %q", m.GetVlan(), m.GetName(), m.GetPorts(), m.GetCreate(), m.GetProblem()))
	}
	want := []string{
		`40 VLAN 40 [2] false "UniFi has more than one network with this VLAN"`,
		`50 VLAN 50 [2] false ""`,
		`60 VLAN 60 [3] false ""`,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("missing:\n%s", strings.Join(got, "\n"))
	}
	if len(p.creates) != 0 || !strings.Contains(describe(p, 3), "no UniFi network for VLAN 60") {
		t.Fatalf("without a selection: %v %s", p.creates, describe(p, 3))
	}

	in.create = ids(60, 60)
	p = mustPlan(t, in)
	if len(p.creates) != 1 || p.creates[0] != (newNetwork{vlan: 60, name: "VLAN 60"}) || !p.missing[2].GetCreate() {
		t.Fatalf("creates %v", p.creates)
	}
	// The network is the first write, with its exact fields.
	var fields []string
	for _, f := range p.writes[0].GetFields() {
		fields = append(fields, f.GetName()+"="+f.GetAfter())
	}
	if p.writes[0].GetVlan() != 60 || p.writes[0].GetPort() != 0 ||
		strings.Join(fields, " ") != "name=VLAN 60 purpose=vlan-only enabled=true vlan_enabled=true vlan=60" {
		t.Fatalf("network write %v", p.writes[0])
	}
	if got := describe(p, 3); got != "write native_networkconf_id:>new network VLAN 60 tagged_vlan_mgmt:>block_all forward:>native" {
		t.Fatalf("port 3: %s", got)
	}
	if !strings.Contains(describe(p, 2), "skip") {
		t.Fatal("port 2 needs VLAN 40")
	}

	for name, create := range map[string][]int32{
		"has a network": ids(10), "not on the device": ids(70), "ambiguous": ids(40), "default": ids(1),
	} {
		in.create = create
		if _, err := makePlan(in); !errors.Is(err, ErrStale) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A port that UniFi gives every network must lose the new one, too: it is in the excluded list of the other ports.
func TestNewNetworksCount(t *testing.T) {
	unit := testUnit(devPort(1, ids(1)), devPort(2, ids(50)), devPort(3, ids(1), 10))
	p := mustPlan(t, input{unit: unit, networks: testNetworks(), create: ids(50)})
	if got := describe(p, 3); !strings.HasSuffix(got, "excluded_networkconf_ids:>forty a, forty b, new network VLAN 50, thirty, twenty") {
		t.Fatalf("port 3: %s", got)
	}
}

// Without the capability, a setting is not compared.
func TestCapabilities(t *testing.T) {
	port := devPort(2, ids(10))
	port.Enabled, port.SpeedMbps = ptr(false), ptr(int32(100))
	unit := testUnit(devPort(1, ids(1)), port)
	unit.Caps = &modelv1.Capabilities{}
	p := mustPlan(t, input{unit: unit, networks: testNetworks()})
	if len(p.writes) != 0 || len(p.changes) != 0 || len(p.missing) != 0 || len(p.skipped) != 0 {
		t.Fatalf("%v %v %v %v", p.writes, p.changes, p.missing, p.skipped)
	}
}

func TestNotes(t *testing.T) {
	port := devPort(2, ids(10), 20)
	port.Name = "printer"
	unit := testUnit(devPort(1, ids(1)), port)
	unit.Config.Mirror = &modelv1.Mirror{Destination: 9, Sources: ids(8)}
	unit.Config.Lags = []*modelv1.Lag{{Id: 1, Ports: ids(8, 9)}}
	p := mustPlan(t, input{unit: unit, networks: testNetworks()})
	all := strings.Join(p.notes, "\n")
	for _, want := range []string{"mirror", "LAGs", "Port names", "System settings", "does not carry the networks that somebody creates later"} {
		if !strings.Contains(all, want) {
			t.Errorf("no note about %s: %s", want, all)
		}
	}
}

func TestNoteAboutDisabledPorts(t *testing.T) {
	const off = `{"port_idx":2,"native_networkconf_id":"","tagged_vlan_mgmt":"block_all","forward":"disabled"}`
	for _, c := range []struct {
		untagged []int32
		speed    int32
		want     bool
	}{{ids(10), 0, true}, {nil, 100, true}, {nil, 0, false}} {
		port := devPort(2, c.untagged)
		port.Enabled, port.SpeedMbps = ptr(false), ptr(c.speed)
		in := input{unit: testUnit(devPort(1, ids(1)), port), networks: testNetworks(), overrides: []unifiapi.Override{over(t, off)}}
		p := mustPlan(t, in)
		if len(p.writes) != 0 || strings.Contains(strings.Join(p.notes, " "), "A disabled port") != c.want {
			t.Errorf("%v: %v %v", c.untagged, p.writes, p.notes)
		}
		in.overrides = nil // now the seed disables the port in UniFi
		p = mustPlan(t, in)
		if len(p.writes) != 1 || strings.Contains(strings.Join(p.notes, " "), "A disabled port") != c.want {
			t.Errorf("%v, port enabled in UniFi: %v %v", c.untagged, p.writes, p.notes)
		}
	}
}

// UniFi excludes a new network from a port with a custom list. A write that does not set the list must not show it.
func TestSpeedOnlyWithNewNetwork(t *testing.T) {
	port := devPort(2, ids(10), 20)
	port.SpeedMbps, port.FullDuplex = ptr(int32(100)), ptr(true)
	p := mustPlan(t, input{
		unit: testUnit(devPort(1, ids(1)), port, devPort(3, ids(50))), networks: testNetworks(), create: ids(50),
		overrides: []unifiapi.Override{over(t, `{"port_idx":2,"native_networkconf_id":"n10","tagged_vlan_mgmt":"custom",
			"forward":"customize","excluded_networkconf_ids":["n1","n30","n40a","n40b"]}`)},
	})
	if got := describe(p, 2); got != "write autoneg:>false speed:>100 full_duplex:>true" {
		t.Fatalf("port 2: %s", got)
	}
}

// The merge keeps all other overrides and all unknown fields, also large numbers.
func TestMerge(t *testing.T) {
	fresh := []unifiapi.Override{
		over(t, `{"port_idx":2,"native_networkconf_id":"n20","unknown":{"big":123456789012345678901,"f":1.50},"speed":100,"autoneg":false,"excluded_networkconf_ids":["n1"]}`),
		over(t, `{"port_idx":7,"name":"other","big":9007199254740993}`),
		over(t, `{"no_port":true}`),
	}
	before := []string{text1(fresh[0]), text1(fresh[1]), text1(fresh[2])}
	unit := testUnit(devPort(1, ids(1)), devPort(2, ids(10)), devPort(3, ids(20)))
	p := mustPlan(t, input{unit: unit, networks: testNetworks(), overrides: fresh[:1]})
	out := merge(fresh, p.ports)
	want := []string{
		`{"autoneg":true,"forward":"native","native_networkconf_id":"n10","port_idx":2,"tagged_vlan_mgmt":"block_all",` +
			`"unknown":{"big":123456789012345678901,"f":1.50}}`,
		before[1],
		before[2],
		`{"forward":"native","native_networkconf_id":"n20","port_idx":3,"tagged_vlan_mgmt":"block_all"}`,
	}
	var got []string
	for _, o := range out {
		got = append(got, text1(o))
	}
	if !slices.Equal(got, want) {
		t.Fatalf("merge:\n%s", strings.Join(got, "\n"))
	}
	if text1(fresh[0]) != before[0] {
		t.Fatal("the fresh overrides changed")
	}
}

func TestChangedPortAndLost(t *testing.T) {
	o := `{"port_idx":2,"excluded_networkconf_ids":["a","b"],"big":9007199254740993}`
	w := []portWrite{{unifiPort: 2, before: over(t, o)}}
	for name, c := range map[string]struct {
		fresh   string
		changed bool
	}{
		"equal":           {o, false},
		"other order":     {`{"big":9007199254740993,"excluded_networkconf_ids":["b","a"],"port_idx":2}`, false},
		"a new network":   {`{"port_idx":2,"excluded_networkconf_ids":["a","b","new"],"big":9007199254740993}`, false},
		"another network": {`{"port_idx":2,"excluded_networkconf_ids":["a","b","c"],"big":9007199254740993}`, true},
		"a large number":  {`{"port_idx":2,"excluded_networkconf_ids":["a","b"],"big":9007199254740992}`, true},
		"another field":   {`{"port_idx":2,"excluded_networkconf_ids":["a","b"],"big":9007199254740993,"name":"x"}`, true},
		"override is out": {`{"port_idx":3}`, true},
	} {
		if _, changed := changedPort([]unifiapi.Override{over(t, c.fresh)}, w, map[string]string{"x": "new"}); changed != c.changed {
			t.Errorf("%s: %v", name, changed)
		}
	}

	sent := []unifiapi.Override{over(t, o), over(t, `{"port_idx":3,"name":"x"}`)}
	for name, c := range map[string]struct {
		got     []string
		written bool
		others  int
	}{
		"equal and more":     {[]string{`{"port_idx":2,"excluded_networkconf_ids":["b","a"],"big":9007199254740993,"new":1}`, `{"port_idx":3,"name":"x"}`}, false, 0},
		"value of our port":  {[]string{`{"port_idx":2,"excluded_networkconf_ids":["a"],"big":9007199254740993}`, `{"port_idx":3,"name":"x"}`}, true, 0},
		"field gone":         {[]string{`{"port_idx":2,"excluded_networkconf_ids":["a","b"]}`, `{"port_idx":3,"name":"x"}`}, true, 0},
		"other port is gone": {[]string{o}, false, 1},
		"deleted field is back": {
			[]string{`{"port_idx":2,"excluded_networkconf_ids":["a","b"],"big":9007199254740993,"speed":100}`, `{"port_idx":3,"name":"x"}`}, true, 0,
		},
	} {
		var got []unifiapi.Override
		for _, s := range c.got {
			got = append(got, over(t, s))
		}
		written, others := lost(sent, got, []portWrite{{unifiPort: 2, del: []string{"speed"}}})
		if written[2] != c.written || len(others) != c.others {
			t.Errorf("%s: %v %v", name, written, others)
		}
	}
}
