// SPDX-License-Identifier: BSD-2-Clause

package openwrt

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
)

// encryption is the only list of values that the driver writes: netifd makes an OPEN network from an unknown one.
var encryption = map[modelv1.WlanSecurity]string{
	modelv1.WlanSecurity_WLAN_SECURITY_OPEN:          "none",
	modelv1.WlanSecurity_WLAN_SECURITY_WPA2_PSK:      "psk2+ccmp",
	modelv1.WlanSecurity_WLAN_SECURITY_WPA2_WPA3_PSK: "sae-mixed",
	modelv1.WlanSecurity_WLAN_SECURITY_WPA3_SAE:      "sae",
}

func securityOf(value string) modelv1.WlanSecurity {
	for s, v := range encryption {
		if v == value {
			return s
		}
	}
	return modelv1.WlanSecurity_WLAN_SECURITY_UNSPECIFIED
}

// uciBool reads a boolean as netifd does: a WLAN with disabled='yes' runs.
func uciBool(v string) bool { return v == "1" || v == "true" }

func uciNumber(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// A section name can have only letters, digits and _, and the first _ after "ub_" ends the id. So the name has the
// id with Z as an escape: ZZ is Z, Z0 is _ and Z1 is -.
var (
	validIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
	encodeID  = strings.NewReplacer("Z", "ZZ", "_", "Z0", "-", "Z1")
	decodeID  = strings.NewReplacer("ZZ", "Z", "Z0", "_", "Z1", "-")
)

// radioIndex returns the radio number of a wifi-device section, or 0 when the driver does not manage it.
func (t *Target) radioIndex(section string) int32 { return int32(slices.Index(t.radios, section) + 1) }

func wlanSection(radio, id string) string { return "ub_" + encodeID.Replace(id) + "_" + radio }

// managed returns the key of a section that the driver owns: ub_<id>_<radio section>.
func (t *Target) managed(s *section) (diff.WlanKey, bool) {
	rest, ok := strings.CutPrefix(s.name, "ub_")
	name, radio, _ := strings.Cut(rest, "_")
	key := diff.WlanKey{Radio: t.radioIndex(radio), ID: decodeID.Replace(name)}
	// wlanSection must give the name back: each section has one id only.
	return key, ok && key.Radio != 0 && validIDRe.MatchString(key.ID) && wlanSection(radio, key.ID) == s.name && s.typ == "wifi-iface"
}

// options are all options of a managed WLAN. The section has no other ones after a write.
func (t *Target) options(w *modelv1.WlanConfig) (map[string][]string, error) {
	enc, ok := encryption[w.GetSecurity()]
	network := t.networks[w.GetVlan()]
	switch {
	case !ok:
		return nil, errors.New("unknown security")
	case network == "":
		return nil, fmt.Errorf("the device has no network for VLAN %d", w.GetVlan())
	}
	s := &section{opts: map[string][]string{}}
	s.set("device", t.radios[w.GetRadio()-1])
	s.set("mode", "ap")
	s.set("network", network)
	s.set("ssid", w.GetSsid())
	s.set("encryption", enc)
	if enc != "none" {
		s.set("key", w.GetPassphrase())
	}
	s.set("hidden", uciNumber(w.GetHidden()))
	s.set("isolate", uciNumber(w.GetClientIsolation()))
	s.set("disabled", "0")
	return s.opts, nil
}

// wlan reads a managed section. A section that does not have the form of the driver (another option, another value)
// gets an unspecified security, so that a plan always writes it again.
func (t *Target) wlan(s *section, key diff.WlanKey) *modelv1.WlanConfig {
	w := &modelv1.WlanConfig{
		Radio: key.Radio, Id: key.ID, Ssid: s.get("ssid"), Passphrase: s.get("key"),
		Security: securityOf(s.get("encryption")), Hidden: uciBool(s.get("hidden")), ClientIsolation: uciBool(s.get("isolate")),
	}
	known := false
	for vlan, network := range t.networks {
		if network == s.get("network") {
			w.Vlan, known = vlan, true
		}
	}
	ok := known && s.get("mode") == "ap" && slices.Equal(s.devices(), t.radios[key.Radio-1:key.Radio]) && !uciBool(s.get("disabled")) &&
		(w.Security == modelv1.WlanSecurity_WLAN_SECURITY_OPEN) == (len(s.opts["key"]) == 0)
	for opt, values := range s.opts {
		ok = ok && len(values) == 1 &&
			slices.Contains([]string{"device", "mode", "network", "ssid", "encryption", "key", "hidden", "isolate", "disabled"}, opt)
	}
	if !ok {
		w.Security = modelv1.WlanSecurity_WLAN_SECURITY_UNSPECIFIED
	}
	return w
}

// current reads the managed config of the device. It has the passphrases.
func (t *Target) current(cfg uciConfig) (*modelv1.WirelessConfig, error) {
	out := &modelv1.WirelessConfig{Country: country(cfg)}
	for i, name := range t.radios {
		dev := cfg.find(name)
		if dev == nil || dev.typ != "wifi-device" {
			return nil, fmt.Errorf("the Wi-Fi config has no radio %s any more", name)
		}
		_, width := htmode(dev.get("htmode"))
		out.Radios = append(out.Radios, &modelv1.RadioConfig{
			Radio:      int32(i + 1),
			Enabled:    proto.Bool(!uciBool(dev.get("disabled"))),
			Channel:    proto.Int32(number(dev.get("channel"))),
			WidthMhz:   proto.Int32(width),
			TxPowerDbm: proto.Int32(number(dev.get("txpower"))),
		})
	}
	for _, s := range cfg {
		if key, ok := t.managed(s); ok {
			out.Wlans = append(out.Wlans, t.wlan(s, key))
		}
	}
	out.Wlans = diff.SortedWlans(out.Wlans)
	return out, nil
}

// number reads a channel or a TX power: 0 is automatic, -1 is a value that is not a number.
func number(v string) int32 {
	if v == "" || v == "auto" {
		return 0
	}
	n, err := strconv.ParseInt(v, 10, 32)
	if err != nil || n <= 0 {
		return -1
	}
	return int32(n)
}

// country is the country of all radios, or "" when they do not have the same one.
func country(cfg uciConfig) string {
	var out []string
	for _, s := range cfg {
		if s.typ == "wifi-device" {
			out = append(out, s.get("country"))
		}
	}
	if out = slices.Compact(out); len(out) == 1 {
		return out[0]
	}
	return ""
}

// expected returns the config that the changes of a plan make from cur. The map has the changes that cannot be made.
func (t *Target) expected(cur uciConfig, desired *modelv1.WirelessConfig, changes []*modelv1.Change) (uciConfig, map[int]error) {
	want := cur.clone()
	errs := map[int]error{}
	wlans := map[diff.WlanKey]*modelv1.WlanConfig{}
	for _, w := range desired.GetWlans() {
		wlans[diff.KeyOfWlan(w)] = w
	}
	radios := map[int32]*modelv1.RadioConfig{}
	for _, r := range desired.GetRadios() {
		radios[r.GetRadio()] = r
	}
	done := map[diff.WlanKey]error{}
	for i, c := range changes {
		var err error
		switch c.GetKind() {
		case modelv1.ChangeKind_CHANGE_KIND_WLAN_CREATE, modelv1.ChangeKind_CHANGE_KIND_WLAN_DELETE,
			modelv1.ChangeKind_CHANGE_KIND_WLAN_SSID, modelv1.ChangeKind_CHANGE_KIND_WLAN_SECURITY,
			modelv1.ChangeKind_CHANGE_KIND_WLAN_PASSPHRASE, modelv1.ChangeKind_CHANGE_KIND_WLAN_VLAN,
			modelv1.ChangeKind_CHANGE_KIND_WLAN_OPTION:
			key := diff.WlanKey{Radio: c.GetRadio(), ID: c.GetWlan()}
			var ok bool
			if err, ok = done[key]; !ok { // all settings of one WLAN are written together
				err = t.expectWlan(&want, key, c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_WLAN_DELETE, wlans[key])
				done[key] = err
			}
		case modelv1.ChangeKind_CHANGE_KIND_WIFI_COUNTRY:
			if desired.GetCountry() == "" {
				err = errors.New("no country in the desired config")
				break
			}
			for _, s := range want {
				if s.typ == "wifi-device" {
					s.set("country", desired.GetCountry())
				}
			}
		default:
			err = t.expectRadio(want, c, radios[c.GetRadio()])
		}
		if err != nil {
			errs[i] = err
		}
	}
	return want, errs
}

func (t *Target) expectWlan(want *uciConfig, key diff.WlanKey, remove bool, w *modelv1.WlanConfig) error {
	if key.Radio < 1 || int(key.Radio) > len(t.radios) || !validIDRe.MatchString(key.ID) {
		return errors.New("no such WLAN")
	}
	name := wlanSection(t.radios[key.Radio-1], key.ID)
	s := want.find(name)
	if s != nil && s.typ != "wifi-iface" {
		return fmt.Errorf("the Wi-Fi config has another section with the name %s", name)
	}
	switch {
	case remove && w != nil:
		return errors.New("the WLAN is in the desired config")
	case remove:
		*want = slices.DeleteFunc(*want, func(s *section) bool { return s.name == name })
	case w == nil:
		return errors.New("the WLAN is not in the desired config")
	default:
		opts, err := t.options(w)
		if err != nil {
			return err
		}
		if s == nil {
			*want = append(*want, &section{name: name, typ: "wifi-iface", opts: opts})
			return nil
		}
		s.opts = opts
	}
	return nil
}

func (t *Target) expectRadio(want uciConfig, c *modelv1.Change, r *modelv1.RadioConfig) error {
	if r == nil || c.GetRadio() < 1 || int(c.GetRadio()) > len(t.radios) {
		return errors.New("the radio does not exist or is not in the desired config")
	}
	dev := want.find(t.radios[c.GetRadio()-1])
	if dev == nil {
		return errors.New("the radio is not in the Wi-Fi config")
	}
	var set bool
	switch c.GetKind() {
	case modelv1.ChangeKind_CHANGE_KIND_RADIO_ENABLE:
		if set = r.Enabled != nil; set {
			dev.set("disabled", uciNumber(!r.GetEnabled()))
		}
	case modelv1.ChangeKind_CHANGE_KIND_RADIO_CHANNEL:
		if set = r.Channel != nil; set {
			value := "auto"
			if r.GetChannel() != 0 {
				value = strconv.Itoa(int(r.GetChannel()))
			}
			dev.set("channel", value)
		}
	case modelv1.ChangeKind_CHANGE_KIND_RADIO_WIDTH:
		if set = r.WidthMhz != nil; set {
			// The generation (HT, VHT, HE, EHT) stays. Without one, only 20 MHz is possible, and the value stays too.
			switch gen, _ := htmode(dev.get("htmode")); {
			case gen != "":
				dev.set("htmode", gen+strconv.Itoa(int(r.GetWidthMhz())))
			case r.GetWidthMhz() != 20:
				return errors.New("the radio can do only 20 MHz without a htmode")
			}
		}
	case modelv1.ChangeKind_CHANGE_KIND_RADIO_TX_POWER:
		if set = r.TxPowerDbm != nil; set {
			value := ""
			if r.GetTxPowerDbm() != 0 {
				value = strconv.Itoa(int(r.GetTxPowerDbm()))
			}
			dev.set("txpower", value)
		}
	default:
		return errors.New("unsupported change")
	}
	if !set {
		return errors.New("the desired config does not set this value")
	}
	return nil
}
