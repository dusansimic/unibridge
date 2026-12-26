// SPDX-License-Identifier: BSD-2-Clause

package class

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

func TestFillAccessPoint(t *testing.T) {
	snap := &modelv1.WirelessSnapshot{
		Config: &modelv1.WirelessConfig{Country: "US", Wlans: []*modelv1.WlanConfig{{Radio: 1, Id: "b", Passphrase: fakeKey}}},
		Radios: []*modelv1.RadioState{{Index: 1, Up: true, Channel: 6, WidthMhz: 20, TxPowerDbm: 20, NoiseDbm: -90}},
		Wlans: []*modelv1.WlanState{
			{Radio: 1, Id: "b", Ssid: "home", Bssid: "02:00:00:00:01:01", Up: true, RxBytes: 7},
			{Radio: 1, Id: "a", Ssid: "guests", Bssid: "02:00:00:00:01:00"},
			{Radio: 1, Ssid: "made by hand", Bssid: "02:00:00:00:01:02", Up: true}, // no id: not shown
			{Radio: 2, Id: "b", Ssid: "home", Bssid: "02:00:00:00:02:00", Up: true},
		},
		Clients: []*modelv1.WirelessClient{
			{Mac: "02:00:00:00:03:02", Radio: 1, WlanId: "b", SignalDbm: -50, NoiseDbm: -90, Authorized: true},
			{Mac: "02:00:00:00:03:01", Radio: 1, WlanId: "b", SignalDbm: -100},
		},
	}
	uc := apUC()
	m := map[string]any{"mac": "02:00:00:00:00:01", "ip": "192.0.2.10"}
	FillAccessPoint(m, uc, uc.Wireless, snap)

	var vaps []string
	for _, v := range m["vap_table"].([]map[string]any) {
		vaps = append(vaps, fmt.Sprint(v["name"], " ", v["id"], " ", v["radio"], " ", v["state"], " ", v["num_sta"]))
	}
	if got, want := strings.Join(vaps, "; "), "ra0 a ng INIT 0; ra1 b ng RUN 2; rai0 b na RUN 0"; got != want {
		t.Errorf("vap_table %q, want %q", got, want)
	}
	sta := m["vap_table"].([]map[string]any)[1]["sta_table"].([]map[string]any)
	if sta[0]["mac"] != "02:00:00:00:03:01" || sta[0]["rssi"] != 0 || sta[1]["rssi"] != 40 || sta[1]["channel"] != 6 {
		t.Errorf("sta_table %v", sta)
	}
	// Without these bits the controller leaves out open and WPA3 WLANs.
	radios := m["radio_table"].([]map[string]any)
	if m["wifi_caps"] != 0x22000 || radios[0]["radio_caps2"] != 1 || radios[0]["name"] != "ra0" || radios[1]["name"] != "rai0" {
		t.Errorf("wifi_caps %v, radio_table %v", m["wifi_caps"], radios)
	}
	if m["country_code"] != 840 || m["num_sta"] != 2 || m["uplink"] != "eth0" {
		t.Errorf("country_code %v num_sta %v uplink %v", m["country_code"], m["num_sta"], m["uplink"])
	}
	b, err := json.Marshal(m)
	if err != nil || strings.Contains(string(b), fakeKey) || strings.Contains(string(b), "made by hand") {
		t.Fatalf("payload %s %v", b, err)
	}

	// Without a snapshot the radios are known, and there is no WLAN.
	m = map[string]any{"vap_table": []any{"echo"}}
	uc.Wireless.Caps.Wpa3 = false
	FillAccessPoint(m, uc, uc.Wireless, nil)
	if len(m["vap_table"].([]map[string]any)) != 0 || len(m["radio_table"].([]map[string]any)) != 2 || m["wifi_caps"] != 0x2000 {
		t.Fatalf("payload %v", m)
	}
}
