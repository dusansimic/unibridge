// SPDX-License-Identifier: BSD-2-Clause

package mikrotik

import (
	"context"
	"math"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/types/known/timestamppb"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

type monitorRecord struct {
	ID         string `json:".id"`
	Rate       string `json:"rate"`
	FullDuplex string `json:"full-duplex"`
	Supported  string `json:"supported"`
}

// monitor reads live values of the ethernet interfaces, by their ID. It is a POST, but it changes nothing. It names
// the interfaces by ID: RouterOS reads a name like "1" as a position in its list, and finds no name with a quote.
func (t *Target) monitor(ctx context.Context, ifs []ifaceRecord, properties string) (map[string]monitorRecord, error) {
	ids := make([]string, len(ifs))
	for i, p := range ifs {
		ids[i] = p.ID
	}
	var list []monitorRecord
	body := map[string]string{"numbers": strings.Join(ids, ","), "once": "", ".proplist": ".id," + properties}
	if err := t.c.do(ctx, "POST", menuEthernet+"/monitor", body, &list); err != nil {
		return nil, err
	}
	out := make(map[string]monitorRecord, len(list))
	for _, m := range list {
		out[m.ID] = m
	}
	return out, nil
}

// linkSpeeds reads the supported link speeds of the ports, port 1 first. A CHR reports none.
func (t *Target) linkSpeeds(ctx context.Context, ports []ifaceRecord) ([][]int32, error) {
	mon, err := t.monitor(ctx, ports, "supported")
	if err != nil {
		return nil, err
	}
	out := make([][]int32, len(ports))
	for i, p := range ports {
		for _, mode := range splitList(mon[p.ID].Supported) {
			speed, _, _ := strings.Cut(mode, "-") // "10G-baseSR-LR"
			if mbps := parseMbps(speed); mbps > 0 {
				out[i] = append(out[i], mbps)
			}
		}
		slices.Sort(out[i])
		out[i] = slices.Compact(out[i])
	}
	return out, nil
}

// parseMbps reads "100Mbps", "2.5Gbps", "10M" or "1G". The result is 0 for another text.
func parseMbps(s string) int32 {
	s = strings.TrimSuffix(s, "bps")
	if len(s) < 2 {
		return 0
	}
	factor := map[byte]float64{'M': 1, 'G': 1000}[s[len(s)-1]]
	n, err := strconv.ParseFloat(s[:len(s)-1], 64)
	if err != nil || n < 0 || n*factor > math.MaxInt32 {
		return 0
	}
	return int32(n * factor)
}

// media is the port type, from the hardware name.
func media(name string) string {
	for _, m := range []struct{ prefix, media string }{
		{"sfp-sfpplus", "SFP+"}, {"sfp28", "SFP28"}, {"qsfp28", "QSFP28"}, {"qsfp", "SFP+"}, {"sfp", "SFP"},
	} {
		if strings.HasPrefix(name, m.prefix) {
			return m.media
		}
	}
	return "GE"
}

// SwitchInfo returns the port list and the capabilities.
func (t *Target) SwitchInfo(ctx context.Context, unit int32) (*modelv1.SwitchInfo, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	var ifs []ifaceRecord
	if err := t.c.get(ctx, menuInterface, ifaceProperties, &ifs); err != nil {
		return nil, t.wrap("switch info", err)
	}
	ports, err := t.findPorts(ifs)
	if err != nil {
		return nil, t.wrap("switch info", err)
	}
	info := &modelv1.SwitchInfo{
		PortCount: int32(len(ports)),
		Caps: &modelv1.Capabilities{
			Vlan_8021Q:     true,
			VlanMax:        maxVLAN,
			VlanIdMax:      maxVLAN,
			Pvid:           true,
			PortEnable:     true,
			ByteCounters:   true,
			PortNoVlan:     true,
			PortTaggedOnly: true, // frame-types=admit-only-vlan-tagged
		},
	}
	for i, p := range ports {
		info.Ports = append(info.Ports, &modelv1.PortInfo{
			Index:           int32(i + 1),
			Name:            p.Name,
			Media:           media(p.hwName()),
			SpeedCapsMbps:   t.speeds[i],
			IsUplinkCapable: true,
		})
	}
	return info, nil
}

// CollectPorts reads link state, counters and the current configuration.
func (t *Target) CollectPorts(ctx context.Context, unit int32) (*modelv1.SwitchSnapshot, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	st, err := t.read(ctx)
	if err != nil {
		return nil, t.wrap("collect", err)
	}
	ifs := make([]ifaceRecord, len(st.ports))
	for i, p := range st.ports {
		ifs[i] = p.ifaceRecord
	}
	mon, err := t.monitor(ctx, ifs, "status,rate,full-duplex")
	if err != nil {
		return nil, t.wrap("collect", err)
	}
	num := func(s string) uint64 { n, _ := strconv.ParseUint(s, 10, 64); return n }
	snap := &modelv1.SwitchSnapshot{At: timestamppb.Now(), Config: st.config()}
	for i, p := range st.ports {
		ps := &modelv1.PortState{
			Index: int32(i + 1), Enabled: p.Disabled != "true",
			RxBytes: num(p.RxByte), TxBytes: num(p.TxByte),
			RxPackets: num(p.RxPacket), TxPackets: num(p.TxPacket),
			RxErrors: num(p.RxError), TxErrors: num(p.TxError),
		}
		if ps.LinkUp = ps.Enabled && p.Running == "true"; ps.LinkUp {
			m := mon[p.ID]
			ps.SpeedMbps, ps.FullDuplex = parseMbps(m.Rate), m.FullDuplex == "true"
		}
		snap.Ports = append(snap.Ports, ps)
	}
	return snap, nil
}
