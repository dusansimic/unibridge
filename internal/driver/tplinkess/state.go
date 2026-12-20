// SPDX-License-Identifier: BSD-2-Clause

package tplinkess

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/davidlukac/escp-go/model"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// defaultVLAN is the VLAN that always exists and cannot be deleted.
const defaultVLAN = 1

// fallbackMaxVLANs is the 802.1Q table size of the TL-SG108E when the switch does not report it.
const fallbackMaxVLANs = 32

// state is one reading of everything the driver manages.
type state struct {
	dot1q  model.Dot1Q
	ports  []model.Port
	mirror model.Mirror
	lags   []model.LAG
}

// readState reads ports, the 802.1Q table (VLANs and PVIDs), the mirror and the LAGs.
// That is 5 ESCP requests (Dot1Q needs two) plus one key exchange per session.
func (t *Target) readState(ctx context.Context) (*state, error) {
	var (
		st  state
		err error
	)
	if st.ports, err = t.c.Ports(ctx); err != nil {
		return nil, fmt.Errorf("read ports: %w", err)
	}
	if st.dot1q, err = t.c.Dot1Q(ctx); err != nil {
		return nil, fmt.Errorf("read 802.1Q: %w", err)
	}
	if st.mirror, err = t.c.PortMirror(ctx); err != nil {
		return nil, fmt.Errorf("read mirror: %w", err)
	}
	if st.lags, err = t.c.LAGs(ctx); err != nil {
		return nil, fmt.Errorf("read LAGs: %w", err)
	}
	slices.SortFunc(st.ports, func(a, b model.Port) int { return int(a.ID) - int(b.ID) })
	t.mu.Lock()
	t.portCount = len(st.ports)
	if st.dot1q.MaxVLANs > 0 {
		t.maxVLANs = st.dot1q.MaxVLANs
	}
	t.mu.Unlock()
	return &st, nil
}

func (s *state) port(id model.PortID) (model.Port, bool) {
	for _, p := range s.ports {
		if p.ID == id {
			return p, true
		}
	}
	return model.Port{}, false
}

func (s *state) allPorts() model.PortSet {
	var all model.PortSet
	for _, p := range s.ports {
		all = all.Union(p.ID.AsSet())
	}
	return all
}

// assumeDot1QReset replaces the VLAN table by what the switch holds right after the
// 802.1Q mode is switched on: VLAN 1 with every port untagged and PVID 1 everywhere.
func (s *state) assumeDot1QReset() {
	s.dot1q.Enabled = true
	s.dot1q.VLANs = []model.Dot1QVLAN{{ID: defaultVLAN, Name: "Default", Untagged: s.allPorts()}}
	s.dot1q.PVIDs = nil
	for _, p := range s.ports {
		s.dot1q.PVIDs = append(s.dot1q.PVIDs, model.PortPVID{Port: p.ID, PVID: defaultVLAN})
	}
}

// config converts the reading to the neutral model, in device port indices.
func (s *state) config() *modelv1.SwitchConfig {
	cfg := &modelv1.SwitchConfig{}
	vlans := slices.Clone(s.dot1q.VLANs)
	slices.SortFunc(vlans, func(a, b model.Dot1QVLAN) int { return int(a.ID) - int(b.ID) })
	for _, v := range vlans {
		cfg.Vlans = append(cfg.Vlans, &modelv1.Vlan{Id: int32(v.ID), Name: string(v.Name)})
	}
	pvid := map[model.PortID]model.VLANID{}
	for _, p := range s.dot1q.PVIDs {
		pvid[p.Port] = p.PVID
	}
	for _, p := range s.ports {
		pc := &modelv1.PortConfig{Index: int32(p.ID)}
		en := p.Enabled
		pc.Enabled = &en
		if v, ok := pvid[p.ID]; ok {
			x := int32(v)
			pc.Pvid = &x
		}
		for _, v := range vlans {
			if v.Untagged.Has(p.ID) {
				pc.Untagged = append(pc.Untagged, int32(v.ID))
			}
			if v.Tagged.Has(p.ID) {
				pc.Tagged = append(pc.Tagged, int32(v.ID))
			}
		}
		mbps, full := speedParts(p.ConfiguredSpeed)
		sp := mbps
		pc.SpeedMbps = &sp
		if mbps != 0 {
			pc.FullDuplex = &full
		}
		cfg.Ports = append(cfg.Ports, pc)
	}
	cfg.Mirror = &modelv1.Mirror{}
	if s.mirror.Enabled {
		cfg.Mirror.Destination = int32(s.mirror.Destination)
		for _, p := range s.mirror.IngressPorts.Union(s.mirror.EgressPorts).Ports() {
			cfg.Mirror.Sources = append(cfg.Mirror.Sources, int32(p))
		}
	}
	for _, l := range s.lags {
		if !l.Ports.IsEmpty() {
			lg := &modelv1.Lag{Id: int32(l.ID)}
			for _, p := range l.Ports.Ports() {
				lg.Ports = append(lg.Ports, int32(p))
			}
			cfg.Lags = append(cfg.Lags, lg)
		}
	}
	return cfg
}

// speedParts splits an ESCP speed into Mbps (0 for auto and for link-down) and duplex.
func speedParts(s model.Speed) (mbps int32, full bool) {
	switch s {
	case model.Speed10Half:
		return 10, false
	case model.Speed10Full:
		return 10, true
	case model.Speed100Half:
		return 100, false
	case model.Speed100Full:
		return 100, true
	case model.Speed1000Full:
		return 1000, true
	default:
		return 0, true
	}
}

// speedFor maps a desired speed to an ESCP speed. Duplex defaults to full.
func speedFor(mbps int32, full bool) (model.Speed, error) {
	switch {
	case mbps == 0:
		return model.SpeedAuto, nil
	case mbps == 10 && full:
		return model.Speed10Full, nil
	case mbps == 10:
		return model.Speed10Half, nil
	case mbps == 100 && full:
		return model.Speed100Full, nil
	case mbps == 100:
		return model.Speed100Half, nil
	case mbps == 1000 && full:
		return model.Speed1000Full, nil
	default:
		return "", fmt.Errorf("speed %d Mbps (full duplex: %t) is not supported (use 0 = auto, 10, 100 half or full, 1000 full)", mbps, full)
	}
}

// vlanName makes a name that ESCP accepts: at most 10 characters from letters, digits, "-" and "_".
func vlanName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
		if b.Len() >= model.MaxVLANNameLen {
			break
		}
	}
	return b.String()
}
