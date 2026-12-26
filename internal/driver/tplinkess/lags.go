// SPDX-License-Identifier: BSD-2-Clause

package tplinkess

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/davidlukac/escp-go"
	"github.com/davidlukac/escp-go/model"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// The order of the LAG writes. The switch can refuse a LAG, and only the write shows it. The VLANs of the ports of a LAG
// are meant for the LAG, so a port must not get them without it. So the driver first makes the LAG and reads it back.
// Only when the LAG is in effect, its ports get their VLANs. When it is not, they keep their VLANs, and none of them is
// enabled. A LAG that goes away is removed at the end.
//
// The switch makes a LAG only of ports that are all enabled or all disabled, but it does not check this later. A disabled
// port that must open is enabled before the LAG only when another port of the LAG is enabled, and only when
// the config allows each VLAN that the port has now.

// The switch has two LAG groups with fixed ports: group 1 has ports 1-4, group 2 has ports 5-8. UniFi numbers its LAGs on its
// own (see "LAG" in docs/drivers/tplink-ess.md), so the number of a LAG in the config says nothing about its group.

// assignLAGs returns the LAGs of the config with the group numbers of the switch. A LAG that the switch cannot have gets a
// number above model.LAGGroupCount: planLAGs refuses it. The plan has the result, so that Apply uses the same groups.
//
// A LAG that is not possible for certain gets no group: its ports are in no group, or it changes a protected port. Each of its
// ports stays as it is. So when all ports of a LAG of the switch are in it, that LAG stays too, and keeps its group.
// Without it, two links to the same device would be a loop.
//
// When two LAGs fit one group, the group goes to the one that has more ports of the LAG that the switch has now. So a LAG
// that is in effect stays, and a second plan for the same config gives the same groups.
func (s *state) assignLAGs(des []*modelv1.Lag, prot model.PortSet) []*modelv1.Lag {
	des = slices.SortedFunc(slices.Values(des), func(a, b *modelv1.Lag) int { return int(a.GetId()) - int(b.GetId()) })
	ports := make([]model.PortSet, len(des))
	groups := make([]model.LAGID, len(des)) // that the LAG can have, or 0
	stays := map[model.LAGID]bool{}
	for i, l := range des {
		ports[i], _ = portSetOf(l.GetPorts(), s.allPorts(), "") // planLAGs reports a port that does not exist
		groups[i] = groupFor(ports[i])
		if groups[i] != 0 && (ports[i].Intersect(prot).IsEmpty() || ports[i] == s.lag(groups[i])) {
			continue
		}
		groups[i] = 0
		for _, have := range s.lags {
			if !have.Ports.IsEmpty() && have.Ports.Minus(ports[i]).IsEmpty() {
				stays[have.ID] = true
			}
		}
	}
	owner := map[model.LAGID]int{} // index in des
	for i, g := range groups {
		if g == 0 || stays[g] {
			continue
		}
		have := s.lag(g)
		if o, taken := owner[g]; !taken || ports[i].Intersect(have).Len() > ports[o].Intersect(have).Len() {
			owner[g] = i
		}
	}
	var out []*modelv1.Lag
	refused := int32(model.LAGGroupCount)
	for i, l := range des {
		id := int32(groups[i])
		if o, ok := owner[groups[i]]; !ok || o != i {
			refused++
			id = refused
		}
		out = append(out, &modelv1.Lag{Id: id, Ports: l.GetPorts()})
	}
	for _, l := range s.config().GetLags() {
		if stays[model.LAGID(l.GetId())] {
			out = append(out, l)
		}
	}
	return out
}

// groupFor returns the group that can have the LAG, or 0.
func groupFor(ports model.PortSet) model.LAGID {
	for g := model.LAGID(1); g <= model.LAGGroupCount; g++ {
		if !ports.IsEmpty() && (model.LAG{ID: g, Ports: ports}).Validate() == nil {
			return g
		}
	}
	return 0
}

// notPossible tells why assignLAGs found no group for a LAG. want has the LAGs that have one.
func notPossible(ports model.PortSet, want map[model.LAGID]model.PortSet) string {
	if g := groupFor(ports); g != 0 {
		first, last := g.Range()
		return fmt.Sprintf("the switch can have only one LAG in the ports %d-%d, and that is %s", first, last, lagName(want[g]))
	}
	var ranges []string
	for g := model.LAGID(1); g <= model.LAGGroupCount; g++ {
		first, last := g.Range()
		ranges = append(ranges, fmt.Sprintf("%d-%d", first, last))
	}
	return fmt.Sprintf("the switch makes a LAG only of %d to %d ports that are all in the ports %s", model.LAGMinPorts, model.LAGPortsPerGroup, strings.Join(ranges, " or all in the ports "))
}

// lagName names a LAG by its ports. The user does not see the number of a LAG in UniFi, and the one of the switch is another.
func lagName(ports model.PortSet) string { return "the LAG of the ports " + ports.String() }

// lagPlan is what planLAGs finds.
type lagPlan struct {
	members  model.PortSet // the ports of the LAGs that the plan makes
	settings []step        // settings of these ports that the switch checks when it makes the LAG
	set      []step        // the writes that make the LAGs
	remove   []step        // the writes that remove a LAG
	refused  map[model.LAGID]lagRefusal
	keep     map[model.PortID]string // ports of a refused LAG, with the reason: no new VLAN, no PVID, not enabled
}

type lagRefusal struct {
	reason    string
	protected bool // the LAG touches a protected port
}

// planLAGs compares the LAGs of the switch with the ones in the config, which have the numbers of assignLAGs. It does not
// write. failed has the LAGs that could not be made, with the reason.
func planLAGs(st *state, desPorts map[model.PortID]*modelv1.PortConfig, des []*modelv1.Lag, sc scope, prot model.PortSet, failed map[model.LAGID]string) (*lagPlan, error) {
	out := &lagPlan{refused: map[model.LAGID]lagRefusal{}, keep: map[model.PortID]string{}}
	want := map[model.LAGID]model.PortSet{}
	for _, l := range des {
		ps, err := portSetOf(l.GetPorts(), st.allPorts(), "LAG")
		if err != nil {
			return nil, err
		}
		want[model.LAGID(l.GetId())] = ps
	}
	refuse := func(g model.LAGID, no lagRefusal) {
		out.refused[g] = no
		for _, p := range want[g].Ports() {
			out.keep[p] = no.reason
		}
	}
	for g, w := range want {
		if g <= model.LAGGroupCount {
			continue
		}
		no := lagRefusal{reason: fmt.Sprintf("%s is not made: %s", lagName(w), notPossible(w, want))}
		if hit := w.Intersect(prot); !hit.IsEmpty() {
			no = lagRefusal{fmt.Sprintf("%s involves protected ports %s", lagName(w), hit), true}
		}
		refuse(g, no)
	}
	for g := model.LAGID(1); g <= model.LAGGroupCount; g++ {
		w, h := want[g], st.lag(g)
		if w == h {
			continue
		}
		lag, desc := model.LAG{ID: g, Ports: w}, "set "+lagName(w)
		if w.IsEmpty() {
			desc = "remove " + lagName(h)
		}
		if err := lag.Validate(); err != nil {
			return nil, fmt.Errorf("LAG %d: %w", g, err)
		}
		set := step{
			key: lagKey(g), desc: desc, lag: w,
			run: func(ctx context.Context, cl *escp.Client) error { return cl.SetLAG(ctx, lag) },
		}
		var settings []step
		no := lagRefusal{reason: failed[g]}
		if hit := w.Union(h).Intersect(prot); !hit.IsEmpty() {
			name := lagName(w)
			if w.Intersect(hit).IsEmpty() {
				name = lagName(h) + ", which the switch has now,"
			}
			no = lagRefusal{fmt.Sprintf("%s involves protected ports %s", name, hit), true}
		}
		switch {
		case no.reason != "":
		case w.IsEmpty():
			if sc[lagKey(g)] {
				out.remove = append(out.remove, set)
			}
			continue
		case !sc[lagKey(g)]:
			first, last := g.Range()
			no.reason = fmt.Sprintf("the LAG of the switch in the ports %d-%d was changed after this plan was made", first, last)
		default:
			var err error
			if settings, no.reason, err = lagSettings(st, desPorts, w, sc); err != nil {
				return nil, err
			}
			if no.reason != "" {
				no.reason = fmt.Sprintf("%s is not made: %s", lagName(w), no.reason)
			}
		}
		if no.reason != "" {
			refuse(g, no)
			continue
		}
		out.members = out.members.Union(w)
		out.settings = append(out.settings, settings...)
		out.set = append(out.set, set)
	}
	return out, nil
}

// lagSettings returns the writes for the ports of a new LAG that must come before it. refusal is not empty when the
// switch would refuse the LAG, or when a port must not be enabled before the LAG.
func lagSettings(st *state, desPorts map[model.PortID]*modelv1.PortConfig, ports model.PortSet, sc scope) (steps []step, refusal string, err error) {
	type member struct {
		cp   model.Port
		want model.PortConfig
	}
	var ms []member
	open := false // a port of the LAG is enabled, also without this plan
	for _, p := range ports.Ports() {
		cp, _ := st.port(p)
		m := member{cp, model.PortConfig{ID: p, Enabled: cp.Enabled, Speed: cp.ConfiguredSpeed, FlowControl: cp.ConfiguredFlowControl}}
		if sc[key{modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE, int32(p)}] {
			if _, m.want, err = portSetting(st, desPorts, p); err != nil {
				return nil, "", err
			}
		}
		open = open || cp.Enabled && m.want.Enabled
		ms = append(ms, m)
	}
	for _, m := range ms {
		p, opens := m.want.ID, m.want.Enabled && !m.cp.Enabled
		switch {
		case open && !m.want.Enabled:
			return nil, fmt.Sprintf("port %d is disabled, and the ports of a LAG must be all enabled or all disabled", p), nil
		case open && opens:
			if v := st.vlanNotIn(p, desPorts[p]); v != 0 {
				return nil, fmt.Sprintf("port %d is disabled, and it has VLAN %d, which it must not have in the LAG; enable it as a normal port first, then add it to the LAG", p, v), nil
			}
		case opens:
			m.want.Enabled, opens = false, false // after the LAG and its VLANs
		}
		if m.want.Enabled == m.cp.Enabled && m.want.Speed == m.cp.ConfiguredSpeed {
			continue
		}
		s := configurePort(m.want)
		if opens {
			s.enables = p
		}
		steps = append(steps, s)
	}
	return steps, "", nil
}

// lag returns the ports of a LAG.
func (s *state) lag(g model.LAGID) model.PortSet {
	for _, l := range s.lags {
		if l.ID == g {
			return l.Ports
		}
	}
	return 0
}

// vlanNotIn returns a VLAN or the PVID that port p has now and that pc does not have, or 0. The port keeps its VLANs when pc
// does not manage them.
func (s *state) vlanNotIn(p model.PortID, pc *modelv1.PortConfig) model.VLANID {
	allowed := slices.Concat(pc.GetUntagged(), pc.GetTagged())
	if len(allowed) == 0 && !pc.GetNoVlan() {
		return 0
	}
	for _, v := range s.dot1q.VLANs {
		if members(v).Has(p) && !slices.Contains(allowed, int32(v.ID)) {
			return v.ID
		}
	}
	for _, v := range s.dot1q.PVIDs {
		if v.Port == p && !slices.Contains(allowed, int32(v.PVID)) {
			return v.PVID
		}
	}
	return 0
}

// makeLAGs does the writes that make a LAG. It returns the LAGs that are not in effect after that, with the reason, and a
// new reading of the switch. It disables the ports again that it enabled for such a LAG.
func (t *Target) makeLAGs(ctx context.Context, steps []step) (map[model.LAGID]string, *state, error) {
	errs := make([]error, len(steps))
	for i, s := range steps {
		if errs[i] = ctx.Err(); errs[i] == nil {
			errs[i] = s.run(ctx, t.c)
		}
	}
	// An interrupted apply must look too: a port can be enabled without its LAG.
	ctx = context.WithoutCancel(ctx)
	st, err := t.readState(ctx)
	if err != nil {
		return nil, nil, err
	}
	failed := map[model.LAGID]string{}
	closed := false
	for i, s := range steps {
		g := model.LAGID(s.key.n)
		if s.lag.IsEmpty() || st.lag(g) == s.lag {
			continue
		}
		failed[g] = fmt.Sprintf("the switch accepted %s, but did not keep it", lagName(s.lag))
		if errs[i] != nil {
			failed[g] = fmt.Sprintf("%s: %v", s.desc, errs[i])
		}
		for j, e := range steps[:i] {
			other := e.key.kind == modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE && !s.lag.Has(model.PortID(e.key.n))
			if e.lag.IsEmpty() && !other && errs[j] != nil {
				failed[g] += fmt.Sprintf(" (before that, %s: %v)", e.desc, errs[j])
			}
			if e.enables == 0 || !s.lag.Has(e.enables) {
				continue
			}
			if p, _ := st.port(e.enables); p.Enabled {
				closed = true
				if err := t.closePort(ctx, p); err != nil {
					failed[g] += fmt.Sprintf(" (%v)", err)
				}
			}
		}
	}
	if closed {
		if st, err = t.readState(ctx); err != nil {
			return nil, nil, err
		}
	}
	return failed, st, nil
}

// closePort disables a port again that was enabled for its LAG. It works also in an interrupted apply.
func (t *Target) closePort(ctx context.Context, p model.Port) error {
	off := model.PortConfig{ID: p.ID, Speed: p.ConfiguredSpeed, FlowControl: p.ConfiguredFlowControl}
	if err := t.c.SetPort(context.WithoutCancel(ctx), off); err != nil {
		return fmt.Errorf("port %d is enabled, and it was not possible to disable it again: %w", p.ID, err)
	}
	return nil
}
