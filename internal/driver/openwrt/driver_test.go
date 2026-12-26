// SPDX-License-Identifier: BSD-2-Clause

package openwrt

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/drivertest"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
)

const (
	open_ = modelv1.WlanSecurity_WLAN_SECURITY_OPEN
	wpa2  = modelv1.WlanSecurity_WLAN_SECURITY_WPA2_PSK
	mixed = modelv1.WlanSecurity_WLAN_SECURITY_WPA2_WPA3_PSK
	wpa3  = modelv1.WlanSecurity_WLAN_SECURITY_WPA3_SAE

	// The config of testdata/uci-wireless.txt.
	oldKey = "fixture-pass-01"
	// A key with each character that needs care in a UCI batch.
	hardKey = `p$$ = #1 "q" \ 'z`
	homeKey = "fixture-home-key"
)

func TestConformance(t *testing.T) { drivertest.Run(t, openTarget(t, newFake(t), nil)) }

func TestOpenErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		cfg  driver.TargetConfig
		want string
	}{
		"address":         {driver.TargetConfig{Address: "192.0.2.1"}, "address is not used"},
		"protected ports": {driver.TargetConfig{ProtectedPorts: []int32{1}}, "no ports"},
		"unknown option":  {driver.TargetConfig{Options: map[string]string{"nope": "S3cret"}}, `unknown option "nope"`},
		"networks form":   {driver.TargetConfig{Options: map[string]string{"networks": "S3cret"}}, "option networks"},
		"networks vlan":   {driver.TargetConfig{Options: map[string]string{"networks": "5000=lan"}}, "option networks"},
		"networks twice":  {driver.TargetConfig{Options: map[string]string{"networks": "0=lan,5=lan"}}, "twice"},
		"missing network": {driver.TargetConfig{Options: map[string]string{"networks": "0=lan,20=iot"}}, `no interface "iot"`},
		"missing radio":   {driver.TargetConfig{Options: map[string]string{"radios": "radio7"}}, `no radio "radio7"`},
		"radio twice":     {driver.TargetConfig{Options: map[string]string{"radios": "radio0,radio0"}}, "option radios"},
		"mgmt none mixed": {driver.TargetConfig{Options: map[string]string{"mgmt_wlan": "none,x"}}, "option mgmt_wlan"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t)
			_, err := open(t.Context(), tc.cfg, f, f.root)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "S3cret") {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestDescribeAndInfo(t *testing.T) {
	tg := openTarget(t, newFake(t), nil)
	info, err := tg.Describe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if info.GetMac() != "02:00:00:00:00:00" || !strings.HasPrefix(info.GetFirmware(), "OpenWrt 25.12.7") ||
		info.GetModel() == "" || info.GetUnits()[0].GetFacets()[0] != modelv1.Facet_FACET_WIRELESS {
		t.Fatalf("describe: %v", info)
	}
	wi, err := tg.WirelessInfo(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	caps := wi.GetCaps()
	if !caps.GetWpa3() || caps.GetMaxWlansPerRadio() != 8 || !slices.Equal(caps.GetVlanIds(), []int32{0}) {
		t.Fatalf("caps: %v", caps)
	}
	r0, r1 := wi.GetRadios()[0], wi.GetRadios()[1]
	if r0.GetBand() != modelv1.WifiBand_WIFI_BAND_2G4 || !slices.Equal(r0.GetWidthsMhz(), []int32{20, 40}) ||
		r0.GetMaxTxPowerDbm() != 30 || r0.GetMinTxPowerDbm() != 1 || r0.GetNss() != 2 || r0.GetName() != "radio0" {
		t.Fatalf("radio0: %v", r0)
	}
	if r1.GetBand() != modelv1.WifiBand_WIFI_BAND_5G || !slices.Equal(r1.GetWidthsMhz(), []int32{20, 40, 80}) || r1.GetMaxTxPowerDbm() != 30 { // board.json has no phy1
		t.Fatalf("radio1: %v", r1)
	}
}

func TestCollect(t *testing.T) {
	tg := openTarget(t, newFake(t), nil)
	snap, err := tg.CollectWireless(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	r := snap.GetRadios()[0]
	if !r.GetUp() || r.GetChannel() != 1 || r.GetWidthMhz() != 20 || r.GetNoiseDbm() != -92 || r.GetTxPowerDbm() == 0 || r.GetUtilizationPercent() != 20 {
		t.Fatalf("radio0: %v", r)
	}
	if snap.GetRadios()[1].GetUp() {
		t.Fatal("radio1 is off")
	}
	wlans := snap.GetWlans()
	if len(wlans) != 2 || wlans[0].GetId() != "" || wlans[0].GetSsid() != "home-net" || wlans[1].GetId() != "w1" ||
		!wlans[1].GetUp() || wlans[1].GetRxBytes() != 100 || wlans[1].GetTxPackets() != 400 {
		t.Fatalf("wlans: %v", wlans)
	}
	if len(snap.GetClients()) != 1 {
		t.Fatalf("clients (of managed WLANs only): %v", snap.GetClients())
	}
	c := snap.GetClients()[0]
	if c.GetMac() != "02:00:00:00:01:00" || c.GetWlanId() != "w1" || c.GetRxRateKbps() != 7200 || c.GetTxRateKbps() != 19500 ||
		c.GetSignalDbm() != -20 || c.GetNoiseDbm() != -92 || c.GetRxBytes() != 1349 || !c.GetAuthorized() || c.GetConnectedSeconds() == 0 {
		t.Fatalf("client: %v", c)
	}
	cfg := snap.GetConfig()
	if cfg.GetCountry() != "US" || len(cfg.GetWlans()) != 1 || cfg.GetWlans()[0].GetSecurity() != wpa2 {
		t.Fatalf("config: %v", cfg)
	}
	for _, key := range []string{oldKey, homeKey} {
		if strings.Contains(snap.String(), key) {
			t.Fatal("the snapshot has a passphrase")
		}
	}
}

// netifd does not report a WLAN on a radio that is off, but the WLAN starts with the radio.
func TestCollectForeignWLANOfRadioThatIsOff(t *testing.T) {
	f := newFake(t)
	for name, opts := range map[string]map[string][]string{
		"default_radio1": {"mode": {"ap"}, "ssid": {"OpenWrt"}, "encryption": {"none"}},
		"text":           {"mode": {"ap"}, "ssid": {"text"}, "device": {"radio0 radio1"}},
		"list":           {"mode": {"ap"}, "ssid": {"list"}, "device": {"radio0", "radio1"}},
		"yes":            {"mode": {"ap"}, "ssid": {"yes"}, "disabled": {"yes"}}, // netifd runs it
		"off":            {"mode": {"ap"}, "ssid": {"off"}, "disabled": {"1"}},
		"client":         {"mode": {"sta"}, "ssid": {"uplink"}},
	} {
		if opts["device"] == nil {
			opts["device"] = []string{"radio1"}
		}
		f.config = append(f.config, &section{name: name, typ: "wifi-iface", opts: opts})
	}
	snap, err := openTarget(t, f, nil).CollectWireless(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, w := range snap.GetWlans() {
		if w.GetRadio() == 2 && w.GetId() == "" && !w.GetUp() {
			got = append(got, w.GetSsid())
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"OpenWrt", "list", "text", "yes"}) {
		t.Fatalf("wlans: %v", got)
	}
}

// The outputs of the VM, as recorded.
func TestRecordedOutputs(t *testing.T) {
	conf := openTarget(t, newFake(t), nil)
	write(t, conf.root, "var/run/hostapd-phy0.conf", testdata(t, "hostapd-phy0.conf"))
	got := conf.hostapdConf()
	if got["phy0-ap0"] != wpa2 || got["phy0-ap1"] != wpa2 {
		t.Fatalf("hostapd conf: %v", got)
	}
	var status map[string]radioStatus
	tg := openTarget(t, newFake(t), nil)
	tg.sys = recorded(testdata(t, "status.json"))
	if err := tg.ubus(t.Context(), &status, "network.wireless", "status"); err != nil {
		t.Fatal(err)
	}
	if r := status["radio0"]; !r.Up || len(r.Interfaces) != 2 || r.Interfaces[1].Section != "ub_w1_radio0" || r.Interfaces[1].Ifname != "phy0-ap1" {
		t.Fatalf("status: %v", status)
	}
	tg.sys = recorded(testdata(t, "get_status.json"))
	if b, ok := tg.bss(t.Context(), "phy0-ap1"); !ok || b.Status != enabled || b.SSID != "ub-test" || b.Airtime.Utilization != 31 {
		t.Fatalf("get_status: %v", b)
	}
}

type recorded string

func (r recorded) run(context.Context, string, string, ...string) ([]byte, error) {
	return []byte(r), nil
}

func TestHostapdConfSecurity(t *testing.T) {
	tg := openTarget(t, newFake(t), nil)
	write(t, tg.root, "var/run/hostapd-phy0.conf", `driver=nl80211
interface=a
wpa=0
bss=b
wpa=2
wpa_key_mgmt=SAE
bss=c
wpa=2
wpa_key_mgmt=SAE WPA-PSK WPA-PSK-SHA256
bss=d
ssid2="open"
`)
	got := tg.hostapdConf()
	if got["a"] != open_ || got["b"] != wpa3 || got["c"] != mixed || got["d"] != open_ {
		t.Fatalf("%v", got)
	}
}

func TestWidths(t *testing.T) {
	for _, tc := range []struct {
		htmode string
		band   modelv1.WifiBand
		modes  []string
		want   []int32
	}{
		{"", modelv1.WifiBand_WIFI_BAND_2G4, []string{"HT20", "HT40"}, []int32{20}},
		{"NOHT", modelv1.WifiBand_WIFI_BAND_5G, nil, []int32{20}},
		{"HE20", modelv1.WifiBand_WIFI_BAND_2G4, []string{"HT20", "HE20", "HE40"}, []int32{20, 40}},
		{"HE80", modelv1.WifiBand_WIFI_BAND_5G, []string{"VHT160", "HE160", "HE20", "HE80"}, []int32{20, 80, 160}},
		{"HT40+", modelv1.WifiBand_WIFI_BAND_5G, nil, []int32{20, 40}},
		{"VHT80", modelv1.WifiBand_WIFI_BAND_5G, nil, []int32{20, 40, 80}},
		{"HE20", modelv1.WifiBand_WIFI_BAND_2G4, nil, []int32{20, 40}},
	} {
		generation, _ := htmode(tc.htmode)
		if got := widths(generation, tc.band, tc.modes); !slices.Equal(got, tc.want) {
			t.Errorf("%q %v: got %v, want %v", tc.htmode, tc.modes, got, tc.want)
		}
	}
}

func wlan(radio int32, id, ssid string, security modelv1.WlanSecurity, key string) *modelv1.WlanConfig {
	return &modelv1.WlanConfig{Radio: radio, Id: id, Ssid: ssid, Security: security, Passphrase: key}
}

// keep is the WLAN that the device has at the start.
func keep() *modelv1.WlanConfig { return wlan(1, "w1", "ub-test", wpa2, oldKey) }

func config(wlans ...*modelv1.WlanConfig) *modelv1.WirelessConfig {
	return &modelv1.WirelessConfig{Wlans: wlans}
}

func radio(n int32, set func(*modelv1.RadioConfig)) *modelv1.RadioConfig {
	r := &modelv1.RadioConfig{Radio: n}
	set(r)
	return r
}

func channel(ch int32) func(*modelv1.RadioConfig) {
	return func(r *modelv1.RadioConfig) { r.Channel = proto.Int32(ch) }
}

func apply(t *testing.T, tg *Target, desired *modelv1.WirelessConfig) (*modelv1.WirelessPlan, []string) {
	t.Helper()
	plan, err := tg.PlanWireless(t.Context(), 1, desired)
	if err != nil {
		t.Fatal(err)
	}
	return plan, run(t, tg, plan)
}

// run applies a plan and returns the error of each change, "" for a good one.
func run(t *testing.T, tg *Target, plan *modelv1.WirelessPlan) []string {
	t.Helper()
	res, err := tg.ApplyWireless(t.Context(), 1, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.GetResults()) != len(plan.GetChanges()) {
		t.Fatalf("%d results for %d changes", len(res.GetResults()), len(plan.GetChanges()))
	}
	out := []string{}
	for i, r := range res.GetResults() {
		if r.GetOk() != (r.GetError() == "") || r.GetChangeIndex() != int32(i) {
			t.Fatalf("result %v", r)
		}
		out = append(out, r.GetError())
	}
	return out
}

func allOK(t *testing.T, errs []string) {
	t.Helper()
	for i, e := range errs {
		if e != "" {
			t.Errorf("change %d: %s", i, e)
		}
	}
}

func TestApply(t *testing.T) {
	f := newFake(t)
	tg := openTarget(t, f, nil)
	foreign := *f.section("default_radio0")
	desired := &modelv1.WirelessConfig{
		Country: "DE",
		Radios: []*modelv1.RadioConfig{
			radio(1, func(r *modelv1.RadioConfig) {
				r.Channel, r.WidthMhz, r.TxPowerDbm = proto.Int32(6), proto.Int32(40), proto.Int32(12)
			}),
			radio(2, func(r *modelv1.RadioConfig) { r.Enabled = proto.Bool(true) }),
		},
		Wlans: []*modelv1.WlanConfig{
			keep(),
			wlan(1, "w_2-Z", `it's "x" # = \ $a ü`, mixed, hardKey),
			wlan(2, "w3", "ub-open", open_, ""),
			{Radio: 2, Id: "w4", Ssid: "ub-wpa3", Security: wpa3, Passphrase: "fixture-pass-03", Hidden: true, ClientIsolation: true},
		},
	}
	plan, errs := apply(t, tg, desired)
	allOK(t, errs)

	for name, want := range map[string]string{
		"radio0.channel": "6", "radio0.htmode": "HE40", "radio0.txpower": "12", "radio0.country": "DE", "radio1.country": "DE",
		"radio1.disabled": "0", "ub_wZ02Z1ZZ_radio0.encryption": "sae-mixed", "ub_wZ02Z1ZZ_radio0.key": hardKey,
		"ub_wZ02Z1ZZ_radio0.ssid": `it's "x" # = \ $a ü`, "ub_w3_radio1.encryption": "none", "ub_w4_radio1.encryption": "sae",
		"ub_w4_radio1.hidden": "1", "ub_w4_radio1.isolate": "1", "ub_w4_radio1.network": "lan",
	} {
		section, opt, _ := strings.Cut(name, ".")
		if got := f.section(section).get(opt); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if _, has := f.section("ub_w3_radio1").opts["key"]; has {
		t.Error("an open WLAN has a key option")
	}
	if !(uciConfig{&foreign}).equal(uciConfig{f.section("default_radio0")}) {
		t.Error("the foreign WLAN changed")
	}
	for _, c := range f.calls {
		for _, key := range []string{hardKey, "fixture-pass-03", oldKey} {
			if strings.Contains(c.line, key) {
				t.Fatalf("a passphrase is in the arguments of %q", c.line)
			}
		}
	}
	if _, err := tg.sys.run(t.Context(), "", "ls"); err == nil {
		t.Fatal("the fake must refuse unknown programs")
	}

	// A second apply of the same plan writes nothing, and the next plan has no changes.
	before := f.writes()
	allOK(t, run(t, tg, plan))
	if f.writes() != before {
		t.Error("the second apply wrote")
	}
	again, err := tg.PlanWireless(t.Context(), 1, desired)
	if err != nil || len(again.GetChanges()) != 0 {
		t.Fatalf("plan after apply: %v %v", again.GetChanges(), err)
	}

	// Without the WLANs, the driver deletes its own sections only.
	_, errs = apply(t, tg, config())
	allOK(t, errs)
	if f.section("ub_w1_radio0") != nil || f.section("ub_w3_radio1") != nil || f.section("default_radio0") == nil {
		t.Error("wrong sections after the delete")
	}
}

// A managed section that somebody changed is written again, completely.
func TestApplyRewritesChangedSection(t *testing.T) {
	for name, edit := range map[string]func(s *section){
		"unknown encryption": func(s *section) { s.set("encryption", "psk2+nonsense") },
		"disabled":           func(s *section) { s.set("disabled", "1") },
		"another option":     func(s *section) { s.set("wpa_psk_file", "/tmp/x") },
		"other network":      func(s *section) { s.set("network", "guest") },
		"mode":               func(s *section) { s.set("mode", "sta") },
		"other device":       func(s *section) { s.set("device", "radio1") },
		"one more device":    func(s *section) { s.opts["device"] = []string{"radio0", "radio1"} },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t)
			tg := openTarget(t, f, nil)
			edit(f.section("ub_w1_radio0"))
			_, errs := apply(t, tg, config(keep()))
			if len(errs) == 0 {
				t.Fatal("no change")
			}
			allOK(t, errs)
			s := f.section("ub_w1_radio0")
			if s.get("encryption") != "psk2+ccmp" || s.get("disabled") != "0" || s.get("mode") != "ap" ||
				s.get("network") != "lan" || !slices.Equal(s.opts["device"], []string{"radio0"}) || len(s.opts["wpa_psk_file"]) != 0 {
				t.Fatalf("section: %v", s.opts)
			}
		})
	}
}

func TestPlan(t *testing.T) {
	isRefused := func(err error) bool { _, ok := driver.Refused(err); return ok }
	f := newFake(t)
	tg := openTarget(t, f, nil)
	plan, err := tg.PlanWireless(t.Context(), 1, nil)
	if err != nil || len(plan.GetChanges()) != 0 {
		t.Fatalf("nil config: %v %v", plan, err)
	}
	plan, err = tg.PlanWireless(t.Context(), 1, config(keep(), wlan(1, "w2", "new", wpa2, hardKey)))
	if err != nil || len(plan.GetChanges()) != 1 || plan.GetChanges()[0].GetKind() != modelv1.ChangeKind_CHANGE_KIND_WLAN_CREATE {
		t.Fatalf("plan: %v %v", plan.GetChanges(), err)
	}
	for _, c := range plan.GetChanges() {
		if strings.Contains(c.String(), hardKey) {
			t.Fatal("a change has a passphrase")
		}
	}
	if f.writes() != 0 {
		t.Fatal("plan wrote")
	}

	// A config that the driver can never write is refused.
	for name, desired := range map[string]*modelv1.WirelessConfig{
		"short key":  config(wlan(1, "w2", "x", wpa2, "short")),
		"bad id":     config(wlan(1, "a b", "x", open_, "")),
		"long id":    config(wlan(1, strings.Repeat("a", 33), "x", open_, "")),
		"no network": config(&modelv1.WlanConfig{Radio: 1, Id: "w2", Ssid: "x", Security: open_, Vlan: 20}),
		"bad radio":  config(wlan(3, "w2", "x", open_, "")),
		"bad width": {Radios: []*modelv1.RadioConfig{radio(1, func(r *modelv1.RadioConfig) {
			r.WidthMhz = proto.Int32(80)
		})}},
	} {
		if _, err := tg.PlanWireless(t.Context(), 1, desired); !isRefused(err) {
			t.Errorf("%s: %v, want a refusal", name, err)
		}
	}

	// Everything temporary is not.
	temporary := func(name string) {
		t.Helper()
		_, err := tg.PlanWireless(t.Context(), 1, config())
		if err == nil || isRefused(err) {
			t.Errorf("%s: %v, want a plain error", name, err)
		}
		if err != nil && strings.Contains(err.Error(), oldKey) {
			t.Errorf("%s: the error has a passphrase: %v", name, err)
		}
	}
	for _, program := range []string{"show wireless", "iw phy"} {
		f.fail, f.failText = program, ": bad "+oldKey
		temporary(program)
	}
	f.fail = ""
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := tg.PlanWireless(ctx, 1, config()); err == nil || isRefused(err) {
		t.Errorf("canceled: %v", err)
	}
	write(t, f.root, "tmp/.uci/wireless", "wireless.radio0.txpower='7'\n")
	temporary("staged changes")
	if _, err := tg.PlanWireless(t.Context(), 1, config()); !errors.Is(err, errStaged) {
		t.Errorf("staged: %v", err)
	}
}

func TestApplyWritesNothing(t *testing.T) {
	desired := config(keep(), wlan(1, "w2", "new", wpa2, hardKey))
	for name, tc := range map[string]struct {
		between func(f *fake)
		want    string
		writes  int
	}{
		"staged by another program": {func(f *fake) { write(f.t, f.root, "tmp/.uci/wireless", "x\n") }, "not saved yet", 0},
		"config changed":            {func(f *fake) { f.config.find("radio0").set("txpower", "7") }, "changed after the plan", 0},
		"a batch line fails":        {func(f *fake) { f.drop = "encryption" }, "did not take all settings", 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t)
			tg := openTarget(t, f, nil)
			plan, err := tg.PlanWireless(t.Context(), 1, desired)
			if err != nil {
				t.Fatal(err)
			}
			tc.between(f)
			errs := run(t, tg, plan)
			if len(errs) != 1 || !strings.Contains(errs[0], tc.want) {
				t.Fatalf("got %q, want %q", errs, tc.want)
			}
			if f.writes() != tc.writes || f.section("ub_w2_radio0") != nil {
				t.Fatalf("%d writes, section %v", f.writes(), f.section("ub_w2_radio0"))
			}
		})
	}
}

// A radio that does not start with new settings gets its old ones back. The WLANs stay as written.
func TestApplyRadioRollback(t *testing.T) {
	for name, fault := range map[string]string{"bad channel": faultNoBSS, "setup fails": faultRetry} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t)
			tg := openTarget(t, f, nil)
			f.fault = func(s *section) string {
				if s.name == "radio0" && s.get("channel") == "11" {
					return fault
				}
				return ""
			}
			desired := config(keep(), wlan(1, "w2", "new", wpa2, hardKey))
			desired.Radios = []*modelv1.RadioConfig{radio(1, channel(11))}
			plan, errs := apply(t, tg, desired)
			if plan.GetChanges()[0].GetKind() != modelv1.ChangeKind_CHANGE_KIND_RADIO_CHANNEL {
				t.Fatalf("%v", plan.GetChanges())
			}
			if !strings.Contains(errs[0], "old settings are back") || errs[1] != "" {
				t.Fatalf("%q", errs)
			}
			if f.section("radio0").get("channel") != "1" || f.section("ub_w2_radio0") == nil {
				t.Fatal("wrong config after the rollback")
			}
		})
	}
}

// The hardware can run two WLANs only: the third one stops the radio, so it goes away and the others run again.
func TestApplyRemovesHarmfulWLAN(t *testing.T) {
	for name, tc := range map[string]struct {
		radio []*modelv1.RadioConfig
		want  []string
	}{
		"new WLAN":                   {nil, []string{"was removed"}},
		"new WLAN and a new channel": {[]*modelv1.RadioConfig{radio(1, channel(11))}, []string{"old settings are back", "was removed"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t)
			tg := openTarget(t, f, nil)
			f.fault = func(s *section) string {
				n := 0
				for _, o := range f.config {
					if o.typ == "wifi-iface" && o.get("device") == s.name && !uciBool(o.get("disabled")) {
						n++
					}
				}
				if s.name == "radio0" && n > 2 {
					return faultRetry
				}
				return ""
			}
			desired := config(keep(), wlan(1, "w2", "new", wpa2, hardKey))
			desired.Radios = tc.radio
			_, errs := apply(t, tg, desired)
			if len(errs) != len(tc.want) {
				t.Fatalf("%q", errs)
			}
			for i, want := range tc.want {
				if !strings.Contains(errs[i], want) {
					t.Errorf("%q, want %q", errs[i], want)
				}
			}
			if f.section("ub_w2_radio0") != nil || f.section("ub_w1_radio0") == nil || f.section("default_radio0") == nil {
				t.Error("only the new WLAN must go")
			}
			if len(f.radios["radio0"].bss) != 2 {
				t.Errorf("%d WLANs run", len(f.radios["radio0"].bss))
			}
		})
	}
}

func TestApplyCountryRollback(t *testing.T) {
	f := newFake(t)
	tg := openTarget(t, f, nil)
	f.fault = func(s *section) string {
		if s.name == "radio0" && s.get("country") == "XX" {
			return faultRetry
		}
		return ""
	}
	desired := config(keep())
	desired.Country = "XX"
	_, errs := apply(t, tg, desired)
	if !strings.Contains(errs[0], "old settings are back") {
		t.Fatalf("%q", errs)
	}
	if f.section("radio0").get("country") != "US" || f.section("radio1").get("country") != "US" {
		t.Fatal("the old country is not back")
	}
}

// The new channel of radio0 is for the new country only. When radio1 brings the old country back, radio0 must get its
// old channel too.
func TestApplyCountryRollbackRadios(t *testing.T) {
	f := newFake(t)
	f.config.find("radio1").set("disabled", "0")
	f.reload()
	f.left = 0
	tg := openTarget(t, f, nil)
	f.fault = func(s *section) string {
		if s.get("country") == "US" && s.get("channel") == "13" || s.get("country") == "DE" && s.get("channel") == "165" {
			return faultNoBSS
		}
		return ""
	}
	desired := config(keep(), wlan(2, "w5", "five", wpa2, hardKey))
	desired.Country = "DE"
	desired.Radios = []*modelv1.RadioConfig{radio(1, channel(13)), radio(2, channel(165))}
	plan, errs := apply(t, tg, desired)
	for i, c := range plan.GetChanges() {
		if radio := c.GetWlan() == ""; radio != strings.Contains(errs[i], "old settings are back") {
			t.Errorf("%s: %q", c.GetField(), errs[i])
		}
	}
	for name, want := range map[string]string{"radio0": "1", "radio1": "36"} {
		if s := f.section(name); s.get("country") != "US" || s.get("channel") != want {
			t.Errorf("%s: %v", name, s.opts)
		}
		if f.radios[name].noBSS {
			t.Errorf("%s does not run", name)
		}
	}
}

// The country is written to all radios, also to those that the driver does not manage.
func TestApplyCountryRollbackUnmanagedRadio(t *testing.T) {
	for name, down := range map[string]bool{"stops": false, "was down before": true} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t)
			f.config.find("radio1").set("disabled", "0")
			f.config = append(f.config, &section{name: "mine", typ: "wifi-iface", opts: map[string][]string{
				"device": {"radio1"}, "mode": {"ap"}, "network": {"lan"}, "ssid": {"mine"}, "encryption": {"psk2+ccmp"}, "key": {hardKey},
			}})
			f.fault = func(s *section) string {
				if s.name == "radio1" && (down || s.get("country") == "DE") {
					return faultRetry
				}
				return ""
			}
			f.reload()
			f.left = 0
			tg := openTarget(t, f, map[string]string{"radios": "radio0", "mgmt_wlan": "none"})
			desired := config(keep())
			desired.Country = "DE"
			_, errs := apply(t, tg, desired)
			want := "US"
			if down {
				want = "DE"
			}
			if len(errs) != 1 || strings.Contains(errs[0], "old settings are back") == down {
				t.Errorf("%q", errs)
			}
			if got := f.section("radio1").get("country"); got != want || f.section("radio0").get("country") != want || f.radios["radio1"].up == down {
				t.Errorf("country %s, radio1 %+v", got, f.radios["radio1"])
			}
		})
	}
}

// Nothing shows that the WLAN stopped.
func TestApplyDeletePending(t *testing.T) {
	f := newFake(t)
	tg := openTarget(t, f, nil)
	f.pending = 1 << 30
	tg.waitLimit = 50 * time.Millisecond
	if _, errs := apply(t, tg, config()); len(errs) != 1 || errs[0] == "" {
		t.Fatalf("%q", errs)
	}
}

func TestMaskLongestFirst(t *testing.T) {
	tg := openTarget(t, newFake(t), nil)
	tg.addSecret("password1")
	tg.addSecret("password1-and-more")
	for range 50 {
		if got := tg.mask("x password1-and-more x"); got != "x [redacted] x" {
			t.Fatal(got)
		}
	}
}

// uci names a section without a name by its position. A write can change that name, but the WLAN is the same one.
func TestApplyAnonymousForeign(t *testing.T) {
	for name, edit := range map[string]func(*modelv1.WirelessConfig){
		"new WLAN":    func(c *modelv1.WirelessConfig) { c.Wlans = append(c.Wlans, wlan(1, "w2", "new", wpa2, hardKey)) },
		"new channel": func(c *modelv1.WirelessConfig) { c.Radios = []*modelv1.RadioConfig{radio(1, channel(6))} },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t)
			f.config = append(f.config, &section{name: "cfg003579", typ: "wifi-iface", opts: map[string][]string{
				"device": {"radio0"}, "mode": {"ap"}, "network": {"lan"}, "ssid": {"mine"}, "encryption": {"psk2+ccmp"}, "key": {hardKey},
			}})
			f.rename()
			f.reload()
			f.left = 0
			tg := openTarget(t, f, nil)
			desired := config() // removes w1, which is before the section
			edit(desired)
			_, errs := apply(t, tg, desired)
			allOK(t, errs)
			if n := f.writes(); n != 3 {
				t.Errorf("%d writes: something was put back", n)
			}
		})
	}
}

func TestApplyEnableRollback(t *testing.T) {
	f := newFake(t)
	tg := openTarget(t, f, nil)
	f.fault = func(s *section) string {
		if s.name == "radio1" && !uciBool(s.get("disabled")) {
			return faultRetry
		}
		return ""
	}
	desired := config(keep(), wlan(2, "w2", "five", wpa2, hardKey))
	desired.Radios = []*modelv1.RadioConfig{radio(2, func(r *modelv1.RadioConfig) { r.Enabled = proto.Bool(true) })}
	_, errs := apply(t, tg, desired)
	if !strings.Contains(errs[0], "old settings are back") || errs[1] != "" {
		t.Fatalf("%q", errs)
	}
	if f.section("radio1").get("disabled") != "1" {
		t.Fatal("radio1 is not off again")
	}
}

func TestApplyDFSIsSuccess(t *testing.T) {
	f := newFake(t)
	tg := openTarget(t, f, nil)
	f.fault = func(s *section) string {
		if s.name == "radio0" {
			return faultDFS
		}
		return ""
	}
	desired := config(keep(), wlan(1, "w2", "new", wpa2, hardKey))
	desired.Radios = []*modelv1.RadioConfig{radio(1, channel(6))}
	_, errs := apply(t, tg, desired)
	allOK(t, errs)
	if f.section("radio0").get("channel") != "6" {
		t.Fatal("rolled back")
	}
}

// The automatic channel takes time. hostapd has no ubus object until the radio sends, and that is not an error.
func TestApplyWaitsForACS(t *testing.T) {
	f := newFake(t)
	tg := openTarget(t, f, nil)
	f.fault = func(s *section) string {
		if s.name == "radio0" {
			return faultACS
		}
		return ""
	}
	desired := config(keep(), wlan(1, "w2", "new", wpa2, hardKey))
	desired.Radios = []*modelv1.RadioConfig{radio(1, channel(0))}
	_, errs := apply(t, tg, desired)
	allOK(t, errs)
	if f.section("radio0").get("channel") != "auto" || f.acs > 0 {
		t.Fatalf("channel %s, %d polls left", f.section("radio0").get("channel"), f.acs)
	}
}

func TestHostapdState(t *testing.T) {
	dir, err := os.MkdirTemp("", "ctl") // the path of a socket must be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "phy1-ap0")
	if got := hostapdState(t.Context(), socket); got != "" {
		t.Fatalf("no socket: %q", got)
	}
	srv, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: socket, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	go func() {
		buf := make([]byte, 64)
		for {
			n, from, err := srv.ReadFromUnix(buf)
			if err != nil {
				return
			}
			if string(buf[:n]) == "STATUS" {
				_, _ = srv.WriteToUnix([]byte("state=DFS\nphy=phy1\nfreq=5300\n"), from)
			}
		}
	}()
	if got := hostapdState(t.Context(), socket); got != "DFS" {
		t.Fatalf("got %q", got)
	}
}

func TestApplyStopsOpenWLAN(t *testing.T) {
	f := newFake(t)
	tg := openTarget(t, f, nil)
	f.fault = func(s *section) string {
		if s.name == "ub_w2_radio0" {
			return faultOpen
		}
		return ""
	}
	_, errs := apply(t, tg, config(keep(), wlan(1, "w2", "new", wpa2, hardKey)))
	if !strings.Contains(errs[0], "without a key") {
		t.Fatalf("%q", errs)
	}
	if f.section("ub_w2_radio0").get("disabled") != "1" || f.section("ub_w1_radio0").get("disabled") != "0" {
		t.Fatal("only the open WLAN must be off")
	}
	for _, r := range f.radios {
		for _, b := range r.bss {
			if b.section == "ub_w2_radio0" {
				t.Fatal("the open WLAN still runs")
			}
		}
	}
}

// An open WLAN shows only when the old channel is back, and radio1 never finds a channel.
func TestApplyStopsOpenWLANLate(t *testing.T) {
	f := newFake(t)
	f.config.find("radio1").set("disabled", "0")
	f.acsPolls = 1 << 30
	f.fault = func(s *section) string {
		switch {
		case s.name == "radio0" && s.get("channel") == "11":
			return faultNoBSS
		case s.name == "radio1":
			return faultACS
		case s.name == "ub_w2_radio0" && f.config.find("radio0").get("channel") == "1":
			return faultOpen
		}
		return ""
	}
	tg := openTarget(t, f, nil)
	tg.waitLimit, tg.total = 500*time.Millisecond, 3*time.Second
	desired := config(keep(), wlan(1, "w2", "new", wpa2, hardKey), wlan(2, "w5", "five", wpa2, hardKey))
	desired.Radios = []*modelv1.RadioConfig{radio(1, channel(11))}
	_, errs := apply(t, tg, desired)
	if !slices.ContainsFunc(errs, func(e string) bool { return strings.Contains(e, "without a key") }) {
		t.Errorf("%q", errs)
	}
	if f.section("ub_w2_radio0").get("disabled") != "1" {
		t.Fatal("the open WLAN stays on")
	}
}

// The open WLAN stops at once: it does not wait until radio1 has a channel. After that, radio1 still gets its time.
func TestApplyStopsOpenWLANFirst(t *testing.T) {
	f := newFake(t)
	f.config.find("radio1").set("disabled", "0")
	f.acsPolls = 100
	f.fault = func(s *section) string {
		switch s.name {
		case "radio1":
			return faultACS
		case "ub_w2_radio0":
			return faultOpen
		}
		return ""
	}
	tg := openTarget(t, f, nil)
	stopped := -1
	f.onCall = func(line string) {
		if strings.HasSuffix(line, " batch") {
			f.mu.Lock()
			stopped = f.acs
			f.mu.Unlock()
		}
	}
	_, errs := apply(t, tg, config(keep(), wlan(1, "w2", "new", wpa2, hardKey), wlan(2, "w5", "five", wpa2, hardKey)))
	if len(errs) != 2 || !strings.Contains(errs[0], "without a key") || errs[1] != "" {
		t.Errorf("%q", errs)
	}
	if stopped < 50 || f.section("ub_w2_radio0").get("disabled") != "1" || f.section("ub_w5_radio1").get("disabled") != "0" {
		t.Errorf("stopped with %d polls left, %v", stopped, f.section("ub_w2_radio0").opts)
	}
}

// Nothing else stops an open WLAN: its config is correct. So one error must not leave it on the air.
func TestApplyStopsOpenWLANAfterError(t *testing.T) {
	for _, what := range []string{" batch", " commit wireless", " reload", "another program"} {
		t.Run(what, func(t *testing.T) {
			f := newFake(t)
			f.fault = func(s *section) string {
				if s.name == "ub_w2_radio0" {
					return faultOpen
				}
				return ""
			}
			tg := openTarget(t, f, nil)
			reloads, commits, done := 0, 0, false
			f.onCall = func(line string) {
				f.mu.Lock()
				defer f.mu.Unlock()
				f.fail = ""
				switch {
				case done:
				case what == "another program" && commits == 2: // it writes right after the commit of the stop
					f.config.find("default_radio0").set("ssid", "changed")
					done = true
				case reloads == 1 && strings.HasSuffix(line, what):
					f.fail, done = what, true
				}
				if strings.HasSuffix(line, " reload") {
					reloads++
				}
				if strings.HasSuffix(line, " commit wireless") {
					commits++
				}
			}
			_, errs := apply(t, tg, config(keep(), wlan(1, "w2", "new", wpa2, hardKey)))
			if !done || !strings.Contains(errs[0], "without a key") {
				t.Errorf("done %v, %q", done, errs)
			}
			for _, b := range f.radios["radio0"].bss {
				if b.section == "ub_w2_radio0" {
					t.Error("the open WLAN still runs")
				}
			}
		})
	}
}

// uci fails for longer than one stop takes, and works again while the driver waits for radio1.
func TestApplyStopsOpenWLANAfterOtherRadio(t *testing.T) {
	f := newFake(t)
	f.config.find("radio1").set("disabled", "0")
	f.acsPolls = 100
	f.fault = func(s *section) string {
		switch s.name {
		case "radio1":
			return faultACS
		case "ub_w2_radio0":
			return faultOpen
		}
		return ""
	}
	tg := openTarget(t, f, nil)
	tg.stopLimit = 20 * time.Millisecond
	var first time.Time
	f.onCall = func(line string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if strings.HasSuffix(line, " reload") && first.IsZero() {
			first = time.Now()
		}
		if f.fail = ""; !first.IsZero() && f.acs > 20 {
			f.fail = " batch"
		}
	}
	_, errs := apply(t, tg, config(keep(), wlan(1, "w2", "new", wpa2, hardKey), wlan(2, "w5", "five", wpa2, hardKey)))
	if len(errs) != 2 || !strings.Contains(errs[0], "so it was stopped") || errs[1] != "" {
		t.Errorf("%q", errs)
	}
	if f.section("ub_w2_radio0").get("disabled") != "1" {
		t.Error("the open WLAN stays on")
	}
}

// uci fails until the driver has no more time to wait for radio1. The open WLAN must still stop, and no other error may
// hide that it ran open.
func TestApplyStopsOpenWLANAtTheEnd(t *testing.T) {
	for _, tc := range []struct {
		name  string
		total time.Duration
		text  string
	}{
		{"time to check", 5 * time.Second, "so it was stopped"},
		{"no time to check", time.Second, "nothing shows yet that it stopped"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t)
			f.config.find("radio1").set("disabled", "0")
			f.acsPolls = 1 << 30
			f.fault = func(s *section) string {
				switch s.name {
				case "radio1":
					return faultACS
				case "ub_w2_radio0":
					return faultOpen
				}
				return ""
			}
			tg := openTarget(t, f, nil)
			tg.stopLimit, tg.waitLimit, tg.total = 500*time.Millisecond, time.Second, tc.total
			var first time.Time
			f.onCall = func(line string) {
				f.mu.Lock()
				defer f.mu.Unlock()
				if strings.HasSuffix(line, " reload") && first.IsZero() {
					first = time.Now()
				}
				if f.fail = ""; !first.IsZero() && time.Since(first) < 700*time.Millisecond {
					f.fail = " batch"
				}
			}
			_, errs := apply(t, tg, config(keep(), wlan(1, "w2", "new", wpa2, hardKey), wlan(2, "w5", "five", wpa2, hardKey)))
			if len(errs) != 2 || !strings.Contains(errs[0], tc.text) || errs[1] == "" {
				t.Errorf("%q", errs)
			}
			if f.section("ub_w2_radio0").get("disabled") != "1" {
				t.Error("the open WLAN stays on")
			}
		})
	}
}

// No other radio takes time, and uci fails for much longer than one stop takes.
func TestApplyStopsOpenWLANAfterLongError(t *testing.T) {
	f := newFake(t)
	f.fault = func(s *section) string {
		if s.name == "ub_w2_radio0" {
			return faultOpen
		}
		return ""
	}
	tg := openTarget(t, f, nil)
	tg.stopLimit, tg.waitLimit, tg.total = 100*time.Millisecond, 500*time.Millisecond, 4*time.Second
	var first time.Time
	f.onCall = func(line string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if strings.HasSuffix(line, " reload") && first.IsZero() {
			first = time.Now()
		}
		if f.fail = ""; !first.IsZero() && time.Since(first) < 600*time.Millisecond {
			f.fail = " batch"
		}
	}
	_, errs := apply(t, tg, config(keep(), wlan(1, "w2", "new", wpa2, hardKey)))
	if len(errs) != 1 || !strings.Contains(errs[0], "so it was stopped") {
		t.Errorf("%q", errs)
	}
	if f.section("ub_w2_radio0").get("disabled") != "1" {
		t.Error("the open WLAN stays on")
	}
}

// The reload works, but its answer is an error each time. The WLAN is off, and the new channel of the radio stays.
func TestApplyOpenWLANStopsWithError(t *testing.T) {
	f := newFake(t)
	f.fault = func(s *section) string {
		if s.name == "ub_w2_radio0" {
			return faultOpen
		}
		return ""
	}
	tg := openTarget(t, f, nil)
	tg.stopLimit = 20 * time.Millisecond
	reloads := 0
	f.onCall = func(line string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if strings.HasSuffix(line, " reload") {
			if reloads++; reloads > 1 {
				f.reload()
				f.fail = " reload"
			}
		}
	}
	desired := config(keep(), wlan(1, "w2", "new", wpa2, hardKey))
	desired.Radios = []*modelv1.RadioConfig{radio(1, channel(6))}
	plan, errs := apply(t, tg, desired)
	for i, c := range plan.GetChanges() {
		if c.GetWlan() == "w2" && !strings.Contains(errs[i], "so it was stopped") || c.GetWlan() == "" && errs[i] != "" {
			t.Errorf("%s: %q", c.GetField(), errs[i])
		}
	}
	if f.section("radio0").get("channel") != "6" {
		t.Error("the channel is rolled back")
	}
}

// The stop of w2 works with an error, and then w5 runs open too. Both must have an error.
func TestApplyTwoOpenWLANs(t *testing.T) {
	for name, showFails := range map[string]bool{"": false, "one read of the config fails": true} {
		t.Run(name, func(t *testing.T) { testTwoOpenWLANs(t, showFails) })
	}
}

func testTwoOpenWLANs(t *testing.T, showFails bool) {
	f := newFake(t)
	f.config.find("radio1").set("disabled", "0")
	f.acsPolls = 1 << 30
	f.fault = func(s *section) string {
		stopped := uciBool(f.config.find("ub_w2_radio0").get("disabled"))
		switch {
		case s.name == "radio1" && !stopped:
			return faultACS
		case s.name == "ub_w2_radio0", s.name == "ub_w5_radio1" && stopped:
			return faultOpen
		}
		return ""
	}
	tg := openTarget(t, f, nil)
	tg.stopLimit = 100 * time.Millisecond
	reloads := 0
	var second time.Time
	looked := false
	f.onCall = func(line string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.fail = ""
		if looked = looked || reloads > 1 && strings.HasSuffix(line, " status"); looked && showFails && strings.Contains(line, " show ") {
			f.fail, showFails = " show ", false // the first one after the look
		}
		if !strings.HasSuffix(line, " reload") {
			return
		}
		if reloads++; reloads == 2 {
			second = time.Now()
			f.reload()
		}
		if reloads > 1 && time.Since(second) < 150*time.Millisecond {
			f.fail = " reload"
		}
	}
	_, errs := apply(t, tg, config(keep(), wlan(1, "w2", "new", wpa2, hardKey), wlan(2, "w5", "five", wpa2, hardKey)))
	if len(errs) != 2 || !strings.Contains(errs[0], "so it was stopped") || !strings.Contains(errs[1], "so it was stopped") {
		t.Errorf("%q", errs)
	}
}

// uci hangs and fails until the time is over, also in the rollback of radio1. The error must still say that the WLAN is open.
func TestApplyOpenWLANNotHiddenByRollback(t *testing.T) {
	f := newFake(t)
	f.config.find("radio1").set("disabled", "0")
	f.fault = func(s *section) string {
		switch {
		case s.name == "radio1" && s.get("channel") == "40":
			return faultRetry
		case s.name == "ub_w2_radio0":
			return faultOpen
		}
		return ""
	}
	tg := openTarget(t, f, nil)
	tg.stopLimit, tg.waitLimit, tg.total = 20*time.Millisecond, 500*time.Millisecond, time.Second
	reloads := 0
	f.onCall = func(line string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if strings.HasSuffix(line, " reload") {
			reloads++
		}
		if reloads > 0 && strings.HasSuffix(line, " batch") {
			time.Sleep(400 * time.Millisecond)
			f.fail = " batch"
		}
	}
	desired := config(keep(), wlan(1, "w2", "new", wpa2, hardKey))
	desired.Radios = []*modelv1.RadioConfig{radio(2, channel(40))}
	plan, errs := apply(t, tg, desired)
	for i, c := range plan.GetChanges() {
		if c.GetWlan() == "w2" && !strings.Contains(errs[i], problemOpen) {
			t.Errorf("%q", errs)
		}
	}
}

// The stop is written, but netifd does not finish the setup of the radio.
func TestApplyOpenWLANStopNotSeen(t *testing.T) {
	f := newFake(t)
	f.fault = func(s *section) string {
		if s.name == "ub_w2_radio0" {
			return faultOpen
		}
		return ""
	}
	tg := openTarget(t, f, nil)
	tg.waitLimit = 500 * time.Millisecond
	reloads := 0
	f.onCall = func(line string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if strings.HasSuffix(line, " reload") {
			if reloads++; reloads == 2 {
				f.pending = 1 << 30
			}
		}
	}
	_, errs := apply(t, tg, config(keep(), wlan(1, "w2", "new", wpa2, hardKey)))
	if len(errs) != 1 || !strings.Contains(errs[0], "nothing shows yet that it stopped") {
		t.Errorf("%q", errs)
	}
}

// The new WLAN stops the other one, so it is removed, but netifd does not finish the setup after that.
func TestApplyRemovedNotSeen(t *testing.T) {
	for name, pending := range map[string]bool{"seen": false, "not seen": true} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t)
			f.fault = func(s *section) string {
				if s.name == "radio0" && f.config.find("ub_w2_radio0") != nil {
					return faultRetry
				}
				return ""
			}
			tg := openTarget(t, f, nil)
			tg.waitLimit = 500 * time.Millisecond
			reloads := 0
			f.onCall = func(line string) {
				f.mu.Lock()
				defer f.mu.Unlock()
				if strings.HasSuffix(line, " reload") {
					if reloads++; reloads == 2 && pending {
						f.pending = 1 << 30
					}
				}
			}
			_, errs := apply(t, tg, config(keep(), wlan(1, "w2", "new", wpa2, hardKey)))
			if len(errs) != 1 || strings.Contains(errs[0], "nothing shows yet") != pending || strings.Contains(errs[0], "so it was removed") == pending {
				t.Errorf("%q", errs)
			}
		})
	}
}

// netifd answers the reload, but the WLAN stays on the air.
func TestApplyOpenWLANDoesNotStop(t *testing.T) {
	f := newFake(t)
	f.fault = func(s *section) string {
		if s.name == "ub_w2_radio0" {
			return faultOpen
		}
		return ""
	}
	tg := openTarget(t, f, nil)
	tg.waitLimit = 500 * time.Millisecond
	f.onCall = func(string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.stuck = f.stuck || f.config.find("ub_w2_radio0") != nil && len(f.radios["radio0"].bss) == 3
	}
	_, errs := apply(t, tg, config(keep(), wlan(1, "w2", "new", wpa2, hardKey)))
	if len(errs) != 1 || !strings.Contains(errs[0], "did not stop") {
		t.Errorf("%q", errs)
	}
}

// The time of the apply is over, and the stop must still work.
func TestStopHasItsOwnTime(t *testing.T) {
	f := newFake(t)
	tg := openTarget(t, f, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if tg.stop(ctx, []string{"ub_w1_radio0"}, outcome{stopped: map[string]bool{}}) == nil || f.section("ub_w1_radio0").get("disabled") != "1" {
		t.Fatal("not stopped")
	}
}

// The stop does not work, but radio1 must still get its time to find a channel.
func TestApplyStopFailsOtherRadioStays(t *testing.T) {
	f := newFake(t)
	f.config.find("radio1").set("disabled", "0")
	f.acsPolls = 100
	f.fault = func(s *section) string {
		switch s.name {
		case "radio1":
			return faultACS
		case "ub_w2_radio0":
			return faultOpen
		}
		return ""
	}
	tg := openTarget(t, f, nil)
	tg.stopLimit = 20 * time.Millisecond
	reloads := 0
	f.onCall = func(line string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if strings.HasSuffix(line, " reload") {
			reloads++
		}
		if reloads > 0 && strings.HasSuffix(line, " batch") {
			f.fail = " batch"
		}
	}
	desired := config(keep(), wlan(1, "w2", "new", wpa2, hardKey), wlan(2, "w5", "five", wpa2, hardKey))
	desired.Radios = []*modelv1.RadioConfig{radio(2, channel(40))}
	plan, errs := apply(t, tg, desired)
	for i, c := range plan.GetChanges() {
		if open := c.GetWlan() == "w2"; open != (errs[i] != "") {
			t.Errorf("%s: %q", c.GetField(), errs[i])
		}
	}
	if f.section("radio1").get("channel") != "40" {
		t.Error("radio1 is rolled back")
	}
}

// A process that ends must not stop in the middle of an apply.
func TestCloseWaitsForApply(t *testing.T) {
	f := newFake(t)
	tg := openTarget(t, f, nil)
	unlock, err := tg.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() { closed <- tg.Close() }()
	select {
	case err := <-closed:
		t.Fatalf("Close did not wait: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	unlock()
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	tg.total, tg.stopLimit = 0, time.Millisecond
	if _, err := tg.lock(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := tg.Close(); err == nil {
		t.Fatal("Close must not wait for ever")
	}
}

// A radio that leaves the option radios keeps its WLANs, and nobody changes them any more.
func TestOpenWarnsAboutLeftWLAN(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	f := newFake(t)
	openTarget(t, f, nil)
	if strings.Contains(logs.String(), "does not manage") {
		t.Fatalf("%s", logs.String())
	}
	openTarget(t, f, map[string]string{"radios": "radio1", "mgmt_wlan": "none"})
	if !strings.Contains(logs.String(), "section=ub_w1_radio0") {
		t.Fatalf("%s", logs.String())
	}
}

// The work goes on when the caller goes away after the first write.
func TestApplyFinishesWithoutCaller(t *testing.T) {
	f := newFake(t)
	tg := openTarget(t, f, nil)
	plan, err := tg.PlanWireless(t.Context(), 1, config(keep(), wlan(1, "w2", "new", wpa2, hardKey)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.onCall = func(line string) {
		if strings.HasSuffix(line, " batch") {
			cancel()
		}
	}
	res, err := tg.ApplyWireless(ctx, 1, plan)
	if err != nil || !res.GetResults()[0].GetOk() {
		t.Fatalf("%v %v", res, err)
	}
}

func TestApplyBadPlan(t *testing.T) {
	f := newFake(t)
	tg := openTarget(t, f, nil)
	plan := &modelv1.WirelessPlan{Changes: []*modelv1.Change{{Kind: modelv1.ChangeKind_CHANGE_KIND_WLAN_DELETE}}, Opaque: []byte("x")}
	if _, err := tg.ApplyWireless(t.Context(), 1, plan); err == nil || f.writes() != 0 {
		t.Fatalf("%v", err)
	}
}

func TestMgmtTags(t *testing.T) {
	changed := keep()
	changed.Ssid = "renamed"
	desired := config(changed, wlan(1, "w2", "new", open_, ""))
	desired.Country = "DE"
	desired.Radios = []*modelv1.RadioConfig{
		radio(1, func(r *modelv1.RadioConfig) { r.Channel, r.TxPowerDbm = proto.Int32(6), proto.Int32(5) }),
		radio(2, channel(40)),
	}
	const country, ch1, tx1, ch2, ssid, create = "country", "1 channel", "1 tx_power_dbm", "2 channel", "1 ssid", "1 w2"
	for name, tc := range map[string]struct {
		mgmt string
		edit func(f *fake)
		want []string
	}{
		"not known":         {"", nil, []string{country, ch1, tx1, ch2, ssid}},
		"none":              {"none", nil, nil},
		"the managed WLAN":  {"ub-test", nil, []string{country, ch1, tx1, ssid}},
		"a foreign WLAN":    {"home-net", nil, []string{country, ch1, tx1, ssid}},
		"an unknown SSID":   {"other", nil, []string{country, ch1, tx1, ch2, ssid}}, // the path is not known
		"one unknown SSID":  {"other,home-net", nil, []string{country, ch1, tx1, ch2, ssid}},
		"the SSID of a new": {"home-net,new", nil, []string{country, ch1, tx1, ch2, ssid, create}},
		"uplink, none":      {"none", uplink("radio1", "sta"), []string{country, ch2}},
		"uplink, mesh":      {"none", uplink("radio0", "mesh"), []string{country, ch1, tx1, ssid, create}},
		"uplink, not known": {"", uplink("radio1", "sta"), []string{country, ch1, tx1, ch2, ssid}},
		"a disabled uplink": {"none", disabledUplink, nil},
		"an uplink that runs with disabled='yes'": {"none", func(f *fake) {
			disabledUplink(f)
			for _, s := range f.config {
				if s.get("mode") == "sta" {
					s.set("disabled", "yes")
				}
			}
		}, []string{country, ch2}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t)
			if tc.edit != nil {
				tc.edit(f)
				f.reload()
				f.left = 0
			}
			tg := openTarget(t, f, map[string]string{"mgmt_wlan": tc.mgmt})
			plan, err := tg.PlanWireless(t.Context(), 1, desired)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, c := range plan.GetChanges() {
				field := c.GetField()
				if c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_WLAN_CREATE {
					field = c.GetWlan()
				}
				if c.GetRadio() != 0 {
					field = string(rune('0'+c.GetRadio())) + " " + field
				}
				if slices.Contains(c.GetTags(), diff.TagMgmtPath) {
					got = append(got, field)
				}
			}
			slices.Sort(got)
			slices.Sort(tc.want)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("tagged %q, want %q", got, tc.want)
			}
		})
	}
}

// After a rename of the management WLAN the option names an SSID that is gone. The path is not known then.
func TestMgmtTagsAfterRename(t *testing.T) {
	t.Run("one WLAN", func(t *testing.T) { mgmtTagsAfterRename(t, newFake(t), "radio0,radio1") })
	// The SSID is also on a radio that is off, so it is not the path.
	for name, radios := range map[string]string{"radio that is off": "radio0,radio1", "radio that is not managed": "radio0"} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t)
			f.config = append(f.config, &section{name: "mine", typ: "wifi-iface", opts: map[string][]string{
				"device": {"radio1"}, "mode": {"ap"}, "network": {"lan"}, "ssid": {"ub-test"}, "encryption": {"psk2+ccmp"}, "key": {oldKey},
			}})
			mgmtTagsAfterRename(t, f, radios)
		})
	}
}

func mgmtTagsAfterRename(t *testing.T, f *fake, radios string) {
	t.Helper()
	tg := openTarget(t, f, map[string]string{"mgmt_wlan": "ub-test", "radios": radios})
	renamed := func() *modelv1.WlanConfig { return wlan(1, "w1", "ub-test-2", wpa2, oldKey) }
	_, errs := apply(t, tg, config(renamed()))
	allOK(t, errs)
	key, off := config(renamed()), config(renamed())
	key.Wlans[0].Passphrase = hardKey
	off.Radios = []*modelv1.RadioConfig{radio(1, func(r *modelv1.RadioConfig) { r.Enabled = proto.Bool(false) })}
	for name, desired := range map[string]*modelv1.WirelessConfig{"passphrase": key, "radio off": off, "delete": config()} {
		plan, err := tg.PlanWireless(t.Context(), 1, desired)
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.GetChanges()) != 1 || !slices.Contains(plan.GetChanges()[0].GetTags(), diff.TagMgmtPath) {
			t.Errorf("%s: %v", name, plan.GetChanges())
		}
	}
}

func uplink(device, mode string) func(f *fake) {
	return func(f *fake) {
		f.config = append(f.config, &section{name: "up", typ: "wifi-iface", opts: map[string][]string{
			"device": {device}, "mode": {mode}, "network": {"lan"}, "ssid": {"up"}, "encryption": {"none"},
		}})
	}
}

func disabledUplink(f *fake) {
	uplink("radio1", "sta")(f)
	f.config.find("up").set("disabled", "1")
}
