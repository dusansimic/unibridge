// SPDX-License-Identifier: BSD-2-Clause

package diff

import (
	"cmp"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"unicode"
	"unicode/utf8"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// wlanID is the form of WlanConfig.id. A driver can use the id in the names of its config.
var wlanID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// Wireless computes changes that turn current into desired. Both configs have the passphrases: a driver fills them in
// its private current config. No change has a passphrase.
//
// An empty country, a radio that desired does not list and a radio field that is not set stay as they are. The WLAN
// list is always managed: a WLAN of current that desired does not list is deleted.
// Order: country, radios by index (enable, channel, width, TX power), WLAN deletes, then WLAN creates and changes, both
// by radio and id. It returns nil when nothing differs or desired is nil.
func Wireless(current, desired *modelv1.WirelessConfig) []*modelv1.Change {
	if desired == nil {
		return nil
	}
	var out []*modelv1.Change
	add := func(c *modelv1.Change) { out = append(out, c) }

	if c := desired.GetCountry(); c != "" && c != current.GetCountry() {
		add(&modelv1.Change{Kind: modelv1.ChangeKind_CHANGE_KIND_WIFI_COUNTRY, Field: "country", OldValue: current.GetCountry(), NewValue: c})
	}

	curRadios := map[int32]*modelv1.RadioConfig{}
	for _, r := range current.GetRadios() {
		curRadios[r.GetRadio()] = r
	}
	radios := slices.SortedFunc(slices.Values(desired.GetRadios()), func(a, b *modelv1.RadioConfig) int {
		return cmp.Compare(a.GetRadio(), b.GetRadio())
	})
	for _, des := range radios {
		cur := curRadios[des.GetRadio()]
		radio := func(kind modelv1.ChangeKind, field, oldV, newV string) {
			add(&modelv1.Change{Kind: kind, Radio: des.GetRadio(), Field: field, OldValue: oldV, NewValue: newV})
		}
		curEnabled := cur == nil || cur.Enabled == nil || cur.GetEnabled() // a radio is enabled by default
		if des.Enabled != nil && des.GetEnabled() != curEnabled {
			radio(modelv1.ChangeKind_CHANGE_KIND_RADIO_ENABLE, "enabled", enableString(curEnabled), enableString(des.GetEnabled()))
		}
		if des.Channel != nil && des.GetChannel() != cur.GetChannel() {
			radio(modelv1.ChangeKind_CHANGE_KIND_RADIO_CHANNEL, "channel", autoString(cur.GetChannel()), autoString(des.GetChannel()))
		}
		if des.WidthMhz != nil && des.GetWidthMhz() != cur.GetWidthMhz() {
			radio(modelv1.ChangeKind_CHANGE_KIND_RADIO_WIDTH, "width_mhz", zeroEmpty(cur.GetWidthMhz()), zeroEmpty(des.GetWidthMhz()))
		}
		if des.TxPowerDbm != nil && des.GetTxPowerDbm() != cur.GetTxPowerDbm() {
			radio(modelv1.ChangeKind_CHANGE_KIND_RADIO_TX_POWER, "tx_power_dbm", autoString(cur.GetTxPowerDbm()), autoString(des.GetTxPowerDbm()))
		}
	}

	curWlans, desWlans := wlansByKey(current.GetWlans()), wlansByKey(desired.GetWlans())
	for _, w := range SortedWlans(current.GetWlans()) {
		if desWlans[KeyOfWlan(w)] == nil {
			add(&modelv1.Change{
				Kind: modelv1.ChangeKind_CHANGE_KIND_WLAN_DELETE, Radio: w.GetRadio(), Wlan: w.GetId(), Field: "wlan", OldValue: wlanString(w),
			})
		}
	}
	for _, des := range SortedWlans(desired.GetWlans()) {
		cur := curWlans[KeyOfWlan(des)]
		wlan := func(kind modelv1.ChangeKind, field, oldV, newV string) *modelv1.Change {
			c := &modelv1.Change{Kind: kind, Radio: des.GetRadio(), Wlan: des.GetId(), Field: field, OldValue: oldV, NewValue: newV}
			add(c)
			return c
		}
		if cur == nil {
			wlan(modelv1.ChangeKind_CHANGE_KIND_WLAN_CREATE, "wlan", "", wlanString(des)).Vlan = des.GetVlan()
			continue
		}
		if cur.GetSsid() != des.GetSsid() {
			wlan(modelv1.ChangeKind_CHANGE_KIND_WLAN_SSID, "ssid", cur.GetSsid(), des.GetSsid())
		}
		if cur.GetSecurity() != des.GetSecurity() {
			wlan(modelv1.ChangeKind_CHANGE_KIND_WLAN_SECURITY, "security", securityName(cur.GetSecurity()), securityName(des.GetSecurity()))
		}
		// To or from open, one side has no key: the security change says it all.
		open := modelv1.WlanSecurity_WLAN_SECURITY_OPEN
		if cur.GetSecurity() != open && des.GetSecurity() != open && cur.GetPassphrase() != des.GetPassphrase() {
			wlan(modelv1.ChangeKind_CHANGE_KIND_WLAN_PASSPHRASE, "passphrase", "", "")
		}
		if cur.GetVlan() != des.GetVlan() {
			wlan(modelv1.ChangeKind_CHANGE_KIND_WLAN_VLAN, "vlan", vlanString(cur.GetVlan()), vlanString(des.GetVlan())).Vlan = des.GetVlan()
		}
		if cur.GetHidden() != des.GetHidden() {
			wlan(modelv1.ChangeKind_CHANGE_KIND_WLAN_OPTION, "hidden", enableString(cur.GetHidden()), enableString(des.GetHidden()))
		}
		if cur.GetClientIsolation() != des.GetClientIsolation() {
			wlan(modelv1.ChangeKind_CHANGE_KIND_WLAN_OPTION, "client_isolation",
				enableString(cur.GetClientIsolation()), enableString(des.GetClientIsolation()))
		}
	}
	return out
}

// WlanKey is the key of a WlanConfig.
type WlanKey struct {
	Radio int32
	ID    string
}

// KeyOfWlan returns the key of w.
func KeyOfWlan(w *modelv1.WlanConfig) WlanKey { return WlanKey{w.GetRadio(), w.GetId()} }

// SortedWlans returns a copy of the list in the order of radio and id.
func SortedWlans(ws []*modelv1.WlanConfig) []*modelv1.WlanConfig {
	return slices.SortedFunc(slices.Values(ws), func(a, b *modelv1.WlanConfig) int {
		return cmp.Or(cmp.Compare(a.GetRadio(), b.GetRadio()), cmp.Compare(a.GetId(), b.GetId()))
	})
}

func wlansByKey(ws []*modelv1.WlanConfig) map[WlanKey]*modelv1.WlanConfig {
	out := make(map[WlanKey]*modelv1.WlanConfig, len(ws))
	for _, w := range ws {
		out[KeyOfWlan(w)] = w
	}
	return out
}

func securityName(s modelv1.WlanSecurity) string {
	switch s {
	case modelv1.WlanSecurity_WLAN_SECURITY_OPEN:
		return "open"
	case modelv1.WlanSecurity_WLAN_SECURITY_WPA2_PSK:
		return "WPA2"
	case modelv1.WlanSecurity_WLAN_SECURITY_WPA2_WPA3_PSK:
		return "WPA2/WPA3"
	case modelv1.WlanSecurity_WLAN_SECURITY_WPA3_SAE:
		return "WPA3"
	default:
		return "unknown"
	}
}

// wlanString is a readable text of a WLAN, without the key.
func wlanString(w *modelv1.WlanConfig) string {
	s := strconv.Quote(w.GetSsid()) + " " + securityName(w.GetSecurity())
	if w.GetVlan() != 0 {
		s += ", VLAN " + vlanString(w.GetVlan())
	}
	if w.GetHidden() {
		s += ", hidden"
	}
	if w.GetClientIsolation() {
		s += ", client isolation"
	}
	return s
}

func vlanString(v int32) string {
	if v == 0 {
		return "untagged"
	}
	return strconv.Itoa(int(v))
}

func autoString(v int32) string {
	if v == 0 {
		return "auto"
	}
	return strconv.Itoa(int(v))
}

// ValidateWireless checks that the access point of info can take desired, with its capabilities. The errors never have a passphrase.
func ValidateWireless(info *modelv1.WirelessInfo, desired *modelv1.WirelessConfig) error {
	caps := info.GetCaps()
	if c := desired.GetCountry(); c != "" && (len(c) != 2 || !upper(c[0]) || !upper(c[1])) {
		return fmt.Errorf("country %q is not 2 upper-case letters", c)
	}
	if desired.GetCountry() != "" && !caps.GetCountry() {
		return errors.New("the device cannot change the country")
	}
	radios := map[int32]*modelv1.RadioInfo{}
	for _, r := range info.GetRadios() {
		radios[r.GetIndex()] = r
	}
	listed := map[int32]bool{}
	for _, r := range desired.GetRadios() {
		ri := radios[r.GetRadio()]
		if ri == nil {
			return fmt.Errorf("radio %d does not exist", r.GetRadio())
		}
		if listed[r.GetRadio()] {
			return fmt.Errorf("radio %d is listed twice", r.GetRadio())
		}
		listed[r.GetRadio()] = true
		if err := checkRadio(ri, caps, r); err != nil {
			return fmt.Errorf("radio %d: %w", r.GetRadio(), err)
		}
	}
	seen := map[WlanKey]bool{}
	perRadio := map[int32]int32{}
	for _, w := range desired.GetWlans() {
		fail := func(msg string) error { return fmt.Errorf("WLAN %q on radio %d: %s", w.GetId(), w.GetRadio(), msg) }
		if radios[w.GetRadio()] == nil {
			return fail("the radio does not exist")
		}
		if !wlanID.MatchString(w.GetId()) {
			return fail("the id must have 1 to 32 letters, digits, - or _")
		}
		if seen[KeyOfWlan(w)] {
			return fail("listed twice")
		}
		seen[KeyOfWlan(w)] = true
		perRadio[w.GetRadio()]++
		if m := caps.GetMaxWlansPerRadio(); m > 0 && perRadio[w.GetRadio()] > m {
			return fail(fmt.Sprintf("the radio can have %d WLANs", m))
		}
		ssid := w.GetSsid()
		if len(ssid) < 1 || len(ssid) > 32 || !utf8.ValidString(ssid) || slices.ContainsFunc([]rune(ssid), unicode.IsControl) {
			return fail("the SSID must have 1 to 32 bytes and no control characters")
		}
		if err := checkKey(w.GetSecurity(), w.GetPassphrase()); err != nil {
			return fail(err.Error())
		}
		wpa3 := w.GetSecurity() == modelv1.WlanSecurity_WLAN_SECURITY_WPA2_WPA3_PSK ||
			w.GetSecurity() == modelv1.WlanSecurity_WLAN_SECURITY_WPA3_SAE
		switch {
		case radios[w.GetRadio()].GetBand() == modelv1.WifiBand_WIFI_BAND_6G && w.GetSecurity() != modelv1.WlanSecurity_WLAN_SECURITY_WPA3_SAE:
			return fail("a WLAN on 6 GHz needs WPA3")
		case wpa3 && !caps.GetWpa3():
			return fail("the device cannot do WPA3")
		case w.GetVlan() < 0 || w.GetVlan() > 4094:
			return fail(fmt.Sprintf("VLAN %d is not 0 to 4094", w.GetVlan()))
		case w.GetVlan() != 0 && !caps.GetVlan():
			return fail("the device cannot put a WLAN into a VLAN")
		case len(caps.GetVlanIds()) > 0 && !slices.Contains(caps.GetVlanIds(), w.GetVlan()):
			return fail(fmt.Sprintf("the device has no network for VLAN %d", w.GetVlan()))
		case w.GetHidden() && !caps.GetHidden():
			return fail("the device cannot hide a WLAN")
		case w.GetClientIsolation() && !caps.GetClientIsolation():
			return fail("the device cannot isolate clients")
		}
	}
	return nil
}

// checkRadio checks the settings of one radio. A wrong value can stop all WLANs of the radio. It does not know which
// channels the country allows.
func checkRadio(info *modelv1.RadioInfo, caps *modelv1.WirelessCapabilities, r *modelv1.RadioConfig) error {
	switch ch := r.GetChannel(); {
	case r.Enabled != nil && !caps.GetRadioEnable():
		return errors.New("the device cannot turn the radio on or off")
	case r.Channel != nil && !caps.GetChannel():
		return errors.New("the device cannot set the channel")
	case ch != 0 && !bandHas(info.GetBand(), ch):
		return fmt.Errorf("channel %d is not in the band of the radio", ch)
	case r.WidthMhz != nil && !caps.GetWidth():
		return errors.New("the device cannot set the channel width")
	case r.WidthMhz != nil && !slices.Contains(info.GetWidthsMhz(), r.GetWidthMhz()):
		return fmt.Errorf("the radio cannot do the channel width %d MHz", r.GetWidthMhz())
	case ch != 0 && r.WidthMhz != nil && !WidthFits(info.GetBand(), ch, r.GetWidthMhz()):
		return fmt.Errorf("channel %d cannot have the width %d MHz", ch, r.GetWidthMhz())
	case r.TxPowerDbm != nil && !caps.GetTxPower():
		return errors.New("the device cannot set the TX power")
	case r.GetTxPowerDbm() != 0 && (r.GetTxPowerDbm() < info.GetMinTxPowerDbm() || r.GetTxPowerDbm() > info.GetMaxTxPowerDbm()):
		return fmt.Errorf("the TX power %d dBm is not %d to %d", r.GetTxPowerDbm(), info.GetMinTxPowerDbm(), info.GetMaxTxPowerDbm())
	}
	return nil
}

// bandHas reports whether a 20 MHz channel with this number exists in the band.
func bandHas(band modelv1.WifiBand, ch int32) bool {
	switch band {
	case modelv1.WifiBand_WIFI_BAND_2G4:
		return ch >= 1 && ch <= 14
	case modelv1.WifiBand_WIFI_BAND_5G:
		return (ch >= 36 && ch <= 64 || ch >= 100 && ch <= 144) && ch%4 == 0 || ch >= 149 && ch <= 177 && ch%4 == 1
	case modelv1.WifiBand_WIFI_BAND_6G:
		return ch >= 1 && ch <= 233 && ch%4 == 1
	default:
		return false
	}
}

// WidthFits reports whether the band has a block of this width that contains the channel. The channel must exist in the
// band.
func WidthFits(band modelv1.WifiBand, ch, width int32) bool {
	if width <= 20 {
		return true
	}
	n := width / 5 // the channel numbers in a block
	switch {
	case band == modelv1.WifiBand_WIFI_BAND_2G4:
		return ch <= 13
	case band == modelv1.WifiBand_WIFI_BAND_6G && width == 320: // these blocks can also start in the middle of another one
		return ch <= 221
	case band == modelv1.WifiBand_WIFI_BAND_6G:
		return (ch-1)/n*n+n <= 232
	case ch <= 64: // 5 GHz has three ranges: 36-64, 100-144 and 149-177
		return true
	case ch <= 144:
		return (ch-100)/n*n+n <= 48
	default:
		return (ch-149)/n*n+n <= 32
	}
}

// checkKey checks the passphrase of one security. Its errors never have the passphrase.
func checkKey(security modelv1.WlanSecurity, key string) error {
	switch security {
	case modelv1.WlanSecurity_WLAN_SECURITY_OPEN:
		if key != "" {
			return errors.New("an open WLAN cannot have a passphrase")
		}
		return nil
	case modelv1.WlanSecurity_WLAN_SECURITY_WPA2_PSK:
		if _, err := hex.DecodeString(key); err == nil && len(key) == 64 {
			return nil
		}
	case modelv1.WlanSecurity_WLAN_SECURITY_WPA2_WPA3_PSK, modelv1.WlanSecurity_WLAN_SECURITY_WPA3_SAE:
	default:
		return errors.New("unknown security")
	}
	if len(key) < 8 || len(key) > 63 || slices.ContainsFunc([]byte(key), func(b byte) bool { return b < 32 || b > 126 }) {
		return errors.New("the passphrase must have 8 to 63 printable ASCII characters")
	}
	return nil
}

func upper(b byte) bool { return b >= 'A' && b <= 'Z' }
