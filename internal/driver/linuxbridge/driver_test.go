// SPDX-License-Identifier: BSD-2-Clause

package linuxbridge

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/drivertest"
	"github.com/dusansimic/unibridge/internal/driver/remote"
	"github.com/dusansimic/unibridge/internal/driver/serve"
	"github.com/dusansimic/unibridge/internal/gate"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

var (
	access = vlanFlags{untagged: true, pvid: true}
	plain  = vlanFlags{untagged: true}
	tagged = vlanFlags{}
)

// fake is a bridge in memory with the VLAN behavior of the kernel. It records every write.
type fake struct {
	st     bridgeState
	writes []string
	fail   string // writes that start with this fail
	drop   string // writes that start with this are lost without an error
	boot   string
	capErr error
	gone   error // read error
}

func newFake() *fake {
	f := &fake{boot: "boot-1", st: bridgeState{
		index: 5, mac: "02:00:00:00:00:FE", filtering: true, protocol: vlanProtocol8021Q,
		uppers: map[string]int32{"br0.99": 99},
	}}
	f.reset()
	return f
}

// reset gives the bridge and four ports the settings of a new bridge. p4 is not listed in the tests.
func (f *fake) reset() {
	f.st.vlans = map[int32]vlanFlags{1: access}
	f.st.members = map[string]*portState{}
	for i := 1; i <= 4; i++ {
		name := fmt.Sprintf("p%d", i)
		f.st.members[name] = &portState{
			name: name, index: 10 + i, up: true, carrier: true, speed: 1000, fullDuplex: true,
			speeds: []int32{100, 1000}, vlans: map[int32]vlanFlags{1: access},
		}
	}
}

func (f *fake) vlans(port string) map[int32]vlanFlags { return f.st.members[port].vlans }

func (f *fake) read(bridge string) (*bridgeState, error) {
	if f.gone != nil || bridge != "br0" {
		return nil, errors.Join(f.gone, errors.New("there is no interface "+bridge))
	}
	st := f.st
	st.vlans, st.uppers, st.members = maps.Clone(st.vlans), maps.Clone(st.uppers), map[string]*portState{}
	for name, p := range f.st.members {
		c := *p
		c.vlans = maps.Clone(p.vlans)
		st.members[name] = &c
	}
	return &st, nil
}

func (f *fake) op(format string, args ...any) (lost bool, err error) {
	s := fmt.Sprintf(format, args...)
	f.writes = append(f.writes, s)
	if f.fail != "" && strings.HasPrefix(s, f.fail) {
		return false, errors.New("kernel says no")
	}
	return f.drop != "" && strings.HasPrefix(s, f.drop), nil
}

func (f *fake) setVLAN(p *portState, vid int32, fl vlanFlags) error {
	suffix := ""
	if fl.pvid {
		suffix += " pvid"
	}
	if fl.untagged {
		suffix += " untagged"
	}
	lost, err := f.op("set %s %d%s", p.name, vid, suffix)
	if err != nil || lost {
		return err
	}
	v := f.vlans(p.name)
	if fl.pvid {
		for id, have := range v {
			have.pvid = false
			v[id] = have
		}
	}
	v[vid] = fl
	return nil
}

func (f *fake) delVLAN(p *portState, vid int32) error {
	lost, err := f.op("del %s %d", p.name, vid)
	if err == nil && !lost {
		delete(f.vlans(p.name), vid)
	}
	return err
}

func (f *fake) setUp(p *portState, up bool) error {
	verb := "down"
	if up {
		verb = "up"
	}
	lost, err := f.op("%s %s", verb, p.name)
	if err == nil && !lost {
		f.st.members[p.name].up = up
	}
	return err
}

func (f *fake) host() (string, string)  { return "Test Box", "6.12.0" }
func (f *fake) bootID() (string, error) { return f.boot, nil }
func (f *fake) canWrite() error         { return f.capErr }
func (f *fake) close() error            { return nil }

func config(opts ...string) driver.TargetConfig {
	cfg := driver.TargetConfig{
		Name: "lab", Driver: Name, Address: "br0", ProtectedPorts: []int32{1},
		Options: map[string]string{"ports": "p1,p2,p3"},
	}
	for _, o := range opts {
		k, v, _ := strings.Cut(o, "=")
		cfg.Options[k] = v
	}
	return cfg
}

func newTarget(t *testing.T, f *fake, opts ...string) *Target {
	t.Helper()
	tg, err := open(t.Context(), config(opts...), f)
	if err != nil {
		t.Fatal(err)
	}
	return tg
}

// port is a desired port with an explicit membership. pvid 0 and enabled are left unmanaged by nil.
func port(i, pvid int32, untagged, tagged []int32) *modelv1.PortConfig {
	pc := &modelv1.PortConfig{Index: i, Untagged: untagged, Tagged: tagged}
	if pvid != 0 {
		pc.Pvid = proto.Int32(pvid)
	}
	return pc
}

func enabled(pc *modelv1.PortConfig, on bool) *modelv1.PortConfig {
	pc.Enabled = proto.Bool(on)
	return pc
}

func desired(table []int32, ports ...*modelv1.PortConfig) *modelv1.SwitchConfig {
	cfg := &modelv1.SwitchConfig{Ports: ports}
	for _, id := range table {
		cfg.Vlans = append(cfg.Vlans, &modelv1.Vlan{Id: id})
	}
	return cfg
}

type ids = []int32

func plan(t *testing.T, tg *Target, des *modelv1.SwitchConfig) *modelv1.SwitchPlan {
	t.Helper()
	p, err := tg.PlanPorts(t.Context(), 1, des)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// apply applies p and returns one line per change: "KIND port vlan [tags]: ok or the error".
func apply(t *testing.T, tg *Target, p *modelv1.SwitchPlan) []string {
	t.Helper()
	res, err := tg.ApplyPorts(t.Context(), 1, p)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for i, r := range res.GetResults() {
		c := p.GetChanges()[i]
		s := "ok"
		if !r.GetOk() {
			s = r.GetError()
		}
		out = append(out, fmt.Sprintf("%s %d %d: %s", strings.TrimPrefix(c.GetKind().String(), "CHANGE_KIND_"), c.GetPort(), c.GetVlan(), s))
	}
	return out
}

func wantLines(t *testing.T, got []string, want ...string) {
	t.Helper()
	ok := len(got) == len(want)
	for i := 0; ok && i < len(got); i++ {
		ok = strings.Contains(got[i], want[i])
	}
	if !ok {
		t.Fatalf("got:\n %s\nwant:\n %s", strings.Join(got, "\n "), strings.Join(want, "\n "))
	}
}

// The shared driver test, in the process and through a driver server with the remote driver.
func TestConformance(t *testing.T) {
	f := newFake()
	f.st.members["p2"].forced = true // the current settings must still give no change
	tg := newTarget(t, f, "mgmt_interface=br0")
	t.Run("in process", func(t *testing.T) { drivertest.Run(t, tg) })
	t.Run("remote", func(t *testing.T) {
		srv := httptest.NewServer(serve.NewHandler(tg, ""))
		t.Cleanup(srv.Close)
		r, err := remote.New(driver.TargetConfig{Name: "lab", Address: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = r.Close() })
		drivertest.Run(t, r)
	})
	if len(f.writes) != 0 {
		t.Fatalf("writes: %v", f.writes)
	}
}

func TestOpenRefusals(t *testing.T) {
	cases := []struct {
		name string
		cfg  func(*driver.TargetConfig)
		fake func(*fake)
		want string
	}{
		{name: "no address", cfg: func(c *driver.TargetConfig) { c.Address = "" }, want: "address"},
		{name: "unknown option", cfg: func(c *driver.TargetConfig) { c.Options["prots"] = "s3cret" }, want: `unknown option "prots"`},
		{name: "no ports", cfg: func(c *driver.TargetConfig) { delete(c.Options, "ports") }, want: "p1,p2,p3,p4"},
		{name: "duplicate", cfg: func(c *driver.TargetConfig) { c.Options["ports"] = "p1,p2,p1" }, want: "twice"},
		{name: "empty name", cfg: func(c *driver.TargetConfig) { c.Options["ports"] = "p1,,p2" }, want: "empty name"},
		{name: "dsa_counters", cfg: func(c *driver.TargetConfig) { c.Options["dsa_counters"] = "s3cret" }, want: "true or false"},
		{name: "relative state file", cfg: func(c *driver.TargetConfig) { c.Options["state_file"] = "s3cret.json" }, want: "absolute"},
		{name: "protected out of range", cfg: func(c *driver.TargetConfig) { c.ProtectedPorts = ids{4} }, want: "protected port 4"},
		{name: "no bridge", cfg: func(c *driver.TargetConfig) { c.Address = "br9" }, want: "no interface br9"},
		{name: "filtering off", fake: func(f *fake) { f.st.filtering = false }, want: "ip link set br0 type bridge vlan_filtering 1"},
		{name: "802.1ad", fake: func(f *fake) { f.st.protocol = 0x88a8 }, want: "0x88a8"},
		{name: "not a member", cfg: func(c *driver.TargetConfig) { c.Options["ports"] = "p1,eth0" }, want: "eth0 is not a port"},
		{name: "no capability", fake: func(f *fake) { f.capErr = errors.New("no CAP_NET_ADMIN") }, want: "CAP_NET_ADMIN"},
		{name: "mgmt interface", cfg: func(c *driver.TargetConfig) { c.Options["mgmt_interface"] = "p2" }, want: "neither the bridge"},
		{name: "state directory", cfg: func(c *driver.TargetConfig) {
			c.Options["state_file"] = filepath.Join(t.TempDir(), "missing", "state.json")
		}, want: "not writable"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, cfg := newFake(), config()
			if c.cfg != nil {
				c.cfg(&cfg)
			}
			if c.fake != nil {
				c.fake(f)
			}
			_, err := open(t.Context(), cfg, f)
			if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "s3cret") {
				t.Fatalf("got %v, want %q", err, c.want)
			}
			if len(f.writes) != 0 {
				t.Fatalf("writes: %v", f.writes)
			}
		})
	}
}

func TestDescribeInfoCollect(t *testing.T) {
	f := newFake()
	p2 := f.st.members["p2"]
	p2.vlans = map[int32]vlanFlags{20: tagged, 10: access, 30: tagged}
	p2.forced, p2.speed = true, 100
	p2.dsa, p2.rxPackets, p2.txBytes = true, 7, 900
	f.st.members["p3"].carrier = false
	f.st.members["p3"].vlans = map[int32]vlanFlags{}
	f.st.members["p3"].rxErrors = 3
	f.st.members["p4"].vlans[77] = tagged // unlisted: not in the table
	tg := newTarget(t, f)

	info, err := tg.Describe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if info.Vendor != "Linux" || info.Model != "Test Box" || info.Firmware != "6.12.0" || info.Mac != "02:00:00:00:00:fe" ||
		info.Units[0].Index != 1 || len(info.Facets) != 2 {
		t.Fatalf("describe: %v", info)
	}
	f.st.members["p1"].permMAC = "AA:BB:CC:00:00:01"
	if info, _ = tg.Describe(t.Context()); info.Mac != "aa:bb:cc:00:00:01" {
		t.Fatalf("MAC of port 1: %v", info.Mac)
	}

	sw, err := tg.SwitchInfo(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if sw.PortCount != 3 || sw.Ports[1].Name != "p2" || !slices.Equal(sw.Ports[1].SpeedCapsMbps, ids{100, 1000}) ||
		sw.Caps.ByteCounters || sw.Caps.PortSpeed || !sw.Caps.PortEnable || !sw.Caps.PortNoVlan || !sw.Caps.PortTaggedOnly || sw.Caps.VlanMax != 4094 {
		t.Fatalf("switch info: %v", sw)
	}

	snap, err := tg.CollectPorts(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	up := enabled(port(1, 1, ids{1}, nil), true)
	forced := enabled(port(2, 10, ids{10}, ids{20, 30}), true)
	forced.SpeedMbps, forced.FullDuplex = proto.Int32(100), proto.Bool(true)
	none := enabled(port(3, 0, nil, nil), true)
	none.NoVlan = true
	want := desired(ids{1, 10, 20, 30}, up, forced, none)
	if !proto.Equal(snap.Config, want) {
		t.Fatalf("config:\n %v\nwant\n %v", snap.Config, want)
	}
	// DSA counters are zero without dsa_counters; a port without carrier has no speed.
	s2, s3 := snap.Ports[1], snap.Ports[2]
	if s2.RxPackets != 0 || s2.TxBytes != 0 || !s2.LinkUp || s2.SpeedMbps != 100 || s3.LinkUp || s3.SpeedMbps != 0 ||
		!s3.Enabled || s3.RxErrors != 3 {
		t.Fatalf("ports: %v %v", s2, s3)
	}

	tg = newTarget(t, f, "dsa_counters=true")
	sw, _ = tg.SwitchInfo(t.Context(), 1)
	snap, _ = tg.CollectPorts(t.Context(), 1)
	if !sw.Caps.ByteCounters || snap.Ports[1].RxPackets != 7 || snap.Ports[1].TxBytes != 900 {
		t.Fatalf("with dsa_counters: %v %v", sw.Caps, snap.Ports[1])
	}

	f.st.filtering = false
	if snap, err := tg.CollectPorts(t.Context(), 1); err == nil || snap != nil {
		t.Fatal("want an error and no snapshot")
	}
	if tg.Health(t.Context()) == nil {
		t.Fatal("want unhealthy")
	}
}

func TestPlanApply(t *testing.T) {
	f := newFake()
	f.st.members["p2"].up = false
	tg := newTarget(t, f)
	des := desired(ids{1, 10},
		enabled(port(2, 10, ids{10}, nil), true),
		enabled(port(3, 1, ids{1}, ids{10}), false))
	p := plan(t, tg, des)
	if len(f.writes) != 0 {
		t.Fatalf("plan wrote: %v", f.writes)
	}
	wantLines(t, apply(t, tg, p), "VLAN_CREATE 0 10: ok", "PORT_PVID 2 0: ok", "PORT_MEMBERSHIP 2 0: ok",
		"PORT_ENABLE 2 0: ok", "PORT_MEMBERSHIP 3 0: ok", "PORT_ENABLE 3 0: ok")
	order := []string{"down p3", "set p2 10 pvid untagged", "del p2 1", "set p3 10", "up p2"}
	if !slices.Equal(f.writes, order) {
		t.Fatalf("writes %v, want %v", f.writes, order)
	}
	f.writes = nil
	apply(t, tg, p)
	if len(f.writes) != 0 {
		t.Fatalf("second apply wrote: %v", f.writes)
	}
	if left := plan(t, tg, des).Changes; len(left) != 0 {
		t.Fatalf("changes after apply: %v", left)
	}
	if !maps.Equal(f.vlans("p4"), map[int32]vlanFlags{1: access}) || !maps.Equal(f.st.vlans, map[int32]vlanFlags{1: access}) {
		t.Fatal("the unlisted member or the bridge entry changed")
	}
}

func TestPVID(t *testing.T) {
	cases := []struct {
		name   string
		cur    map[int32]vlanFlags
		des    *modelv1.PortConfig
		writes []string
		want   map[int32]vlanFlags
	}{
		{
			"keep the PVID when only the untagged flag changes",
			map[int32]vlanFlags{10: access},
			port(2, 10, nil, ids{10}),
			[]string{"set p2 10 pvid"},
			map[int32]vlanFlags{10: {pvid: true}},
		},
		{
			"keep the PVID that is not in the desired state",
			map[int32]vlanFlags{10: access},
			port(2, 0, ids{10}, ids{20}),
			[]string{"set p2 20"},
			map[int32]vlanFlags{10: access, 20: tagged},
		},
		{
			"no PVID on a port with tagged VLANs only",
			map[int32]vlanFlags{10: access},
			port(2, 0, nil, ids{10, 20}),
			[]string{"set p2 10", "set p2 20"},
			map[int32]vlanFlags{10: tagged, 20: tagged},
		},
		{
			"move the PVID and remove the old VLAN",
			map[int32]vlanFlags{10: access, 1: plain},
			port(2, 1, ids{1}, nil),
			[]string{"set p2 1 pvid untagged", "del p2 10"},
			map[int32]vlanFlags{1: access},
		},
		{
			"remove the PVID VLAN without a new PVID",
			map[int32]vlanFlags{10: access, 1: plain},
			port(2, 0, ids{1}, nil),
			[]string{"del p2 10"},
			map[int32]vlanFlags{1: plain},
		},
		{
			"no VLAN",
			map[int32]vlanFlags{1: access, 10: tagged, 20: tagged},
			&modelv1.PortConfig{Index: 2, NoVlan: true},
			[]string{"del p2 1", "del p2 10", "del p2 20"},
			map[int32]vlanFlags{},
		},
		{
			"from no VLAN",
			map[int32]vlanFlags{},
			port(2, 1, ids{1}, nil),
			[]string{"set p2 1 pvid untagged"},
			map[int32]vlanFlags{1: access},
		},
		{
			"move only the PVID",
			map[int32]vlanFlags{10: access, 1: plain},
			port(2, 1, ids{1, 10}, nil),
			[]string{"set p2 1 pvid untagged"},
			map[int32]vlanFlags{1: access, 10: plain},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFake()
			f.st.members["p2"].vlans = c.cur
			tg := newTarget(t, f)
			for _, line := range apply(t, tg, plan(t, tg, desired(nil, c.des))) {
				if !strings.HasSuffix(line, ": ok") {
					t.Fatal(line)
				}
			}
			if !slices.Equal(f.writes, c.writes) || !maps.Equal(f.vlans("p2"), c.want) {
				t.Fatalf("writes %v, vlans %v", f.writes, f.vlans("p2"))
			}
		})
	}
}

// The membership of the management VLAN 10 stays the same, so only a PVID change lets the gate see the loss.
func TestLostPVIDIsInThePlan(t *testing.T) {
	f := newFake()
	f.st.members["p1"].vlans = map[int32]vlanFlags{10: {pvid: true}} // protected
	f.st.members["p2"].vlans = map[int32]vlanFlags{10: {pvid: true}}
	tg := newTarget(t, f)
	p := plan(t, tg, desired(nil, port(1, 0, nil, ids{10}), port(2, 0, nil, ids{10})))
	if len(p.Changes) != 2 || p.Changes[1].OldValue != "10" || p.Changes[1].NewValue != "none" ||
		!gate.Evaluate(gate.DefaultConfig(), gate.Input{Switch: p, MgmtVLAN: 10}).Hold {
		t.Fatalf("changes %v", p.Changes)
	}
	wantLines(t, apply(t, tg, p), "refused: port 1 is protected", "PORT_PVID 2 0: ok")
	if !slices.Equal(f.writes, []string{"set p2 10"}) {
		t.Fatalf("writes %v", f.writes)
	}
}

func TestProtected(t *testing.T) {
	f := newFake()
	tg := newTarget(t, f)
	des := desired(ids{1, 10}, enabled(port(1, 10, ids{10}, nil), false))
	des.Ports[0].SpeedMbps = proto.Int32(100)
	p := plan(t, tg, des)
	// VLAN 10 would be on the protected port only, so there is no VLAN_CREATE.
	if len(p.Changes) != 4 {
		t.Fatalf("changes %v", p.Changes)
	}
	for _, c := range p.Changes {
		if !slices.Equal(c.Tags, []string{"protected-port"}) {
			t.Fatalf("no tag: %v", c)
		}
	}
	const refused = "refused: port 1 is protected"
	wantLines(t, apply(t, tg, p), refused, refused, refused, refused)
	for _, c := range p.Changes {
		c.Tags = nil // a plan that core or a user made wrong
	}
	wantLines(t, apply(t, tg, p), refused, refused, refused, refused)

	st, err := tg.readState(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"p1", "p4"} {
		pt := st.members[name]
		if tg.setVLAN(t.Context(), pt, 10, plain) == nil || tg.delVLAN(t.Context(), pt, 1) == nil ||
			tg.setUp(t.Context(), pt, false) == nil {
			t.Fatalf("the guard let a write to %s pass", name)
		}
	}
	if len(f.writes) != 0 {
		t.Fatalf("writes: %v", f.writes)
	}
}

func TestVLANTable(t *testing.T) {
	f := newFake()
	f.st.members["p1"].vlans[20] = tagged // protected
	f.st.members["p2"].vlans[30] = tagged
	f.st.members["p3"].vlans[30] = tagged // no desired port: not changed
	f.st.members["p2"].vlans[40] = tagged
	tg := newTarget(t, f)

	// "Allow all" is expanded, with the desired table and without one with the current table.
	all := port(2, 1, ids{1}, nil)
	all.TagAll = true
	p := plan(t, tg, desired(ids{1, 10}, all))
	i := slices.IndexFunc(p.Changes, func(c *modelv1.Change) bool {
		return c.Kind == modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP
	})
	if p.Changes[i].NewValue != "U:1 T:10" {
		t.Fatalf("new value %q", p.Changes[i].NewValue)
	}
	if p := plan(t, tg, desired(nil, all)); !strings.Contains(p.Changes[0].NewValue, "T:20,30,40") {
		t.Fatalf("current table: %v", p.Changes)
	}

	// VLAN 50 gets no port, VLAN 1 stays. 20 is only on the protected port, and p3 is not in the
	// desired config: they keep their VLANs, and that is no change.
	p = plan(t, tg, desired(ids{1, 50}, port(2, 1, ids{1}, nil)))
	wantLines(t, apply(t, tg, p), "PORT_MEMBERSHIP 2 0: ok", "VLAN_DELETE 0 30: ok", "VLAN_DELETE 0 40: ok")
	if !slices.Equal(p.Changes[1].Tags, []string{"vlan-in-use"}) {
		t.Fatalf("tags %v", p.Changes[1].Tags)
	}
	if len(f.vlans("p1")) != 2 || len(f.vlans("p3")) != 2 {
		t.Fatalf("p1 %v, p3 %v", f.vlans("p1"), f.vlans("p3"))
	}
	// A port with a desired config that says nothing about its VLANs keeps them, and the result says it.
	p = plan(t, tg, desired(ids{1}, port(2, 1, ids{1}, nil), enabled(port(3, 0, nil, nil), true)))
	wantLines(t, apply(t, tg, p), "VLAN_DELETE 0 30: VLAN 30 stays on port 3 (p3), which this plan does not change")
}

func TestPlanErrors(t *testing.T) {
	f := newFake()
	tg := newTarget(t, f)
	both := port(2, 0, ids{1}, nil)
	both.NoVlan = true
	for name, des := range map[string]*modelv1.SwitchConfig{
		"VLAN id in the table":    desired(ids{4095}),
		"VLAN id on a port":       desired(nil, port(2, 0, ids{5000}, nil)),
		"tagged and untagged":     desired(nil, port(2, 0, ids{10}, ids{10})),
		"PVID not in membership":  desired(nil, port(2, 10, ids{1}, nil)),
		"PVID removed":            desired(nil, port(2, 1, ids{10}, nil)),
		"no VLAN and VLANs":       desired(nil, both),
		"PVID without membership": desired(nil, port(2, 10, nil, nil)),
	} {
		_, err := tg.PlanPorts(t.Context(), 1, des)
		if _, ok := driver.Refused(err); !ok {
			t.Errorf("%s: want a refusal, got %v", name, err)
		}
	}
	// The port numbers come from the config of unibridge, not from the push.
	_, err := tg.PlanPorts(t.Context(), 1, desired(nil, port(4, 0, ids{1}, nil)))
	if _, ok := driver.Refused(err); ok || err == nil {
		t.Errorf("a port that does not exist is temporary, got %v", err)
	}
	f.gone = errors.New("busy")
	_, err = tg.PlanPorts(t.Context(), 1, desired(nil, port(2, 1, ids{1}, nil)))
	if _, ok := driver.Refused(err); ok || err == nil {
		t.Errorf("a failed read is temporary, got %v", err)
	}
}

func TestApplyFailures(t *testing.T) {
	des := desired(ids{1, 10},
		enabled(port(2, 10, ids{10}, nil), true),
		enabled(port(3, 10, ids{10}, nil), true))
	cases := []struct {
		name       string
		fail, drop string
		want       []string
		p2up       bool
	}{
		{
			name: "failed VLAN write", fail: "set p2", p2up: false,
			want: []string{
				"10: ok", "set VLAN 10 on p2: kernel says no", "set VLAN 10 on p2: kernel says no",
				"p2 is not enabled: set VLAN 10 on p2", "PVID 3 0: ok", "MEMBERSHIP 3 0: ok", "ENABLE 3 0: ok",
			},
		},
		{
			name: "failed enable", fail: "up p2", p2up: false,
			want: []string{"ok", "ok", "ok", "enable p2: kernel says no", "ok", "ok", "ok"},
		},
		{
			name: "lost write", drop: "set p2", p2up: true,
			want: []string{"ok", "PVID 2 0: not in effect", "MEMBERSHIP 2 0: not in effect", "ok", "ok", "ok", "ok"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFake()
			f.st.members["p2"].up, f.st.members["p3"].up = false, false
			tg := newTarget(t, f)
			p := plan(t, tg, des)
			f.fail, f.drop = c.fail, c.drop
			wantLines(t, apply(t, tg, p), c.want...)
			if f.st.members["p2"].up != c.p2up || !f.st.members["p3"].up {
				t.Fatalf("writes %v", f.writes)
			}
			if c.fail == "set p2" && !maps.Equal(f.vlans("p2"), map[int32]vlanFlags{1: access}) {
				t.Fatalf("p2 must keep its VLANs: %v", f.vlans("p2"))
			}
		})
	}
	t.Run("no port gets the new VLAN, failed disable", func(t *testing.T) {
		f := newFake()
		tg := newTarget(t, f)
		p := plan(t, tg, desired(ids{1, 10}, enabled(port(2, 10, ids{10}, nil), false)))
		f.fail = "set p2"
		wantLines(t, apply(t, tg, p), "CREATE 0 10: set VLAN 10", "PVID", "MEMBERSHIP", "ENABLE 2 0: ok")
		f = newFake()
		tg = newTarget(t, f)
		p = plan(t, tg, desired(nil, enabled(port(2, 0, nil, nil), false)))
		f.fail = "down"
		wantLines(t, apply(t, tg, p), "disable p2: kernel says no")
	})
	t.Run("canceled", func(t *testing.T) {
		f := newFake()
		tg := newTarget(t, f)
		p := plan(t, tg, des)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		res, err := tg.ApplyPorts(ctx, 1, p)
		if err == nil && res.Results[0].Ok {
			t.Fatal("want a failure")
		}
		if len(f.writes) != 0 {
			t.Fatalf("writes %v", f.writes)
		}
	})
}

func TestForeignAndUnsupported(t *testing.T) {
	f := newFake()
	tg := newTarget(t, f)
	des := desired(ids{1, 10}, port(2, 10, ids{10}, nil))
	p := plan(t, tg, des)
	f.st.mac = "02:00:00:00:00:01"
	wantLines(t, apply(t, tg, p), "plan is for the bridge", "plan is for the bridge", "plan is for the bridge")
	p.Opaque = []byte("nonsense")
	wantLines(t, apply(t, tg, p), "no linux-bridge state", "no linux-bridge state", "no linux-bridge state")

	speed := port(2, 0, nil, nil)
	speed.SpeedMbps = proto.Int32(100)
	des = desired(nil, speed)
	des.Mirror = &modelv1.Mirror{Destination: 2, Sources: ids{3}}
	des.Lags = []*modelv1.Lag{{Id: 1, Ports: ids{2, 3}}}
	const unsupported = "is not supported by this driver"
	wantLines(t, apply(t, tg, plan(t, tg, des)), unsupported, unsupported, unsupported)
	if len(f.writes) != 0 {
		t.Fatalf("writes %v", f.writes)
	}
}

func TestSystem(t *testing.T) {
	f := newFake()
	mgmt := func(tg *Target) (int32, error) {
		c, err := tg.CurrentSystem(t.Context(), 1)
		return c.GetMgmtVlan(), err
	}
	check := func(tg *Target, want int32) {
		t.Helper()
		if got, err := mgmt(tg); err != nil || got != want {
			t.Fatalf("management VLAN %d %v, want %d", got, err, want)
		}
	}
	check(newTarget(t, f), 0)
	br := newTarget(t, f, "mgmt_interface=br0")
	check(br, 1)
	upper := newTarget(t, f, "mgmt_interface=br0.99")
	check(upper, 99)
	f.st.vlans = map[int32]vlanFlags{1: plain}
	check(br, 0)
	f.st.uppers = nil
	if _, err := mgmt(upper); err == nil {
		t.Fatal("want an error for a removed interface")
	}
	unmanaged := &modelv1.SystemConfig{NtpServers: []string{"a"}, Timezone: "UTC", SyslogHosts: []string{"b"}}
	for _, tg := range []*Target{newTarget(t, f), br, upper} {
		if p, err := tg.PlanSystem(t.Context(), 1, unmanaged); err != nil || len(p.Changes) != 0 {
			t.Fatalf("NTP, timezone and syslog: %v %v", p, err)
		}
	}

	f.st.vlans = map[int32]vlanFlags{1: access}
	for _, c := range []struct {
		desired *modelv1.SystemConfig
		changes int
	}{
		{&modelv1.SystemConfig{MgmtVlan: 1}, 0},
		{&modelv1.SystemConfig{MgmtVlan: 5, Timezone: "UTC"}, 1},
	} {
		p, err := br.PlanSystem(t.Context(), 1, c.desired)
		if err != nil || len(p.Changes) != c.changes {
			t.Fatalf("%v: %v %v", c.desired, p, err)
		}
		res, err := br.ApplySystem(t.Context(), 1, p)
		if err != nil || len(res.Results) != c.changes || c.changes == 1 && (res.Results[0].Ok || res.Results[0].Error == "") {
			t.Fatalf("apply: %v %v", res, err)
		}
	}
}

func TestStateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	opt := "state_file=" + path
	f := newFake()
	read := func() string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	tg := newTarget(t, f, opt)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("open must not write the file")
	}
	des := desired(ids{1, 10}, port(1, 1, ids{1}, nil), enabled(port(2, 10, ids{10}, nil), false), port(3, 1, ids{1}, ids{10}))
	apply(t, tg, plan(t, tg, des))
	saved := read()
	if !strings.Contains(saved, `"boot_id":"boot-1"`) || !strings.Contains(saved, `"p3":{"vlans"`) || strings.Contains(saved, `"p1"`) {
		t.Fatalf("saved %s", saved)
	}

	// The same boot: a restart writes nothing, also when somebody changed the bridge.
	f.reset()
	f.writes = nil
	newTarget(t, f, opt)
	if len(f.writes) != 0 {
		t.Fatalf("writes %v", f.writes)
	}

	// A new bridge and a new boot restore the ports. A port that is protected now is left alone.
	restored := []string{"down p2", "set p2 10 pvid untagged", "del p2 1", "set p3 10"}
	f.st.index = 9
	newTarget(t, f, opt)
	if !slices.Equal(f.writes, restored) || !strings.Contains(read(), `"bridge_index":9`) {
		t.Fatalf("writes %v, file %s", f.writes, read())
	}
	f.reset()
	f.writes, f.boot = nil, "boot-2"
	cfg := config(opt)
	cfg.ProtectedPorts = ids{1, 2}
	if _, err := open(t.Context(), cfg, f); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.writes, []string{"set p3 10"}) || strings.Contains(read(), `"p2"`) {
		t.Fatalf("writes %v, file %s", f.writes, read())
	}

	// A failed restore keeps the saved port and the old boot id, also after an apply.
	if err := os.WriteFile(path, []byte(saved), 0o600); err != nil {
		t.Fatal(err)
	}
	f.reset()
	f.writes, f.fail = nil, "set p2"
	tg = newTarget(t, f, opt)
	if read() != saved {
		t.Fatalf("a failed restore changed the file: %s", read())
	}
	res := apply(t, tg, plan(t, tg, desired(ids{1, 10, 30}, enabled(port(2, 10, ids{10}, nil), false), port(3, 30, ids{30}, nil))))
	if !strings.Contains(strings.Join(res, "\n"), "kernel says no") {
		t.Fatalf("port 2 must fail: %v", res)
	}
	f.fail = ""
	if got := read(); !strings.Contains(got, `"boot_id":"boot-1"`) || !strings.Contains(got, `"p2":{"enabled":false,"vlans":{"pvid":10`) ||
		!strings.Contains(got, `"p3":{"vlans":{"pvid":30`) {
		t.Fatalf("after an apply: %s", got)
	}
	f.writes = nil
	newTarget(t, f, opt) // the next start tries again
	if !slices.Equal(f.writes, restored[1:3]) || !strings.Contains(read(), `"boot_id":"boot-2"`) {
		t.Fatalf("writes %v, file %s", f.writes, read())
	}

	// A failed save keeps the results ok.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	tg = newTarget(t, f, opt)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	wantLines(t, apply(t, tg, plan(t, tg, desired(nil, port(3, 1, ids{1}, nil)))), "ok", "ok")

	for _, bad := range []string{
		"{", `{"v":2,"bridge":"br0"}`, `{"v":1,"bridge":"br1"}`,
		`{"v":1,"bridge":"br0","ports":{"p2":{"vlans":{"pvid":7}}}}`, `{"v":1,"bridge":"br0","ports":{"p2":{"vlans":{"tagged":[5000]}}}}`,
	} {
		file := filepath.Join(t.TempDir(), "state.json")
		if err := os.WriteFile(file, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := open(t.Context(), config("state_file="+file), newFake()); err == nil || !strings.Contains(err.Error(), "delete the file") {
			t.Fatalf("%s: %v", bad, err)
		}
	}
}

// A restore writes only what UniFi wanted last. A port that already has it gets no change and no
// apply, so the plan must update the file.
func TestRestoreOnlyWhatUniFiWants(t *testing.T) {
	opt := "state_file=" + filepath.Join(t.TempDir(), "state.json")
	f := newFake()
	restart := func(want ...string) *Target {
		t.Helper()
		f.writes = nil
		tg := newTarget(t, f, opt)
		if !slices.Equal(f.writes, want) {
			t.Fatalf("writes %v, want %v", f.writes, want)
		}
		return tg
	}
	tg := newTarget(t, f, opt)
	apply(t, tg, plan(t, tg, desired(ids{1, 10}, port(2, 10, ids{10}, nil))))

	// The bridge is made again, and UniFi wants the VLAN that port 2 has now.
	f.reset()
	f.st.index = 9
	if p := plan(t, tg, desired(ids{1}, port(2, 1, ids{1}, nil))); len(p.Changes) != 0 {
		t.Fatalf("changes %v", p.Changes)
	}
	restart()
	f.boot = "boot-2"
	restart()

	// The same after a restore that failed, with an apply for another port.
	tg = restart()
	apply(t, tg, plan(t, tg, desired(ids{1, 10}, port(2, 10, ids{10}, nil))))
	f.reset()
	f.boot, f.fail = "boot-3", "set p2"
	tg = restart("set p2 10 pvid untagged")
	f.fail = ""
	f.reset()
	apply(t, tg, plan(t, tg, desired(ids{1, 20}, port(2, 1, ids{1}, nil), port(3, 20, ids{20}, nil))))
	restart()

	f.reset()
	f.boot = "boot-4"
	restart("set p3 20 pvid untagged", "del p3 1")

	// UniFi manages only the enable of port 3 and nothing of port 2: the boot config wins for the rest.
	opt = "state_file=" + filepath.Join(t.TempDir(), "state.json")
	f = newFake()
	tg = newTarget(t, f, opt)
	apply(t, tg, plan(t, tg, desired(nil, enabled(port(3, 0, nil, nil), false))))
	f.reset()
	f.st.members["p2"].vlans = map[int32]vlanFlags{99: access}
	f.st.members["p3"].vlans = map[int32]vlanFlags{99: access}
	f.boot = "boot-2"
	tg = restart("down p3")

	// Port 2 gets a VLAN from UniFi and then leaves the UniFi config: the old VLAN must not come back.
	apply(t, tg, plan(t, tg, desired(ids{10}, port(2, 10, ids{10}, nil))))
	plan(t, tg, desired(ids{10}, enabled(port(3, 0, nil, nil), false)))
	f.reset()
	f.boot = "boot-3"
	tg = restart("down p3")

	// Half-done VLANs, and a VLAN that somebody adds between plan and apply, are not saved.
	f.fail = "del p2"
	apply(t, tg, plan(t, tg, desired(ids{10}, port(2, 10, ids{10}, nil))))
	f.fail = ""
	f.reset()
	f.st.members["p2"].vlans = map[int32]vlanFlags{10: plain, 20: access}
	p := plan(t, tg, desired(nil, port(2, 10, ids{10, 20}, nil)))
	f.vlans("p2")[99] = tagged
	wantLines(t, apply(t, tg, p), "PORT_PVID 2 0: ok")
	f.reset()
	f.boot = "boot-4"
	tg = restart()

	// UniFi does not manage the VLANs of port 2 (a refused LAG), or sends no enable: the port keeps what it has, and the file too.
	apply(t, tg, plan(t, tg, desired(ids{10}, enabled(port(2, 10, ids{10}, nil), false))))
	if p := plan(t, tg, desired(ids{10}, port(2, 0, nil, nil))); len(p.Changes) != 0 {
		t.Fatalf("changes %v", p.Changes)
	}
	f.reset()
	f.boot = "boot-5"
	tg = restart("down p2", "set p2 10 pvid untagged", "del p2 1")

	// A held plan changes nothing in the file.
	plan(t, tg, desired(ids{10}, enabled(port(2, 10, nil, ids{10}), true)))
	f.reset()
	f.boot = "boot-6"
	tg = restart("down p2", "set p2 10 pvid untagged", "del p2 1")

	// UniFi blocks all VLANs of port 2: the VLANs of the boot config must not come back.
	apply(t, tg, plan(t, tg, desired(ids{10}, &modelv1.PortConfig{Index: 2, NoVlan: true})))
	f.reset()
	f.boot = "boot-7"
	restart("down p2", "del p2 1")
}

// A write that the kernel loses is not ok, also when only the flag "untagged" is wrong.
func TestLostUntaggedFlag(t *testing.T) {
	f := newFake()
	f.st.members["p2"].vlans = map[int32]vlanFlags{1: access, 10: plain}
	tg := newTarget(t, f)
	f.drop = "set p2 10"
	wantLines(t, apply(t, tg, plan(t, tg, desired(nil, port(2, 1, ids{1}, ids{10})))), "PORT_MEMBERSHIP 2 0: not in effect after apply")
}

// A push without a VLAN table says nothing about the VLANs of a port.
func TestAllowAllWithoutTable(t *testing.T) {
	tg := newTarget(t, newFake())
	pc := port(2, 0, nil, nil)
	pc.TagAll = true
	if p := plan(t, tg, desired(nil, pc)); len(p.Changes) != 0 {
		t.Fatalf("changes %v", p.Changes)
	}
}

func TestWrongUnit(t *testing.T) {
	f := newFake()
	tg := newTarget(t, f)
	p := plan(t, tg, desired(ids{1, 10}, port(2, 10, ids{10}, nil))) // a plan with changes
	ctx := t.Context()
	_, e1 := tg.SwitchInfo(ctx, 0)
	_, e2 := tg.CollectPorts(ctx, 2)
	_, e3 := tg.PlanPorts(ctx, 0, nil)
	_, e4 := tg.ApplyPorts(ctx, 0, p)
	_, e5 := tg.CurrentSystem(ctx, 0)
	_, e6 := tg.PlanSystem(ctx, 0, nil)
	_, e7 := tg.ApplySystem(ctx, 0, nil)
	for i, err := range []error{e1, e2, e3, e4, e5, e6, e7} {
		if err == nil || !strings.Contains(err.Error(), "no unit") {
			t.Errorf("method %d: %v", i, err)
		}
	}
	if len(f.writes) != 0 {
		t.Fatalf("a refused apply wrote: %v", f.writes)
	}
}
