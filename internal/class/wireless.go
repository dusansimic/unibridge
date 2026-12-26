// SPDX-License-Identifier: BSD-2-Clause

package class

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
)

// The wireless rules fail closed: a WLAN whose settings unibridge does not fully understand is not created, and one that
// unibridge made before is removed. That is better than an open WLAN or a WLAN in a wrong VLAN.

var (
	reWlanKey    = regexp.MustCompile(`^(aaa|wireless)\.(\d+)\.(.+)$`)
	reRadioKey   = regexp.MustCompile(`^radio\.(\d+)\.(.+)$`)
	reBridgeDev  = regexp.MustCompile(`^bridge\.(\d+)\.devname$`)
	reBridgePort = regexp.MustCompile(`^bridge\.(\d+)\.port\.(\d+)\.devname$`)
	reMacACL     = regexp.MustCompile(`^macacl\.(\d+)\.(devname|status|acl\.(?:policy|status|\d+\.(?:mac|type|status)))$`)
	reStamgr     = regexp.MustCompile(`^stamgr\.\d+\.(minrssi|loadbalance)\.status$`)
	// reNetwork are the other known keys of the bridges and VLANs. They do not say where the traffic of a WLAN goes.
	reNetwork = regexp.MustCompile(`^bridge\.(status|\d+\.(fd|stp\.status))$`)
	// reVLAN are the VLAN interfaces: vlan.N with the wired port and the VLAN makes eth0.<vid>.
	reVLAN = regexp.MustCompile(`^vlan\.(\d+)\.(devname|id)$`)
	// reUplink is the wired port of a bridge. The number is the VLAN.
	reUplink = regexp.MustCompile(`^eth0(?:\.([1-9]\d{0,3}))?$`)
	// reWidth finds the width in an ieee_mode, for example 11nght40 or 11naht80.
	reWidth = regexp.MustCompile(`^11[a-z]*[a-z](20|40|80|160)(?:\+|-|plus|minus)?$`)
)

// apIgnored are the keys of an access point push, besides ignoredKeys, that mean nothing to unibridge. It reads some of
// them (bandsteering, stamgr, a part of ebtables) before.
var apIgnored = regexp.MustCompile(`^(mesh|connectivity|ebtables|qos|cron|iptables|ip6tables|redirector|ipset|dnsmasq|` +
	`bandsteering|stamgr)\.|^switch\.status$`)

// The known keys of a WLAN, and of a radio. N is collapsed to *.
var (
	knownAAA = words(`11k.status auth_cache br.devname bss_transition country_beacon devname driver dynamic_vlan
		eapol_version ft.status hide_ssid hs20.status iapp_key id is_guest p2p p2p_cross_connect pmf.cipher pmf.mode
		pmf.status proxy_arp radius.auth.*.ip radius.auth.*.port radius.auth.*.secret radius.macacl.status sae.psk.*.mac
		sae.psk.*.psk ssid status tdls_prohibit verbose wpa wpa.group_rekey wpa.key.*.mgmt wpa.*.pairwise wpa.psk
		wpa3.ft.status wpa3.support wpa3.transition`)
	knownWireless = words(`addmtikie advertise_ap_name authmode autowds beacon_rate devname dtim_period element_adopt
		hide_ssid id is_guest l2_isolation mac_acl.policy mac_acl.status mcast.enhance mcastrate mgmt_rate
		minrate_cck_rates.status minrate_data mode multicast.inspect no2ghz_oui parent pureg puren schedule_enabled security
		ssid status uapsd usage vport vwire wds wmm`)
	knownRadio = words(`ack.auto acktimeout ampdu.status antenna antenna.gain bcmc_l2_filter.status bgscan.status channel
		clksel countrycode cwm.enable cwm.mode devname forbiasauto freq hard_noisefloor.status ieee_mode mode phyname
		rate.auto rate.mcs rfscan status txpower txpower_mode virtual.*.devname virtual.*.mode virtual.*.status`)
)

// An unknown key refuses the WLAN when its value is not neutral, because it asks for something. sensitive are the parts of
// an unknown key that refuse it with any value: they can change who can join the WLAN, or where its traffic goes.
var sensitive = []string{
	"psk", "wpa", "sae", "radius", "auth", "key", "eap", "owe", "wep", "guest", "acl", "vlan", "crypt", "cipher", "pmf",
}

// neutral reports whether the value of an unknown key means that the setting is off.
func neutral(value string) bool {
	return slices.Contains([]string{"", "0", "false", "disabled", "off", "no", "none"}, value)
}

// wlanOption is a setting that unibridge does not apply. A value that is not neutral asks for the feature.
type wlanOption struct{ neutral, feature string }

var (
	aaaOptions = map[string]wlanOption{
		"11k.status":        {"disabled", "802.11k"},
		"bss_transition":    {"enabled", "turning off BSS transition"},
		"country_beacon":    {"disabled", "the country beacon"},
		"p2p":               {"disabled", "Wi-Fi Direct"},
		"p2p_cross_connect": {"disabled", "Wi-Fi Direct cross connect"},
		"pmf.cipher":        {"AES-128-CMAC", "this management frame cipher"},
		"proxy_arp":         {"disabled", "proxy ARP"},
		"tdls_prohibit":     {"disabled", "blocking TDLS"},
	}
	wirelessOptions = map[string]wlanOption{
		"addmtikie":         {"disabled", "addmtikie"},
		"advertise_ap_name": {"disabled", "AP name advertisement"},
		"mcast.enhance":     {"0", "multicast enhancement"},
		"multicast.inspect": {"false", "multicast filtering"},
		"no2ghz_oui":        {"disabled", "moving fast devices to 5 GHz"},
		"puren":             {"0", "802.11n only"},
		"uapsd":             {"disabled", "U-APSD"},
		"vport":             {"disabled", "vport"},
		"wmm":               {"enabled", "turning off WMM"},
	}
)

func words(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// fields are the keys of one indexed group, by the part after the index.
type fields map[string]entry

func (f fields) get(name string) string { return f[name].val }

type bridge struct {
	dev      string
	ports    []string
	conflict bool
}

// wifiParse collects the Wi-Fi keys of one push. build turns them into a desired WirelessConfig.
type wifiParse struct {
	uc        UnitContext
	col       *collector
	unhandled map[string]struct{}
	stuckOn   map[int32]bool // radios that UniFi turned off, but that the device cannot turn off

	global  fields // radio.status, wireless.status, aaa.status and radio.countrycode
	any     bool   // the push has Wi-Fi settings
	radios  map[int]fields
	aaa, wl map[int]fields
	bridges map[int]*bridge
	vlans   map[int]fields
	vlansOn entry // vlan.status
	acls    map[int]fields
	// unknownNet: a bridge or a VLAN has a setting that unibridge does not know, so no VLAN of a WLAN is sure.
	unknownNet bool
	// unknownACL: the same for the MAC address filter.
	unknownACL bool
}

func newWifiParse(uc UnitContext, col *collector, unhandled map[string]struct{}) *wifiParse {
	return &wifiParse{
		uc: uc, col: col, unhandled: unhandled, stuckOn: map[int32]bool{}, global: fields{}, radios: map[int]fields{}, aaa: map[int]fields{},
		wl: map[int]fields{}, bridges: map[int]*bridge{}, vlans: map[int]fields{}, acls: map[int]fields{},
	}
}

func group(m map[int]fields, n string) fields {
	i := atoi(n)
	if m[i] == nil {
		m[i] = fields{}
	}
	return m[i]
}

func (w *wifiParse) bridge(n string) *bridge {
	i := atoi(n)
	if w.bridges[i] == nil {
		w.bridges[i] = &bridge{}
	}
	return w.bridges[i]
}

// accept claims the key if the Wi-Fi settings need it.
func (w *wifiParse) accept(e entry) bool {
	w.any = w.any || strings.HasPrefix(e.key, "radio.") || strings.HasPrefix(e.key, "wireless.") || strings.HasPrefix(e.key, "aaa.")
	switch e.key {
	case "radio.status", "wireless.status", "aaa.status", "radio.countrycode":
		w.global[e.key] = e
		return true
	case "radio.outdoor":
		return true
	case "bandsteering.status":
		if e.val != "disabled" {
			w.col.reject(e.key, "band steering is not supported")
		}
		return true
	}
	if m := reRadioKey.FindStringSubmatch(e.key); m != nil {
		group(w.radios, m[1])[m[2]] = e
		return true
	}
	if m := reWlanKey.FindStringSubmatch(e.key); m != nil {
		to := w.aaa
		if m[1] == "wireless" {
			to = w.wl
		}
		group(to, m[2])[m[3]] = e
		return true
	}
	if m := reBridgeDev.FindStringSubmatch(e.key); m != nil {
		b := w.bridge(m[1])
		b.dev, b.conflict = e.val, b.conflict || e.conflict
		return true
	}
	if m := reBridgePort.FindStringSubmatch(e.key); m != nil {
		b := w.bridge(m[1])
		b.ports, b.conflict = append(b.ports, e.val), b.conflict || e.conflict
		return true
	}
	if m := reVLAN.FindStringSubmatch(e.key); m != nil {
		group(w.vlans, m[1])[m[2]] = e
		return true
	}
	if e.key == "vlan.status" {
		w.vlansOn = e
		return true
	}
	if m := reMacACL.FindStringSubmatch(e.key); m != nil {
		group(w.acls, m[1])[m[2]] = e
		return true
	}
	if m := reStamgr.FindStringSubmatch(e.key); m != nil {
		if e.val == "true" || e.val == "enabled" {
			feature := "minimum RSSI"
			if m[1] == "loadbalance" {
				feature = "load balancing"
			}
			w.col.reject(e.key, "%s is not supported", feature)
		}
		return true
	}
	if strings.HasPrefix(e.key, "macacl.") {
		if e.key != "macacl.status" {
			w.unhandled[CollapseKey(e.key)] = struct{}{}
			w.unknownACL = w.unknownACL || !neutral(e.val)
		}
		return true
	}
	if strings.HasPrefix(e.key, "bridge.") || strings.HasPrefix(e.key, "vlan.") || strings.HasPrefix(e.key, "ebtables.add_vlan.") {
		if !reNetwork.MatchString(e.key) && (e.key != "ebtables.add_vlan.status" || !neutral(e.val)) {
			w.unhandled[CollapseKey(e.key)] = struct{}{}
			w.unknownNet = w.unknownNet || !neutral(e.val)
		}
		return true
	}
	return false
}

// build returns the desired config, or nil when the push says nothing about Wi-Fi. When Wi-Fi is not on, the list of
// WLANs is empty, which removes the WLANs that unibridge made: an old one must not stay on the air.
func (w *wifiParse) build() *modelv1.WirelessConfig {
	if !w.any {
		w.col.reject("wireless.status", "the push has no Wi-Fi settings, unibridge does not change the Wi-Fi")
		return nil
	}
	c := &modelv1.WirelessConfig{Country: w.country(), Radios: w.buildRadios()}
	on := true
	for _, k := range []string{"wireless.status", "aaa.status", "radio.status"} {
		e := w.global[k]
		on = on && e.val == "enabled" && !e.conflict
		if e.conflict || e.val != "enabled" && e.val != "disabled" {
			w.col.reject(k, "Wi-Fi is not on in this push, all WLANs are removed")
		}
	}
	if on {
		c.Wlans = w.buildWlans()
	}
	return c
}

// ---- WLANs ----

func (w *wifiParse) buildWlans() []*modelv1.WlanConfig {
	// An entry is off only when wireless.N.status says so. Without wireless.N, aaa.N.status decides: such an entry is
	// broken, and so is one with an odd status.
	var on []int
	for _, n := range slices.Sorted(maps.Keys(union(w.aaa, w.wl))) {
		if b := w.wl[n]; b != nil && b.get("status") != "disabled" || b == nil && w.aaa[n].get("status") != "disabled" {
			on = append(on, n)
		}
	}
	devnames := map[string]int{}
	ids := map[diff.WlanKey]int{}
	for _, n := range on {
		b := w.wl[n]
		devnames[b.get("devname")]++
		if r, ok := w.radio(b.get("parent")); ok {
			ids[diff.WlanKey{Radio: r.Index, ID: b.get("id")}]++
		}
		w.noteUnknown(n)
	}

	var out []*modelv1.WlanConfig
	seen := map[string]bool{} // one commit error for each WLAN and reason, not one for each radio
	for _, n := range on {
		a, b := w.aaa[n], w.wl[n]
		ssid, id := cmp.Or(b.get("ssid"), a.get("ssid")), cmp.Or(b.get("id"), a.get("id"), strconv.Itoa(n))
		report := func(format string, args ...any) {
			msg := fmt.Sprintf("WLAN %q: ", ssid) + fmt.Sprintf(format, args...)
			if !seen[id+"\x00"+msg] {
				seen[id+"\x00"+msg] = true
				w.col.reject(fmt.Sprintf("wireless.%d", n), "%s", msg)
			}
		}
		cfg, reason := w.wlan(n, devnames, ids)
		if reason == "" {
			// The check of the facet: SSID, passphrase, limits of the radio.
			err := diff.ValidateWireless(w.uc.Wireless, &modelv1.WirelessConfig{Wlans: append(slices.Clone(out), cfg)})
			if err != nil {
				reason = err.Error()
				if _, rest, ok := strings.Cut(reason, fmt.Sprintf("on radio %d: ", cfg.GetRadio())); ok {
					reason = rest
				}
			}
		}
		if reason != "" {
			report("%s, the WLAN is not created", reason)
			continue
		}
		out = append(out, cfg)
		for _, t := range []struct {
			f    fields
			opts map[string]wlanOption
		}{{a, aaaOptions}, {b, wirelessOptions}} {
			for _, name := range slices.Sorted(maps.Keys(t.opts)) {
				if o := t.opts[name]; t.f[name].key != "" && t.f.get(name) != o.neutral {
					report("%s is not supported, the WLAN works without it", o.feature)
				}
			}
		}
		if a.get("pmf.mode") == "1" && cfg.GetSecurity() == modelv1.WlanSecurity_WLAN_SECURITY_WPA2_PSK {
			report("optional management frame protection is not supported, the WLAN works without it")
		}
		// 1 Mbit/s on 2.4 GHz and 6 Mbit/s on 5 GHz are the lowest rates.
		r, _ := w.radio(b.get("parent"))
		if v := b.get("minrate_data"); v != "" && v != "1000" && (v != "6000" || r.Code != "na") {
			report("a minimum data rate is not supported, the WLAN works without it")
		}
	}
	return diff.SortedWlans(out)
}

func union(a, b map[int]fields) map[int]bool {
	out := map[int]bool{}
	for n := range a {
		out[n] = true
	}
	for n := range b {
		out[n] = true
	}
	return out
}

func (w *wifiParse) radio(name string) (Radio, bool) {
	i := slices.IndexFunc(w.uc.Radios, func(r Radio) bool { return r.Name == name })
	if i < 0 {
		return Radio{}, false
	}
	return w.uc.Radios[i], true
}

// noteUnknown reports the unknown keys of an entry.
func (w *wifiParse) noteUnknown(n int) {
	for _, g := range []struct {
		prefix string
		f      fields
		known  map[string]bool
	}{{"aaa", w.aaa[n], knownAAA}, {"wireless", w.wl[n], knownWireless}} {
		for name := range g.f {
			if !known(g.known, name) {
				w.unhandled[g.prefix+".*."+CollapseKey(name)] = struct{}{}
			}
		}
	}
}

func known(set map[string]bool, name string) bool { return set[CollapseKey(name)] }

// noSchedule reports whether name is a setting of a schedule that is off.
func noSchedule(b fields, name string) bool {
	return strings.HasPrefix(name, "schedule_") && b.get("schedule_enabled") == "disabled" && !b["schedule_enabled"].conflict
}

// wlan returns the config of entry n, or the reason why unibridge does not create the WLAN.
func (w *wifiParse) wlan(n int, devnames map[string]int, ids map[diff.WlanKey]int) (*modelv1.WlanConfig, string) {
	const broken = "its settings do not fit together"
	a, b := w.aaa[n], w.wl[n]
	if a == nil || b == nil || a.get("status") != "enabled" || b.get("status") != "enabled" {
		return nil, broken
	}
	for _, f := range []fields{a, b} {
		for name, e := range f {
			if e.conflict && !noSchedule(b, name) {
				return nil, broken
			}
		}
	}
	for _, name := range []string{"devname", "ssid", "id"} {
		if a.get(name) == "" || a.get(name) != b.get(name) {
			return nil, broken
		}
	}
	dev := b.get("devname")
	if devnames[dev] > 1 {
		return nil, broken
	}
	radio, ok := w.radio(b.get("parent"))
	if !ok {
		return nil, "the device has no radio for it"
	}
	if w.stuckOn[radio.Index] {
		return nil, "its radio is off in UniFi, and the device cannot turn the radio off"
	}
	if ids[diff.WlanKey{Radio: radio.Index, ID: b.get("id")}] > 1 {
		return nil, broken
	}
	if reason := w.refusedFeature(a, b, dev); reason != "" {
		return nil, reason
	}
	security, passphrase, reason := wlanSecurity(a, b)
	if reason != "" {
		return nil, reason
	}
	vlan, ok := w.vlan(a.get("br.devname"), dev)
	if !ok {
		return nil, "its VLAN cannot be read from the network bridges"
	}
	cfg := &modelv1.WlanConfig{
		Radio: radio.Index, Id: b.get("id"), Ssid: b.get("ssid"), Security: security, Passphrase: passphrase, Vlan: vlan,
		// A difference between the two copies counts as hidden.
		Hidden:          !off(a.get("hide_ssid"), "false") || !off(b.get("hide_ssid"), "false"),
		ClientIsolation: !off(b.get("l2_isolation"), "disabled"),
	}
	caps := w.uc.Wireless.GetCaps()
	switch {
	case cfg.Hidden && !caps.GetHidden():
		return nil, "the device cannot hide a WLAN"
	case cfg.ClientIsolation && !caps.GetClientIsolation():
		return nil, "the device cannot isolate clients"
	case vlan != 0 && !caps.GetVlan():
		return nil, "the device cannot put a WLAN into a VLAN"
	case len(caps.GetVlanIds()) > 0 && !slices.Contains(caps.GetVlanIds(), vlan):
		if vlan == 0 {
			return nil, "the device has no network for untagged traffic"
		}
		return nil, fmt.Sprintf("the device has no network for VLAN %d", vlan)
	case (security == modelv1.WlanSecurity_WLAN_SECURITY_WPA2_WPA3_PSK ||
		security == modelv1.WlanSecurity_WLAN_SECURITY_WPA3_SAE) && !caps.GetWpa3():
		return nil, "the device cannot do WPA3"
	}
	return cfg, ""
}

// off reports whether a switch of a WLAN is off: not set, or the value that means off.
func off(value, offValue string) bool { return value == "" || value == offValue }

// refusedFeature returns why a WLAN asks for something that unibridge never does.
func (w *wifiParse) refusedFeature(a, b fields, dev string) string {
	var radius, eap bool
	var unknown []string
	privatePSK := false
	for name, e := range a {
		radius = radius || strings.HasPrefix(name, "radius.auth")
		eap = eap || CollapseKey(name) == "wpa.key.*.mgmt" && strings.HasPrefix(e.val, "WPA-EAP")
		if parts := strings.Split(name, "."); len(parts) == 4 && parts[0] == "sae" && parts[1] == "psk" {
			privatePSK = privatePSK || parts[2] != "1" || parts[3] == "mac" && e.val != "ff:ff:ff:ff:ff:ff"
		}
		if !known(knownAAA, name) {
			unknown = append(unknown, name)
		}
	}
	for name := range b {
		if !known(knownWireless, name) && !noSchedule(b, name) {
			unknown = append(unknown, name)
		}
	}
	for _, name := range unknown {
		privatePSK = privatePSK || strings.Contains(name, "ppsk") || strings.Contains(name, "psk_file") ||
			strings.HasPrefix(name, "wpa.psk.")
	}
	switch {
	case radius || eap:
		return "WPA-Enterprise is not supported"
	case !off(a.get("is_guest"), "false") || !off(b.get("is_guest"), "false") || b.get("usage") == "guest":
		return "the guest portal is not supported"
	case !off(b.get("schedule_enabled"), "disabled"):
		return "a WLAN schedule is not supported"
	case !off(a.get("radius.macacl.status"), "disabled") || !off(b.get("mac_acl.policy"), "deny") || w.macList(dev):
		return "the MAC address filter is not supported"
	case privatePSK:
		return "private pre-shared keys are not supported"
	case !off(a.get("ft.status"), "disabled") || !off(a.get("wpa3.ft.status"), "disabled"):
		return "fast roaming (802.11r) is not supported"
	case !off(a.get("hs20.status"), "disabled"):
		return "Hotspot 2.0 is not supported"
	case !off(b.get("vwire"), "disabled") || !off(b.get("wds"), "disabled") || !off(b.get("autowds"), "disabled") ||
		!off(b.get("element_adopt"), "disabled") || !off(b.get("mode"), "master"):
		return "wireless uplink and mesh are not supported"
	case !off(a.get("dynamic_vlan"), "0"):
		return "dynamic VLAN is not supported"
	case b.get("usage") != "" && b.get("usage") != "user":
		return "its usage is not supported"
	case !off(b.get("security"), "none"): // it is "none" for each security mode
		return "its security settings are not supported"
	}
	for _, name := range unknown {
		for _, part := range strings.Split(name, ".") {
			if slices.ContainsFunc(sensitive, func(s string) bool { return strings.Contains(part, s) }) {
				return "it has a security setting that unibridge does not know"
			}
		}
	}
	for _, name := range unknown {
		if !neutral(a.get(name)) || !neutral(b.get(name)) {
			return "it has a setting that unibridge does not know"
		}
	}
	return ""
}

// macList reports whether the MAC filter section has a list, or an allow policy, for the interface. A section without an
// interface is for all.
func (w *wifiParse) macList(dev string) bool {
	if w.unknownACL {
		return true
	}
	for _, f := range w.acls {
		if d := f.get("devname"); d != "" && d != dev {
			continue
		}
		for name, e := range f {
			if name == "acl.policy" && e.val != "deny" || strings.HasSuffix(name, ".mac") {
				return true
			}
		}
	}
	return false
}

// wlanSecurity reads the security of a WLAN. wireless.N.security is always "none", also for WPA2, so it never counts.
// Settings that do not fit exactly one of the rows are refused. It never returns open by default.
func wlanSecurity(a, b fields) (modelv1.WlanSecurity, string, string) {
	const bad = "its security settings are not supported"
	refuse := func(reason string) (modelv1.WlanSecurity, string, string) {
		return modelv1.WlanSecurity_WLAN_SECURITY_UNSPECIFIED, "", reason
	}
	var mgmt []string
	var keys, sae bool // any wpa*, sae* or radius.auth* key; any sae* key
	for name, e := range a {
		sae = sae || strings.HasPrefix(name, "sae")
		keys = keys || strings.HasPrefix(name, "wpa") || strings.HasPrefix(name, "sae") || strings.HasPrefix(name, "radius.auth")
		switch CollapseKey(name) {
		case "wpa.key.*.mgmt":
			mgmt = append(mgmt, e.val)
		case "wpa.*.pairwise":
			if e.val != "CCMP" {
				return refuse("only the CCMP cipher is supported")
			}
		}
	}
	pmf := a.get("pmf.mode")
	if pmf != "" && pmf != "0" && pmf != "1" && pmf != "2" {
		return refuse(bad)
	}
	switch b.get("authmode") {
	case "0":
		if keys || pmf != "" && pmf != "0" {
			return refuse(bad)
		}
		return modelv1.WlanSecurity_WLAN_SECURITY_OPEN, "", ""
	case "1":
	default:
		return refuse(bad)
	}
	if v := a.get("wpa"); v != "2" && v != "3" { // 3 is WPA and WPA2 mixed: unibridge uses WPA2 only
		return refuse(bad)
	}
	slices.Sort(mgmt)
	mgmt = slices.Compact(mgmt)
	psk, saePSK := a.get("wpa.psk"), a.get("sae.psk.1.psk")
	support, transition := a.get("wpa3.support"), a.get("wpa3.transition")
	switch {
	case off(support, "disabled"):
		if !slices.Equal(mgmt, []string{"WPA-PSK"}) || pmf == "2" || sae || psk == "" {
			return refuse(bad)
		}
		return modelv1.WlanSecurity_WLAN_SECURITY_WPA2_PSK, psk, ""
	case support == "enabled" && transition == "enabled":
		other := slices.ContainsFunc(mgmt, func(m string) bool { return m != "WPA-PSK" && m != "SAE" })
		if other || !slices.Contains(mgmt, "SAE") || psk == "" || saePSK != "" && saePSK != psk {
			return refuse(bad)
		}
		return modelv1.WlanSecurity_WLAN_SECURITY_WPA2_WPA3_PSK, psk, ""
	case support == "enabled" && transition == "disabled":
		if !slices.Equal(mgmt, []string{"SAE"}) || psk != "" && saePSK != "" && saePSK != psk || cmp.Or(saePSK, psk) == "" {
			return refuse(bad)
		}
		return modelv1.WlanSecurity_WLAN_SECURITY_WPA3_SAE, cmp.Or(saePSK, psk), ""
	}
	return refuse(bad)
}

// vlan returns the VLAN of the bridge br with the interface dev: untagged (0) with the uplink eth0, or the VLAN of
// eth0.<vid>. The name of the bridge does not say the VLAN: with a management VLAN, br0 is on eth0.<vid>.
func (w *wifiParse) vlan(br, dev string) (int32, bool) {
	if w.unknownNet {
		return 0, false
	}
	var found []*bridge
	devBridges := 0
	for _, b := range w.bridges {
		if b.dev == br {
			found = append(found, b)
		}
		if slices.Contains(b.ports, dev) {
			devBridges++
		}
	}
	if br == "" || len(found) != 1 || devBridges != 1 || found[0].conflict || !slices.Contains(found[0].ports, dev) {
		return 0, false
	}
	uplinks, vid := 0, 0
	for _, p := range found[0].ports {
		if w.isWlanDev(p) {
			continue
		}
		m := reUplink.FindStringSubmatch(p)
		if m == nil {
			return 0, false
		}
		uplinks++
		vid = atoi(m[1])
	}
	return int32(vid), uplinks == 1 && vid <= maxVLANID && w.vlansFit(vid)
}

// vlansFit reports whether all VLAN interfaces are on the wired port, and one of them is eth0.<vid>. vid 0 needs none.
func (w *wifiParse) vlansFit(vid int) bool {
	found := vid == 0
	for _, v := range w.vlans {
		dev, id := v["devname"], v["id"]
		if dev.val != "eth0" || dev.conflict || id.conflict {
			return false
		}
		found = found || w.vlansOn.val == "enabled" && !w.vlansOn.conflict && id.val == strconv.Itoa(vid)
	}
	return found
}

// isWlanDev reports whether a WLAN of the push has this interface.
func (w *wifiParse) isWlanDev(dev string) bool {
	for _, m := range []map[int]fields{w.aaa, w.wl} {
		for _, f := range m {
			if f.get("devname") == dev {
				return true
			}
		}
	}
	return false
}

// ---- radios ----

func (w *wifiParse) buildRadios() []*modelv1.RadioConfig {
	infos := map[int32]*modelv1.RadioInfo{}
	for _, r := range w.uc.Wireless.GetRadios() {
		infos[r.GetIndex()] = r
	}
	var out []*modelv1.RadioConfig
	seen := map[int32]bool{}
	for _, k := range slices.Sorted(maps.Keys(w.radios)) {
		f := w.radios[k]
		for name := range f {
			if !known(knownRadio, name) {
				w.unhandled["radio.*."+CollapseKey(name)] = struct{}{}
			}
		}
		r, ok := w.radio(f.get("phyname"))
		if !ok || infos[r.Index] == nil || seen[r.Index] {
			w.unhandled["radio.*.phyname"] = struct{}{}
			continue
		}
		seen[r.Index] = true
		if c := w.buildRadio(k, f, infos[r.Index]); c != nil {
			out = append(out, c)
		}
	}
	return out
}

// fitWidth makes the width smaller when the fixed channel of the radio cannot take it.
func (w *wifiParse) fitWidth(c *modelv1.RadioConfig, info *modelv1.RadioInfo, reject func(field, format string, args ...any)) {
	if c.GetChannel() == 0 || c.WidthMhz == nil {
		return
	}
	fits := func(width int32) bool {
		one := &modelv1.WirelessConfig{Radios: []*modelv1.RadioConfig{{Radio: c.Radio, Channel: c.Channel, WidthMhz: &width}}}
		return diff.ValidateWireless(w.uc.Wireless, one) == nil
	}
	want := c.GetWidthMhz()
	if fits(want) {
		return
	}
	best := int32(0)
	for _, width := range info.GetWidthsMhz() {
		if width < want && width > best && fits(width) {
			best = width
		}
	}
	if best == 0 {
		c.WidthMhz = nil
		reject("ieee_mode", "channel %d cannot take a width of %d MHz", c.GetChannel(), want)
		return
	}
	c.WidthMhz = &best
	reject("ieee_mode", "channel %d cannot take a width of %d MHz, it uses %d MHz", c.GetChannel(), want, best)
}

// buildRadio returns the config of one radio, or nil when nothing of it is managed.
func (w *wifiParse) buildRadio(k int, f fields, info *modelv1.RadioInfo) *modelv1.RadioConfig {
	caps := w.uc.Wireless.GetCaps()
	reject := func(field, format string, args ...any) {
		w.col.reject(fmt.Sprintf("radio.%d.%s", k, field), format, args...)
	}
	c := &modelv1.RadioConfig{Radio: info.GetIndex()}
	switch v := f.get("status"); v {
	case "":
	case "enabled", "disabled":
		switch {
		case caps.GetRadioEnable():
			c.Enabled = ptr(v == "enabled")
		case v == "disabled":
			w.stuckOn[info.GetIndex()] = true
			reject("status", "the device cannot turn the radio off")
		}
	default:
		reject("status", "invalid value")
	}

	switch v := f.get("channel"); v {
	case "":
	case "auto":
		if caps.GetChannel() {
			c.Channel = ptr(int32(0))
		}
	default:
		n, err := strconv.ParseInt(v, 10, 32)
		if err != nil || n <= 0 {
			reject("channel", "invalid value")
			break
		}
		c.Channel = ptr(int32(n))
		// The facet check knows the channels of each band.
		one := &modelv1.WirelessConfig{Radios: []*modelv1.RadioConfig{{Radio: info.GetIndex(), Channel: c.Channel}}}
		if diff.ValidateWireless(w.uc.Wireless, one) != nil {
			c.Channel = nil
			reject("channel", "the device cannot use channel %d", n)
		}
	}

	if v := f.get("ieee_mode"); v != "" {
		switch m := reWidth.FindStringSubmatch(v); {
		case m == nil:
			reject("ieee_mode", "invalid value")
		case caps.GetWidth():
			want, best := int32(atoi(m[1])), int32(0)
			for _, width := range info.GetWidthsMhz() {
				if width <= want {
					best = max(best, width)
				}
			}
			if best != 0 {
				c.WidthMhz = ptr(best)
			}
			switch {
			case best == 0:
				reject("ieee_mode", "the radio cannot do a width of %d MHz", want)
			case best != want:
				reject("ieee_mode", "the radio cannot do a width of %d MHz, it uses %d MHz", want, best)
			}
		}
	}
	w.fitWidth(c, info, reject)

	c.TxPowerDbm = w.txPower(f, info, reject)
	if c.Enabled == nil && c.Channel == nil && c.WidthMhz == nil && c.TxPowerDbm == nil {
		return nil
	}
	return c
}

// txPower returns the TX power of a radio, nil when it is not managed.
func (w *wifiParse) txPower(f fields, info *modelv1.RadioInfo, reject func(field, format string, args ...any)) *int32 {
	mode := f.get("txpower_mode")
	switch mode {
	case "":
		return nil
	case "auto":
		if w.uc.Wireless.GetCaps().GetTxPower() {
			return ptr(int32(0))
		}
		return nil
	case "disabled":
		if f.get("status") != "disabled" {
			reject("txpower_mode", "invalid value")
		}
		return nil
	case "custom", "low", "medium", "high":
	default:
		reject("txpower_mode", "invalid value")
		return nil
	}
	lo, hi := max(info.GetMinTxPowerDbm(), 1), info.GetMaxTxPowerDbm() // 0 dBm means automatic
	switch {
	case !w.uc.Wireless.GetCaps().GetTxPower():
		reject("txpower_mode", "the device cannot set the TX power")
		return nil
	case hi < lo:
		reject("txpower_mode", "the TX power range of the radio is not known")
		return nil
	}
	switch mode {
	case "low":
		return ptr(lo)
	case "medium":
		return ptr((lo + hi) / 2)
	case "high":
		return ptr(hi)
	}
	n, err := strconv.Atoi(f.get("txpower"))
	if err != nil {
		reject("txpower", "invalid value")
		return nil
	}
	return ptr(min(max(int32(min(max(n, 0), 100)), lo), hi))
}

// ---- country ----

// country returns the alpha-2 code of the country that the push wants, "" when it is not managed.
func (w *wifiParse) country() string {
	v := w.global.get("radio.countrycode")
	if v == "" {
		return ""
	}
	for _, f := range w.radios {
		if c := f.get("countrycode"); c != "" && c != v {
			w.col.reject("radio.countrycode", "the radios have different countries")
			return ""
		}
	}
	code := alpha2(v)
	switch {
	case code == "":
		w.col.reject("radio.countrycode", "unknown country code")
	case !w.uc.Wireless.GetCaps().GetCountry():
		if code != w.uc.Country {
			w.col.reject("radio.countrycode", "the device cannot change the country")
		}
	default:
		return code
	}
	return ""
}

// ParseWirelessCfg is ParseSystemCfg for an access point. It returns the desired Wi-Fi config with the passphrases, so
// never log or store it. A WLAN that it refuses is not in the config: no error, unhandled entry or other output has a
// passphrase.
func ParseWirelessCfg(raw string, uc UnitContext) (*Parsed, error) {
	if len(raw) > maxCfgBytes {
		return nil, fmt.Errorf("system_cfg is %d bytes, more than the %d byte limit", len(raw), maxCfgBytes)
	}
	var (
		col       collector
		unhandled = map[string]struct{}{}
		wifi      = newWifiParse(uc, &col, unhandled)
		sys       = newSystemParse(uc, &col)
	)
	for _, e := range splitCfg(raw) {
		switch {
		case wifi.accept(e):
		case sys.accept(e):
		case isIgnored(e.key) || apIgnored.MatchString(e.key):
		default:
			unhandled[CollapseKey(e.key)] = struct{}{}
		}
	}
	p := &Parsed{Wireless: wifi.build(), System: sys.build()}
	p.finish(col.rejected, unhandled)
	return p, nil
}

var reWifiSetting = regexp.MustCompile(`(?m)^[ \t]*(aaa|wireless)\.`)

// HasWifiSettings reports whether a system_cfg is one of an access point, so it can have Wi-Fi keys.
func HasWifiSettings(raw string) bool { return reWifiSetting.MatchString(raw) }
