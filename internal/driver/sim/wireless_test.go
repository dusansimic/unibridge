// SPDX-License-Identifier: BSD-2-Clause

package sim

import (
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/driver/drivertest"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
)

const (
	open  = modelv1.WlanSecurity_WLAN_SECURITY_OPEN
	wpa2  = modelv1.WlanSecurity_WLAN_SECURITY_WPA2_PSK
	wpa3  = modelv1.WlanSecurity_WLAN_SECURITY_WPA3_SAE
	phone = "correct-horse-battery"
)

// desired has one WPA2 WLAN on radio 1 and one open WLAN on radio 2.
func desired() *modelv1.WirelessConfig {
	return &modelv1.WirelessConfig{
		Country: "RS",
		Radios:  []*modelv1.RadioConfig{{Radio: 1, Channel: proto.Int32(11)}},
		Wlans: []*modelv1.WlanConfig{
			{Radio: 1, Id: "w1", Ssid: "home", Security: wpa2, Passphrase: phone, Vlan: 20},
			{Radio: 2, Id: "w2", Ssid: "guest", Security: open},
		},
	}
}

// apply plans and applies cfg on the access point unit and fails on a change that fails.
func apply(t *testing.T, s *Sim, unit int32, cfg *modelv1.WirelessConfig) *modelv1.WirelessPlan {
	t.Helper()
	p, err := s.PlanWireless(t.Context(), unit, cfg)
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.ApplyWireless(t.Context(), unit, p)
	if err != nil || len(res.Results) != len(p.Changes) {
		t.Fatalf("apply: %v %v", res, err)
	}
	for _, r := range res.Results {
		if !r.Ok {
			t.Fatalf("change failed: %s", r.Error)
		}
	}
	return p
}

func forged(t *testing.T, cfg *modelv1.WirelessConfig, changes ...*modelv1.Change) *modelv1.WirelessPlan {
	t.Helper()
	b, err := proto.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &modelv1.WirelessPlan{Changes: changes, Opaque: b}
}

func TestDescribeUnits(t *testing.T) {
	const sw, wl, sys = modelv1.Facet_FACET_SWITCH, modelv1.Facet_FACET_WIRELESS, modelv1.Facet_FACET_SYSTEM
	describe := func(opts map[string]string) *modelv1.TargetInfo {
		info, err := newSim(t, opts).Describe(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	// Without radios nothing changes.
	plain := describe(map[string]string{"mac": "02:00:00:00:00:09"})
	facets := []modelv1.Facet{sw, sys}
	want := &modelv1.TargetInfo{
		Name: "lab", Driver: "sim", Vendor: "unibridge", Model: "SIM-8", Firmware: "1.0.0-sim", Mac: "02:00:00:00:00:09",
		Facets: facets, Units: []*modelv1.UnitInfo{{Index: 1, Mac: "02:00:00:00:00:09", Facets: facets}},
	}
	if !proto.Equal(plain, want) {
		t.Errorf("without radios: %v", plain)
	}

	ap := describe(map[string]string{"radios": "2g,5g"})
	if len(ap.Units) != 1 || !slices.Equal(ap.Units[0].Facets, []modelv1.Facet{wl, sys}) ||
		!slices.Equal(ap.Facets, ap.Units[0].Facets) || ap.Units[0].Mac != ap.Mac {
		t.Errorf("access point: %v", ap)
	}

	both := describe(map[string]string{"radios": "2g", "ports": "8"})
	if len(both.Units) != 2 || !slices.Equal(both.Units[0].Facets, facets) ||
		!slices.Equal(both.Units[1].Facets, []modelv1.Facet{wl, sys}) || !slices.Equal(both.Facets, []modelv1.Facet{sw, sys, wl}) {
		t.Fatalf("switch and access point: %v", both)
	}
	// The unit MAC has the locally-administered bit set: the two units must still differ.
	set := func(mac string) string { return mac[:1] + "x" + mac[2:] }
	if set(both.Units[0].Mac) == set(both.Units[1].Mac) {
		t.Errorf("unit MACs %s and %s", both.Units[0].Mac, both.Units[1].Mac)
	}
}

func TestRadiosOption(t *testing.T) {
	for _, v := range []string{"2g,2g", "7g", "2g,", ","} {
		if err := newSim(t, nil).initAP(v, "", ""); err == nil {
			t.Errorf("radios %q: want error", v)
		}
	}
	info, err := newSim(t, map[string]string{"radios": "2g,5g,6g"}).WirelessInfo(t.Context(), 1)
	if err != nil || len(info.Radios) != 3 || info.Radios[2].Band != modelv1.WifiBand_WIFI_BAND_6G || info.Caps.MaxWlansPerRadio != 8 {
		t.Fatalf("info %v %v", info, err)
	}
	cfg := newSim(t, map[string]string{"radios": "2g,5g,6g"}).Wireless()
	for i, want := range []int32{20, 80, 160} {
		if r := cfg.Radios[i]; r.GetWidthMhz() != want || r.GetChannel() != 0 || r.GetTxPowerDbm() != 0 || !r.GetEnabled() {
			t.Errorf("radio %d: %v", i+1, r)
		}
	}
	if cfg.Country != "US" || len(cfg.Wlans) != 0 {
		t.Errorf("initial config %v", cfg)
	}
}

func TestWLANVLANs(t *testing.T) {
	for _, v := range []string{"x", "-1", "4095", "0,", ","} {
		if err := newSim(t, nil).initAP("2g", v, ""); err == nil {
			t.Errorf("wlan_vlans %q: want error", v)
		}
	}
	s := newSim(t, map[string]string{"radios": "2g,5g", "wlan_vlans": "0, 20"})
	info, err := s.WirelessInfo(t.Context(), 1)
	if err != nil || !slices.Equal(info.Caps.VlanIds, []int32{0, 20}) {
		t.Fatalf("info %v %v", info, err)
	}
	apply(t, s, 1, desired()) // VLAN 20 and untagged
	other := desired()
	other.Wlans[0].Vlan = 30
	if _, err := s.PlanWireless(t.Context(), 1, other); err == nil || !strings.Contains(err.Error(), "VLAN 30") {
		t.Errorf("plan: %v", err)
	}
	if _, err := s.ApplyWireless(t.Context(), 1, forged(t, other)); err == nil {
		t.Error("apply must refuse a VLAN without a network")
	}
	// The default is every VLAN.
	if info, _ := newSim(t, map[string]string{"radios": "2g"}).WirelessInfo(t.Context(), 1); len(info.Caps.VlanIds) != 0 {
		t.Errorf("default %v", info.Caps.VlanIds)
	}
}

func TestWirelessConformance(t *testing.T) {
	for name, opts := range map[string]map[string]string{
		"access point":            {"radios": "2g,5g"},
		"switch and access point": {"radios": "2g,5g", "ports": "8"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSim(t, opts)
			drivertest.Run(t, s)
			if s.Applies() != 0 {
				t.Error("the conformance test must not write")
			}
			// Again with WLANs that have a key.
			apply(t, s, int32(len(s.units)), desired())
			drivertest.Run(t, s)
			if s.Applies() != 1 {
				t.Error("the conformance test must not write")
			}
		})
	}
}

func TestWirelessRefusedUnit(t *testing.T) {
	s := newSim(t, map[string]string{"radios": "2g,5g", "ports": "8"})
	p, err := s.PlanWireless(t.Context(), 2, desired())
	if err != nil || len(p.Changes) == 0 {
		t.Fatalf("want a plan with changes: %v %v", p, err)
	}
	before := s.Wireless()
	if _, err := s.ApplyWireless(t.Context(), 1, p); err == nil {
		t.Error("the switch unit must refuse a wireless plan")
	}
	if !proto.Equal(before, s.Wireless()) || s.Applies() != 0 {
		t.Error("a refused plan must not write")
	}
}

func TestWirelessPlanApplyCollect(t *testing.T) {
	ctx := t.Context()
	s := newSim(t, map[string]string{"radios": "2g,5g"})
	p := apply(t, s, 1, desired())
	if len(p.Changes) != 4 { // country, channel and two WLANs
		t.Fatalf("changes %v", p.Changes)
	}
	for _, c := range p.Changes {
		if strings.Contains(c.String(), phone) {
			t.Errorf("a change has the passphrase: %v", c)
		}
	}
	got := s.Wireless()
	if got.Country != "RS" || got.Radios[0].GetChannel() != 11 || !slices.EqualFunc(got.Wlans, desired().Wlans, func(a, b *modelv1.WlanConfig) bool { return proto.Equal(a, b) }) {
		t.Fatalf("config %v", got)
	}

	// Idempotent: the second apply writes nothing, and a new plan has no changes.
	if _, err := s.ApplyWireless(ctx, 1, p); err != nil || s.Applies() != 1 || !proto.Equal(got, s.Wireless()) {
		t.Fatalf("second apply: %v, applies %d", err, s.Applies())
	}
	if again, err := s.PlanWireless(ctx, 1, desired()); err != nil || len(again.Changes) != 0 {
		t.Fatalf("plan after apply: %v %v", again.GetChanges(), err)
	}
	if none, err := s.PlanWireless(ctx, 1, nil); err != nil || len(none.Changes) != 0 {
		t.Fatalf("plan without a config: %v %v", none, err)
	}

	collect := func() *modelv1.WirelessSnapshot {
		snap, err := s.CollectWireless(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(snap.String(), phone) {
			t.Fatal("the snapshot has the passphrase")
		}
		return snap
	}
	a, b := collect(), collect()
	if len(a.Radios) != 2 || a.Radios[0].Channel != 11 || a.Radios[1].Channel == 0 || a.Radios[1].UtilizationPercent == nil {
		t.Errorf("radios %v", a.Radios)
	}
	ids := func(snap *modelv1.WirelessSnapshot) (out []string) {
		for _, w := range snap.Wlans {
			out = append(out, w.Id+"/"+w.Ssid)
		}
		return out
	}
	if !slices.Equal(ids(a), []string{"/sim-manual", "w1/home", "w2/guest"}) {
		t.Errorf("WLANs %v", ids(a))
	}
	perWLAN := map[string]int{}
	for i, c := range a.Clients {
		perWLAN[c.WlanId]++
		if d := b.Clients[i]; d.Mac != c.Mac || d.RxBytes <= c.RxBytes || d.TxBytes <= c.TxBytes || !c.Authorized {
			t.Errorf("client %v, then %v", c, d)
		}
	}
	if len(perWLAN) != 2 || perWLAN["w1"] < 1 || perWLAN["w1"] > 2 || perWLAN["w2"] < 1 || perWLAN["w2"] > 2 {
		t.Errorf("clients per WLAN %v", perWLAN)
	}
	if b.Wlans[1].RxBytes <= a.Wlans[1].RxBytes {
		t.Error("WLAN counters did not grow")
	}

	// A radio that is off: its WLANs are down and have no client.
	off := desired()
	off.Radios[0].Enabled = proto.Bool(false)
	apply(t, s, 1, off)
	if snap := collect(); snap.Radios[0].Up || snap.Wlans[1].Up || slices.ContainsFunc(snap.Clients, func(c *modelv1.WirelessClient) bool { return c.Radio == 1 }) {
		t.Errorf("radio off: %v", snap)
	}

	// An empty list removes the managed WLANs, not the one of somebody else.
	apply(t, s, 1, &modelv1.WirelessConfig{})
	if snap := collect(); len(s.Wireless().Wlans) != 0 || !slices.Equal(ids(snap), []string{"/sim-manual"}) {
		t.Errorf("after delete: %v", snap)
	}
}

func TestWirelessNeverOpenByMistake(t *testing.T) {
	ctx := t.Context()
	s := newSim(t, map[string]string{"radios": "2g,5g"})
	apply(t, s, 1, desired())
	before := s.Wireless()

	bad := desired()
	bad.Wlans[0].Security, bad.Wlans[0].Passphrase = modelv1.WlanSecurity_WLAN_SECURITY_UNSPECIFIED, ""
	change := &modelv1.Change{Kind: modelv1.ChangeKind_CHANGE_KIND_WLAN_SECURITY, Radio: 1, Wlan: "w1"}
	if _, err := s.PlanWireless(ctx, 1, bad); err == nil {
		t.Error("plan must refuse an unknown security")
	}
	if _, err := s.ApplyWireless(ctx, 1, forged(t, bad, change)); err == nil {
		t.Error("apply must refuse an unknown security")
	}

	// The changes of one WLAN fail together.
	missing := desired()
	missing.Wlans = missing.Wlans[1:]
	res, err := s.ApplyWireless(ctx, 1, forged(t, missing,
		&modelv1.Change{Kind: modelv1.ChangeKind_CHANGE_KIND_WLAN_SSID, Radio: 1, Wlan: "w1"}, change))
	if err != nil || len(res.Results) != 2 || res.Results[0].Ok || res.Results[1].Ok || res.Results[1].Error == "" {
		t.Errorf("want two failed changes: %v %v", res, err)
	}
	if !proto.Equal(before, s.Wireless()) || s.Applies() != 1 {
		t.Error("a refused plan must not write")
	}

	// One change of a WLAN writes all its settings: a new key comes with the new security.
	next := desired()
	next.Wlans[1].Security, next.Wlans[1].Passphrase = wpa3, phone
	if _, err := s.ApplyWireless(ctx, 1, forged(t, next, &modelv1.Change{Kind: modelv1.ChangeKind_CHANGE_KIND_WLAN_OPTION, Radio: 2, Wlan: "w2"})); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(s.Wireless().Wlans[1], next.Wlans[1]) {
		t.Errorf("WLAN %v", s.Wireless().Wlans[1])
	}
}

func TestWirelessLimit(t *testing.T) {
	s := newSim(t, map[string]string{"radios": "2g"})
	full := &modelv1.WirelessConfig{}
	for _, id := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		full.Wlans = append(full.Wlans, &modelv1.WlanConfig{Radio: 1, Id: id, Ssid: id, Security: open})
	}
	apply(t, s, 1, full)
	one := &modelv1.WirelessConfig{Wlans: []*modelv1.WlanConfig{{Radio: 1, Id: "i", Ssid: "i", Security: open}}}
	res, err := s.ApplyWireless(t.Context(), 1, forged(t, one, &modelv1.Change{Kind: modelv1.ChangeKind_CHANGE_KIND_WLAN_CREATE, Radio: 1, Wlan: "i"}))
	if err != nil || res.Results[0].Ok || len(s.Wireless().Wlans) != 8 {
		t.Errorf("ninth WLAN: %v %v", res, err)
	}
}

func TestMgmtPathTag(t *testing.T) {
	// The kinds that get the tag, for a management WLAN "home" on radio 1.
	s := newSim(t, map[string]string{"radios": "2g,5g", "mgmt_wlan": "home"})
	apply(t, s, 1, desired())
	tagged := func(s *Sim, cfg *modelv1.WirelessConfig) (out []string) {
		p, err := s.PlanWireless(t.Context(), 1, cfg)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range p.Changes {
			if slices.Contains(c.Tags, diff.TagMgmtPath) {
				out = append(out, c.Kind.String()[len("CHANGE_KIND_"):]+" "+c.Field)
			}
		}
		return out
	}
	next := desired()
	next.Country = "US"
	next.Radios = []*modelv1.RadioConfig{
		{Radio: 1, Enabled: proto.Bool(false), Channel: proto.Int32(1), WidthMhz: proto.Int32(40), TxPowerDbm: proto.Int32(5)},
		{Radio: 2, Enabled: proto.Bool(false), Channel: proto.Int32(40)},
	}
	next.Wlans[0] = &modelv1.WlanConfig{Radio: 1, Id: "w1", Ssid: "other", Security: wpa3, Passphrase: phone + "x", Hidden: true}
	next.Wlans[1].Ssid, next.Wlans[1].Vlan = "guest2", 30
	want := []string{
		"WIFI_COUNTRY country", "RADIO_ENABLE enabled", "RADIO_CHANNEL channel", "RADIO_WIDTH width_mhz", "RADIO_TX_POWER tx_power_dbm",
		"WLAN_SSID ssid", "WLAN_SECURITY security", "WLAN_PASSPHRASE passphrase", "WLAN_VLAN vlan", "WLAN_OPTION hidden",
	}
	if got := tagged(s, next); !slices.Equal(got, want) {
		t.Errorf("tagged %v, want %v", got, want)
	}
	if got := tagged(s, &modelv1.WirelessConfig{}); !slices.Equal(got, []string{"WLAN_DELETE wlan"}) {
		t.Errorf("delete: tagged %v", got)
	}

	// The WLAN of somebody else is on radio 1 too.
	f := newSim(t, map[string]string{"radios": "2g,5g", "mgmt_wlan": foreignSSID})
	cfg := &modelv1.WirelessConfig{Radios: []*modelv1.RadioConfig{{Radio: 1, Channel: proto.Int32(1)}, {Radio: 2, Channel: proto.Int32(40)}}}
	p, err := f.PlanWireless(t.Context(), 1, cfg)
	if err != nil || len(p.Changes) != 2 || len(p.Changes[0].Tags) != 1 || len(p.Changes[1].Tags) != 0 {
		t.Errorf("foreign management WLAN: %v %v", p.GetChanges(), err)
	}
}

func TestWirelessFailure(t *testing.T) {
	s := newSim(t, map[string]string{"radios": "2g"})
	s.SetFail(true)
	if _, err := s.CollectWireless(t.Context(), 1); err == nil {
		t.Error("collect must fail")
	}
}
