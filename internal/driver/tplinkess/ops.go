// SPDX-License-Identifier: BSD-2-Clause

package tplinkess

import (
	"context"
	"fmt"
	"slices"

	"github.com/davidlukac/escp-go"
	"github.com/davidlukac/escp-go/model"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// fieldVLANMode is the Field of the driver's own change that switches the switch to 802.1Q mode.
const fieldVLANMode = "vlan_mode"

// key names the thing a change is about. A write step covers one or more keys.
// PORT_ENABLE and PORT_SPEED share a key because ESCP writes both in one port write.
type key struct {
	kind modelv1.ChangeKind
	n    int32
}

var modeKey = key{kind: modelv1.ChangeKind_CHANGE_KIND_SYSTEM_OTHER}

func keyOf(c *modelv1.Change) (key, bool) {
	switch c.GetKind() {
	case modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE, modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE:
		return key{c.GetKind(), c.GetVlan()}, true
	case modelv1.ChangeKind_CHANGE_KIND_PORT_PVID, modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP:
		return key{c.GetKind(), c.GetPort()}, true
	case modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE, modelv1.ChangeKind_CHANGE_KIND_PORT_SPEED:
		return key{modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE, c.GetPort()}, true
	case modelv1.ChangeKind_CHANGE_KIND_MIRROR, modelv1.ChangeKind_CHANGE_KIND_LAG:
		return key{kind: c.GetKind()}, true
	case modelv1.ChangeKind_CHANGE_KIND_SYSTEM_OTHER:
		if c.GetField() == fieldVLANMode {
			return modeKey, true
		}
	}
	return key{}, false
}

type scope map[key]bool

func scopeOf(changes []*modelv1.Change) scope {
	sc := scope{}
	for _, c := range changes {
		if k, ok := keyOf(c); ok {
			sc[k] = true
		}
	}
	return sc
}

func (sc scope) ids(kind modelv1.ChangeKind) []int32 {
	var out []int32
	for k := range sc {
		if k.kind == kind {
			out = append(out, k.n)
		}
	}
	slices.Sort(out)
	return out
}

// Write phases, in order: create VLANs, memberships, PVIDs, port settings, mirror, LAG, delete VLANs.
const (
	phaseCreate = iota + 1
	phaseMembership
	phasePVID
	phasePort
	phaseMirror
	phaseLAG
	phaseDelete
)

type step struct {
	phase int
	keys  []key
	desc  string
	run   func(ctx context.Context, c *escp.Client) error
}

type built struct {
	steps   []step
	refused map[key]string // keys the driver refuses
	keeps   map[key]bool   // refused to keep a port in a VLAN; the other ones touch a protected port
}

type vlanRow struct {
	name             model.VLANName
	tagged, untagged model.PortSet
	exists           bool
}

func (v *vlanRow) members() model.PortSet { return v.tagged.Union(v.untagged) }

func portSetOf(ports []int32, all model.PortSet, what string) (model.PortSet, error) {
	var s model.PortSet
	for _, p := range ports {
		id := model.PortID(p)
		if err := id.Validate(); err != nil || !all.Has(id) {
			return 0, fmt.Errorf("%s: port %d does not exist on this switch", what, p)
		}
		s = s.Union(id.AsSet())
	}
	return s, nil
}

// buildSteps computes the ESCP writes that turn the reading st into the desired state, for the
// keys in sc only. It does not write. Protected ports are never part of a step: their keys go to
// refused. The same function runs in Plan (to find errors early), in Apply (to write) and after
// Apply (to find what is still pending).
func buildSteps(st *state, des *modelv1.SwitchConfig, sc scope, prot model.PortSet) (*built, error) {
	out := &built{refused: map[key]string{}, keeps: map[key]bool{}}
	all := st.allPorts()
	refuse := func(k key, why string) { out.refused[k] = why }
	refuseNoVLAN := func(k key, ports model.PortSet) {
		refuse(k, fmt.Sprintf("port %s would be in no VLAN, and it is not known what this switch does with the frames of such a port", ports))
		out.keeps[k] = true
	}
	protMsg := func(p model.PortID) string { return fmt.Sprintf("port %d is protected", p) }

	desPorts := map[model.PortID]*modelv1.PortConfig{}
	for _, pc := range des.GetPorts() {
		desPorts[model.PortID(pc.GetIndex())] = pc
	}
	desNames := map[int32]string{}
	for _, v := range des.GetVlans() {
		desNames[v.GetId()] = v.GetName()
	}

	cur := map[model.VLANID]*vlanRow{}
	next := map[model.VLANID]*vlanRow{}
	for _, v := range st.dot1q.VLANs {
		cur[v.ID] = &vlanRow{name: v.Name, tagged: v.Tagged, untagged: v.Untagged, exists: true}
		next[v.ID] = &vlanRow{name: v.Name, tagged: v.Tagged, untagged: v.Untagged, exists: true}
	}
	ensure := func(id int32) (*vlanRow, error) {
		vid := model.VLANID(id)
		if err := vid.Validate(); err != nil {
			return nil, err
		}
		if r, ok := next[vid]; ok {
			return r, nil
		}
		r := &vlanRow{name: model.VLANName(vlanName(desNames[id]))}
		next[vid] = r
		return r, nil
	}
	for _, id := range sc.ids(modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE) {
		if _, err := ensure(id); err != nil {
			return nil, err
		}
	}

	// Memberships. A VLAN write replaces the whole VLAN row, so the new rows start from the
	// current ones and only the ports in scope change. Protected ports keep their row entries.
	for _, pn := range sc.ids(modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP) {
		p := model.PortID(pn)
		k := key{modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP, pn}
		if prot.Has(p) {
			refuse(k, protMsg(p))
			continue
		}
		pc := desPorts[p]
		if !all.Has(p) || pc == nil {
			return nil, fmt.Errorf("membership of port %d: the port is not in the desired state or not on the switch", pn)
		}
		if pc.GetNoVlan() {
			refuseNoVLAN(k, p.AsSet())
			continue
		}
		for _, r := range next {
			r.tagged, r.untagged = r.tagged.Minus(p.AsSet()), r.untagged.Minus(p.AsSet())
		}
		for _, id := range pc.GetUntagged() {
			r, err := ensure(id)
			if err != nil {
				return nil, fmt.Errorf("port %d untagged: %w", pn, err)
			}
			r.untagged = r.untagged.Union(p.AsSet())
		}
		for _, id := range pc.GetTagged() {
			r, err := ensure(id)
			if err != nil {
				return nil, fmt.Errorf("port %d tagged: %w", pn, err)
			}
			if r.untagged.Has(p) {
				return nil, fmt.Errorf("port %d is both tagged and untagged in VLAN %d", pn, id)
			}
			r.tagged = r.tagged.Union(p.AsSet())
		}
	}

	// Deletes: the VLANs the plan removes, and VLANs that lost every member (ESCP cannot keep an empty VLAN).
	deletes := map[model.VLANID]bool{}
	for _, id := range sc.ids(modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE) {
		vid := model.VLANID(id)
		k := key{modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE, id}
		switch {
		case vid == defaultVLAN:
			refuse(k, "VLAN 1 cannot be deleted")
		case cur[vid] == nil:
			// already gone
		case !cur[vid].members().Intersect(prot).IsEmpty():
			refuse(k, fmt.Sprintf("VLAN %d has protected ports %s as members", id, cur[vid].members().Intersect(prot)))
		default:
			deletes[vid] = true
		}
	}
	// A port that the plan does not move out of a deleted VLAN must have another VLAN.
	var kept model.PortSet
	for vid, r := range next {
		if !deletes[vid] {
			kept = kept.Union(r.members())
		}
	}
	for vid := range deletes {
		if alone := next[vid].members().Minus(kept); !alone.IsEmpty() {
			refuseNoVLAN(key{modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE, int32(vid)}, alone)
			delete(deletes, vid)
		}
	}
	// The same for the PVID of a member that the config does not manage: it would point to a VLAN that does not exist.
	for _, v := range st.dot1q.PVIDs {
		pc := desPorts[v.Port]
		if deletes[v.PVID] && next[v.PVID].members().Has(v.Port) && pc.GetPvid() == 0 && len(pc.GetUntagged())+len(pc.GetTagged()) == 0 {
			k := key{modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE, int32(v.PVID)}
			refuse(k, fmt.Sprintf("port %d has PVID %d, and the config does not manage the VLANs of this port", v.Port, v.PVID))
			out.keeps[k] = true
			delete(deletes, v.PVID)
		}
	}
	for vid, r := range next {
		if r.members().IsEmpty() {
			if vid == defaultVLAN {
				return nil, fmt.Errorf("VLAN 1 would have no member ports; it cannot be deleted, so at least one port must stay in it")
			}
			if cur[vid] != nil {
				deletes[vid] = true
			}
		}
	}

	// VLAN writes.
	ids := make([]model.VLANID, 0, len(next))
	for id := range next {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	creates := 0
	for _, vid := range ids {
		r, c := next[vid], cur[vid]
		if r.members().IsEmpty() || deletes[vid] {
			continue // a VLAN without members cannot exist on this switch
		}
		v := model.Dot1QVLAN{ID: vid, Name: r.name, Tagged: r.tagged, Untagged: r.untagged}
		if c == nil {
			creates++
			keys := []key{{modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE, int32(vid)}}
			for _, p := range r.members().Ports() {
				keys = append(keys, key{modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP, int32(p)})
			}
			out.steps = append(out.steps, step{
				phase: phaseCreate, keys: keys, desc: fmt.Sprintf("create VLAN %d", vid),
				run: func(ctx context.Context, cl *escp.Client) error { return cl.SetDot1QVLAN(ctx, v) },
			})
			continue
		}
		diffPorts := c.tagged.Minus(r.tagged).Union(r.tagged.Minus(c.tagged)).Union(c.untagged.Minus(r.untagged)).Union(r.untagged.Minus(c.untagged))
		if diffPorts.IsEmpty() {
			continue
		}
		var keys []key
		for _, p := range diffPorts.Ports() {
			keys = append(keys, key{modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP, int32(p)})
		}
		v.Name = c.name
		out.steps = append(out.steps, step{
			phase: phaseMembership, keys: keys, desc: fmt.Sprintf("set members of VLAN %d", vid),
			run: func(ctx context.Context, cl *escp.Client) error { return cl.SetDot1QVLAN(ctx, v) },
		})
	}
	for _, vid := range ids {
		if deletes[vid] {
			out.steps = append(out.steps, step{
				phase: phaseDelete, keys: []key{{modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE, int32(vid)}},
				desc: fmt.Sprintf("delete VLAN %d", vid),
				run:  func(ctx context.Context, cl *escp.Client) error { return cl.DeleteDot1QVLAN(ctx, vid) },
			})
		}
	}
	if maxV := st.dot1q.MaxVLANs; maxV > 0 {
		total := len(cur) + creates
		for vid := range deletes {
			if cur[vid] != nil {
				total--
			}
		}
		if total > maxV {
			return nil, fmt.Errorf("the 802.1Q table holds at most %d VLANs and the plan needs %d", maxV, total)
		}
	}
	finalExists := func(vid model.VLANID) bool {
		r := next[vid]
		return r != nil && !r.members().IsEmpty() && !deletes[vid]
	}

	// PVIDs.
	curPVID := map[model.PortID]model.VLANID{}
	for _, p := range st.dot1q.PVIDs {
		curPVID[p.Port] = p.PVID
	}
	for _, pn := range sc.ids(modelv1.ChangeKind_CHANGE_KIND_PORT_PVID) {
		p := model.PortID(pn)
		k := key{modelv1.ChangeKind_CHANGE_KIND_PORT_PVID, pn}
		if prot.Has(p) {
			refuse(k, protMsg(p))
			continue
		}
		pc := desPorts[p]
		if !all.Has(p) || pc == nil || pc.Pvid == nil {
			return nil, fmt.Errorf("PVID of port %d: the port has no desired PVID or is not on the switch", pn)
		}
		want := model.VLANID(pc.GetPvid())
		if err := want.Validate(); err != nil {
			return nil, fmt.Errorf("PVID of port %d: %w", pn, err)
		}
		if !finalExists(want) {
			return nil, fmt.Errorf("PVID of port %d is VLAN %d, which would have no member ports and cannot exist on this switch", pn, want)
		}
		if curPVID[p] == want {
			continue
		}
		out.steps = append(out.steps, step{
			phase: phasePVID, keys: []key{k}, desc: fmt.Sprintf("set PVID of port %d to %d", pn, want),
			run: func(ctx context.Context, cl *escp.Client) error {
				return cl.SetPVIDs(ctx, []model.PortPVID{{Port: p, PVID: want}})
			},
		})
	}

	// Port settings.
	for _, pn := range sc.ids(modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE) {
		p := model.PortID(pn)
		k := key{modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE, pn}
		if prot.Has(p) {
			refuse(k, protMsg(p))
			continue
		}
		cp, ok := st.port(p)
		pc := desPorts[p]
		if !ok || pc == nil {
			return nil, fmt.Errorf("settings of port %d: the port is not in the desired state or not on the switch", pn)
		}
		want := model.PortConfig{ID: p, Enabled: cp.Enabled, Speed: cp.ConfiguredSpeed}
		if pc.Enabled != nil {
			want.Enabled = pc.GetEnabled()
		}
		if pc.SpeedMbps != nil {
			sp, err := speedFor(pc.GetSpeedMbps(), pc.FullDuplex == nil || pc.GetFullDuplex())
			if err != nil {
				return nil, fmt.Errorf("port %d: %w", pn, err)
			}
			want.Speed = sp
		}
		want.FlowControl = cp.ConfiguredFlowControl && want.Speed.AllowsFlowControl()
		if want.Enabled == cp.Enabled && want.Speed == cp.ConfiguredSpeed {
			continue
		}
		out.steps = append(out.steps, step{
			phase: phasePort, keys: []key{k}, desc: fmt.Sprintf("configure port %d", pn),
			run: func(ctx context.Context, cl *escp.Client) error { return cl.SetPort(ctx, want) },
		})
	}

	// Mirror.
	if mk := (key{kind: modelv1.ChangeKind_CHANGE_KIND_MIRROR}); sc[mk] {
		want := model.Mirror{}
		if m := des.GetMirror(); m != nil && m.GetDestination() != 0 {
			src, err := portSetOf(m.GetSources(), all, "mirror sources")
			if err != nil {
				return nil, err
			}
			if _, err := portSetOf([]int32{m.GetDestination()}, all, "mirror destination"); err != nil {
				return nil, err
			}
			want = model.Mirror{Enabled: true, Destination: model.PortID(m.GetDestination()), IngressPorts: src, EgressPorts: src}
			if err := want.Validate(); err != nil {
				return nil, fmt.Errorf("mirror: %w", err)
			}
		}
		cm := st.mirror
		same := cm.Enabled == want.Enabled &&
			(!want.Enabled || cm.Destination == want.Destination && cm.IngressPorts.Union(cm.EgressPorts) == want.IngressPorts.Union(want.EgressPorts))
		if !same {
			touched := want.IngressPorts.Union(want.EgressPorts).Union(cm.IngressPorts).Union(cm.EgressPorts)
			if want.Destination != 0 {
				touched = touched.Union(want.Destination.AsSet())
			}
			if cm.Destination != 0 {
				touched = touched.Union(cm.Destination.AsSet())
			}
			if hit := touched.Intersect(prot); !hit.IsEmpty() {
				refuse(mk, fmt.Sprintf("the mirror involves protected ports %s", hit))
			} else {
				out.steps = append(out.steps, step{
					phase: phaseMirror, keys: []key{mk}, desc: "set port mirror",
					run: func(ctx context.Context, cl *escp.Client) error { return cl.SetPortMirror(ctx, want) },
				})
			}
		}
	}

	// LAG.
	if lk := (key{kind: modelv1.ChangeKind_CHANGE_KIND_LAG}); sc[lk] {
		want := map[model.LAGID]model.PortSet{}
		for _, l := range des.GetLags() {
			if l.GetId() < 1 || l.GetId() > model.LAGGroupCount {
				return nil, fmt.Errorf("LAG %d does not exist (valid: 1-%d)", l.GetId(), model.LAGGroupCount)
			}
			ps, err := portSetOf(l.GetPorts(), all, fmt.Sprintf("LAG %d", l.GetId()))
			if err != nil {
				return nil, err
			}
			want[model.LAGID(l.GetId())] = ps
		}
		have := map[model.LAGID]model.PortSet{}
		for _, l := range st.lags {
			have[l.ID] = l.Ports
		}
		for g := model.LAGID(1); g <= model.LAGGroupCount; g++ {
			w, h := want[g], have[g]
			if w == h {
				continue
			}
			lag := model.LAG{ID: g, Ports: w}
			if err := lag.Validate(); err != nil {
				return nil, fmt.Errorf("LAG %d: %w", g, err)
			}
			if hit := w.Union(h).Intersect(prot); !hit.IsEmpty() {
				refuse(lk, fmt.Sprintf("LAG %d involves protected ports %s", g, hit))
				continue
			}
			out.steps = append(out.steps, step{
				phase: phaseLAG, keys: []key{lk}, desc: fmt.Sprintf("set LAG %d", g),
				run: func(ctx context.Context, cl *escp.Client) error { return cl.SetLAG(ctx, lag) },
			})
		}
	}

	slices.SortStableFunc(out.steps, func(a, b step) int { return a.phase - b.phase })
	return out, nil
}
