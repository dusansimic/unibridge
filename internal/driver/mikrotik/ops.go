// SPDX-License-Identifier: BSD-2-Clause

package mikrotik

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// key names the thing a change is about. A write step covers one or more keys.
type key struct {
	kind modelv1.ChangeKind
	n    int32 // port or VLAN
}

const (
	vlanCreate = modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE
	vlanDelete = modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE
	portPVID   = modelv1.ChangeKind_CHANGE_KIND_PORT_PVID
	portVLANs  = modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP
	portEnable = modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE
)

func keyOf(c *modelv1.Change) (key, bool) {
	switch c.GetKind() {
	case vlanCreate, vlanDelete:
		return key{c.GetKind(), c.GetVlan()}, true
	case portPVID, portVLANs, portEnable:
		return key{c.GetKind(), c.GetPort()}, true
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

// numbers returns the sorted ports or VLANs of the keys with one of these kinds.
func (sc scope) numbers(kinds ...modelv1.ChangeKind) []int32 {
	var out []int32
	for k := range sc {
		if slices.Contains(kinds, k.kind) {
			out = append(out, k.n)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// request is one write to the device.
type request struct {
	method, menu string
	id           string // empty for PUT
	body         map[string]string
}

// Write phases, in order.
const (
	phaseCreate = iota + 1
	phaseRows
	phasePorts
	phaseEnable
	phaseDelete
)

type step struct {
	phase int
	keys  []key // the changes this step is a part of
	needs []key // the changes that must have no failed step before this one
	desc  string
	req   request
}

type refusal struct {
	why       string
	protected bool
}

type built struct {
	steps   []step
	refused map[key]refusal
}

// portPlan is the state one port must have after the apply.
type portPlan struct {
	n                int32
	name             string
	cur              *member
	tagged, untagged vlanSet
	pvid             int
	frameTypes       string
	keys             []key
}

// frameTypesFor selects the frame-types for a membership. It keeps the current value when that fits.
func frameTypesFor(tagged, untagged vlanSet, current string) string {
	switch {
	case len(untagged) == 0:
		return admitTagged
	case len(tagged) > 0 || current == admitTagged:
		return admitAll
	}
	return current
}

func managed(pc *modelv1.PortConfig) bool { return len(pc.GetUntagged())+len(pc.GetTagged()) > 0 }

func desiredPorts(des *modelv1.SwitchConfig) map[int32]*modelv1.PortConfig {
	out := map[int32]*modelv1.PortConfig{}
	for _, pc := range des.GetPorts() {
		out[pc.GetIndex()] = pc
	}
	return out
}

// buildSteps computes the writes that turn the reading st into the desired state, for the keys in sc only. It does
// not write. Changes that the driver does not make go to refused. The same function runs in Plan (to find the
// refusals), in Apply (to write) and after Apply (to find what is still pending). Port and VLAN numbers in sc must
// be in range.
func buildSteps(st *state, des *modelv1.SwitchConfig, sc scope, prot map[int32]bool) *built {
	out := &built{refused: map[key]refusal{}}
	refuse := func(protected bool, why string, keys ...key) {
		for _, k := range keys {
			out.refused[k] = refusal{why: why, protected: protected}
		}
	}
	protMsg := func(n int32) string { return fmt.Sprintf("port %d is protected", n) }
	desired := desiredPorts(des)

	// The target state of each port with a PVID or membership change.
	var plans []*portPlan
	for _, n := range sc.numbers(portPVID, portVLANs) {
		pvidKey, vlansKey := key{portPVID, n}, key{portVLANs, n}
		var keys []key
		for _, k := range []key{pvidKey, vlansKey} {
			if sc[k] {
				keys = append(keys, k)
			}
		}
		dp, pc := st.ports[n-1], desired[n]
		switch {
		case prot[n]:
			refuse(true, protMsg(n), keys...)
			continue
		case dp.bridge == nil:
			refuse(false, fmt.Sprintf("port %d is not a port of the bridge", n), keys...)
			continue
		case pc == nil || (sc[vlansKey] && !managed(pc)):
			refuse(false, fmt.Sprintf("the plan has no desired VLANs for port %d", n), keys...)
			continue
		}
		p := &portPlan{n: n, name: dp.Name, cur: dp.bridge, keys: keys, pvid: dp.bridge.pvid}
		if sc[vlansKey] {
			p.tagged, p.untagged = setOf(pc.GetTagged()), setOf(pc.GetUntagged())
		} else {
			p.tagged, p.untagged = st.configured(dp.Name)
		}
		if sc[pvidKey] && pc.Pvid != nil {
			p.pvid = int(pc.GetPvid())
		}
		if !p.untagged[p.pvid] && (len(p.untagged) > 0 || (sc[pvidKey] && !managed(pc))) {
			refuse(false, fmt.Sprintf("PVID %d of port %d is not an untagged VLAN of the port", p.pvid, n), keys...)
			continue
		}
		p.frameTypes = frameTypesFor(p.tagged, p.untagged, p.cur.frameTypes)
		plans = append(plans, p)
	}

	// VLAN table entries. An entry changes only for the ports in plans, all other names stay.
	creates := vlanSet{}
	for _, v := range sc.numbers(vlanCreate) {
		creates[int(v)] = true
	}
	ids := maps.Clone(creates)
	for v := range st.static {
		ids[v] = true
	}
	for _, p := range plans {
		maps.Copy(ids, p.tagged)
		maps.Copy(ids, p.untagged)
	}
	names := map[int]string{}
	for _, v := range des.GetVlans() {
		names[int(v.GetId())] = v.GetName()
	}
	for _, v32 := range ids.sorted() {
		v := int(v32)
		e := st.static[v]
		var tagged, untagged []string
		if e != nil {
			tagged, untagged = e.tagged, e.untagged
		}
		var keys []key
		for _, p := range plans {
			// The PVID gives the untagged membership. Keep a static entry for it when there is one.
			wantUntagged := p.untagged[v] && (v != p.pvid || slices.Contains(untagged, p.name))
			t, tc := setListed(tagged, p.name, p.tagged[v])
			u, uc := setListed(untagged, p.name, wantUntagged)
			if tagged, untagged = t, u; tc || uc {
				keys = append(keys, p.keys...)
			}
		}
		lists := map[string]string{"tagged": strings.Join(tagged, ","), "untagged": strings.Join(untagged, ",")}
		switch {
		case e != nil && len(keys) > 0:
			out.steps = append(out.steps, step{
				phase: phaseRows, keys: keys, desc: fmt.Sprintf("set members of VLAN %d", v),
				req: request{method: "PATCH", menu: menuRow, id: e.id, body: lists},
			})
		case e == nil && (creates[v] || len(tagged)+len(untagged) > 0):
			body := map[string]string{"bridge": st.bridge, "vlan-ids": strconv.Itoa(v)}
			maps.Copy(body, lists)
			maps.DeleteFunc(body, func(_, s string) bool { return s == "" })
			if names[v] != "" {
				body["comment"] = names[v]
			}
			s := step{phase: phaseRows, keys: keys, desc: fmt.Sprintf("add members of VLAN %d", v), req: request{method: "PUT", menu: menuRow, body: body}}
			if creates[v] {
				s.phase, s.desc = phaseCreate, fmt.Sprintf("create VLAN %d", v)
				s.keys = append(s.keys, key{vlanCreate, v32})
			}
			out.steps = append(out.steps, s)
		}
	}

	// Port settings, in one request, so that the port moves in one step.
	for _, p := range plans {
		body := map[string]string{}
		if p.pvid != p.cur.pvid {
			body["pvid"] = strconv.Itoa(p.pvid)
		}
		if p.frameTypes != p.cur.frameTypes {
			body["frame-types"] = p.frameTypes
		}
		if !p.cur.ingress {
			body["ingress-filtering"] = "true"
		}
		if len(body) > 0 {
			out.steps = append(out.steps, step{
				// After a failed VLAN table write the port keeps its old PVID: with the new one it could lose all VLANs.
				phase: phasePorts, keys: p.keys, needs: p.keys, desc: fmt.Sprintf("configure the bridge port %d", p.n),
				req: request{method: "PATCH", menu: menuPort, id: p.cur.id, body: body},
			})
		}
	}

	for _, n := range sc.numbers(portEnable) {
		k := key{portEnable, n}
		dp, pc := st.ports[n-1], desired[n]
		switch {
		case prot[n]:
			refuse(true, protMsg(n), k)
		case pc == nil || pc.Enabled == nil:
			refuse(false, fmt.Sprintf("the plan has no desired state for port %d", n), k)
		case (dp.Disabled != "true") != pc.GetEnabled():
			out.steps = append(out.steps, step{
				phase: phaseEnable, keys: []key{k}, desc: fmt.Sprintf("enable or disable port %d", n),
				req: request{method: "PATCH", menu: menuEthernet, id: dp.ID, body: map[string]string{"disabled": strconv.FormatBool(!pc.GetEnabled())}},
			})
		}
	}

	buildDeletes(st, sc, prot, plans, out, refuse)
	slices.SortStableFunc(out.steps, func(a, b step) int { return a.phase - b.phase })
	return out
}

// setListed returns list with or without name and reports a change. It keeps the order of the other names.
func setListed(list []string, name string, want bool) ([]string, bool) {
	switch has := slices.Contains(list, name); {
	case has == want:
		return list, false
	case want:
		return append(slices.Clip(list), name), true
	}
	return slices.DeleteFunc(slices.Clone(list), func(n string) bool { return n == name }), true
}

// buildDeletes adds the steps that remove VLAN table entries, and refuses the deletes of VLANs that stay in use.
func buildDeletes(st *state, sc scope, prot map[int32]bool, plans []*portPlan, out *built,
	refuse func(bool, string, ...key),
) {
	own := st.ownVLANs()
	for _, v32 := range sc.numbers(vlanDelete) {
		v, k := int(v32), key{vlanDelete, v32}
		if v == defaultVLAN || own[v] {
			refuse(false, fmt.Sprintf("the device itself uses VLAN %d", v), k)
			continue
		}
		var listed []string
		e := st.static[v]
		if e != nil {
			listed = slices.Concat(e.tagged, e.untagged)
		}
		isMember := func(name string) bool {
			tagged, untagged := st.membership(name)
			return tagged[v] || untagged[v] || slices.Contains(listed, name)
		}
		var needs []key
		var protMembers, members []string
		devices := map[string]bool{}
		for i, dp := range st.ports {
			n := int32(i + 1)
			devices[dp.Name] = true
			was := isMember(dp.Name)
			if prot[n] {
				if was {
					protMembers = append(protMembers, dp.Name)
				}
				continue
			}
			stays := was
			if j := slices.IndexFunc(plans, func(p *portPlan) bool { return p.n == n }); j >= 0 {
				p := plans[j]
				stays = p.tagged[v] || p.untagged[v] || st.learned(dp.Name, v)
				if was {
					needs = append(needs, p.keys...)
				}
			}
			if stays {
				members = append(members, dp.Name)
			}
		}
		others := slices.Concat(slices.Collect(maps.Keys(st.bridged)), listed)
		slices.Sort(others)
		for _, name := range slices.Compact(others) {
			if !devices[name] && isMember(name) {
				members = append(members, name)
			}
		}
		switch {
		case len(protMembers) > 0:
			refuse(true, fmt.Sprintf("VLAN %d has protected ports as members: %s", v, strings.Join(protMembers, ", ")), k)
		case len(members) > 0:
			refuse(false, fmt.Sprintf("VLAN %d still has members: %s", v, strings.Join(members, ", ")), k)
		case e != nil:
			out.steps = append(out.steps, step{
				phase: phaseDelete, keys: []key{k}, needs: needs, desc: fmt.Sprintf("delete VLAN %d", v),
				req: request{method: "DELETE", menu: menuRow, id: e.id},
			})
		}
	}
}

// learned reports a membership from a dynamic entry that does not come from the PVID, for example from 802.1X.
func (st *state) learned(name string, v int) bool {
	m := st.memberOf(name)
	return slices.ContainsFunc(st.dynamic, func(e vlanEntry) bool {
		return slices.Contains(e.vlans, v) &&
			(slices.Contains(e.tagged, name) || (slices.Contains(e.untagged, name) && (m == nil || v != m.pvid)))
	})
}

var reID = regexp.MustCompile(`^\*[0-9A-Fa-f]+$`)

var errRefused = errors.New("mikrotik: write refused by the guard")

// guard is the second and independent check of each write, directly before the request. It uses only the reading
// the steps came from and the request. It allows changes to non-protected ports and to nothing else.
func guard(st *state, prot map[int32]bool, r request) error {
	refused := func(format string, args ...any) error {
		return fmt.Errorf("%w: "+format, append([]any{errRefused}, args...)...)
	}
	if r.method != "PUT" && !reID.MatchString(r.id) {
		return refused("%q is not an ID", r.id)
	}
	// port returns the device port with this name, 0 when there is none.
	port := func(name string) int32 {
		return int32(slices.IndexFunc(st.ports, func(p devicePort) bool { return p.Name == name })) + 1
	}
	writable := func(name string) error {
		switch n := port(name); {
		case n == 0:
			return refused("%q is not a port of the switch", name)
		case prot[n]:
			return fmt.Errorf("%w (port %d)", ErrProtectedPort, n)
		}
		return nil
	}
	onlyKeys := func(allowed ...string) error {
		for k := range r.body {
			if !slices.Contains(allowed, k) {
				return refused("the driver never writes %q in %s", k, r.menu)
			}
		}
		return nil
	}
	switch {
	case r.menu == menuPort && r.method == "PATCH":
		for name, m := range st.bridged {
			if m.id == r.id {
				return errors.Join(writable(name), onlyKeys("pvid", "frame-types", "ingress-filtering"))
			}
		}
		return refused("%s is not a port of the bridge", r.id)
	case r.menu == menuEthernet && r.method == "PATCH":
		for _, p := range st.ports {
			if p.ID == r.id {
				return errors.Join(writable(p.Name), onlyKeys("disabled"))
			}
		}
		return refused("%s is not a port of the switch", r.id)
	case r.menu != menuRow:
		return refused("the driver never sends %s %s", r.method, r.menu)
	}

	var old vlanEntry
	v := 0
	if r.method == "PUT" {
		if err := onlyKeys("bridge", "vlan-ids", "tagged", "untagged", "comment"); err != nil {
			return err
		}
		v = atoi(r.body["vlan-ids"])
		if r.id != "" || r.body["bridge"] != st.bridge || v < 1 || v > maxVLAN || st.static[v] != nil {
			return refused("a new entry needs the bridge and one VLAN without an entry")
		}
	} else {
		for vlan, e := range st.static {
			if e.id == r.id {
				old, v = *e, vlan
			}
		}
		if v == 0 {
			return refused("%s is not a static VLAN entry of the bridge", r.id)
		}
	}
	newTagged, newUntagged := old.tagged, old.untagged
	switch r.method {
	case "PATCH":
		if err := onlyKeys("tagged", "untagged"); err != nil {
			return err
		}
		fallthrough
	case "PUT":
		if s, ok := r.body["tagged"]; ok {
			newTagged = splitList(s)
		}
		if s, ok := r.body["untagged"]; ok {
			newUntagged = splitList(s)
		}
	case "DELETE":
		if v == defaultVLAN || st.ownVLANs()[v] {
			return refused("the device itself uses VLAN %d", v)
		}
		for i, p := range st.ports {
			tagged, untagged := st.membership(p.Name)
			if prot[int32(i+1)] && (tagged[v] || untagged[v]) {
				return fmt.Errorf("%w (port %d is in VLAN %d)", ErrProtectedPort, i+1, v)
			}
		}
		newTagged, newUntagged = nil, nil
		if len(r.body) > 0 {
			return refused("DELETE has no body")
		}
	default:
		return refused("the driver never sends %s %s", r.method, r.menu)
	}
	for _, name := range slices.Concat(old.tagged, old.untagged, newTagged, newUntagged) {
		// A DELETE removes the entry, so it also touches a name that only the old entry lists.
		if slices.Contains(old.tagged, name) == slices.Contains(newTagged, name) &&
			slices.Contains(old.untagged, name) == slices.Contains(newUntagged, name) {
			continue
		}
		if err := writable(name); err != nil {
			return err
		}
	}
	return nil
}

// write sends one request. Each write of the driver goes through this function.
func (t *Target) write(ctx context.Context, st *state, r request) error {
	if err := guard(st, t.protected, r); err != nil {
		return err
	}
	path := r.menu
	if r.id != "" {
		path += "/" + r.id
	}
	return t.c.do(ctx, r.method, path, r.body, nil)
}
