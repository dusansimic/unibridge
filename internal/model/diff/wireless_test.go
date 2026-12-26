// SPDX-License-Identifier: BSD-2-Clause

package diff

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

const (
	secOpen   = modelv1.WlanSecurity_WLAN_SECURITY_OPEN
	secWPA2   = modelv1.WlanSecurity_WLAN_SECURITY_WPA2_PSK
	secMixed  = modelv1.WlanSecurity_WLAN_SECURITY_WPA2_WPA3_PSK
	secWPA3   = modelv1.WlanSecurity_WLAN_SECURITY_WPA3_SAE
	oldSecret = "old-secret-key"
	newSecret = "new-secret-key"
)

// wlanSummary renders changes as "kind radio wlan field vlan old>new".
func wlanSummary(chs []*modelv1.Change) []string {
	var out []string
	for _, c := range chs {
		out = append(out, fmt.Sprintf("%s r%d %q %s v%d %q>%q", c.GetKind().String()[len("CHANGE_KIND_"):],
			c.GetRadio(), c.GetWlan(), c.GetField(), c.GetVlan(), c.GetOldValue(), c.GetNewValue()))
	}
	return out
}

func TestWireless(t *testing.T) {
	wlan := func(radio int32, id string, sec modelv1.WlanSecurity, key string) *modelv1.WlanConfig {
		return &modelv1.WlanConfig{Radio: radio, Id: id, Ssid: id, Security: sec, Passphrase: key}
	}
	cfg := func(ws ...*modelv1.WlanConfig) *modelv1.WirelessConfig { return &modelv1.WirelessConfig{Wlans: ws} }
	radio := &modelv1.RadioConfig{
		Radio: 1, Enabled: ptr(true), Channel: ptr(int32(0)), WidthMhz: ptr(int32(20)), TxPowerDbm: ptr(int32(10)),
	}
	cases := []struct {
		name     string
		cur, des *modelv1.WirelessConfig
		want     []string
	}{
		{name: "nil desired", cur: cfg(wlan(1, "a", secWPA2, oldSecret))},
		{
			name: "equal",
			cur:  &modelv1.WirelessConfig{Country: "US", Radios: []*modelv1.RadioConfig{radio}, Wlans: []*modelv1.WlanConfig{wlan(1, "a", secWPA2, oldSecret)}},
			des:  &modelv1.WirelessConfig{Country: "US", Radios: []*modelv1.RadioConfig{radio}, Wlans: []*modelv1.WlanConfig{wlan(1, "a", secWPA2, oldSecret)}},
		},
		{
			name: "unset country and radio fields are not managed",
			cur:  &modelv1.WirelessConfig{Country: "US", Radios: []*modelv1.RadioConfig{radio}},
			des:  &modelv1.WirelessConfig{Radios: []*modelv1.RadioConfig{{Radio: 1}}},
		},
		{
			name: "country and radios, by index",
			cur:  &modelv1.WirelessConfig{Country: "US", Radios: []*modelv1.RadioConfig{radio}},
			des: &modelv1.WirelessConfig{Country: "RS", Radios: []*modelv1.RadioConfig{
				{Radio: 2, Enabled: ptr(false)},
				{Radio: 1, Enabled: ptr(false), Channel: ptr(int32(11)), WidthMhz: ptr(int32(40)), TxPowerDbm: ptr(int32(0))},
			}},
			want: []string{
				`WIFI_COUNTRY r0 "" country v0 "US">"RS"`,
				`RADIO_ENABLE r1 "" enabled v0 "enabled">"disabled"`,
				`RADIO_CHANNEL r1 "" channel v0 "auto">"11"`,
				`RADIO_WIDTH r1 "" width_mhz v0 "20">"40"`,
				`RADIO_TX_POWER r1 "" tx_power_dbm v0 "10">"auto"`,
				`RADIO_ENABLE r2 "" enabled v0 "enabled">"disabled"`,
			},
		},
		{
			name: "deletes first, then by radio and id",
			cur:  cfg(wlan(2, "gone", secOpen, ""), wlan(1, "gone", secWPA2, oldSecret), wlan(2, "b", secOpen, "")),
			des: cfg(
				wlan(2, "b", secOpen, ""),
				&modelv1.WlanConfig{Radio: 2, Id: "a", Ssid: "guest", Security: secWPA2, Passphrase: newSecret, Vlan: 20, Hidden: true, ClientIsolation: true},
				wlan(1, "z", secWPA3, newSecret),
			),
			want: []string{
				`WLAN_DELETE r1 "gone" wlan v0 "\"gone\" WPA2">""`,
				`WLAN_DELETE r2 "gone" wlan v0 "\"gone\" open">""`,
				`WLAN_CREATE r1 "z" wlan v0 "">"\"z\" WPA3"`,
				`WLAN_CREATE r2 "a" wlan v20 "">"\"guest\" WPA2, VLAN 20, hidden, client isolation"`,
			},
		},
		{
			name: "every setting",
			cur:  cfg(wlan(1, "a", secWPA2, oldSecret)),
			des:  cfg(&modelv1.WlanConfig{Radio: 1, Id: "a", Ssid: "new", Security: secMixed, Passphrase: newSecret, Vlan: 30, Hidden: true, ClientIsolation: true}),
			want: []string{
				`WLAN_SSID r1 "a" ssid v0 "a">"new"`,
				`WLAN_SECURITY r1 "a" security v0 "WPA2">"WPA2/WPA3"`,
				`WLAN_PASSPHRASE r1 "a" passphrase v0 "">""`,
				`WLAN_VLAN r1 "a" vlan v30 "untagged">"30"`,
				`WLAN_OPTION r1 "a" hidden v0 "disabled">"enabled"`,
				`WLAN_OPTION r1 "a" client_isolation v0 "disabled">"enabled"`,
			},
		},
		{
			name: "from open gives only the security change",
			cur:  cfg(wlan(1, "a", secOpen, "")),
			des:  cfg(wlan(1, "a", secWPA2, newSecret)),
			want: []string{`WLAN_SECURITY r1 "a" security v0 "open">"WPA2"`},
		},
		{
			name: "to open gives only the security change",
			cur:  cfg(wlan(1, "a", secWPA2, oldSecret)),
			des:  cfg(wlan(1, "a", secOpen, "")),
			want: []string{`WLAN_SECURITY r1 "a" security v0 "WPA2">"open"`},
		},
		{
			name: "a key that the driver cannot read is set",
			cur:  cfg(wlan(1, "a", secWPA2, "")),
			des:  cfg(wlan(1, "a", secWPA2, newSecret)),
			want: []string{`WLAN_PASSPHRASE r1 "a" passphrase v0 "">""`},
		},
		{
			name: "an empty list removes all",
			cur:  cfg(wlan(1, "a", secOpen, "")),
			des:  cfg(),
			want: []string{`WLAN_DELETE r1 "a" wlan v0 "\"a\" open">""`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Wireless(tc.cur, tc.des)
			if !slices.Equal(wlanSummary(got), tc.want) {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(wlanSummary(got), "\n"), strings.Join(tc.want, "\n"))
			}
			for _, c := range got {
				if s := c.String(); strings.Contains(s, oldSecret) || strings.Contains(s, newSecret) {
					t.Errorf("a change has a passphrase: %s", s)
				}
				if p := PortsTouched(c); len(p) != 0 {
					t.Errorf("%s touches ports %v", c.GetKind(), p)
				}
			}
		})
	}
}

func TestValidateWireless(t *testing.T) {
	info := func() *modelv1.WirelessInfo {
		return &modelv1.WirelessInfo{
			Radios: []*modelv1.RadioInfo{
				{Index: 1, Band: modelv1.WifiBand_WIFI_BAND_2G4, WidthsMhz: []int32{20, 40}, MinTxPowerDbm: 1, MaxTxPowerDbm: 20},
				{Index: 2, Band: modelv1.WifiBand_WIFI_BAND_5G, WidthsMhz: []int32{20, 40, 80}, MinTxPowerDbm: 1, MaxTxPowerDbm: 23},
				{Index: 3, Band: modelv1.WifiBand_WIFI_BAND_6G, WidthsMhz: []int32{20, 160}, MinTxPowerDbm: 1, MaxTxPowerDbm: 23},
			},
			Caps: &modelv1.WirelessCapabilities{
				MaxWlansPerRadio: 2, Wpa3: true, Vlan: true, Hidden: true, ClientIsolation: true,
				Channel: true, Width: true, TxPower: true, RadioEnable: true, Country: true,
			},
		}
	}
	// secret has a mark that no error text may have.
	const secret = "s3cr3t-passphrase"
	valid := func() *modelv1.WirelessConfig {
		return &modelv1.WirelessConfig{
			Country: "RS",
			Radios:  []*modelv1.RadioConfig{{Radio: 1}},
			Wlans:   []*modelv1.WlanConfig{{Radio: 1, Id: "w1", Ssid: "home", Security: secWPA2, Passphrase: secret}},
		}
	}
	type mod = func(*modelv1.WirelessCapabilities, *modelv1.WirelessConfig, *modelv1.WlanConfig)
	wl := func(f func(w *modelv1.WlanConfig)) mod {
		return func(_ *modelv1.WirelessCapabilities, _ *modelv1.WirelessConfig, w *modelv1.WlanConfig) { f(w) }
	}
	on6 := func(security modelv1.WlanSecurity, key string) mod {
		return wl(func(w *modelv1.WlanConfig) { w.Radio, w.Security, w.Passphrase = 3, security, key })
	}
	radio := func(f func(*modelv1.WirelessCapabilities, *modelv1.RadioConfig)) mod {
		return func(c *modelv1.WirelessCapabilities, cfg *modelv1.WirelessConfig, _ *modelv1.WlanConfig) {
			f(c, cfg.Radios[0])
		}
	}
	add := func(ws ...*modelv1.WlanConfig) mod {
		return func(_ *modelv1.WirelessCapabilities, c *modelv1.WirelessConfig, _ *modelv1.WlanConfig) {
			c.Wlans = append(c.Wlans, ws...)
		}
	}
	other := func(radio int32, id string) *modelv1.WlanConfig {
		return &modelv1.WlanConfig{Radio: radio, Id: id, Ssid: id, Security: secOpen}
	}
	cases := []struct {
		name string
		mod  mod
		want string // empty: valid
	}{
		{name: "valid", mod: wl(func(*modelv1.WlanConfig) {})},
		{name: "open", mod: wl(func(w *modelv1.WlanConfig) { w.Security, w.Passphrase = secOpen, "" })},
		{name: "64 hex digits", mod: wl(func(w *modelv1.WlanConfig) { w.Passphrase = strings.Repeat("aF09", 16) })},
		{name: "63 characters", mod: wl(func(w *modelv1.WlanConfig) { w.Passphrase = strings.Repeat("~", 63) })},
		{name: "same id on two radios", mod: add(other(2, "w1"))},
		{name: "no radio", mod: wl(func(w *modelv1.WlanConfig) { w.Radio = 4 }), want: `WLAN "w1" on radio 4: the radio does not exist`},
		{name: "duplicate", mod: add(other(1, "w1")), want: "listed twice"},
		{name: "too many", mod: add(other(1, "w2"), other(1, "w3")), want: "the radio can have 2 WLANs"},
		{name: "no id", mod: wl(func(w *modelv1.WlanConfig) { w.Id = "" }), want: "the id must have"},
		{name: "id with a quote and a new line", mod: wl(func(w *modelv1.WlanConfig) { w.Id = "a'\nb" }), want: "the id must have"},
		{name: "long id", mod: wl(func(w *modelv1.WlanConfig) { w.Id = strings.Repeat("b", 33) }), want: "the id must have"},
		{name: "WPA2 on 6 GHz", mod: on6(secWPA2, secret), want: "6 GHz needs WPA3"},
		{name: "open on 6 GHz", mod: on6(secOpen, ""), want: "6 GHz needs WPA3"},
		{name: "WPA3 on 6 GHz", mod: on6(secWPA3, secret)},
		{name: "no ssid", mod: wl(func(w *modelv1.WlanConfig) { w.Ssid = "" }), want: "SSID"},
		{name: "long ssid", mod: wl(func(w *modelv1.WlanConfig) { w.Ssid = strings.Repeat("č", 17) }), want: "SSID"},
		{name: "control character", mod: wl(func(w *modelv1.WlanConfig) { w.Ssid = "a\nb" }), want: "SSID"},
		{name: "unknown security", mod: wl(func(w *modelv1.WlanConfig) { w.Security = 0 }), want: "unknown security"},
		{name: "future security", mod: wl(func(w *modelv1.WlanConfig) { w.Security = 99 }), want: "unknown security"},
		{name: "open with a key", mod: wl(func(w *modelv1.WlanConfig) { w.Security = secOpen }), want: "cannot have a passphrase"},
		{name: "no key", mod: wl(func(w *modelv1.WlanConfig) { w.Passphrase = "" }), want: "8 to 63"},
		{name: "short key", mod: wl(func(w *modelv1.WlanConfig) { w.Passphrase = "s3cr3t" }), want: "8 to 63"},
		{name: "64 characters", mod: wl(func(w *modelv1.WlanConfig) { w.Passphrase = secret + strings.Repeat("x", 47) }), want: "8 to 63"},
		{name: "key with a newline", mod: wl(func(w *modelv1.WlanConfig) { w.Passphrase = secret + "\n" }), want: "8 to 63"},
		{name: "hex key with WPA3", mod: wl(func(w *modelv1.WlanConfig) { w.Security, w.Passphrase = secWPA3, strings.Repeat("a", 64) }), want: "8 to 63"},
		{name: "hex key with mixed mode", mod: wl(func(w *modelv1.WlanConfig) { w.Security, w.Passphrase = secMixed, strings.Repeat("a", 64) }), want: "8 to 63"},
		{name: "vlan 4095", mod: wl(func(w *modelv1.WlanConfig) { w.Vlan = 4095 }), want: "VLAN 4095"},
		{name: "negative vlan", mod: wl(func(w *modelv1.WlanConfig) { w.Vlan = -1 }), want: "VLAN -1"},
		{name: "no wpa3", mod: func(c *modelv1.WirelessCapabilities, _ *modelv1.WirelessConfig, w *modelv1.WlanConfig) {
			c.Wpa3, w.Security = false, secMixed
		}, want: "WPA3"},
		{name: "no vlan", mod: func(c *modelv1.WirelessCapabilities, _ *modelv1.WirelessConfig, w *modelv1.WlanConfig) {
			c.Vlan, w.Vlan = false, 5
		}, want: "into a VLAN"},
		{name: "no hidden", mod: func(c *modelv1.WirelessCapabilities, _ *modelv1.WirelessConfig, w *modelv1.WlanConfig) {
			c.Hidden, w.Hidden = false, true
		}, want: "hide"},
		{name: "no isolation", mod: func(c *modelv1.WirelessCapabilities, _ *modelv1.WirelessConfig, w *modelv1.WlanConfig) {
			c.ClientIsolation, w.ClientIsolation = false, true
		}, want: "isolate"},
		{name: "vlan of a network", mod: func(c *modelv1.WirelessCapabilities, _ *modelv1.WirelessConfig, w *modelv1.WlanConfig) {
			c.VlanIds, w.Vlan = []int32{0, 20}, 20
		}},
		{name: "vlan without a network", mod: func(c *modelv1.WirelessCapabilities, _ *modelv1.WirelessConfig, w *modelv1.WlanConfig) {
			c.VlanIds, w.Vlan = []int32{0, 20}, 30
		}, want: "no network for VLAN 30"},
		{name: "no untagged network", mod: func(c *modelv1.WirelessCapabilities, _ *modelv1.WirelessConfig, _ *modelv1.WlanConfig) {
			c.VlanIds = []int32{20}
		}, want: "no network for VLAN 0"},
		{name: "a list does not allow VLANs without the capability", mod: func(c *modelv1.WirelessCapabilities, _ *modelv1.WirelessConfig, w *modelv1.WlanConfig) {
			c.Vlan, c.VlanIds, w.Vlan = false, []int32{0, 20}, 20
		}, want: "into a VLAN"},
		{name: "lower-case country", mod: func(_ *modelv1.WirelessCapabilities, c *modelv1.WirelessConfig, _ *modelv1.WlanConfig) {
			c.Country = "rs"
		}, want: "country"},
		{name: "long country", mod: func(_ *modelv1.WirelessCapabilities, c *modelv1.WirelessConfig, _ *modelv1.WlanConfig) {
			c.Country = "SRB"
		}, want: "country"},
		{name: "unknown radio", mod: func(_ *modelv1.WirelessCapabilities, c *modelv1.WirelessConfig, _ *modelv1.WlanConfig) {
			c.Radios[0].Radio = 0
		}, want: "radio 0 does not exist"},
		{name: "radio twice", mod: func(_ *modelv1.WirelessCapabilities, c *modelv1.WirelessConfig, _ *modelv1.WlanConfig) {
			c.Radios = append(c.Radios, proto.CloneOf(c.Radios[0]))
		}, want: "listed twice"},
		{name: "all radio settings", mod: radio(func(_ *modelv1.WirelessCapabilities, r *modelv1.RadioConfig) {
			r.Enabled, r.Channel, r.WidthMhz, r.TxPowerDbm = proto.Bool(true), proto.Int32(13), proto.Int32(40), proto.Int32(20)
		})},
		{name: "automatic channel and power", mod: radio(func(_ *modelv1.WirelessCapabilities, r *modelv1.RadioConfig) {
			r.Channel, r.TxPowerDbm = proto.Int32(0), proto.Int32(0)
		})},
		{name: "channel of another band", mod: radio(func(_ *modelv1.WirelessCapabilities, r *modelv1.RadioConfig) {
			r.Channel = proto.Int32(36)
		}), want: "radio 1: channel 36 is not in the band"},
		{name: "channel that does not exist", mod: radio(func(_ *modelv1.WirelessCapabilities, r *modelv1.RadioConfig) {
			r.Radio, r.Channel = 2, proto.Int32(38)
		}), want: "radio 2: channel 38"},
		{name: "channel between the 5 GHz ranges", mod: radio(func(_ *modelv1.WirelessCapabilities, r *modelv1.RadioConfig) {
			r.Radio, r.Channel = 2, proto.Int32(68)
		}), want: "radio 2: channel 68"},
		{name: "last channel before the gap", mod: radio(func(_ *modelv1.WirelessCapabilities, r *modelv1.RadioConfig) {
			r.Radio, r.Channel, r.WidthMhz = 2, proto.Int32(64), proto.Int32(80)
		})},
		{name: "channel 96", mod: radio(func(_ *modelv1.WirelessCapabilities, r *modelv1.RadioConfig) {
			r.Radio, r.Channel = 2, proto.Int32(96)
		}), want: "radio 2: channel 96"},
		{name: "width that the channel cannot have", mod: radio(func(_ *modelv1.WirelessCapabilities, r *modelv1.RadioConfig) {
			r.Radio, r.Channel, r.WidthMhz = 3, proto.Int32(233), proto.Int32(160)
		}), want: "channel 233 cannot have the width 160 MHz"},
		{name: "negative channel", mod: radio(func(_ *modelv1.WirelessCapabilities, r *modelv1.RadioConfig) {
			r.Channel = proto.Int32(-1)
		}), want: "channel -1"},
		{name: "width", mod: radio(func(_ *modelv1.WirelessCapabilities, r *modelv1.RadioConfig) {
			r.WidthMhz = proto.Int32(80)
		}), want: "channel width 80 MHz"},
		{name: "too much power", mod: radio(func(_ *modelv1.WirelessCapabilities, r *modelv1.RadioConfig) {
			r.TxPowerDbm = proto.Int32(21)
		}), want: "TX power 21 dBm"},
		{name: "no radio enable", mod: radio(func(c *modelv1.WirelessCapabilities, r *modelv1.RadioConfig) {
			c.RadioEnable, r.Enabled = false, proto.Bool(true)
		}), want: "on or off"},
		{name: "no channel", mod: radio(func(c *modelv1.WirelessCapabilities, r *modelv1.RadioConfig) {
			c.Channel, r.Channel = false, proto.Int32(0)
		}), want: "set the channel"},
		{name: "no width", mod: radio(func(c *modelv1.WirelessCapabilities, r *modelv1.RadioConfig) {
			c.Width, r.WidthMhz = false, proto.Int32(20)
		}), want: "set the channel width"},
		{name: "no power", mod: radio(func(c *modelv1.WirelessCapabilities, r *modelv1.RadioConfig) {
			c.TxPower, r.TxPowerDbm = false, proto.Int32(0)
		}), want: "set the TX power"},
		{name: "no country", mod: func(caps *modelv1.WirelessCapabilities, c *modelv1.WirelessConfig, _ *modelv1.WlanConfig) {
			caps.Country, c.Country = false, "RS"
		}, want: "cannot change the country"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			i, c := info(), valid()
			tc.mod(i.Caps, c, c.Wlans[0])
			err := ValidateWireless(i, c)
			switch {
			case tc.want == "" && err != nil:
				t.Errorf("valid config refused: %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Errorf("want an error with %q, got %v", tc.want, err)
			case err != nil && (strings.Contains(err.Error(), "s3cr3t") || strings.Contains(err.Error(), "aaaaaaaa")):
				t.Errorf("the error has the passphrase: %v", err)
			}
		})
	}
}

func TestWidthFits(t *testing.T) {
	g2, g5, g6 := modelv1.WifiBand_WIFI_BAND_2G4, modelv1.WifiBand_WIFI_BAND_5G, modelv1.WifiBand_WIFI_BAND_6G
	for _, tc := range []struct {
		band      modelv1.WifiBand
		ch, width int32
		want      bool
	}{
		{g2, 13, 40, true},
		{g2, 14, 20, true},
		{g2, 14, 40, false},
		{g5, 36, 160, true},
		{g5, 64, 160, true},
		{g5, 128, 160, true},
		{g5, 132, 160, false},
		{g5, 144, 80, true},
		{g5, 144, 160, false},
		{g5, 149, 160, true},
		{g5, 177, 160, true},
		{g6, 221, 160, true},
		{g6, 225, 160, false},
		{g6, 197, 320, true},
		{g6, 225, 320, false},
		{g6, 229, 40, true},
		{g6, 233, 20, true},
		{g6, 233, 40, false},
	} {
		if got := WidthFits(tc.band, tc.ch, tc.width); got != tc.want {
			t.Errorf("%s channel %d width %d: %v, want %v", tc.band, tc.ch, tc.width, got, tc.want)
		}
	}
}
