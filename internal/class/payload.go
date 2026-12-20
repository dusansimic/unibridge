// SPDX-License-Identifier: BSD-2-Clause

package class

import (
	"fmt"
	"slices"
	"sort"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// Bits of port_table[].speed_caps, as the controller reads them.
const (
	speedCapFull10   = 2
	speedCapFull100  = 8
	speedCapFull1000 = 32
	speedCapFull2G5  = 64
	speedCapFull5G   = 128
	speedCapFull10G  = 256
	speedCapAutoNeg  = 1048576
)

// Bits of switch_caps.feature_caps and switch_caps.vlan_caps.
const (
	swCapIGMPSnooping = 1 << 8
	swCapLACP         = 1 << 13

	vlanCapAccess  = 2
	vlanCapTagging = 4
)

// Facts about the supported device that the capability message has no field
// for: the TL-SG108E has one mirror session and two aggregation groups.
const (
	maxMirrorSessions    = 1
	maxAggregateSessions = 2
)

const (
	defaultMedia = "GE"
	uplinkIfName = "eth0"
)

// FillSwitch adds switch fields to an inform payload map: port_table,
// ethernet_table, if_table, uplink, switch_caps and, always together,
// udapi_version and udapi_caps. info and snap are in DEVICE port indices; the
// output is in UniFi indices (1..PortMap.ProfilePorts). Profile ports with no
// device port are reported down and disabled. snap may be nil: then all ports
// are reported down. Entries that m already holds for a port (from the
// descriptor) are the base, so fields like ifname stay; live fields are
// written over them. If the capabilities have no byte counters, the byte
// counters are 0: the bridge does not estimate them.
func FillSwitch(m map[string]any, uc UnitContext, info *modelv1.SwitchInfo, snap *modelv1.SwitchSnapshot) {
	if m == nil {
		return
	}
	caps := uc.Caps
	pm := uc.PortMap
	live := map[int32]*modelv1.PortState{}
	for _, p := range snap.GetPorts() {
		live[p.GetIndex()] = p
	}
	infoPorts := map[int32]*modelv1.PortInfo{}
	for _, p := range info.GetPorts() {
		infoPorts[p.GetIndex()] = p
	}
	cur := currentPortConfig(snap)
	lagOf := map[int32]int32{}
	for _, l := range snap.GetConfig().GetLags() {
		for _, p := range l.GetPorts() {
			lagOf[p] = l.GetId()
		}
	}
	macs := macTables(uc, snap)
	base := baseEntries(m["port_table"])

	table := make([]map[string]any, 0, pm.ProfilePorts)
	var uplinkEntry map[string]any
	for idx := int32(1); idx <= pm.ProfilePorts; idx++ {
		e := base[idx]
		if e == nil {
			e = map[string]any{}
		}
		dev, mapped := pm.ToDevice[idx]
		ps := live[dev]
		if !mapped {
			ps = nil
		}
		fillPort(e, idx, uc, infoPorts[dev], ps, cur[dev], macs[idx])
		if mapped && lagOf[dev] != 0 {
			e["op_mode"], e["aggregated_by"], e["lag_member"] = "aggregate", true, true
		}
		if idx == pm.Uplink {
			uplinkEntry = e
		}
		table = append(table, e)
	}
	m["port_table"] = table

	mac, _ := m["mac"].(string)
	m["ethernet_table"] = []map[string]any{{
		"mac":      mac,
		"name":     uplinkIfName,
		"num_port": int(pm.ProfilePorts),
	}}

	// uplink is the NAME of an interface in if_table; the controller builds
	// its uplink record from the matching if_table entry.
	m["uplink"] = uplinkIfName
	m["if_table"] = []map[string]any{ifEntry(m, uplinkEntry, pm.ProfilePorts)}

	m["switch_caps"] = switchCaps(caps)

	// udapi_version and udapi_caps go out together or not at all: a bare
	// udapi_caps makes the controller drop the whole capability update.
	_, hasVer := m["udapi_version"]
	_, hasCaps := m["udapi_caps"]
	switch {
	case hasVer && !hasCaps:
		m["udapi_caps"] = 0
	case !hasVer && hasCaps:
		delete(m, "udapi_caps")
	}
}

// baseEntries indexes an existing port_table value by port_idx.
func baseEntries(v any) map[int32]map[string]any {
	out := map[int32]map[string]any{}
	var rows []map[string]any
	switch t := v.(type) {
	case []map[string]any:
		rows = t
	case []any:
		for _, r := range t {
			if row, ok := r.(map[string]any); ok {
				rows = append(rows, row)
			}
		}
	}
	for _, r := range rows {
		var idx int32
		switch n := r["port_idx"].(type) {
		case int:
			idx = int32(n)
		case int32:
			idx = n
		case int64:
			idx = int32(n)
		case float64:
			idx = int32(n)
		}
		if idx > 0 {
			cp := make(map[string]any, len(r))
			for k, val := range r {
				cp[k] = val
			}
			out[idx] = cp
		}
	}
	return out
}

func currentPortConfig(snap *modelv1.SwitchSnapshot) map[int32]*modelv1.PortConfig {
	out := map[int32]*modelv1.PortConfig{}
	for _, pc := range snap.GetConfig().GetPorts() {
		out[pc.GetIndex()] = pc
	}
	return out
}

// macTables groups snapshot FDB entries by UniFi port. It is empty unless
// the device reports an FDB.
func macTables(uc UnitContext, snap *modelv1.SwitchSnapshot) map[int32][]map[string]any {
	out := map[int32][]map[string]any{}
	if !uc.Caps.GetFdb() {
		return out
	}
	toUnifi := reverseMap(uc.PortMap)
	for _, f := range snap.GetFdb() {
		u, ok := toUnifi[f.GetPort()]
		if !ok {
			continue
		}
		out[u] = append(out[u], map[string]any{
			"mac": f.GetMac(), "vlan": int(f.GetVlan()), "age": 0, "uptime": 0, "static": false,
		})
	}
	for _, rows := range out {
		sort.Slice(rows, func(i, j int) bool { return rows[i]["mac"].(string) < rows[j]["mac"].(string) })
	}
	return out
}

func reverseMap(pm PortMap) map[int32]int32 {
	out := make(map[int32]int32, len(pm.ToDevice))
	for u, d := range pm.ToDevice {
		out[d] = u
	}
	return out
}

// fillPort writes one port_table entry. ps is nil for a profile port with no
// live state (unmapped, or no snapshot): the port is down and disabled.
func fillPort(e map[string]any, idx int32, uc UnitContext, info *modelv1.PortInfo, ps *modelv1.PortState, cfg *modelv1.PortConfig, macs []map[string]any) {
	caps := uc.Caps
	e["port_idx"] = int(idx)
	if _, ok := e["ifname"]; !ok {
		e["ifname"] = fmt.Sprintf("eth%d", idx)
	}
	name, _ := e["name"].(string)
	if name == "" {
		name = fmt.Sprintf("Port %d", idx)
	}
	if caps.GetPortNames() && cfg.GetName() != "" {
		name = cfg.GetName()
	}
	e["name"] = name

	media := defaultMedia
	if v, ok := e["media"].(string); ok && v != "" {
		media = v
	}
	if info.GetMedia() != "" {
		media = info.GetMedia()
	}
	e["media"] = media
	e["poe_caps"] = 0
	e["port_poe"] = false
	e["poe_enable"] = false
	e["is_uplink"] = idx == uc.PortMap.Uplink
	if sc := speedCaps(info.GetSpeedCapsMbps()); sc != 0 {
		e["speed_caps"] = sc
	}

	counters := []string{
		"rx_bytes", "tx_bytes", "rx_packets", "tx_packets", "rx_errors", "tx_errors",
		"rx_dropped", "tx_dropped", "rx_multicast", "tx_multicast", "rx_broadcast", "tx_broadcast",
	}
	for _, k := range counters {
		e[k] = uint64(0)
	}
	e["rx_bytes-r"], e["tx_bytes-r"], e["bytes-r"] = 0, 0, 0
	e["flowctrl_rx"], e["flowctrl_tx"] = false, false
	e["jumbo"] = false
	e["stp_pathcost"] = 0
	e["anomalies"] = 0
	e["op_mode"], e["aggregated_by"] = "switch", false
	e["mac_table"] = []map[string]any{}
	e["mac_table_count"] = 0

	if ps == nil {
		e["enable"], e["up"] = false, false
		e["speed"], e["full_duplex"] = 0, false
		e["autoneg"] = true
		e["stp_state"] = "disabled"
		return
	}

	up := ps.GetLinkUp() && ps.GetEnabled()
	e["enable"] = ps.GetEnabled()
	e["up"] = up
	speed := 0
	if up {
		speed = int(ps.GetSpeedMbps())
	}
	e["speed"] = speed
	e["full_duplex"] = up && ps.GetFullDuplex()
	e["autoneg"] = cfg == nil || cfg.GetSpeedMbps() == 0
	e["rx_packets"], e["tx_packets"] = ps.GetRxPackets(), ps.GetTxPackets()
	e["rx_errors"], e["tx_errors"] = ps.GetRxErrors(), ps.GetTxErrors()
	if caps.GetByteCounters() {
		e["rx_bytes"], e["tx_bytes"] = ps.GetRxBytes(), ps.GetTxBytes()
	}
	if up {
		e["stp_state"] = "forwarding"
		e["satisfaction"] = 100
	} else {
		e["stp_state"] = "disabled"
	}
	if len(macs) > 0 {
		e["mac_table"] = macs
		e["mac_table_count"] = len(macs)
	}
}

// speedCaps renders the speed_caps bitmap from a list of full-duplex speeds.
// It is 0 (and omitted) when the port lists no speed.
func speedCaps(mbps []int32) int {
	bits := 0
	for _, s := range mbps {
		switch s {
		case 10:
			bits |= speedCapFull10
		case 100:
			bits |= speedCapFull100
		case 1000:
			bits |= speedCapFull1000
		case 2500:
			bits |= speedCapFull2G5
		case 5000:
			bits |= speedCapFull5G
		case 10000:
			bits |= speedCapFull10G
		}
	}
	if bits == 0 {
		return 0
	}
	return bits | speedCapAutoNeg
}

// ifEntry builds the if_table row of the management interface. It copies the
// row m already holds (IP, netmask) and takes link state and counters from
// the uplink port entry. Without an uplink port the interface is down.
func ifEntry(m map[string]any, uplink map[string]any, ports int32) map[string]any {
	e := map[string]any{}
	switch rows := m["if_table"].(type) {
	case []map[string]any:
		for _, r := range rows {
			if r["name"] == uplinkIfName {
				for k, v := range r {
					e[k] = v
				}
			}
		}
	}
	mac, _ := m["mac"].(string)
	e["name"] = uplinkIfName
	e["mac"] = mac
	if ip, ok := m["ip"]; ok {
		if _, has := e["ip"]; !has {
			e["ip"] = ip
		}
	}
	e["num_port"] = int(ports)
	if _, ok := e["time_delta"]; !ok {
		e["time_delta"] = 10.0
	}
	for _, k := range []string{
		"up", "enable", "speed", "full_duplex", "rx_bytes", "tx_bytes", "rx_packets", "tx_packets",
		"rx_dropped", "tx_dropped", "rx_errors", "tx_errors", "rx_multicast",
	} {
		if uplink != nil {
			e[k] = uplink[k]
			continue
		}
		switch k {
		case "up", "enable", "full_duplex":
			e[k] = false
		default:
			e[k] = 0
		}
	}
	return e
}

// switchCaps renders switch_caps from the capabilities. Only features the
// device really honors are claimed.
func switchCaps(c *modelv1.Capabilities) map[string]any {
	feat := 0
	if c.GetLacp() {
		feat |= swCapLACP
	}
	if c.GetIgmpGlobal() {
		feat |= swCapIGMPSnooping
	}
	vlan := 0
	if c.GetVlan_8021Q() {
		vlan = vlanCapAccess | vlanCapTagging
	}
	mirror, agg := 0, 0
	if c.GetMirror() {
		mirror = maxMirrorSessions
	}
	if c.GetLagStatic() || c.GetLacp() {
		agg = maxAggregateSessions
	}
	return map[string]any{
		"feature_caps":           feat,
		"max_mirror_sessions":    mirror,
		"max_aggregate_sessions": agg,
		"vlan_caps":              vlan,
		"stp_caps":               0,
		"storm_control_caps":     0,
		"igmp_snoop_caps":        0,
	}
}

// CommitErrorsValue returns the value for the top-level "commit_errors" inform
// key: a list of {key, message} objects, in the given order. It returns nil
// for no errors; the caller must then leave the key out, because the
// controller tests only for the presence of commit_errors.
func CommitErrorsValue(errs []CommitError) any {
	if len(errs) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(errs))
	for _, e := range slices.Clone(errs) {
		out = append(out, map[string]any{"key": e.Key, "message": e.Message})
	}
	return out
}
