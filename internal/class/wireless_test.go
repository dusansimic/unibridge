// SPDX-License-Identifier: BSD-2-Clause

package class

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/redact"
)

const (
	open  = modelv1.WlanSecurity_WLAN_SECURITY_OPEN
	wpa2  = modelv1.WlanSecurity_WLAN_SECURITY_WPA2_PSK
	mixed = modelv1.WlanSecurity_WLAN_SECURITY_WPA2_WPA3_PSK
	wpa3  = modelv1.WlanSecurity_WLAN_SECURITY_WPA3_SAE

	fakeKey    = "Fake-Key-0001"
	fakeSecret = "fake-radius-secret"
)

func apInfo() *modelv1.WirelessInfo {
	return &modelv1.WirelessInfo{
		Radios: []*modelv1.RadioInfo{
			{Index: 1, Name: "radio0", Band: modelv1.WifiBand_WIFI_BAND_2G4, WidthsMhz: []int32{20, 40}, MinTxPowerDbm: 3, MaxTxPowerDbm: 21, Nss: 2},
			{Index: 2, Name: "radio1", Band: modelv1.WifiBand_WIFI_BAND_5G, WidthsMhz: []int32{20, 40, 80}, MinTxPowerDbm: 5, MaxTxPowerDbm: 23, Nss: 2},
		},
		Caps: &modelv1.WirelessCapabilities{
			MaxWlansPerRadio: 8, Wpa3: true, Vlan: true, Hidden: true, ClientIsolation: true, Channel: true, Width: true,
			TxPower: true, RadioEnable: true, Country: true, ClientCounters: true,
		},
	}
}

func apUC() UnitContext {
	return UnitContext{
		Model: "UAL6", Wireless: apInfo(), Country: "US",
		Radios: []Radio{{Name: "ra0", Code: "ng", Index: 1}, {Name: "rai0", Code: "na", Index: 2}},
	}
}

// wpa2Cfg is a push with one WPA2 WLAN on the 2.4 GHz radio, untagged.
const wpa2Cfg = `wireless.status=enabled
aaa.status=enabled
radio.status=enabled
radio.countrycode=840
radio.1.phyname=ra0
radio.1.countrycode=840
radio.1.status=enabled
radio.1.channel=auto
radio.1.ieee_mode=11nght20
radio.1.txpower_mode=auto
radio.1.txpower=auto
vlan.status=enabled
vlan.1.devname=eth0
vlan.1.id=20
bridge.status=enabled
bridge.1.devname=br0
bridge.1.port.1.devname=eth0
bridge.1.port.2.devname=ra0
wireless.1.status=enabled
wireless.1.devname=ra0
wireless.1.parent=ra0
wireless.1.ssid=home
wireless.1.id=0123456789abcdef01234567
wireless.1.authmode=1
wireless.1.security=none
wireless.1.is_guest=false
wireless.1.hide_ssid=false
wireless.1.l2_isolation=disabled
wireless.1.wmm=enabled
aaa.1.status=enabled
aaa.1.devname=ra0
aaa.1.ssid=home
aaa.1.id=0123456789abcdef01234567
aaa.1.br.devname=br0
aaa.1.wpa=2
aaa.1.wpa.key.1.mgmt=WPA-PSK
aaa.1.wpa.psk=Fake-Key-0001
aaa.1.wpa.1.pairwise=CCMP
aaa.1.pmf.mode=0
aaa.1.hide_ssid=false
`

// edit sets and adds lines of a cfg. A value "-" removes the line, and "-" after a key that ends in "*" removes all
// lines with that prefix.
func edit(cfg string, lines ...string) string {
	out := strings.Split(strings.TrimSuffix(cfg, "\n"), "\n")
	for _, l := range lines {
		k, v, _ := strings.Cut(l, "=")
		prefix, all := strings.CutSuffix(k, "*")
		match := func(have string) bool {
			key, _, _ := strings.Cut(have, "=")
			return key == k || all && strings.HasPrefix(key, prefix)
		}
		if v == "-" {
			out = slices.DeleteFunc(out, match)
		} else if i := slices.IndexFunc(out, match); i >= 0 {
			out[i] = l
		} else {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n") + "\n"
}

func parseAP(t *testing.T, uc UnitContext, cfg string) *Parsed {
	t.Helper()
	p, err := ParseWirelessCfg(cfg, uc)
	if err != nil {
		t.Fatal(err)
	}
	keptMessages(t, p)
	return p
}

// keptMessages fails when a recording does not keep the reason of a commit error: internal/redact has a list of them.
func keptMessages(t *testing.T, p *Parsed) {
	t.Helper()
	for _, e := range p.Rejected {
		m := map[string]any{"key": e.Key, "message": e.Message}
		out, err := json.Marshal(redact.NewFixture([]byte("salt")).Map(map[string]any{"commit_errors": []any{m}}))
		if err != nil {
			t.Fatal(err)
		}
		reason := e.Message
		if i := strings.LastIndex(reason, `": `); i >= 0 {
			reason = reason[i+3:]
		}
		if !strings.Contains(string(out), reason) {
			t.Errorf("a recording does not keep the message %q: %s", e.Message, out)
		}
	}
}

func messages(p *Parsed) string {
	var out []string
	for _, e := range p.Rejected {
		out = append(out, e.Key+": "+e.Message)
	}
	return strings.Join(out, "\n")
}

// noSecrets fails when a commit error or an unhandled key has a secret of the tests.
func noSecrets(t *testing.T, p *Parsed) {
	t.Helper()
	b, err := json.Marshal([]any{p.Rejected, p.Unhandled})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{fakeKey, fakeSecret, "Fake-Key"} {
		if strings.Contains(string(b), s) {
			t.Fatalf("a secret in %s", b)
		}
	}
}

func TestWirelessSecurity(t *testing.T) {
	sae := []string{
		"aaa.1.wpa3.support=enabled", "aaa.1.pmf.mode=2", "aaa.1.wpa.key.1.mgmt=SAE",
		"aaa.1.sae.psk.1.psk=" + fakeKey, "aaa.1.sae.psk.1.mac=ff:ff:ff:ff:ff:ff",
	}
	for name, tc := range map[string]struct {
		lines    []string
		security modelv1.WlanSecurity
		vlan     int32
		key      string
	}{
		"wpa2":              {nil, wpa2, 0, fakeKey},
		"wpa mixed":         {[]string{"aaa.1.wpa=3"}, wpa2, 0, fakeKey},
		"open":              {[]string{"wireless.1.authmode=0", "aaa.1.wpa*=-"}, open, 0, ""},
		"wpa2 + wpa3":       {[]string{"aaa.1.wpa3.support=enabled", "aaa.1.wpa3.transition=enabled", "aaa.1.wpa.key.1.mgmt=SAE", "aaa.1.pmf.mode=1"}, mixed, 0, fakeKey},
		"wpa3":              {append(slices.Clone(sae), "aaa.1.wpa3.transition=disabled"), wpa3, 0, fakeKey},
		"wpa3 only sae key": {append(slices.Clone(sae), "aaa.1.wpa3.transition=disabled", "aaa.1.wpa.psk=-"), wpa3, 0, fakeKey},
		"value as it is":    {[]string{"aaa.1.wpa.psk= p$$ = #1 \"q\" \\ \r"}, wpa2, 0, " p$$ = #1 \"q\" \\ "},
		"vlan":              {[]string{"bridge.1.devname=br0.20", "aaa.1.br.devname=br0.20", "bridge.1.port.1.devname=eth0.20"}, wpa2, 20, fakeKey},
		// With a management VLAN, br0 is tagged and the untagged bridge has another name.
		"vlan behind br0":   {[]string{"bridge.1.port.1.devname=eth0.20"}, wpa2, 20, fakeKey},
		"untagged br-trunk": {[]string{"bridge.1.devname=br-trunk", "aaa.1.br.devname=br-trunk"}, wpa2, 0, fakeKey},
	} {
		t.Run(name, func(t *testing.T) {
			p := parseAP(t, apUC(), edit(wpa2Cfg, tc.lines...))
			w := p.Wireless.GetWlans()
			if len(w) != 1 || len(p.Rejected) != 0 || len(p.Unhandled) != 0 {
				t.Fatalf("WLANs %v, rejected %v, unhandled %v", w, messages(p), p.Unhandled)
			}
			if w[0].GetSecurity() != tc.security || w[0].GetVlan() != tc.vlan || w[0].GetPassphrase() != tc.key ||
				w[0].GetSsid() != "home" || w[0].GetRadio() != 1 || w[0].GetId() != "0123456789abcdef01234567" {
				t.Fatalf("got %v", w[0])
			}
		})
	}
}

func TestWirelessRefused(t *testing.T) {
	open0 := []string{"wireless.1.authmode=0", "aaa.1.wpa*=-"}
	sae := []string{"aaa.1.wpa3.support=enabled", "aaa.1.wpa3.transition=disabled", "aaa.1.pmf.mode=2", "aaa.1.wpa.key.1.mgmt=SAE"}
	with := func(base []string, more ...string) []string { return append(slices.Clone(base), more...) }
	const (
		broken   = "do not fit together"
		security = "security settings are not supported"
		unknown  = "security setting that unibridge does not know"
		vlan     = "VLAN cannot be read"
	)
	for name, tc := range map[string]struct {
		lines []string
		want  string
	}{
		"enterprise":         {[]string{"aaa.1.wpa.key.1.mgmt=WPA-EAP", "aaa.1.radius.auth.1.secret=" + fakeSecret}, "WPA-Enterprise"},
		"radius on open":     {with(open0, "aaa.1.radius.auth.1.secret="+fakeSecret), "WPA-Enterprise"},
		"guest":              {with(open0, "wireless.1.is_guest=true"), "guest portal"},
		"guest usage":        {[]string{"wireless.1.usage=guest"}, "guest portal"},
		"schedule":           {[]string{"wireless.1.schedule_enabled=enabled"}, "schedule"},
		"radius mac filter":  {[]string{"aaa.1.radius.macacl.status=enabled"}, "MAC address filter"},
		"mac allow list":     {[]string{"wireless.1.mac_acl.status=enabled", "wireless.1.mac_acl.policy=allow"}, "MAC address filter"},
		"mac list":           {[]string{"macacl.status=enabled", "macacl.1.devname=ra0", "macacl.1.status=enabled", "macacl.1.acl.policy=allow", "macacl.1.acl.1.mac=02:00:00:00:00:01"}, "MAC address filter"},
		"private psk":        {with(sae, "aaa.1.sae.psk.1.psk="+fakeKey, "aaa.1.sae.psk.2.psk=Fake-Key-0002"), "private pre-shared keys"},
		"psk for one client": {with(sae, "aaa.1.sae.psk.1.psk="+fakeKey, "aaa.1.sae.psk.1.mac=02:00:00:00:00:01"), "private pre-shared keys"},
		"fast roaming":       {[]string{"aaa.1.ft.status=enabled"}, "802.11r"},
		"wpa3 fast roaming":  {[]string{"aaa.1.wpa3.ft.status=enabled"}, "802.11r"},
		"hotspot 2.0":        {[]string{"aaa.1.hs20.status=enabled"}, "Hotspot 2.0"},
		"vwire":              {[]string{"wireless.1.vwire=enabled"}, "mesh"},
		"wds":                {[]string{"wireless.1.wds=enabled"}, "mesh"},
		"element adopt":      {[]string{"wireless.1.element_adopt=enabled"}, "mesh"},
		"dynamic vlan":       {[]string{"aaa.1.dynamic_vlan=1"}, "dynamic VLAN"},
		"tkip":               {[]string{"aaa.1.wpa.1.pairwise=TKIP CCMP"}, "CCMP"},
		"wpa 1":              {[]string{"aaa.1.wpa=1"}, security},
		"authmode":           {[]string{"wireless.1.authmode=2"}, security},
		"no authmode":        {[]string{"wireless.1.authmode=-"}, security},
		"open with keys":     {[]string{"wireless.1.authmode=0"}, security},
		"open with a psk":    {with(open0, "aaa.1.wpa.psk="+fakeKey), security},
		"open with pmf":      {with(open0, "aaa.1.pmf.mode=2"), security},
		"open with sae":      {with(open0, "aaa.1.sae.psk.1.psk="+fakeKey), security},
		"wpa2 without psk":   {[]string{"aaa.1.wpa.psk=-"}, security},
		"wpa2 with sae mgmt": {[]string{"aaa.1.wpa.key.1.mgmt=SAE"}, security},
		"wpa2 with pmf 2":    {[]string{"aaa.1.pmf.mode=2"}, security},
		"wpa3 without sae":   {[]string{"aaa.1.wpa3.support=enabled", "aaa.1.wpa3.transition=enabled"}, security},
		"wpa3 two keys":      {with(sae, "aaa.1.sae.psk.1.psk=Fake-Key-0002"), security},
		"wpa3 transition":    {[]string{"aaa.1.wpa3.support=enabled"}, security},
		"short key":          {[]string{"aaa.1.wpa.psk=Fake"}, "8 to 63"},
		"long ssid":          {[]string{"wireless.1.ssid=" + strings.Repeat("s", 33), "aaa.1.ssid=" + strings.Repeat("s", 33)}, "SSID"},
		"aaa off":            {[]string{"aaa.1.status=disabled"}, broken},
		"no aaa":             {[]string{"aaa.1.*=-"}, broken},
		"no wireless":        {[]string{"wireless.1.*=-"}, broken},
		"other ssid":         {[]string{"aaa.1.ssid=other"}, broken},
		"other id":           {[]string{"aaa.1.id=ffffffffffffffffffffffff"}, broken},
		"no devname":         {[]string{"aaa.1.devname=-"}, broken},
		"unknown radio":      {[]string{"wireless.1.parent=rax0"}, "no radio"},
		"no bridge":          {[]string{"bridge.1.*=-"}, vlan},
		"no uplink":          {[]string{"bridge.1.port.1.devname=-"}, vlan},
		"two uplinks":        {[]string{"bridge.1.port.3.devname=eth0.20"}, vlan},
		"another vlan id":    {[]string{"bridge.1.port.1.devname=eth0.20", "vlan.1.id=30"}, vlan},
		"no vlan id":         {[]string{"bridge.1.port.1.devname=eth0.20", "vlan.1.id=-"}, vlan},
		"vlans off":          {[]string{"bridge.1.port.1.devname=eth0.20", "vlan.status=disabled"}, vlan},
		"vlan on a WLAN":     {[]string{"vlan.1.devname=ra0"}, vlan},
		"other uplink":       {[]string{"bridge.1.port.1.devname=eth1"}, vlan},
		"not in the bridge":  {[]string{"bridge.1.port.2.devname=ra9"}, vlan},
		"in two bridges":     {[]string{"bridge.2.devname=br1", "bridge.2.port.1.devname=ra0"}, vlan},
		"unknown key":        {[]string{"aaa.1.owe_transition=enabled"}, unknown},
		"unknown wireless":   {[]string{"wireless.1.acl.type=1"}, unknown},
		"unknown vlan key":   {[]string{"wireless.1.vlan_tagged=20"}, unknown},
	} {
		t.Run(name, func(t *testing.T) {
			p := parseAP(t, apUC(), edit(wpa2Cfg, tc.lines...))
			if w := p.Wireless.GetWlans(); p.Wireless == nil || len(w) != 0 {
				t.Fatalf("got WLANs %v, rejected %s", w, messages(p))
			}
			if got := messages(p); !strings.Contains(got, tc.want) || !strings.Contains(got, ", the WLAN is not created") {
				t.Fatalf("rejected %q, want %q", got, tc.want)
			}
			noSecrets(t, p)
		})
	}
}

// Two lines with one key and two values: which one counts is not known.
func TestWirelessConflicts(t *testing.T) {
	for _, line := range []string{"aaa.1.wpa.psk=Fake-Key-0002", "wireless.1.authmode=0", "wireless.1.ssid=other"} {
		p := parseAP(t, apUC(), wpa2Cfg+line+"\n")
		if len(p.Wireless.GetWlans()) != 0 || !strings.Contains(messages(p), "do not fit together") {
			t.Fatalf("%s: %v %s", line, p.Wireless.GetWlans(), messages(p))
		}
		noSecrets(t, p)
	}
	// The same value twice is one value.
	if p := parseAP(t, apUC(), wpa2Cfg+"aaa.1.wpa.psk="+fakeKey+"\n"); len(p.Wireless.GetWlans()) != 1 {
		t.Fatalf("got %s", messages(p))
	}
	// One interface for two WLANs: none of them.
	p := parseAP(t, apUC(), wpa2Cfg+"wireless.2.status=enabled\nwireless.2.devname=ra0\naaa.2.status=enabled\n")
	if len(p.Wireless.GetWlans()) != 0 {
		t.Fatalf("got %v", p.Wireless.GetWlans())
	}
}

func TestWirelessOptions(t *testing.T) {
	p := parseAP(t, apUC(), edit(wpa2Cfg, "wireless.1.hide_ssid=true", "wireless.1.l2_isolation=enabled"))
	if w := p.Wireless.GetWlans(); len(w) != 1 || !w[0].GetHidden() || !w[0].GetClientIsolation() || len(p.Rejected) != 0 {
		t.Fatalf("got %v %s", w, messages(p))
	}
	// A feature that unibridge does not apply: the WLAN works and the admin learns it.
	p = parseAP(t, apUC(), edit(wpa2Cfg, "aaa.1.proxy_arp=enabled", "wireless.1.wmm=disabled"))
	if len(p.Wireless.GetWlans()) != 1 || strings.Count(messages(p), "the WLAN works without it") != 2 {
		t.Fatalf("got %v %s", p.Wireless.GetWlans(), messages(p))
	}
	// A disabled WLAN is not there, whatever else it has.
	p = parseAP(t, apUC(), edit(wpa2Cfg, "wireless.1.status=disabled", "aaa.1.status=disabled", "aaa.1.wpa.key.1.mgmt=WPA-EAP"))
	if p.Wireless == nil || len(p.Wireless.GetWlans()) != 0 || len(p.Rejected) != 0 {
		t.Fatalf("got %v %s", p.Wireless, messages(p))
	}

	// Without a capability, the WLAN that needs it is not created.
	for want, lines := range map[string][]string{
		"hide":            {"wireless.1.hide_ssid=true"},
		"isolate":         {"wireless.1.l2_isolation=enabled"},
		"put a WLAN into": {"bridge.1.port.1.devname=eth0.20"},
		"do WPA3":         {"aaa.1.wpa3.support=enabled", "aaa.1.wpa3.transition=enabled", "aaa.1.wpa.key.1.mgmt=SAE"},
	} {
		uc := apUC()
		c := uc.Wireless.Caps
		c.Hidden, c.ClientIsolation, c.Vlan, c.Wpa3 = false, false, false, false
		p := parseAP(t, uc, edit(wpa2Cfg, lines...))
		if len(p.Wireless.GetWlans()) != 0 || !strings.Contains(messages(p), want) {
			t.Fatalf("%s: %v %s", want, p.Wireless.GetWlans(), messages(p))
		}
	}
	for want, ids := range map[string][]int32{"no network for untagged": {20}, "": {0, 20}} {
		uc := apUC()
		uc.Wireless.Caps.VlanIds = ids
		p := parseAP(t, uc, wpa2Cfg)
		if (len(p.Wireless.GetWlans()) == 1) != (want == "") || !strings.Contains(messages(p), want) {
			t.Fatalf("%q: %v %s", want, p.Wireless.GetWlans(), messages(p))
		}
	}
}

func TestWirelessRadios(t *testing.T) {
	radio := func(p *Parsed) string {
		var out []string
		for _, r := range p.Wireless.GetRadios() {
			s := fmt.Sprint(r.GetRadio())
			if r.Enabled != nil {
				s += fmt.Sprint(" on=", r.GetEnabled())
			}
			if r.Channel != nil {
				s += fmt.Sprint(" ch=", r.GetChannel())
			}
			if r.WidthMhz != nil {
				s += fmt.Sprint(" w=", r.GetWidthMhz())
			}
			if r.TxPowerDbm != nil {
				s += fmt.Sprint(" tx=", r.GetTxPowerDbm())
			}
			out = append(out, s)
		}
		return strings.Join(out, "; ")
	}
	for name, tc := range map[string]struct {
		lines []string
		want  string
		error string
	}{
		"auto":          {nil, "1 on=true ch=0 w=20 tx=0", ""},
		"fixed":         {[]string{"radio.1.channel=11", "radio.1.ieee_mode=11nght40", "radio.1.txpower_mode=custom", "radio.1.txpower=12"}, "1 on=true ch=11 w=40 tx=12", ""},
		"high":          {[]string{"radio.1.txpower_mode=high"}, "1 on=true ch=0 w=20 tx=21", ""},
		"medium":        {[]string{"radio.1.txpower_mode=medium"}, "1 on=true ch=0 w=20 tx=12", ""},
		"low":           {[]string{"radio.1.txpower_mode=low"}, "1 on=true ch=0 w=20 tx=3", ""},
		"clamped":       {[]string{"radio.1.txpower_mode=custom", "radio.1.txpower=30"}, "1 on=true ch=0 w=20 tx=21", ""},
		"disabled":      {[]string{"radio.1.status=disabled", "radio.1.txpower_mode=disabled"}, "1 on=false ch=0 w=20", ""},
		"bad channel":   {[]string{"radio.1.channel=36"}, "1 on=true w=20 tx=0", "radio.1.channel: the device cannot use channel 36"},
		"not a number":  {[]string{"radio.1.channel=x"}, "1 on=true w=20 tx=0", "radio.1.channel: invalid value"},
		"wide":          {[]string{"radio.1.ieee_mode=11nght80"}, "1 on=true ch=0 w=40 tx=0", "it uses 40 MHz"},
		"bad mode":      {[]string{"radio.1.ieee_mode=fast"}, "1 on=true ch=0 tx=0", "radio.1.ieee_mode: invalid value"},
		"bad txpower":   {[]string{"radio.1.txpower_mode=custom", "radio.1.txpower=x"}, "1 on=true ch=0 w=20", "radio.1.txpower: invalid value"},
		"bad status":    {[]string{"radio.1.status=x"}, "1 ch=0 w=20 tx=0", "radio.1.status: invalid value"},
		"unknown radio": {[]string{"radio.1.phyname=rax0", "wireless.1.status=disabled"}, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			p := parseAP(t, apUC(), edit(wpa2Cfg, tc.lines...))
			if got := radio(p); got != tc.want {
				t.Errorf("radios %q, want %q", got, tc.want)
			}
			if got := messages(p); (got == "") != (tc.error == "") || !strings.Contains(got, tc.error) {
				t.Errorf("rejected %q, want %q", got, tc.error)
			}
		})
	}

	// A width that the fixed channel cannot have becomes the next smaller one that fits.
	uc := apUC()
	uc.Wireless.Radios[1].WidthsMhz = []int32{20, 40, 80, 160}
	for channel, want := range map[int]int32{100: 160, 132: 80, 165: 160} {
		p := parseAP(t, uc, edit(wpa2Cfg, "wireless.1.status=disabled", "radio.1.phyname=rai0",
			fmt.Sprint("radio.1.channel=", channel), "radio.1.ieee_mode=11naht160"))
		got := p.Wireless.GetRadios()
		if len(got) != 1 || got[0].GetChannel() != int32(channel) || got[0].GetWidthMhz() != want {
			t.Errorf("channel %d: %v, want %d MHz", channel, got, want)
		}
		if m := messages(p); strings.Contains(m, "cannot take a width of 160 MHz, it uses 80 MHz") != (want == 80) {
			t.Errorf("channel %d: rejected %q", channel, m)
		}
	}

	// Without capabilities, only a request is an error.
	uc = apUC()
	uc.Wireless.Caps = &modelv1.WirelessCapabilities{MaxWlansPerRadio: 8}
	uc.Country = ""
	p := parseAP(t, uc, edit(wpa2Cfg, "radio.countrycode=-", "radio.1.countrycode=-"))
	if got := radio(p); got != "1" && got != "" || len(p.Rejected) != 0 {
		t.Fatalf("got %q %s", got, messages(p))
	}
	p = parseAP(t, uc, edit(wpa2Cfg, "radio.countrycode=-", "radio.1.countrycode=-", "radio.1.status=disabled", "radio.1.txpower_mode=high"))
	if got := messages(p); !strings.Contains(got, "turn the radio off") || !strings.Contains(got, "set the TX power") {
		t.Fatalf("got %s", got)
	}
}

// A setting that unibridge does not know refuses the WLAN, unless the setting is off. It is always reported.
func TestWirelessUnknownSettings(t *testing.T) {
	for line, reason := range map[string]string{
		"wireless.1.bridge=br5":               "a setting that unibridge does not know",
		"wireless.1.tunnel.status=enabled":    "a setting that unibridge does not know",
		"wireless.1.portal=enabled":           "a setting that unibridge does not know",
		"wireless.1.isolation_mode=strict":    "a setting that unibridge does not know",
		"aaa.1.network=iot":                   "a setting that unibridge does not know",
		"aaa.1.password=Fake-Key-0001":        "a setting that unibridge does not know",
		"aaa.1.8021x=enabled":                 "a setting that unibridge does not know",
		"wireless.1.newauth.status=disabled":  "a security setting that unibridge does not know",
		"bridge.1.port.2.vlan=20":             "its VLAN cannot be read",
		"bridge.1.port.1.pvid=20":             "its VLAN cannot be read",
		"bridge.1.vlan_filtering=1":           "its VLAN cannot be read",
		"bridge.filter.status=enabled":        "its VLAN cannot be read",
		"vlan.1.map=20":                       "its VLAN cannot be read",
		"ebtables.add_vlan.status=enabled":    "its VLAN cannot be read",
		"macacl.policy=allow":                 "the MAC address filter",
		"macacl.1.acl.macs=02:00:00:00:00:01": "the MAC address filter",
		"macacl.1.acl.file=/tmp/x":            "the MAC address filter",
		"wireless.1.tunnel.status=disabled":   "",
		"wireless.1.portal=0":                 "",
		"wireless.1.schedule_mode=block":      "a setting that unibridge does not know",
		"bridge.1.vlan_filtering=0":           "",
	} {
		p := parseAP(t, apUC(), edit(wpa2Cfg, line))
		if got := messages(p); !strings.Contains(got, reason) || (reason == "") != (got == "") || (reason == "") != (len(p.Wireless.GetWlans()) == 1) {
			t.Errorf("%s: WLANs %d, rejected %q, want %q", line, len(p.Wireless.GetWlans()), got, reason)
		}
		if len(p.Unhandled) != 1 {
			t.Errorf("%s: unhandled %v", line, p.Unhandled)
		}
		noSecrets(t, p)
	}
	// Known keys that do not fit together.
	for lines, reason := range map[string]string{
		"macacl.1.acl.policy=allow":            "the MAC address filter",
		"macacl.1.acl.1.mac=02:00:00:00:00:01": "the MAC address filter",
		"bridge.1.port.3.devname=gre1":         "its VLAN cannot be read",
		"wireless.1.status=x":                  "its settings do not fit together",
		"wireless.1.status=-":                  "its settings do not fit together",
	} {
		p := parseAP(t, apUC(), edit(wpa2Cfg, lines))
		if len(p.Wireless.GetWlans()) != 0 || !strings.Contains(messages(p), reason) {
			t.Errorf("%s: %v %s", lines, p.Wireless.GetWlans(), messages(p))
		}
	}
	// The settings of a schedule that is off have no effect.
	p := parseAP(t, apUC(), edit(wpa2Cfg, "wireless.1.schedule_enabled=disabled", "wireless.1.schedule_mode=block"))
	if len(p.Wireless.GetWlans()) != 1 || messages(p) != "" || !slices.Equal(p.Unhandled, []string{"wireless.*.schedule_mode"}) {
		t.Errorf("schedule off: %v %s %v", p.Wireless.GetWlans(), messages(p), p.Unhandled)
	}
	// Two values: nobody knows if the schedule is on.
	for _, v := range []string{"enabled\nwireless.1.schedule_enabled=disabled", "disabled\nwireless.1.schedule_enabled=enabled"} {
		if p := parseAP(t, apUC(), edit(wpa2Cfg)+"\nwireless.1.schedule_enabled="+v+"\n"); len(p.Wireless.GetWlans()) != 0 {
			t.Errorf("schedule %q: %v", v, p.Wireless.GetWlans())
		}
	}
	// The WLANs of a radio that UniFi turned off must not stay on the air.
	uc := apUC()
	uc.Wireless.Caps.RadioEnable = false
	p = parseAP(t, uc, edit(wpa2Cfg, "radio.1.status=disabled"))
	if len(p.Wireless.GetWlans()) != 0 || !strings.Contains(messages(p), "its radio is off in UniFi") {
		t.Errorf("radio off: %v %s", p.Wireless.GetWlans(), messages(p))
	}
	// A known key with a value that never occurs.
	p = parseAP(t, apUC(), edit(wpa2Cfg, "wireless.1.security=wep"))
	if len(p.Wireless.GetWlans()) != 0 || !strings.Contains(messages(p), "its security settings are not supported") {
		t.Errorf("security=wep: %v %s", p.Wireless.GetWlans(), messages(p))
	}
	// Options that have no effect: the WLAN works, and the controller shows it.
	for line, reason := range map[string]string{
		"aaa.1.pmf.mode=1":                  "optional management frame protection",
		"wireless.1.multicast.inspect=true": "multicast filtering",
		"wireless.1.minrate_data=12000":     "a minimum data rate",
		"wireless.1.minrate_data=6000":      "a minimum data rate", // the lowest rate only on 5 GHz
		"wireless.1.minrate_data=1000":      "",
	} {
		p := parseAP(t, apUC(), edit(wpa2Cfg, line))
		if got := messages(p); len(p.Wireless.GetWlans()) != 1 || !strings.Contains(got, reason) || (reason == "") != (got == "") {
			t.Errorf("%s: WLANs %d, rejected %q, want %q", line, len(p.Wireless.GetWlans()), got, reason)
		}
	}
}

func TestWirelessCountry(t *testing.T) {
	de := []string{"radio.countrycode=276", "radio.1.countrycode=276"}
	for name, tc := range map[string]struct {
		lines   []string
		change  func(*UnitContext)
		country string
		error   string
	}{
		"same":            {nil, nil, "US", ""},
		"other":           {de, nil, "DE", ""},
		"unknown code":    {[]string{"radio.countrycode=999", "radio.1.countrycode=999"}, nil, "", "unknown country code"},
		"radios differ":   {[]string{"radio.1.countrycode=276"}, nil, "", "different countries"},
		"cannot":          {de, func(u *UnitContext) { u.Wireless.Caps.Country = false }, "", "cannot change the country"},
		"cannot, current": {nil, func(u *UnitContext) { u.Wireless.Caps.Country = false }, "", ""},
	} {
		uc := apUC()
		if tc.change != nil {
			tc.change(&uc)
		}
		p := parseAP(t, uc, edit(wpa2Cfg, tc.lines...))
		if got := p.Wireless.GetCountry(); got != tc.country || !strings.Contains(messages(p), tc.error) || (tc.error == "") != (messages(p) == "") {
			t.Errorf("%s: country %q, %q", name, got, messages(p))
		}
	}
}

func TestWirelessGlobal(t *testing.T) {
	// A push that says nothing about Wi-Fi changes nothing, and the controller shows it.
	p := parseAP(t, apUC(), edit(wpa2Cfg, "radio.*=-", "wireless.*=-", "aaa.*=-"))
	if p.Wireless != nil || !strings.Contains(messages(p), "no Wi-Fi settings") {
		t.Fatalf("no Wi-Fi settings: %v %s", p.Wireless, messages(p))
	}
	// Wi-Fi is off: an empty list, so that no old WLAN stays on the air. The radios and the country stay managed.
	for _, key := range []string{"wireless.status", "aaa.status", "radio.status"} {
		for value, wantError := range map[string]bool{"disabled": false, "-": true, "x": true} {
			p := parseAP(t, apUC(), edit(wpa2Cfg, key+"="+value))
			if p.Wireless == nil || len(p.Wireless.GetWlans()) != 0 || len(p.Wireless.GetRadios()) != 1 || p.Wireless.GetCountry() != "US" {
				t.Fatalf("%s=%s: %v", key, value, p.Wireless)
			}
			if got := strings.Contains(messages(p), key+": Wi-Fi is not on"); got != wantError || !wantError && len(p.Rejected) != 0 {
				t.Fatalf("%s=%s: rejected %s", key, value, messages(p))
			}
		}
	}
	// No WLAN entries: an empty list, which removes the WLANs.
	p = parseAP(t, apUC(), edit(wpa2Cfg, "wireless.1.*=-", "aaa.1.*=-"))
	if p.Wireless == nil || len(p.Wireless.GetWlans()) != 0 || len(p.Rejected) != 0 {
		t.Fatalf("got %v %s", p.Wireless, messages(p))
	}
	// Sections of an access point push that mean nothing are silent, features that are on are not.
	p = parseAP(t, apUC(), edit(wpa2Cfg, "users.1.name=admin", "qos.status=enabled", "ebtables.1.cmd=x", "mesh.status=enabled",
		"bandsteering.status=disabled", "stamgr.status=enabled", "stamgr.2.minrssi.status=false", "switch.status=disabled"))
	if len(p.Rejected) != 0 || len(p.Unhandled) != 0 {
		t.Fatalf("rejected %s unhandled %v", messages(p), p.Unhandled)
	}
	p = parseAP(t, apUC(), edit(wpa2Cfg, "bandsteering.status=enabled", "stamgr.2.minrssi.status=true",
		"stamgr.2.loadbalance.status=true", "radio.1.future=1", "wireless.1.future=disabled", "nonsense.1=2"))
	got := messages(p)
	for _, want := range []string{"band steering", "minimum RSSI", "load balancing"} {
		if !strings.Contains(got, want) {
			t.Errorf("rejected %s, want %s", got, want)
		}
	}
	if len(p.Wireless.GetWlans()) != 1 || !slices.Equal(p.Unhandled, []string{"nonsense.*", "radio.*.future", "wireless.*.future"}) {
		t.Errorf("WLANs %v, unhandled %v", p.Wireless.GetWlans(), p.Unhandled)
	}
}

// wlanSummary is what a WLAN is, without its name, its key and its id.
func wlanSummary(p *Parsed) []string {
	var out []string
	for _, w := range p.Wireless.GetWlans() {
		out = append(out, fmt.Sprintf("radio=%d %s vlan=%d hidden=%t isolated=%t", w.GetRadio(),
			strings.TrimPrefix(w.GetSecurity().String(), "WLAN_SECURITY_"), w.GetVlan(), w.GetHidden(), w.GetClientIsolation()))
	}
	return out
}

// The pushes of real controllers, with fake keys: WPA2, WPA3, mixed and open WLANs work, the others are refused. The
// open WLAN is in VLAN 20; in the 10.6.109 push, VLAN 20 is also the management VLAN (br0), untagged is br-trunk.
func TestWirelessRealPushes(t *testing.T) {
	for _, version := range []string{"10.6.109", "11.1.61"} {
		t.Run(version, func(t *testing.T) {
			raw := readFile(t, "wireless/network-"+version+".cfg")
			p := parseAP(t, apUC(), raw)
			byName := map[string]string{}
			for _, w := range p.Wireless.GetWlans() {
				byName[fmt.Sprintf("%s/%d", w.GetSsid(), w.GetRadio())] = fmt.Sprintf("%s %d %t %t",
					strings.TrimPrefix(w.GetSecurity().String(), "WLAN_SECURITY_"), w.GetVlan(), w.GetHidden(), w.GetClientIsolation())
			}
			want := map[string]string{}
			for name, v := range map[string]string{
				"p-wpa2": "WPA2_PSK 0 false false", "p-wpa3": "WPA3_SAE 0 false false", "p-mixed": "WPA2_WPA3_PSK 0 false false",
				"p open = x": "OPEN 20 true true",
			} {
				want[name+"/1"], want[name+"/2"] = v, v
			}
			delete(want, "p-mixed/1") // only on 5 GHz
			if fmt.Sprint(byName) != fmt.Sprint(want) {
				t.Errorf("WLANs:\n got %v\nwant %v", byName, want)
			}
			got := messages(p)
			for _, reason := range []string{`"p-eap": WPA-Enterprise`, `"p-guest": the guest portal`, `"p-macf": the MAC address filter`} {
				if strings.Count(got, reason) != 1 {
					t.Errorf("want one %s in %s", reason, got)
				}
			}
			if len(p.Unhandled) != 0 {
				t.Errorf("unhandled %v", p.Unhandled)
			}
			noSecrets(t, p)

			// A recording keeps enough to replay it, without names and keys.
			red := redact.NewFixture([]byte("salt")).Map(map[string]any{"system_cfg": raw})["system_cfg"].(string)
			for _, secret := range []string{fakeKey, fakeSecret, "fake = #2", "p-wpa2", "p open", "02:00:00:00:00:01"} {
				if strings.Contains(red, secret) {
					t.Errorf("%q is in the recording", secret)
				}
			}
			again := parseAP(t, apUC(), red)
			a, b := wlanSummary(p), wlanSummary(again)
			slices.Sort(a)
			slices.Sort(b)
			if !slices.Equal(a, b) || len(again.Rejected) != len(p.Rejected) {
				t.Errorf("replay:\n got %v %s\nwant %v", b, messages(again), a)
			}
			// The commit errors of the payload stay readable.
			payload := []any{}
			for _, e := range p.Rejected {
				payload = append(payload, map[string]any{"key": e.Key, "message": e.Message})
			}
			out := redact.NewFixture([]byte("salt")).Map(map[string]any{"commit_errors": payload})
			text, err := json.Marshal(out)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(text), "p-eap") || strings.Count(string(text), "name-") != len(p.Rejected) {
				t.Errorf("commit errors in the recording: %s", text)
			}
		})
	}
}

// No form of redaction leaves a key of a push.
func TestWirelessRedaction(t *testing.T) {
	secrets := []string{"Fake-WPA-key-1", "Fake SAE key = 2", "fake-radius-secret-3", "fedcba98765432100123456789abcdef", "Fake-mesh-key-4"}
	cfg := strings.Join([]string{
		"aaa.1.wpa.psk=" + secrets[0], "aaa.1.sae.psk.1.psk=" + secrets[1], "aaa.1.radius.auth.1.secret=" + secrets[2],
		"aaa.1.iapp_key=" + secrets[3], "mesh.psk=" + secrets[4],
	}, "\n")
	fields := map[string]any{
		"vap_table":  []any{map[string]any{"x_passphrase": secrets[0], "x_iapp_key": secrets[3], "sae_psk": secrets[1]}},
		"system_cfg": map[string]any{"mesh_psk": secrets[4], "radius_secret": secrets[2]},
	}
	b, err := json.Marshal(redact.Map(fields))
	if err != nil {
		t.Fatal(err)
	}
	for name, out := range map[string]string{
		"SystemCfg": redact.SystemCfg(cfg), "Text": redact.Text(cfg), "Map": string(b),
		"Fixture": redact.NewFixture(nil).Map(map[string]any{"system_cfg": cfg})["system_cfg"].(string),
	} {
		for _, s := range secrets {
			if strings.Contains(out, s) {
				t.Errorf("%s: %q stays in %s", name, s, out)
			}
		}
	}
}

// A random edit of a WPA2 push never gives an open WLAN.
func FuzzWirelessNeverOpen(f *testing.F) {
	lines := strings.Split(strings.TrimSuffix(wpa2Cfg, "\n"), "\n")
	for i, l := range lines {
		k, _, _ := strings.Cut(l, "=")
		for _, v := range []string{"", "0", "disabled", "enabled", "none", "open"} {
			f.Add(uint16(i), uint8(0), k+"="+v)
		}
		f.Add(uint16(i), uint8(1), "")
		f.Add(uint16(i), uint8(2), k+"=0")
		f.Add(uint16(i), uint8(3), "")
	}
	f.Fuzz(func(t *testing.T, at uint16, op uint8, line string) {
		out := slices.Clone(lines)
		i := int(at) % len(out)
		line, _, _ = strings.Cut(line, "\n") // one edit: one line
		switch op % 4 {
		case 0:
			out[i] = line
		case 1:
			out = slices.Delete(out, i, i+1)
		case 2:
			out = append(out, line)
		case 3:
			out[i] = out[i][:len(out[i])/2]
		}
		p, err := ParseWirelessCfg(strings.Join(out, "\n"), apUC())
		if err != nil {
			return
		}
		for _, w := range p.Wireless.GetWlans() {
			if w.GetSecurity() == open || w.GetPassphrase() == "" || w.GetSecurity() == modelv1.WlanSecurity_WLAN_SECURITY_UNSPECIFIED {
				t.Fatalf("WLAN %v from line %d, op %d, %q", w, i, op%4, line)
			}
		}
	})
}
