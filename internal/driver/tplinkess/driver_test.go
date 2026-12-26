// SPDX-License-Identifier: BSD-2-Clause

package tplinkess_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/davidlukac/escp-go/escptest"
	"github.com/davidlukac/escp-go/model"
	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/drivertest"
	"github.com/dusansimic/unibridge/internal/driver/tplinkess"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
)

func b(v bool) *bool     { return &v }
func i32(v int32) *int32 { return &v }

// open starts a fake switch in "freshly reset" state and opens a driver target for it.
func open(t *testing.T, protected []int32, opts map[string]string) (*tplinkess.Target, *escptest.Switch) {
	t.Helper()
	sw := escptest.Start(t)
	sw.EnableModel(map[model.PortID]escptest.LinkSpeed{1: escptest.Link1000Full, 2: escptest.Link100Full})
	var stats [][]byte
	for p := byte(1); p <= 8; p++ {
		link := byte(0)
		switch p {
		case 1:
			link = 6
		case 2:
			link = 5
		}
		// port, state, link, tx good, tx bad, rx good, rx bad
		stats = append(stats, []byte{p, 1, link, 0, 0, 0x03, 0xe8, 0, 0, 0, byte(p), 0, 0, 0x07, 0xd0, 0, 0, 0, 2 * byte(p)})
	}
	sw.EnableRows(escptest.TLVType(16384), stats...)
	o := map[string]string{
		"switch_port":    strconv.Itoa(sw.UDPPort()),
		"host_port":      strconv.Itoa(escptest.FreeUDPPort(t)),
		"broadcast_addr": escptest.Loopback().String(),
		"timeout":        "2s",
		"retries":        "0",
	}
	for k, v := range opts {
		o[k] = v
	}
	tg, err := tplinkess.Open(t.Context(), driver.TargetConfig{
		Name: "fake", Driver: tplinkess.Name, Address: "127.0.0.1",
		Username: escptest.Username, Password: escptest.Password,
		Options: o, ProtectedPorts: protected,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tg.Close() })
	return tg.(*tplinkess.Target), sw
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	return c
}

// requireDiff skips a test while diff.Switch is a stub.
func requireDiff(t *testing.T) {
	t.Helper()
	cur := &modelv1.SwitchConfig{Vlans: []*modelv1.Vlan{{Id: 1}}}
	des := &modelv1.SwitchConfig{Vlans: []*modelv1.Vlan{{Id: 1}, {Id: 77}}}
	if len(diff.Switch(cur, des)) == 0 {
		t.Skip("diff.Switch is still a stub")
	}
}

func TestRegistered(t *testing.T) {
	if _, err := driver.Lookup(tplinkess.Name); err != nil {
		t.Fatal(err)
	}
}

func TestConformance(t *testing.T) {
	tg, _ := open(t, nil, nil)
	drivertest.Run(t, tg)
}

func TestConfigValidation(t *testing.T) {
	base := driver.TargetConfig{Address: "192.0.2.5", Username: "u", Password: "p"}
	for name, mod := range map[string]func(*driver.TargetConfig){
		"no password":   func(c *driver.TargetConfig) { c.Password = "" },
		"no address":    func(c *driver.TargetConfig) { c.Address = "" },
		"broadcast":     func(c *driver.TargetConfig) { c.Address = "255.255.255.255" },
		"bad protected": func(c *driver.TargetConfig) { c.ProtectedPorts = []int32{0} },
		"bad timeout":   func(c *driver.TargetConfig) { c.Options = map[string]string{"timeout": "soon"} },
		"bad mac":       func(c *driver.TargetConfig) { c.Options = map[string]string{"mac": "zz"} },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := base
			mod(&cfg)
			tg, err := tplinkess.New(cfg)
			if err == nil {
				_ = tg.Close()
				t.Fatal("want error")
			}
		})
	}
	tg, err := tplinkess.New(base) // sends nothing
	if err != nil {
		t.Fatal(err)
	}
	_ = tg.Close()
}

// The error for a wrong address does not show it: it can have a password.
func TestWrongAddressIsNotShown(t *testing.T) {
	for addr, ok := range map[string]bool{
		"192.0.2.5": true, "switch.example": true, "office_sw-1": true,
		"admin:S3cret": false, "https://admin:S3cret": false, "https://admin:12/S3cret%40192.0.2.5": false,
		"https://admin:S3cret%2540192.0.2.5": false, "admin/S3cret": false, "admin S3cret": false, "admin@S3cret": false, "S3\ncret": false,
	} {
		err := tplinkess.CheckConfig(driver.TargetConfig{Address: addr, Username: "u", Password: "p"})
		if (err == nil) != ok || err != nil && strings.Contains(err.Error(), "S3") {
			t.Errorf("%q: %v", addr, err)
		}
	}
}

func TestDescribeAndInfo(t *testing.T) {
	tg, _ := open(t, nil, nil)
	info, err := tg.Describe(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	if info.GetVendor() != "TP-Link" || info.GetDriver() != "tplink-ess" || info.GetMac() == "" || info.GetFirmware() == "" {
		t.Fatalf("describe: %v", info)
	}
	if len(info.GetFacets()) != 1 || info.GetFacets()[0] != modelv1.Facet_FACET_SWITCH {
		t.Fatalf("facets: %v", info.GetFacets())
	}
	if err := tg.Health(ctx(t)); err != nil {
		t.Fatal(err)
	}
	si, err := tg.SwitchInfo(ctx(t), 1)
	if err != nil {
		t.Fatal(err)
	}
	caps := si.GetCaps()
	if si.GetPortCount() != 8 || len(si.GetPorts()) != 8 || caps.GetVlanMax() != 32 || caps.GetVlanIdMax() != 4094 ||
		!caps.GetVlan_8021Q() || !caps.GetPvid() || !caps.GetMirror() || !caps.GetLagStatic() || caps.GetLacp() || caps.GetByteCounters() || caps.GetMgmtVlan() || caps.GetPortNoVlan() || caps.GetPortTaggedOnly() {
		t.Fatalf("switch info: %v", si)
	}
	if _, err := tg.SwitchInfo(ctx(t), 2); err == nil {
		t.Fatal("unit 2 must fail")
	}
}

func TestCollect(t *testing.T) {
	tg, _ := open(t, nil, nil)
	snap, err := tg.CollectPorts(ctx(t), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.GetPorts()) != 8 {
		t.Fatalf("ports: %d", len(snap.GetPorts()))
	}
	p1, p2, p3 := snap.GetPorts()[0], snap.GetPorts()[1], snap.GetPorts()[2]
	if !p1.GetLinkUp() || p1.GetSpeedMbps() != 1000 || !p1.GetFullDuplex() || !p1.GetEnabled() {
		t.Errorf("port 1: %v", p1)
	}
	if !p2.GetLinkUp() || p2.GetSpeedMbps() != 100 {
		t.Errorf("port 2: %v", p2)
	}
	if p3.GetLinkUp() || p3.GetSpeedMbps() != 0 {
		t.Errorf("port 3: %v", p3)
	}
	if p1.GetTxPackets() != 1000 || p1.GetRxPackets() != 2000 || p1.GetTxErrors() != 1 || p1.GetRxErrors() != 2 || p1.GetRxBytes() != 0 || p1.GetTxBytes() != 0 {
		t.Errorf("counters of port 1: %v", p1)
	}
	cfg := snap.GetConfig()
	if len(cfg.GetPorts()) != 8 || cfg.GetMirror().GetDestination() != 0 || len(cfg.GetLags()) != 0 {
		t.Fatalf("config: %v", cfg)
	}
	// The fresh fake runs in port-based mode: the 802.1Q table still has VLAN 1.
	if len(cfg.GetVlans()) != 1 || cfg.GetVlans()[0].GetId() != 1 || cfg.GetVlans()[0].GetName() != "Default" {
		t.Fatalf("vlans: %v", cfg.GetVlans())
	}
	if pc := cfg.GetPorts()[2]; pc.GetPvid() != 1 || len(pc.GetUntagged()) != 1 || pc.GetSpeedMbps() != 0 || !pc.GetEnabled() {
		t.Fatalf("port 3 config: %v", pc)
	}
}

// desired builds a desired state: VLAN 20 "iot", port 3 untagged in it with PVID 20, port 4 tagged in it.
func desired() *modelv1.SwitchConfig {
	return &modelv1.SwitchConfig{
		Vlans: []*modelv1.Vlan{{Id: 1, Name: "Default"}, {Id: 20, Name: "iot"}},
		Ports: []*modelv1.PortConfig{
			{Index: 3, Pvid: i32(20), Untagged: []int32{20}},
			{Index: 4, Pvid: i32(1), Untagged: []int32{1}, Tagged: []int32{20}},
		},
	}
}

func apply(t *testing.T, tg *tplinkess.Target, want *modelv1.SwitchConfig) (*modelv1.SwitchPlan, *modelv1.ApplyResult) {
	t.Helper()
	plan, err := tg.PlanPorts(ctx(t), 1, want)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tg.ApplyPorts(ctx(t), 1, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.GetResults()) != len(plan.GetChanges()) {
		t.Fatalf("%d results for %d changes", len(res.GetResults()), len(plan.GetChanges()))
	}
	return plan, res
}

func TestPlanDoesNotWrite(t *testing.T) {
	tg, sw := open(t, nil, nil)
	if _, err := tg.PlanPorts(ctx(t), 1, desired()); err != nil {
		t.Fatal(err)
	}
	if n := sw.WriteCount(); n != 0 {
		t.Fatalf("Plan wrote %d times", n)
	}
}

func TestPlanApplyRoundTrip(t *testing.T) {
	requireDiff(t)
	tg, _ := open(t, nil, nil)
	plan, res := apply(t, tg, desired())
	if len(plan.GetChanges()) == 0 {
		t.Fatal("no changes planned")
	}
	if plan.GetChanges()[0].GetField() != "vlan_mode" {
		t.Errorf("the first change must switch the VLAN mode: %v", plan.GetChanges()[0])
	}
	for i, r := range res.GetResults() {
		if !r.GetOk() {
			t.Errorf("change %d %v failed: %s", i, plan.GetChanges()[i], r.GetError())
		}
	}
	snap, err := tg.CollectPorts(ctx(t), 1)
	if err != nil {
		t.Fatal(err)
	}
	cfg := snap.GetConfig()
	if len(cfg.GetVlans()) != 2 {
		t.Fatalf("vlans: %v", cfg.GetVlans())
	}
	p3, p4 := cfg.GetPorts()[2], cfg.GetPorts()[3]
	if p3.GetPvid() != 20 || len(p3.GetUntagged()) != 1 || p3.GetUntagged()[0] != 20 || len(p3.GetTagged()) != 0 {
		t.Errorf("port 3: %v", p3)
	}
	if p4.GetPvid() != 1 || len(p4.GetTagged()) != 1 || p4.GetTagged()[0] != 20 {
		t.Errorf("port 4: %v", p4)
	}
	// Idempotent: planning the same state again finds nothing.
	plan2, err := tg.PlanPorts(ctx(t), 1, desired())
	if err != nil {
		t.Fatal(err)
	}
	if len(plan2.GetChanges()) != 0 {
		t.Errorf("second plan: %v", plan2.GetChanges())
	}
}

func TestApplyTwiceWritesNothingSecondTime(t *testing.T) {
	requireDiff(t)
	tg, sw := open(t, nil, nil)
	plan, res := apply(t, tg, desired())
	for _, r := range res.GetResults() {
		if !r.GetOk() {
			t.Fatalf("first apply: %v", res)
		}
	}
	before := sw.WriteCount()
	res2, err := tg.ApplyPorts(ctx(t), 1, plan)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range res2.GetResults() {
		if !r.GetOk() {
			t.Errorf("second apply change %d: %s", i, r.GetError())
		}
	}
	if n := sw.WriteCount(); n != before {
		t.Fatalf("second apply wrote %d times", n-before)
	}
}

func TestPortSettingsMirrorLAGAndDelete(t *testing.T) {
	requireDiff(t)
	tg, _ := open(t, nil, nil)
	_, res := apply(t, tg, desired())
	for _, r := range res.GetResults() {
		if !r.GetOk() {
			t.Fatalf("setup: %v", r)
		}
	}
	want := &modelv1.SwitchConfig{
		Vlans: []*modelv1.Vlan{{Id: 1, Name: "Default"}},
		Ports: []*modelv1.PortConfig{
			{Index: 3, Pvid: i32(1), Untagged: []int32{1}, Enabled: b(false)},
			{Index: 4, Pvid: i32(1), Untagged: []int32{1}, SpeedMbps: i32(100), FullDuplex: b(true)},
		},
		Mirror: &modelv1.Mirror{Destination: 5, Sources: []int32{6}},
		Lags:   []*modelv1.Lag{{Id: 2, Ports: []int32{7, 8}}},
	}
	plan, res := apply(t, tg, want)
	for i, r := range res.GetResults() {
		if !r.GetOk() {
			t.Errorf("change %d %v: %s", i, plan.GetChanges()[i], r.GetError())
		}
	}
	snap, err := tg.CollectPorts(ctx(t), 1)
	if err != nil {
		t.Fatal(err)
	}
	cfg := snap.GetConfig()
	if len(cfg.GetVlans()) != 1 {
		t.Errorf("VLAN 20 must be gone: %v", cfg.GetVlans())
	}
	if cfg.GetPorts()[2].GetEnabled() || cfg.GetPorts()[3].GetSpeedMbps() != 100 {
		t.Errorf("ports: %v %v", cfg.GetPorts()[2], cfg.GetPorts()[3])
	}
	if cfg.GetMirror().GetDestination() != 5 || len(cfg.GetMirror().GetSources()) != 1 || cfg.GetMirror().GetSources()[0] != 6 {
		t.Errorf("mirror: %v", cfg.GetMirror())
	}
	if len(cfg.GetLags()) != 1 || cfg.GetLags()[0].GetId() != 2 || len(cfg.GetLags()[0].GetPorts()) != 2 {
		t.Errorf("lags: %v", cfg.GetLags())
	}
}

func TestVLAN1IsNeverDeleted(t *testing.T) {
	requireDiff(t)
	tg, _ := open(t, nil, nil)
	want := desired()
	want.Vlans = []*modelv1.Vlan{{Id: 20, Name: "iot"}} // VLAN 1 not listed
	want.Ports[1].Untagged = []int32{1}
	plan, err := tg.PlanPorts(ctx(t), 1, want)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range plan.GetChanges() {
		if c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE && c.GetVlan() == 1 {
			t.Fatalf("plan deletes VLAN 1: %v", c)
		}
	}
}

func TestVLAN1WithoutMembersIsRefusedInPlan(t *testing.T) {
	requireDiff(t)
	tg, _ := open(t, nil, nil)
	// Every port leaves VLAN 1.
	want := &modelv1.SwitchConfig{Vlans: []*modelv1.Vlan{{Id: 1}, {Id: 20}}}
	for p := int32(1); p <= 8; p++ {
		want.Ports = append(want.Ports, &modelv1.PortConfig{Index: p, Pvid: i32(20), Untagged: []int32{20}})
	}
	_, err := tg.PlanPorts(ctx(t), 1, want)
	if r, ok := driver.Refused(err); !ok || !strings.Contains(r.Reason, "VLAN 1") {
		t.Fatalf("want a refusal, because VLAN 1 would be empty: %v", err)
	}
	// The port numbers come from the config of unibridge, not from the push.
	want.Ports = append(want.Ports, &modelv1.PortConfig{Index: 9, Pvid: i32(20), Untagged: []int32{20}})
	_, err = tg.PlanPorts(ctx(t), 1, want)
	if _, ok := driver.Refused(err); ok || err == nil {
		t.Fatalf("a port that does not exist is temporary: %v", err)
	}
}

// It is not known what the switch does with a port in no VLAN, so no plan may leave a port there.
func TestPortInNoVLANIsRefused(t *testing.T) {
	requireDiff(t)
	tg, sw := open(t, nil, nil)
	_, res := apply(t, tg, desired())
	for _, r := range res.GetResults() {
		if !r.GetOk() {
			t.Fatalf("setup: %v", r)
		}
	}
	before, err := tg.CollectPorts(ctx(t), 1)
	if err != nil {
		t.Fatal(err)
	}
	writes := sw.WriteCount()
	vlan20 := []*modelv1.Vlan{{Id: 1, Name: "Default"}, {Id: 20, Name: "iot"}}
	port4 := &modelv1.PortConfig{Index: 4, Pvid: i32(1), Untagged: []int32{1}, Tagged: []int32{20}}
	for _, tc := range []struct {
		name string
		want *modelv1.SwitchConfig
		kind modelv1.ChangeKind
	}{
		{
			"port 3 blocks all VLANs",
			&modelv1.SwitchConfig{Vlans: vlan20, Ports: []*modelv1.PortConfig{{Index: 3, NoVlan: true}, port4}},
			modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP,
		},
		{
			// Port 3 is not managed, for example because its LAG was refused, and is only in VLAN 20.
			"the VLAN of port 3 is deleted",
			&modelv1.SwitchConfig{Vlans: vlan20[:1], Ports: []*modelv1.PortConfig{{Index: 3}}},
			modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, res := apply(t, tg, tc.want)
			if len(plan.GetChanges()) != 1 || plan.GetChanges()[0].GetKind() != tc.kind {
				t.Fatalf("changes: %v", plan.GetChanges())
			}
			if slices.Contains(plan.GetChanges()[0].GetTags(), "protected-port") {
				t.Error("the port is not protected")
			}
			if r := res.GetResults()[0]; r.GetOk() || !strings.Contains(r.GetError(), "port 3 would be in no VLAN") {
				t.Errorf("result: %v", r)
			}
			if n := sw.WriteCount(); n != writes {
				t.Errorf("%d writes", n-writes)
			}
			after, err := tg.CollectPorts(ctx(t), 1)
			if err != nil {
				t.Fatal(err)
			}
			if !proto.Equal(before.GetConfig(), after.GetConfig()) {
				t.Errorf("config:\n %v\nwant\n %v", after.GetConfig(), before.GetConfig())
			}
		})
	}
}

// Port 3 has another VLAN, but its PVID would be a VLAN that does not exist.
func TestVLANOfAnUnmanagedPVIDIsNotDeleted(t *testing.T) {
	requireDiff(t)
	tg, sw := open(t, nil, nil)
	want := desired()
	want.Ports[0].Tagged = []int32{1}
	apply(t, tg, want)
	writes := sw.WriteCount()
	del := &modelv1.SwitchConfig{Vlans: want.Vlans[:1], Ports: []*modelv1.PortConfig{{Index: 3}, {Index: 4, Pvid: i32(1), Untagged: []int32{1}}}}
	plan, res := apply(t, tg, del)
	for i, c := range plan.GetChanges() {
		if r := res.GetResults()[i]; c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE && (r.GetOk() || !strings.Contains(r.GetError(), "port 3 has PVID 20") || slices.Contains(c.GetTags(), "protected-port")) {
			t.Fatalf("delete: %v %v", c, r)
		}
	}
	if n := sw.WriteCount() - writes; n != 1 { // port 4 leaves VLAN 20
		t.Fatalf("%d writes", n)
	}
	snap, err := tg.CollectPorts(ctx(t), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.GetConfig().GetVlans()) != 2 || snap.GetConfig().GetPorts()[2].GetPvid() != 20 {
		t.Fatalf("config: %v", snap.GetConfig())
	}
	// When the config moves the port, the VLAN goes away.
	del.Ports[0] = &modelv1.PortConfig{Index: 3, Pvid: i32(1), Untagged: []int32{1}}
	if _, res := apply(t, tg, del); slices.ContainsFunc(res.GetResults(), func(r *modelv1.ChangeResult) bool { return !r.GetOk() }) {
		t.Fatalf("results: %v", res)
	}
}

func TestProtectedPortIsRefused(t *testing.T) {
	requireDiff(t)
	tg, sw := open(t, []int32{1}, nil)
	// Port 1 is the uplink. The desired state moves it to VLAN 20 and disables it. Port 3 changes too.
	want := &modelv1.SwitchConfig{
		Vlans: []*modelv1.Vlan{{Id: 1}, {Id: 20, Name: "iot"}},
		Ports: []*modelv1.PortConfig{
			{Index: 1, Pvid: i32(20), Untagged: []int32{20}, Enabled: b(false)},
			{Index: 3, Pvid: i32(20), Untagged: []int32{20}},
		},
	}
	plan, res := apply(t, tg, want)
	var refused, ok int
	for i, c := range plan.GetChanges() {
		r := res.GetResults()[i]
		if c.GetPort() == 1 {
			if r.GetOk() {
				t.Errorf("change for protected port 1 succeeded: %v", c)
			}
			refused++
			continue
		}
		if c.GetPort() == 3 && !r.GetOk() {
			t.Errorf("change for port 3 failed: %v: %s", c, r.GetError())
		}
		if r.GetOk() {
			ok++
		}
	}
	if refused == 0 || ok == 0 {
		t.Fatalf("refused=%d ok=%d plan=%v", refused, ok, plan.GetChanges())
	}
	snap, err := tg.CollectPorts(ctx(t), 1)
	if err != nil {
		t.Fatal(err)
	}
	p1 := snap.GetConfig().GetPorts()[0]
	if !p1.GetEnabled() || p1.GetPvid() != 1 || len(p1.GetUntagged()) != 1 || p1.GetUntagged()[0] != 1 {
		t.Fatalf("protected port 1 changed: %v", p1)
	}
	_ = sw
}

// The library gate must refuse a protected port even when the driver code asks for it.
func TestLibraryGateRefusesProtectedPortWrites(t *testing.T) {
	tg, sw := open(t, []int32{1}, nil)
	before := sw.WriteCount()
	err := tg.WriteDirectForTest(ctx(t), model.PortConfig{ID: 1, Enabled: false, Speed: model.SpeedAuto})
	if !errors.Is(err, tplinkess.ErrProtectedPort) {
		t.Fatalf("want ErrProtectedPort, got %v", err)
	}
	if sw.WriteCount() != before {
		t.Fatal("the gate let a write through")
	}
	if err := tg.WriteDirectForTest(ctx(t), model.PortConfig{ID: 3, Enabled: true, Speed: model.SpeedAuto}); err != nil {
		t.Fatalf("port 3 must pass: %v", err)
	}
}

func TestApplyRefusesAForeignPlan(t *testing.T) {
	tg, _ := open(t, nil, nil)
	res, err := tg.ApplyPorts(ctx(t), 1, &modelv1.SwitchPlan{
		Changes: []*modelv1.Change{{Kind: modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE, Port: 3}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.GetResults()) != 1 || res.GetResults()[0].GetOk() {
		t.Fatalf("result: %v", res)
	}
}

func TestSpeedMapping(t *testing.T) {
	requireDiff(t)
	tg, _ := open(t, nil, nil)
	want := &modelv1.SwitchConfig{Ports: []*modelv1.PortConfig{{Index: 5, SpeedMbps: i32(10), FullDuplex: b(false)}}}
	_, res := apply(t, tg, want)
	for _, r := range res.GetResults() {
		if !r.GetOk() {
			t.Fatalf("%v", r)
		}
	}
	snap, _ := tg.CollectPorts(ctx(t), 1)
	if pc := snap.GetConfig().GetPorts()[4]; pc.GetSpeedMbps() != 10 || pc.GetFullDuplex() {
		t.Fatalf("port 5: %v", pc)
	}
	bad := &modelv1.SwitchConfig{Ports: []*modelv1.PortConfig{{Index: 6, SpeedMbps: i32(1000), FullDuplex: b(false)}}}
	if _, err := tg.PlanPorts(ctx(t), 1, bad); err == nil {
		t.Fatal("1000 half duplex must be refused")
	}
}
