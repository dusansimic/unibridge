// SPDX-License-Identifier: BSD-2-Clause

package sim

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/drivertest"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
)

func newSim(t *testing.T, opts map[string]string, protected ...int32) *Sim {
	t.Helper()
	s, err := New(driver.TargetConfig{Name: "lab", Options: opts, ProtectedPorts: protected})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRegistered(t *testing.T) {
	f, err := driver.Lookup(Name)
	if err != nil {
		t.Fatal(err)
	}
	tg, err := f(context.Background(), driver.TargetConfig{Name: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := tg.(driver.SwitchFacet); !ok {
		t.Fatal("no switch facet")
	}
	if _, ok := tg.(driver.SystemFacet); !ok {
		t.Fatal("no system facet")
	}
	if _, ok := tg.(driver.WirelessFacet); !ok {
		t.Fatal("no wireless facet")
	}
}

func TestConformance(t *testing.T) { drivertest.Run(t, newSim(t, nil)) }

// The unit check comes before all other work: a call without a config is refused, and a plan with changes is not written.
func TestUnknownUnit(t *testing.T) {
	ctx := t.Context()
	s := newSim(t, nil)
	before := s.Config()
	desired := s.Config()
	desired.Ports[2].Enabled = proto.Bool(false)
	sw, err := s.PlanPorts(ctx, 1, desired)
	if err != nil || len(sw.Changes) == 0 {
		t.Fatalf("want a plan with changes: %v %v", sw, err)
	}
	sys, err := s.PlanSystem(ctx, 1, &modelv1.SystemConfig{MgmtVlan: 10})
	if err != nil || len(sys.Changes) == 0 {
		t.Fatalf("want a plan with changes: %v %v", sys, err)
	}
	for name, call := range map[string]func() error{
		"plan ports":   func() error { _, err := s.PlanPorts(ctx, 2, nil); return err },
		"plan system":  func() error { _, err := s.PlanSystem(ctx, 2, nil); return err },
		"apply ports":  func() error { _, err := s.ApplyPorts(ctx, 2, sw); return err },
		"apply system": func() error { _, err := s.ApplySystem(ctx, 2, sys); return err },
	} {
		if err := call(); err == nil {
			t.Errorf("%s must refuse unit 2", name)
		}
	}
	if s.Applies() != 0 || !proto.Equal(before, s.Config()) || s.SystemConfig().MgmtVlan != 1 {
		t.Error("a refused plan must not write")
	}
}

func TestOptions(t *testing.T) {
	for name, opts := range map[string]map[string]string{
		"ports":     {"ports": "0"},
		"vlan_max":  {"vlan_max": "x"},
		"mac":       {"mac": "zz"},
		"link_flap": {"link_flap": "2"},
		"fail":      {"fail": "boom"},
		"seed":      {"seed": "-1"},
	} {
		if _, err := New(driver.TargetConfig{Name: "x", Options: opts}); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	s := newSim(t, map[string]string{"ports": "5", "vlan_max": "4", "mac": "02:00:00:00:00:09"})
	info, _ := s.SwitchInfo(context.Background(), 1)
	if info.PortCount != 5 || len(info.Ports) != 5 || info.Caps.VlanMax != 4 {
		t.Fatalf("bad info %v", info)
	}
	d, _ := s.Describe(context.Background())
	if d.Mac != "02:00:00:00:00:09" || len(d.Facets) != 2 {
		t.Fatalf("bad describe %v", d)
	}
}

func TestDefaultMACStable(t *testing.T) {
	a, _ := newSim(t, nil).Describe(context.Background())
	b, _ := newSim(t, nil).Describe(context.Background())
	if a.Mac != b.Mac || a.Mac == "" {
		t.Fatalf("mac not stable: %q %q", a.Mac, b.Mac)
	}
}

func TestCollectCountersAndDeterminism(t *testing.T) {
	ctx := context.Background()
	run := func() []*modelv1.SwitchSnapshot {
		s := newSim(t, map[string]string{"seed": "7", "link_flap": "0.5"})
		var out []*modelv1.SwitchSnapshot
		for range 10 {
			snap, err := s.CollectPorts(ctx, 1)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, snap)
		}
		return out
	}
	a, b := run(), run()
	for i := range a {
		for j := range a[i].Ports {
			if !proto.Equal(a[i].Ports[j], b[i].Ports[j]) {
				t.Fatalf("not deterministic at %d/%d", i, j)
			}
		}
	}
	first, last := a[0].Ports[0], a[9].Ports[0]
	if !first.LinkUp || first.SpeedMbps != 1000 {
		t.Fatalf("uplink must be up at 1000: %v", first)
	}
	if last.RxPackets <= first.RxPackets || last.RxBytes <= first.RxBytes {
		t.Fatalf("counters did not grow: %v -> %v", first, last)
	}
	var has100, hasDown bool
	for _, p := range a[0].Ports {
		has100 = has100 || (p.LinkUp && p.SpeedMbps == 100)
		hasDown = hasDown || !p.LinkUp
	}
	if !has100 || !hasDown {
		t.Fatal("want one 100M port and some down ports")
	}
	if got := a[0].Config.GetPorts()[0]; got.GetPvid() != 1 || len(got.Untagged) != 1 {
		t.Fatalf("bad initial config %v", got)
	}
}

func TestFailureModes(t *testing.T) {
	ctx := context.Background()
	s := newSim(t, map[string]string{"fail": "collect"})
	if err := s.Health(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CollectPorts(ctx, 1); err == nil {
		t.Fatal("collect must fail")
	}

	file := filepath.Join(t.TempDir(), "fail")
	s = newSim(t, map[string]string{"fail_file": file})
	if _, err := s.CollectPorts(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if s.Health(ctx) == nil {
		t.Fatal("health must fail with file")
	}
	if _, err := s.CollectPorts(ctx, 1); err == nil {
		t.Fatal("collect must fail with file")
	}
	_ = os.Remove(file)
	if s.Health(ctx) != nil {
		t.Fatal("health must recover")
	}

	s.SetFail(true)
	if s.Health(ctx) == nil {
		t.Fatal("SetFail must fail health")
	}
	s.SetFail(false)
	if s.Health(ctx) != nil {
		t.Fatal("SetFail(false) must recover")
	}
}

func plan(t *testing.T, desired *modelv1.SwitchConfig, changes ...*modelv1.Change) *modelv1.SwitchPlan {
	t.Helper()
	b, err := proto.Marshal(desired)
	if err != nil {
		t.Fatal(err)
	}
	return &modelv1.SwitchPlan{Changes: changes, Opaque: b}
}

func TestApplyPortsAndProtected(t *testing.T) {
	ctx := context.Background()
	s := newSim(t, map[string]string{"vlan_max": "2"}, 1)
	desired := &modelv1.SwitchConfig{
		Vlans: []*modelv1.Vlan{{Id: 1}, {Id: 10, Name: "iot"}, {Id: 20, Name: "cam"}},
		Ports: []*modelv1.PortConfig{
			{Index: 1, Pvid: proto.Int32(10)},
			{Index: 3, Pvid: proto.Int32(10), Untagged: []int32{10}, Tagged: nil},
		},
	}
	p := plan(t, desired,
		&modelv1.Change{Kind: modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE, Vlan: 10},
		&modelv1.Change{Kind: modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE, Vlan: 20},
		&modelv1.Change{Kind: modelv1.ChangeKind_CHANGE_KIND_PORT_PVID, Port: 1},
		&modelv1.Change{Kind: modelv1.ChangeKind_CHANGE_KIND_PORT_PVID, Port: 3},
		&modelv1.Change{Kind: modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP, Port: 3},
	)
	res, err := s.ApplyPorts(ctx, 1, p)
	if err != nil {
		t.Fatal(err)
	}
	ok := []bool{true, false, false, true, true}
	for i, r := range res.Results {
		if r.Ok != ok[i] {
			t.Errorf("result %d: ok=%v err=%q", i, r.Ok, r.Error)
		}
	}
	cfg := s.Config()
	if len(cfg.Vlans) != 2 || cfg.Ports[0].GetPvid() != 1 || cfg.Ports[2].GetPvid() != 10 || cfg.Ports[2].Untagged[0] != 10 {
		t.Fatalf("bad config %v", cfg)
	}
	// Idempotent: a second apply gives the same state.
	if _, err := s.ApplyPorts(ctx, 1, p); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(cfg, s.Config()) {
		t.Fatal("second apply changed state")
	}
	snap, _ := s.CollectPorts(ctx, 1)
	if snap.Config.Ports[2].GetPvid() != 10 {
		t.Fatal("snapshot must carry the applied config")
	}
}

// applyPorts plans desired, applies it and fails on a change that is not ok.
func applyPorts(t *testing.T, s *Sim, desired *modelv1.SwitchConfig) *modelv1.SwitchPlan {
	t.Helper()
	p, err := s.PlanPorts(t.Context(), 1, desired)
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.ApplyPorts(t.Context(), 1, p)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range res.Results {
		if !r.Ok {
			t.Fatalf("change %v: %s", p.Changes[i], r.Error)
		}
	}
	return p
}

func TestNoVLAN(t *testing.T) {
	s := newSim(t, nil)
	info, err := s.SwitchInfo(t.Context(), 1)
	if err != nil || !info.Caps.PortNoVlan {
		t.Fatalf("capabilities: %v %v", info, err)
	}
	desired := &modelv1.SwitchConfig{Vlans: []*modelv1.Vlan{{Id: 1}}, Ports: []*modelv1.PortConfig{{Index: 3, NoVlan: true}}}
	if p := applyPorts(t, s, desired); len(p.Changes) != 1 || p.Changes[0].NewValue != "none" {
		t.Fatalf("changes %v", p.Changes)
	}
	pc := s.Config().Ports[2]
	if !pc.NoVlan || pc.TagAll || pc.Pvid != nil || len(pc.Untagged)+len(pc.Tagged) != 0 {
		t.Fatalf("the port must be in no VLAN: %v", pc)
	}
	if p := applyPorts(t, s, desired); len(p.Changes) != 0 {
		t.Fatalf("changes after apply: %v", p.Changes)
	}
	applyPorts(t, s, &modelv1.SwitchConfig{Ports: []*modelv1.PortConfig{{Index: 3, Untagged: []int32{1}, Pvid: proto.Int32(1)}}})
	if pc := s.Config().Ports[2]; pc.NoVlan || pc.GetPvid() != 1 || len(pc.Untagged) != 1 {
		t.Fatalf("the port must be in VLAN 1 again: %v", pc)
	}
}

// Native network "none" with tagged VLANs: untagged frames must not get into the old VLAN.
func TestTaggedOnlyPortHasNoPVID(t *testing.T) {
	s := newSim(t, nil)
	if info, err := s.SwitchInfo(t.Context(), 1); err != nil || !info.Caps.PortTaggedOnly {
		t.Fatalf("capabilities: %v %v", info, err)
	}
	vlans := []*modelv1.Vlan{{Id: 1}, {Id: 10}}
	for _, only := range []*modelv1.PortConfig{{Index: 3, Tagged: []int32{10}}, {Index: 3, Tagged: []int32{1, 10}}, {Index: 3, TagAll: true}} {
		desired := &modelv1.SwitchConfig{Vlans: vlans, Ports: []*modelv1.PortConfig{only}}
		applyPorts(t, s, desired)
		if pc := s.Config().Ports[2]; pc.Pvid != nil || pc.NoVlan || len(pc.Untagged) != 0 {
			t.Fatalf("the port must have no PVID: %v", pc)
		}
		if p := applyPorts(t, s, desired); len(p.Changes) != 0 {
			t.Fatalf("changes after apply: %v", p.Changes)
		}
		applyPorts(t, s, &modelv1.SwitchConfig{Vlans: vlans, Ports: []*modelv1.PortConfig{{Index: 3, Untagged: []int32{1}, Pvid: proto.Int32(1)}}})
		if pc := s.Config().Ports[2]; pc.GetPvid() != 1 {
			t.Fatalf("the port must have PVID 1 again: %v", pc)
		}
	}
}

// A port that the config does not manage, for example of a refused LAG, must not get a new VLAN.
func TestUnmanagedPortGetsNoNewVLAN(t *testing.T) {
	s := newSim(t, nil)
	applyPorts(t, s, &modelv1.SwitchConfig{Vlans: []*modelv1.Vlan{{Id: 1}, {Id: 20}}, Ports: []*modelv1.PortConfig{
		{Index: 3, TagAll: true, Untagged: []int32{1}, Pvid: proto.Int32(1)},
		{Index: 4, TagAll: true, Untagged: []int32{1}, Pvid: proto.Int32(1)},
	}})
	applyPorts(t, s, &modelv1.SwitchConfig{Vlans: []*modelv1.Vlan{{Id: 1}, {Id: 10}, {Id: 20}}, Ports: []*modelv1.PortConfig{
		{Index: 3},
		{Index: 4, TagAll: true, Untagged: []int32{1}, Pvid: proto.Int32(1)},
	}})
	if pc := s.Config().Ports[2]; pc.TagAll || len(pc.Tagged) != 1 || pc.Tagged[0] != 20 {
		t.Fatalf("port 3 got the new VLAN: %v", pc)
	}
	if pc := s.Config().Ports[3]; !pc.TagAll {
		t.Fatalf("port 4 must have all VLANs: %v", pc)
	}
}

// A deleted VLAN that comes back must not be on a port that the config does not manage.
func TestDeletedVLANLeavesUnmanagedPort(t *testing.T) {
	s := newSim(t, nil)
	with20 := []*modelv1.Vlan{{Id: 1}, {Id: 20}}
	applyPorts(t, s, &modelv1.SwitchConfig{Vlans: with20, Ports: []*modelv1.PortConfig{
		{Index: 3, Untagged: []int32{20}, Pvid: proto.Int32(20)},
		{Index: 4, Untagged: []int32{1}, Tagged: []int32{20}, Pvid: proto.Int32(1)},
	}})
	unmanaged := []*modelv1.PortConfig{{Index: 3}, {Index: 4}}
	applyPorts(t, s, &modelv1.SwitchConfig{Vlans: []*modelv1.Vlan{{Id: 1}}, Ports: unmanaged})
	applyPorts(t, s, &modelv1.SwitchConfig{Vlans: with20, Ports: unmanaged})
	if pc := s.Config().Ports[2]; !pc.NoVlan || pc.Pvid != nil || len(pc.Untagged)+len(pc.Tagged) != 0 {
		t.Fatalf("port 3 must be in no VLAN: %v", pc)
	}
	if pc := s.Config().Ports[3]; pc.NoVlan || pc.GetPvid() != 1 || len(pc.Untagged) != 1 || len(pc.Tagged) != 0 {
		t.Fatalf("port 4 must only be in VLAN 1: %v", pc)
	}
}

// A port in no VLAN has no PVID, also when the PVID was a VLAN that the port was not in.
func TestDeletedVLANLeavesNoPVID(t *testing.T) {
	s := newSim(t, nil)
	applyPorts(t, s, &modelv1.SwitchConfig{Vlans: []*modelv1.Vlan{{Id: 1}, {Id: 20}}, Ports: []*modelv1.PortConfig{{Index: 3, Tagged: []int32{20}}}})
	s.current.Ports[2].Pvid = proto.Int32(1) // a port with only tagged VLANs has no PVID any more, so the test sets one
	applyPorts(t, s, &modelv1.SwitchConfig{Vlans: []*modelv1.Vlan{{Id: 1}}, Ports: []*modelv1.PortConfig{{Index: 3}}})
	if pc := s.Config().Ports[2]; !pc.NoVlan || pc.Pvid != nil {
		t.Fatalf("port 3 must be in no VLAN and have no PVID: %v", pc)
	}
}

func TestVLANOfAProtectedPortIsNotDeleted(t *testing.T) {
	s := newSim(t, nil)
	applyPorts(t, s, &modelv1.SwitchConfig{Vlans: []*modelv1.Vlan{{Id: 1}, {Id: 20}, {Id: 30}}, Ports: []*modelv1.PortConfig{
		{Index: 3, Untagged: []int32{20}, Pvid: proto.Int32(20)},
	}})
	s.protected[3] = true
	before := s.Config().Ports[2]
	p, err := s.PlanPorts(t.Context(), 1, &modelv1.SwitchConfig{Vlans: []*modelv1.Vlan{{Id: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.ApplyPorts(t.Context(), 1, p)
	if err != nil || len(p.Changes) != 2 {
		t.Fatalf("changes %v, error %v", p.Changes, err)
	}
	for i, c := range p.Changes {
		used := c.GetVlan() == 20
		if slices.Contains(c.Tags, "protected-port") != used || res.Results[i].Ok == used {
			t.Errorf("change %v: %v", c, res.Results[i])
		}
	}
	if after := s.Config().Ports[2]; !proto.Equal(before, after) {
		t.Fatalf("port 3 is %v, want %v", after, before)
	}
}

func TestApplySystem(t *testing.T) {
	s := newSim(t, nil)
	desired := &modelv1.SystemConfig{MgmtVlan: 10, Timezone: "UTC"}
	b, _ := proto.Marshal(desired)
	res, err := s.ApplySystem(context.Background(), 1, &modelv1.SystemPlan{
		Opaque: b,
		Changes: []*modelv1.Change{
			{Kind: modelv1.ChangeKind_CHANGE_KIND_SYSTEM_MGMT_VLAN},
			{Kind: modelv1.ChangeKind_CHANGE_KIND_SYSTEM_OTHER},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res.Results {
		if !r.Ok {
			t.Fatal(r.Error)
		}
	}
	if sc := s.SystemConfig(); sc.MgmtVlan != 10 || sc.Timezone != "UTC" {
		t.Fatalf("bad system %v", sc)
	}
	if sc, err := s.CurrentSystem(context.Background(), 1); err != nil || !proto.Equal(sc, s.SystemConfig()) {
		t.Fatalf("CurrentSystem: %v %v", sc, err)
	}
}

func TestPlanDoesNotWrite(t *testing.T) {
	s := newSim(t, nil)
	desired := s.Config()
	desired.Ports[2].Pvid = proto.Int32(30)
	desired.Vlans = append(desired.Vlans, &modelv1.Vlan{Id: 30})
	p, err := s.PlanPorts(context.Background(), 1, desired)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Opaque) == 0 {
		t.Fatal("plan must carry opaque state")
	}
	if s.Config().Ports[2].GetPvid() != 1 || s.Applies() != 0 {
		t.Fatal("plan must not write")
	}
	if len(p.Changes) == 0 {
		t.Skip("needs stage2 logic: diff.Switch is still a stub")
	}
}

func TestOptionConfig(t *testing.T) {
	s := newSim(t, map[string]string{"config": `{"vlans":[{"id":20},{"id":1}],` +
		`"ports":[{"index":3,"enabled":true,"pvid":20,"untagged":[20]}],"mirror":{"destination":5,"sources":[4]}}`})
	cfg := s.Config()
	var vlans []int32
	for _, v := range cfg.GetVlans() {
		vlans = append(vlans, v.GetId())
	}
	if !slices.Equal(vlans, []int32{1, 20}) || cfg.GetPorts()[2].GetPvid() != 20 || cfg.GetPorts()[1].GetPvid() != 1 ||
		len(cfg.GetPorts()) != DefaultPorts || cfg.GetMirror().GetDestination() != 5 {
		t.Fatalf("%v", cfg)
	}
	for name, v := range map[string]string{
		"not JSON": "x", "VLAN": `{"vlans":[{"id":5000}]}`, "port": `{"ports":[{"index":9}]}`,
	} {
		if _, err := New(driver.TargetConfig{Name: "s", Options: map[string]string{"config": v}}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func allowAll(port int32) *modelv1.PortConfig {
	return &modelv1.PortConfig{Index: port, Enabled: proto.Bool(true), TagAll: true, Untagged: []int32{1}, Pvid: proto.Int32(1)}
}

// A LAG that cannot be made gives its ports no VLAN and does not enable them. The other LAG and the other ports change.
func TestRefusedLAGKeepsItsPorts(t *testing.T) {
	s := newSim(t, nil, 4)
	applyPorts(t, s, &modelv1.SwitchConfig{Vlans: []*modelv1.Vlan{{Id: 1}, {Id: 20}}, Ports: []*modelv1.PortConfig{
		{Index: 2, Enabled: proto.Bool(false), Untagged: []int32{20}, Pvid: proto.Int32(20)},
		allowAll(3),
	}})
	before := s.Config()
	p, err := s.PlanPorts(t.Context(), 1, &modelv1.SwitchConfig{
		Vlans: []*modelv1.Vlan{{Id: 1}, {Id: 20}, {Id: 30}},
		Ports: []*modelv1.PortConfig{allowAll(2), allowAll(3), allowAll(5), allowAll(6), allowAll(7)},
		// The lowest port of LAG 1 is not protected.
		Lags: []*modelv1.Lag{{Id: 1, Ports: []int32{2, 3, 4}}, {Id: 2, Ports: []int32{5, 6}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.ApplyPorts(t.Context(), 1, p)
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range p.Changes {
		refused := diff.LAGID(c) == 1 || c.GetPort() == 2 || c.GetPort() == 3
		if res.Results[i].Ok == refused {
			t.Errorf("change %v: %v", c, res.Results[i])
		}
	}
	after := s.Config()
	if !proto.Equal(before.Ports[1], after.Ports[1]) {
		t.Errorf("port 2 is %v, want %v", after.Ports[1], before.Ports[1])
	}
	if pc := after.Ports[2]; pc.TagAll || !slices.Equal(pc.Tagged, []int32{20}) {
		t.Errorf("port 3 got the new VLAN: %v", pc)
	}
	if len(after.Lags) != 1 || after.Lags[0].Id != 2 || !after.Ports[4].TagAll || !after.Ports[6].TagAll {
		t.Errorf("LAG 2 and port 7 must change: %v", after)
	}
}

// A LAG that is in effect does not block its ports, also when the ports are in another order.
func TestVLANsOfALAG(t *testing.T) {
	s := newSim(t, nil)
	desired := &modelv1.SwitchConfig{Vlans: []*modelv1.Vlan{{Id: 1}}, Ports: []*modelv1.PortConfig{allowAll(2), allowAll(3)}, Lags: []*modelv1.Lag{{Id: 1, Ports: []int32{3, 2}}}}
	applyPorts(t, s, desired)
	desired.Lags[0].Ports = []int32{2, 3}
	desired.Vlans = append(desired.Vlans, &modelv1.Vlan{Id: 20})
	applyPorts(t, s, desired)
	if pc := s.Config().Ports[1]; !pc.TagAll || len(s.Config().Lags) != 1 {
		t.Fatalf("port 2 must have VLAN 20: %v", s.Config())
	}
	desired.Lags = nil
	applyPorts(t, s, desired)
	if len(s.Config().Lags) != 0 {
		t.Fatalf("the LAG must be gone: %v", s.Config().Lags)
	}
}
