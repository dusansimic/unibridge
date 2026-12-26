// SPDX-License-Identifier: BSD-2-Clause

package tplinkess

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/davidlukac/escp-go"
	"github.com/davidlukac/escp-go/model"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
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

func lagKey(g model.LAGID) key { return key{modelv1.ChangeKind_CHANGE_KIND_LAG, int32(g)} }

func keyOf(c *modelv1.Change) (key, bool) {
	switch c.GetKind() {
	case modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE, modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE:
		return key{c.GetKind(), c.GetVlan()}, true
	case modelv1.ChangeKind_CHANGE_KIND_PORT_PVID, modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP:
		return key{c.GetKind(), c.GetPort()}, true
	case modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE, modelv1.ChangeKind_CHANGE_KIND_PORT_SPEED:
		return key{modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE, c.GetPort()}, true
	case modelv1.ChangeKind_CHANGE_KIND_MIRROR:
		return key{kind: c.GetKind()}, true
	case modelv1.ChangeKind_CHANGE_KIND_LAG:
		return lagKey(model.LAGID(diff.LAGID(c))), true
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

// step is a write that is not for the 802.1Q table.
type step struct {
	key     key
	desc    string
	enables model.PortID  // the port that this step enables, or 0
	lag     model.PortSet // the ports of the LAG that this step makes, or empty
	run     func(ctx context.Context, c *escp.Client) error
}

type built struct {
	lags    []step         // the writes that make a LAG; before all other ones, see lags.go
	vlans   *vlanGoal      // the 802.1Q table, see vlans.go
	steps   []step         // the writes after the table, in order: port settings, mirror, LAGs that are removed
	refused map[key]string // keys the driver refuses
	keeps   map[key]bool   // refused to keep a port as it is; the other ones touch a protected port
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
// Apply (to find what is still pending). The VLAN writes are not steps: each one depends on the table at
// that moment, so writeVLANs finds them. failed has the LAGs that could not be made, with the reason: their ports stay as
// they are.
func buildSteps(st *state, des *modelv1.SwitchConfig, sc scope, prot model.PortSet, failed map[model.LAGID]string) (*built, error) {
	return buildStepsHolding(st, des, sc, prot, failed, nil)
}

// buildStepsHolding is buildSteps with ports that stay as they are, with the reason.
func buildStepsHolding(st *state, des *modelv1.SwitchConfig, sc scope, prot model.PortSet, failed map[model.LAGID]string, hold map[model.PortID]string) (*built, error) {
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

	lags, err := planLAGs(st, desPorts, des.GetLags(), sc, prot, failed)
	if err != nil {
		return nil, err
	}
	for g, why := range lags.refused {
		refuse(lagKey(g), why.reason)
		out.keeps[lagKey(g)] = !why.protected
	}
	noLAG := "" // why a port of a LAG keeps its VLANs
	for _, p := range st.allPorts().Ports() {
		if why, ok := lags.keep[p]; ok && noLAG == "" {
			noLAG = fmt.Sprintf("port %d keeps its VLANs: %s", p, why)
		}
	}
	maps.Copy(lags.keep, hold)
	// keep refuses a change that a port must not get before its LAG is in effect.
	keep := func(k key, p model.PortID) bool {
		why, ok := lags.keep[p]
		if ok {
			refuse(k, fmt.Sprintf("port %d stays as it is: %s", p, why))
			out.keeps[k] = true
		}
		return ok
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
	var managed model.PortSet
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
		if keep(k, p) {
			continue
		}
		if pc.GetNoVlan() {
			refuseNoVLAN(k, p.AsSet())
			continue
		}
		managed = managed.Union(p.AsSet())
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
		_, stays := lags.keep[v.Port]
		unmanaged := stays || pc.GetPvid() == 0 && len(pc.GetUntagged())+len(pc.GetTagged()) == 0
		if deletes[v.PVID] && next[v.PVID].members().Has(v.Port) && unmanaged {
			k := key{modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE, int32(v.PVID)}
			refuse(k, fmt.Sprintf("port %d has PVID %d, and this plan does not change the VLANs of this port", v.Port, v.PVID))
			out.keeps[k] = true
			delete(deletes, v.PVID)
		}
	}
	for vid, r := range next {
		if r.members().IsEmpty() {
			if vid == defaultVLAN {
				if leaving := cur[vid]; hold == nil && noLAG != "" && leaving != nil && !leaving.members().IsEmpty() {
					// The refused LAG would be in VLAN 1. One port stays there, so that the other changes are possible.
					// It is not a port of a LAG, if possible: the ports of a LAG need the same VLANs.
					free := leaving.members()
					for _, l := range des.GetLags() {
						for _, n := range l.GetPorts() {
							free = free.Minus(model.PortID(n).AsSet())
						}
					}
					if free.IsEmpty() {
						free = leaving.members()
					}
					p := free.Ports()[0]
					return buildStepsHolding(st, des, sc, prot, failed, map[model.PortID]string{p: "VLAN 1 must have a member port, and " + noLAG})
				}
				return nil, fmt.Errorf("VLAN 1 would have no member ports; it cannot be deleted, so at least one port must stay in it")
			}
			if cur[vid] != nil {
				deletes[vid] = true
			}
		}
	}

	creates := 0
	out.vlans = &vlanGoal{managed: managed, want: map[model.VLANID]model.Dot1QVLAN{}, deletes: deletes, pvid: map[model.PortID]model.VLANID{}, max: st.dot1q.MaxVLANs}
	if out.vlans.max == 0 {
		out.vlans.max = fallbackMaxVLANs
	}
	for vid, r := range next {
		if cur[vid] == nil && !r.members().IsEmpty() {
			creates++
		}
		out.vlans.want[vid] = model.Dot1QVLAN{ID: vid, Name: r.name, Tagged: r.tagged.Intersect(managed), Untagged: r.untagged.Intersect(managed)}
	}
	if maxV := st.dot1q.MaxVLANs; maxV > 0 {
		total := len(cur) + creates
		for vid := range deletes {
			if cur[vid] != nil {
				total--
			}
		}
		if total > maxV {
			err := fmt.Errorf("the 802.1Q table holds at most %d VLANs and the plan needs %d", maxV, total)
			if noLAG != "" {
				err = fmt.Errorf("%w (%s)", err, noLAG)
			}
			return nil, err
		}
	}
	finalExists := func(vid model.VLANID) bool {
		r := next[vid]
		return r != nil && !r.members().IsEmpty() && !deletes[vid]
	}

	// PVIDs.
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
		if keep(k, p) {
			continue
		}
		if !finalExists(want) {
			return nil, fmt.Errorf("PVID of port %d is VLAN %d, which would have no member ports and cannot exist on this switch", pn, want)
		}
		out.vlans.pvid[p] = want
	}

	// Port settings.
	for _, pn := range sc.ids(modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE) {
		p := model.PortID(pn)
		k := key{modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE, pn}
		if prot.Has(p) {
			refuse(k, protMsg(p))
			continue
		}
		cp, want, err := portSetting(st, desPorts, p)
		if err != nil {
			return nil, err
		}
		if want.Enabled == cp.Enabled && want.Speed == cp.ConfiguredSpeed || want.Enabled && !cp.Enabled && keep(k, p) {
			continue
		}
		s := configurePort(want)
		if want.Enabled && !cp.Enabled {
			s.enables = p
		}
		out.steps = append(out.steps, s)
	}

	// Mirror. The switch refuses a LAG with a port that is mirrored or is the mirror port, so the mirror is first.
	mirrorFirst := false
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
					key: mk, desc: "set port mirror",
					run: func(ctx context.Context, cl *escp.Client) error { return cl.SetPortMirror(ctx, want) },
				})
				mirrorFirst = !touched.Intersect(lags.members).IsEmpty()
			}
		}
	}

	if mirrorFirst {
		out.lags = append(out.lags, out.steps[len(out.steps)-1])
	}
	out.lags = append(lags.settings, append(out.lags, lags.set...)...)
	out.steps = append(out.steps, lags.remove...)
	return out, nil
}

// portSetting returns port p now, and the settings that the config asks for.
func portSetting(st *state, desPorts map[model.PortID]*modelv1.PortConfig, p model.PortID) (cp model.Port, want model.PortConfig, err error) {
	cp, ok := st.port(p)
	pc := desPorts[p]
	if !ok || pc == nil {
		return cp, want, fmt.Errorf("settings of port %d: the port is not in the desired state or not on the switch", p)
	}
	want = model.PortConfig{ID: p, Enabled: cp.Enabled, Speed: cp.ConfiguredSpeed}
	if pc.Enabled != nil {
		want.Enabled = pc.GetEnabled()
	}
	if pc.SpeedMbps != nil {
		if want.Speed, err = speedFor(pc.GetSpeedMbps(), pc.FullDuplex == nil || pc.GetFullDuplex()); err != nil {
			return cp, want, fmt.Errorf("port %d: %w", p, err)
		}
	}
	want.FlowControl = cp.ConfiguredFlowControl && want.Speed.AllowsFlowControl()
	return cp, want, nil
}

func configurePort(want model.PortConfig) step {
	return step{
		key: key{modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE, int32(want.ID)}, desc: fmt.Sprintf("configure port %d", want.ID),
		run: func(ctx context.Context, cl *escp.Client) error { return cl.SetPort(ctx, want) },
	}
}
