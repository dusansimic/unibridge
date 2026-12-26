// SPDX-License-Identifier: BSD-2-Clause

package mikrotik

import (
	"cmp"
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

// Write phases, in order. A port gets its new VLANs before it loses the old ones: make before break.
const (
	phaseCreate = iota + 1
	phaseAdd    // add names to entries, and move names between tagged and untagged
	phasePorts
	phaseRemove // remove names from entries
	phaseEnable
	phaseDelete
)

type step struct {
	phase int
	vlan  int   // of a VLAN table write, else 0
	port  int32 // of a VLAN table write for one port only, else 0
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

// managed reports whether pc says which VLANs the port has. With no_vlan it has none: then the port is in no VLAN table
// entry, admits only tagged frames and has ingress filtering, so RouterOS drops all its frames.
func managed(pc *modelv1.PortConfig) bool {
	return pc.GetNoVlan() || len(pc.GetUntagged())+len(pc.GetTagged()) > 0
}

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
		// Without a membership change in the plan, no change shows other settings, so they stay.
		p.frameTypes = p.cur.frameTypes
		switch {
		case sc[vlansKey]:
			p.frameTypes = frameTypesFor(p.tagged, p.untagged, p.cur.frameTypes)
		case p.cur.frameTypes == admitTagged && len(p.untagged)+len(pc.GetUntagged()) > 0:
			refuse(false, fmt.Sprintf("PVID %d of port %d needs another frame-types than %s, and the plan has no change "+
				"of the VLANs of the port", p.pvid, n, admitTagged), keys...)
			continue
		}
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
		// Each edit is one request. It starts from the entry as it is: recompute puts the earlier edits in.
		type edit struct {
			phase            int
			port             int32
			tagged, untagged []string
			keys             []key
		}
		var edits []*edit
		editFor := func(phase int, port int32) *edit {
			for _, ed := range edits {
				if ed.phase == phase && ed.port == port {
					return ed
				}
			}
			edits = append(edits, &edit{phase: phase, port: port, tagged: tagged, untagged: untagged})
			return edits[len(edits)-1]
		}
		if creates[v] && e == nil {
			editFor(phaseCreate, 0).keys = []key{{vlanCreate, v32}}
		}
		for _, p := range plans {
			// The PVID gives the untagged membership. Keep a static entry for it when there is one.
			wantUntagged := p.untagged[v] && (v != p.pvid || slices.Contains(untagged, p.name))
			_, tc := setListed(tagged, p.name, p.tagged[v])
			_, uc := setListed(untagged, p.name, wantUntagged)
			if !tc && !uc {
				continue
			}
			// RouterOS (7.24.8 and 7.25.3) has a fault: when one request changes several ports whose PVID is this VLAN,
			// some of them lose the VLAN, and the tables do not show it. So each of them gets its own request.
			phase, port := phaseAdd, int32(0)
			switch {
			case v == p.pvid || v == p.cur.pvid:
				port = p.n
			case creates[v] && e == nil:
				phase = phaseCreate
			}
			if !p.tagged[v] && !wantUntagged {
				phase = phaseRemove
			}
			ed := editFor(phase, port)
			ed.tagged, _ = setListed(ed.tagged, p.name, p.tagged[v])
			ed.untagged, _ = setListed(ed.untagged, p.name, wantUntagged)
			ed.keys = append(ed.keys, p.keys...)
		}
		for _, ed := range edits {
			s := step{phase: ed.phase, vlan: v, port: ed.port, keys: ed.keys, desc: fmt.Sprintf("set members of VLAN %d", v)}
			body := map[string]string{"tagged": strings.Join(ed.tagged, ","), "untagged": strings.Join(ed.untagged, ",")}
			if e != nil {
				s.req = request{method: "PATCH", menu: menuRow, id: e.id, body: body}
				out.steps = append(out.steps, s)
				continue
			}
			maps.DeleteFunc(body, func(_, s string) bool { return s == "" })
			body["bridge"], body["vlan-ids"] = st.bridge, strconv.Itoa(v)
			if names[v] != "" {
				body["comment"] = names[v]
			}
			s.req = request{method: "PUT", menu: menuRow, body: body}
			switch {
			case ed.phase == phaseCreate:
				s.desc = fmt.Sprintf("create VLAN %d", v)
			case creates[v]:
				s.needs = []key{{vlanCreate, v32}}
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
		if sc[key{portVLANs, p.n}] && !p.cur.ingress {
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
		// A port whose VLANs are not right yet must not come up: it could be in a VLAN that UniFi blocks.
		var needs []key
		vlansRefused := ""
		if pc.GetEnabled() {
			for _, vk := range []key{{portPVID, n}, {portVLANs, n}} {
				if sc[vk] {
					needs = append(needs, vk)
					vlansRefused = cmp.Or(vlansRefused, out.refused[vk].why)
				}
			}
		}
		switch {
		case prot[n]:
			refuse(true, protMsg(n), k)
		case pc == nil || pc.Enabled == nil:
			refuse(false, fmt.Sprintf("the plan has no desired state for port %d", n), k)
		case (dp.Disabled != "true") == pc.GetEnabled():
		case vlansRefused != "":
			refuse(false, fmt.Sprintf("port %d is not enabled: %s", n, vlansRefused), k)
		default:
			out.steps = append(out.steps, step{
				phase: phaseEnable, keys: []key{k}, needs: needs, desc: fmt.Sprintf("enable or disable port %d", n),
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
	// The membership of a name is read once, not once for each VLAN: the table and the list of deletes can be long.
	all := map[string]vlanSet{}
	membership := func(name string) vlanSet {
		if all[name] == nil {
			tagged, untagged := st.membership(name)
			maps.Copy(tagged, untagged)
			all[name] = tagged
		}
		return all[name]
	}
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
		isMember := func(name string) bool { return membership(name)[v] || slices.Contains(listed, name) }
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
				phase: phaseDelete, vlan: v, keys: []key{k}, needs: needs, desc: fmt.Sprintf("delete VLAN %d", v),
				req: request{method: "DELETE", menu: menuRow, id: e.id},
			})
		}
	}
}

// learned reports a membership from a dynamic entry that does not come from the PVID, for example from 802.1X.
func (st *state) learned(name string, v int) bool {
	m := st.memberOf(name)
	return slices.ContainsFunc(st.dynamic, func(e vlanEntry) bool {
		_, in := slices.BinarySearch(e.vlans, v)
		return in &&
			(slices.Contains(e.tagged, name) || (slices.Contains(e.untagged, name) && (m == nil || v != m.pvid)))
	})
}

var reID = regexp.MustCompile(`^\*[0-9A-Fa-f]+$`)

var errRefused = errors.New("mikrotik: write refused by the guard")

// guard is the second and independent check of each write, directly before the request. It uses only a reading (for
// the VLAN table the one of recompute) and the request. It allows changes to non-protected ports and to nothing else.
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

// recompute reads the VLAN table again, directly before a write to it, and computes the write of step s again from
// that reading. A PATCH replaces the whole list of an entry, so a change by hand since the first reading must be in
// it. Ports with a failed step are not in the new scope: they keep their old VLANs, and they do not stop the removal
// of other ports. The request is nil when nothing is to do. A refusal of a key of s goes into refused.
func (t *Target) recompute(ctx context.Context, st *state, desired *modelv1.SwitchConfig, sc scope, s step,
	failures map[key]error, refused map[key]refusal,
) (*state, *request, error) {
	var rows []rowRecord
	if err := t.c.get(ctx, menuRow, rowProperties, &rows); err != nil {
		return nil, nil, fmt.Errorf("read the VLAN table again: %w", err)
	}
	now := *st
	now.static, now.dynamic = map[int]*vlanEntry{}, nil
	if err := now.addRows(rows); err != nil {
		return nil, nil, err
	}
	rest := maps.Clone(sc)
	maps.DeleteFunc(rest, func(k key, _ bool) bool {
		return (k.kind == portPVID || k.kind == portVLANs) &&
			(failures[key{portPVID, k.n}] != nil || failures[key{portVLANs, k.n}] != nil)
	})
	b := buildSteps(&now, desired, rest, t.protected)
	var err error
	for _, k := range s.keys {
		if r := b.refused[k]; r.why != "" {
			refused[k], err = r, errors.New(r.why)
		}
	}
	// The same VLAN, port and role. A create and an add are one role: a change by hand turns one into the other.
	i := slices.IndexFunc(b.steps, func(o step) bool {
		return o.vlan == s.vlan && o.port == s.port && max(o.phase, phaseAdd) == max(s.phase, phaseAdd)
	})
	if err != nil || i < 0 {
		return nil, nil, err
	}
	return &now, &b.steps[i].req, nil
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
