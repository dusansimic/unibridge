// SPDX-License-Identifier: BSD-2-Clause

package tplinkess

import (
	"context"
	"fmt"

	"github.com/davidlukac/escp-go/model"
	"google.golang.org/protobuf/types/known/timestamppb"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// SwitchInfo returns the port list and the capabilities.
// The port count and the VLAN table size are hardware facts: they are read once and cached.
func (t *Target) SwitchInfo(ctx context.Context, unit int32) (*modelv1.SwitchInfo, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	t.mu.Lock()
	n, maxV := t.portCount, t.maxVLANs
	t.mu.Unlock()
	if n == 0 || maxV == 0 {
		if _, err := t.readState(ctx); err != nil {
			return nil, fmt.Errorf("tplink-ess switch info: %w", err)
		}
		t.mu.Lock()
		n, maxV = t.portCount, t.maxVLANs
		t.mu.Unlock()
	}
	if maxV == 0 {
		maxV = fallbackMaxVLANs
	}
	info := &modelv1.SwitchInfo{
		PortCount: int32(n),
		Caps: &modelv1.Capabilities{
			Vlan_8021Q:   true,
			VlanMax:      int32(maxV),
			VlanIdMax:    int32(model.MaxVLANID),
			Pvid:         true,
			PortEnable:   true,
			PortSpeed:    true,
			Mirror:       true,
			LagStatic:    true,
			Lacp:         false,
			IgmpGlobal:   false, // escp-go can set IGMP, but SwitchConfig has no field for it
			Fdb:          false,
			ByteCounters: false, // the switch counts packets only
			MgmtVlan:     false,
			PortNames:    false,
			PortNoVlan:   false, // see "Port in no VLAN" in docs/drivers/tplink-ess.md
			// Not measured: a port always has a PVID, and it is not known if the switch drops untagged frames when the port is not
			// in that VLAN. True also needs a driver that moves the PVID out of the VLANs of the port. See "Port with only tagged
			// VLANs" in docs/drivers/tplink-ess.md.
			PortTaggedOnly: false,
			LagVlans:       true,
		},
	}
	for i := 1; i <= n; i++ {
		info.Ports = append(info.Ports, &modelv1.PortInfo{
			Index:           int32(i),
			Media:           "GE",
			SpeedCapsMbps:   []int32{10, 100, 1000},
			IsUplinkCapable: true,
		})
	}
	return info, nil
}

// CollectPorts reads link state, packet counters and the current configuration.
// ESCP needs 7 requests for it (ports, 2 for 802.1Q, mirror, LAGs, statistics).
func (t *Target) CollectPorts(ctx context.Context, unit int32) (*modelv1.SwitchSnapshot, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	st, err := t.readState(ctx)
	if err != nil {
		return nil, fmt.Errorf("tplink-ess collect: %w", err)
	}
	stats, err := t.c.PortStats(ctx)
	if err != nil {
		return nil, fmt.Errorf("tplink-ess collect: read statistics: %w", err)
	}
	byPort := make(map[model.PortID]model.PortStats, len(stats))
	for _, s := range stats {
		byPort[s.ID] = s
	}
	snap := &modelv1.SwitchSnapshot{At: timestamppb.Now(), Config: st.config()}
	for _, p := range st.ports {
		ps := &modelv1.PortState{Index: int32(p.ID), Enabled: p.Enabled}
		if p.ActualSpeed != model.SpeedLinkDown && p.ActualSpeed != "" {
			ps.LinkUp = true
			ps.SpeedMbps, ps.FullDuplex = speedParts(p.ActualSpeed)
		}
		if s, ok := byPort[p.ID]; ok {
			// Good frames only. Bad frames are counted as errors. The counters are 32 bit and can wrap.
			ps.RxPackets, ps.TxPackets = uint64(s.RxGood), uint64(s.TxGood)
			ps.RxErrors, ps.TxErrors = uint64(s.RxBad), uint64(s.TxBad)
		}
		snap.Ports = append(snap.Ports, ps)
	}
	return snap, nil
}
