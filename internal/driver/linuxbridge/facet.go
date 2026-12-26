// SPDX-License-Identifier: BSD-2-Clause

package linuxbridge

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

const maxVLANID = 4094

// SwitchInfo returns the listed ports and the capabilities.
func (t *Target) SwitchInfo(ctx context.Context, unit int32) (*modelv1.SwitchInfo, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	st, err := t.readState(ctx)
	if err != nil {
		return nil, fmt.Errorf("linux-bridge switch info: %w", err)
	}
	info := &modelv1.SwitchInfo{
		PortCount: int32(len(t.ports)),
		Caps: &modelv1.Capabilities{
			Vlan_8021Q:     true,
			VlanMax:        maxVLANID,
			VlanIdMax:      maxVLANID,
			Pvid:           true,
			PortEnable:     true,
			ByteCounters:   true,
			PortNoVlan:     true,
			PortTaggedOnly: true, // without a PVID, the kernel drops untagged frames
		},
	}
	for i, name := range t.ports {
		p := st.members[name]
		if t.noCounters(p) {
			info.Caps.ByteCounters = false
		}
		info.Ports = append(info.Ports, &modelv1.PortInfo{
			Index:           int32(i + 1),
			Name:            name,
			Media:           "GE",
			SpeedCapsMbps:   slices.Clone(p.speeds),
			IsUplinkCapable: true,
		})
	}
	return info, nil
}

// noCounters is true for a DSA port without dsa_counters. The kernel counts only the CPU traffic
// of such a port, unless the driver of the switch chip has hardware counters, and user space
// cannot see which.
func (t *Target) noCounters(p *portState) bool { return p.dsa && !t.dsaCounters }

// CollectPorts reads link state, counters and the current configuration.
func (t *Target) CollectPorts(ctx context.Context, unit int32) (*modelv1.SwitchSnapshot, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	st, err := t.readState(ctx)
	if err != nil {
		return nil, fmt.Errorf("linux-bridge collect: %w", err)
	}
	snap := &modelv1.SwitchSnapshot{At: timestamppb.Now(), Config: t.config(st)}
	for i, name := range t.ports {
		p := st.members[name]
		ps := &modelv1.PortState{Index: int32(i + 1), Enabled: p.up, LinkUp: p.up && p.carrier}
		if ps.LinkUp {
			ps.SpeedMbps, ps.FullDuplex = p.speed, p.fullDuplex
		}
		if !t.noCounters(p) {
			ps.RxPackets, ps.TxPackets = p.rxPackets, p.txPackets
			ps.RxBytes, ps.TxBytes = p.rxBytes, p.txBytes
			ps.RxErrors, ps.TxErrors = p.rxErrors, p.txErrors
		}
		snap.Ports = append(snap.Ports, ps)
	}
	return snap, nil
}

// config is the configuration of the listed ports. The VLAN table is the union of their VLANs.
func (t *Target) config(st *bridgeState) *modelv1.SwitchConfig {
	cfg := &modelv1.SwitchConfig{}
	all := map[int32]bool{}
	for i, name := range t.ports {
		p := st.members[name]
		pc := &modelv1.PortConfig{Index: int32(i + 1), Enabled: proto.Bool(p.up)}
		for _, vid := range slices.Sorted(maps.Keys(p.vlans)) {
			all[vid] = true
			if p.vlans[vid].untagged {
				pc.Untagged = append(pc.Untagged, vid)
			} else {
				pc.Tagged = append(pc.Tagged, vid)
			}
		}
		if id := pvidOf(p.vlans); id != 0 {
			pc.Pvid = proto.Int32(id)
		}
		pc.NoVlan = len(p.vlans) == 0
		if p.forced && p.speed > 0 {
			pc.SpeedMbps, pc.FullDuplex = proto.Int32(p.speed), proto.Bool(p.fullDuplex)
		}
		cfg.Ports = append(cfg.Ports, pc)
	}
	for _, id := range slices.Sorted(maps.Keys(all)) {
		cfg.Vlans = append(cfg.Vlans, &modelv1.Vlan{Id: id})
	}
	return cfg
}

// pvidOf returns the PVID of the entries, or 0.
func pvidOf(vlans map[int32]vlanFlags) int32 {
	for id, f := range vlans {
		if f.pvid {
			return id
		}
	}
	return 0
}
