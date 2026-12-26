// SPDX-License-Identifier: BSD-2-Clause

package class

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"

	"oddparts.dev/unifi-emu/catalog/capbits"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// Fixed values of the access point tables.
const (
	// radioCapsWPA3 is the bit of radio_caps2 without which the controller leaves out WPA3-only WLANs.
	radioCapsWPA3 = 1
	// staStateConnected is the state of a connected client.
	staStateConnected = 15
	// defaultNoise makes an rssi from a signal when the noise is not known.
	defaultNoise = -95
	uplinkSpeed  = 1000
)

// FillAccessPoint adds the access point fields to an inform payload map: radio_table, radio_table_stats, wifi_caps,
// vap_table with its clients, country_code, num_sta, uplink, ethernet_table and if_table. It writes over the
// defaults of the emulator. info and snap have DEVICE radio numbers. snap may be nil: then no WLAN is reported. WLANs
// that unibridge did not make are not shown. No value comes from a passphrase.
func FillAccessPoint(m map[string]any, uc UnitContext, info *modelv1.WirelessInfo, snap *modelv1.WirelessSnapshot) {
	if m == nil {
		return
	}
	infos := map[int32]*modelv1.RadioInfo{}
	for _, r := range info.GetRadios() {
		infos[r.GetIndex()] = r
	}
	states := map[int32]*modelv1.RadioState{}
	for _, r := range snap.GetRadios() {
		states[r.GetIndex()] = r
	}
	configs := map[int32]*modelv1.RadioConfig{}
	for _, r := range snap.GetConfig().GetRadios() {
		configs[r.GetRadio()] = r
	}

	wlans := map[int32][]*modelv1.WlanState{}
	for _, w := range snap.GetWlans() {
		if w.GetId() != "" { // without an id, the controller drops the row
			wlans[w.GetRadio()] = append(wlans[w.GetRadio()], w)
		}
	}
	clients := map[[2]string][]*modelv1.WirelessClient{}
	for _, c := range snap.GetClients() {
		k := [2]string{strconv.Itoa(int(c.GetRadio())), c.GetWlanId()}
		clients[k] = append(clients[k], c)
	}

	base := radioRows(m["radio_table"])
	radioTable := []map[string]any{}
	stats := []map[string]any{}
	vaps := []map[string]any{}
	total := 0
	for _, r := range uc.Radios {
		ri, state, cfg := infos[r.Index], states[r.Index], configs[r.Index]
		e := base[r.Name]
		if e == nil {
			e = map[string]any{}
		}
		e["name"], e["radio"] = r.Name, r.Code
		e["min_txpower"], e["max_txpower"] = int(ri.GetMinTxPowerDbm()), int(ri.GetMaxTxPowerDbm())
		e["nss"] = int(ri.GetNss())
		e["radio_caps"] = 0
		e["radio_caps2"] = 0
		if info.GetCaps().GetWpa3() {
			e["radio_caps2"] = radioCapsWPA3
		}
		e["tx_power_mode"] = "auto"
		if cfg.GetTxPowerDbm() != 0 {
			e["tx_power_mode"] = "custom"
		}
		if ch := cmp.Or(state.GetChannel(), cfg.GetChannel()); ch != 0 {
			e["channel"] = int(ch)
		}
		if width := cmp.Or(state.GetWidthMhz(), cfg.GetWidthMhz()); width != 0 {
			e["ht"] = strconv.Itoa(int(width))
		}
		if p := state.GetTxPowerDbm(); p != 0 {
			e["tx_power"] = int(p)
		}
		radioTable = append(radioTable, e)

		list := wlans[r.Index]
		slices.SortStableFunc(list, func(a, b *modelv1.WlanState) int { return cmp.Compare(a.GetId(), b.GetId()) })
		sta := 0
		for i, w := range list {
			rows := staTable(clients[[2]string{strconv.Itoa(int(r.Index)), w.GetId()}], e["channel"])
			sta += len(rows)
			vap := map[string]any{
				"essid": w.GetSsid(), "bssid": w.GetBssid(), "id": w.GetId(), "t": "vap", "usage": "user",
				"name": strings.TrimSuffix(r.Name, "0") + strconv.Itoa(i), "radio": r.Code, "radio_name": r.Name,
				"up": w.GetUp(), "state": "INIT", "num_sta": len(rows), "sta_table": rows,
				"rx_bytes": w.GetRxBytes(), "tx_bytes": w.GetTxBytes(),
				"rx_packets": w.GetRxPackets(), "tx_packets": w.GetTxPackets(),
			}
			if w.GetUp() {
				vap["state"] = "RUN"
			}
			copyKnown(vap, e, "channel", "tx_power")
			if ht, ok := e["ht"].(string); ok {
				if bw, err := strconv.Atoi(ht); err == nil {
					vap["bw"] = bw
				}
			}
			vaps = append(vaps, vap)
		}
		total += sta

		s := map[string]any{
			"name": r.Name, "radio": r.Code, "num_sta": sta, "user-num_sta": sta, "guest-num_sta": 0,
		}
		copyKnown(s, e, "channel", "tx_power")
		if state != nil && state.UtilizationPercent != nil {
			s["cu_total"] = int(state.GetUtilizationPercent())
		}
		if n := state.GetNoiseDbm(); n != 0 {
			s["noise"] = int(n)
		}
		stats = append(stats, s)
	}
	m["radio_table"], m["radio_table_stats"], m["vap_table"] = radioTable, stats, vaps
	m["num_sta"] = total

	wifiCaps := capbits.WiFiCapOpenHostapd // without it, open WLANs arrive with aaa disabled
	if info.GetCaps().GetWpa3() {
		wifiCaps |= capbits.WiFiCapWPA3
	}
	m["wifi_caps"] = wifiCaps
	if n := numericCountry(snap.GetConfig().GetCountry()); n != 0 {
		m["country_code"] = n
	}
	fillAPUplink(m)
}

// copyKnown copies the keys that from has.
func copyKnown(to, from map[string]any, keys ...string) {
	for _, k := range keys {
		if v, ok := from[k]; ok {
			to[k] = v
		}
	}
}

// radioRows indexes the radio_table rows of the emulator by name.
func radioRows(v any) map[string]map[string]any {
	out := map[string]map[string]any{}
	rows, _ := v.([]map[string]any)
	for _, r := range rows {
		if name, ok := r["name"].(string); ok {
			out[name] = maps.Clone(r)
		}
	}
	return out
}

func staTable(clients []*modelv1.WirelessClient, channel any) []map[string]any {
	rows := []map[string]any{}
	for _, c := range clients {
		noise := cmp.Or(c.GetNoiseDbm(), defaultNoise)
		row := map[string]any{
			"mac": c.GetMac(), "rssi": int(max(c.GetSignalDbm()-noise, 0)), "signal": int(c.GetSignalDbm()),
			"noise": int(noise), "tx_rate": int(c.GetTxRateKbps()), "rx_rate": int(c.GetRxRateKbps()),
			"rx_bytes": c.GetRxBytes(), "tx_bytes": c.GetTxBytes(),
			"rx_packets": c.GetRxPackets(), "tx_packets": c.GetTxPackets(),
			"uptime": c.GetConnectedSeconds(), "idletime": 0, "authorized": c.GetAuthorized(),
			"state": staStateConnected, "ccq": 0,
		}
		if channel != nil {
			row["channel"] = channel
		}
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b map[string]any) int { return cmp.Compare(a["mac"].(string), b["mac"].(string)) })
	return rows
}

// fillAPUplink reports the wired uplink eth0 as up: the controller builds the uplink record from it.
func fillAPUplink(m map[string]any) {
	mac, _ := m["mac"].(string)
	row := map[string]any{
		"name": uplinkIfName, "mac": mac, "num_port": 1, "up": true, "enable": true, "speed": uplinkSpeed, "full_duplex": true,
		"rx_bytes": 0, "tx_bytes": 0, "rx_packets": 0, "tx_packets": 0, "rx_dropped": 0, "tx_dropped": 0, "rx_errors": 0,
		"tx_errors": 0, "rx_multicast": 0, "time_delta": 10.0,
	}
	if ip, ok := m["ip"]; ok {
		row["ip"] = ip
	}
	m["uplink"] = uplinkIfName
	m["if_table"] = []map[string]any{row}
	m["ethernet_table"] = []map[string]any{{"mac": mac, "name": uplinkIfName, "num_port": 1}}
}
