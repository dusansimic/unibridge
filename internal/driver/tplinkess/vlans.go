// SPDX-License-Identifier: BSD-2-Clause

package tplinkess

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"maps"
	"slices"
	"strings"

	"github.com/davidlukac/escp-go"
	"github.com/davidlukac/escp-go/model"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// The order of the VLAN writes. A write can fail and an apply can be interrupted after each write, so the
// table must be safe after each one: a port first gets its new VLANs and its new PVID, and only then loses
// its old VLANs. Such a write uses a reading of the table that is newer than all other writes. The driver does not
// take a VLAN from a port that would be in no VLAN after that, or that did not get all its new settings. Only a
// new VLAN that waits for a free place in the table does not count: an old VLAN must go first then.

// vlanTable is the 802.1Q table of the switch: the VLAN rows and the PVIDs.
type vlanTable struct {
	rows map[model.VLANID]model.Dot1QVLAN
	pvid map[model.PortID]model.VLANID
}

func tableOf(q model.Dot1Q) vlanTable {
	t := vlanTable{rows: map[model.VLANID]model.Dot1QVLAN{}, pvid: map[model.PortID]model.VLANID{}}
	for _, v := range q.VLANs {
		t.rows[v.ID] = v
	}
	for _, p := range q.PVIDs {
		t.pvid[p.Port] = p.PVID
	}
	return t
}

func (t vlanTable) clone() vlanTable {
	return vlanTable{rows: maps.Clone(t.rows), pvid: maps.Clone(t.pvid)}
}

func (t vlanTable) has(v model.VLANID) bool {
	_, ok := t.rows[v]
	return ok
}

// elsewhere reports whether p is in a VLAN other than v.
func (t vlanTable) elsewhere(p model.PortID, v model.VLANID) bool {
	for id, r := range t.rows {
		if id != v && members(r).Has(p) {
			return true
		}
	}
	return false
}

func members(v model.Dot1QVLAN) model.PortSet { return v.Tagged.Union(v.Untagged) }

func sortedKeys[K ~int, V any](m map[K]V) []K { return slices.Sorted(maps.Keys(m)) }

// vlanGoal is the part of the 802.1Q table that a plan sets.
type vlanGoal struct {
	managed model.PortSet                    // ports whose membership the plan sets
	want    map[model.VLANID]model.Dot1QVLAN // the members of each VLAN, managed ports only
	deletes map[model.VLANID]bool            // VLANs that the plan deletes
	pvid    map[model.PortID]model.VLANID    // the PVIDs that the plan sets
	max     int                              // the size of the table
}

// vlanWrite is one ESCP write of the 802.1Q table.
type vlanWrite struct {
	desc   string // names the write; the same write is never sent twice
	keys   []key
	takes  bool // it takes a VLAN from a port
	rows   bool // it changes a VLAN row, not a PVID
	run    func(ctx context.Context, c *escp.Client) error
	effect func(t vlanTable)
}

func createDesc(v model.VLANID) string { return fmt.Sprintf("create VLAN %d", v) }

func membershipKeys(ports model.PortSet) []key {
	var out []key
	for _, p := range ports.Ports() {
		out = append(out, membershipKey(p))
	}
	return out
}

func membershipKey(p model.PortID) key {
	return key{modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP, int32(p)}
}

func pvidKey(p model.PortID) key { return key{modelv1.ChangeKind_CHANGE_KIND_PORT_PVID, int32(p)} }

func rowWrite(desc string, row model.Dot1QVLAN, changed model.PortSet) *vlanWrite {
	return &vlanWrite{
		desc: desc, keys: membershipKeys(changed), rows: true,
		run:    func(ctx context.Context, c *escp.Client) error { return c.SetDot1QVLAN(ctx, row) },
		effect: func(t vlanTable) { t.rows[row.ID] = row },
	}
}

func (g *vlanGoal) create(v model.VLANID) *vlanWrite {
	w := rowWrite(createDesc(v), g.want[v], members(g.want[v]))
	w.keys = append(w.keys, key{modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE, int32(v)})
	return w
}

func (g *vlanGoal) remove(t vlanTable, v model.VLANID) *vlanWrite {
	return &vlanWrite{
		desc: fmt.Sprintf("delete VLAN %d", v), takes: true, rows: true,
		keys:   append(membershipKeys(members(t.rows[v])), key{modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE, int32(v)}),
		run:    func(ctx context.Context, c *escp.Client) error { return c.DeleteDot1QVLAN(ctx, v) },
		effect: func(t vlanTable) { delete(t.rows, v) },
	}
}

// gives returns the ports that VLAN v does not have yet, and its tagged ports that become untagged.
func (g *vlanGoal) gives(t vlanTable, v model.VLANID) (tagged, untagged model.PortSet) {
	if g.deletes[v] {
		return 0, 0
	}
	w, r := g.want[v], t.rows[v]
	return w.Tagged.Minus(members(r)), w.Untagged.Minus(r.Untagged)
}

// takes returns the ports that must leave VLAN v, and its untagged ports that become tagged.
func (g *vlanGoal) takes(t vlanTable, v model.VLANID) (leave, tag model.PortSet) {
	r := t.rows[v]
	if g.deletes[v] {
		return members(r), 0
	}
	w := g.want[v]
	return members(r).Intersect(g.managed).Minus(members(w)), w.Tagged.Intersect(r.Untagged)
}

// goes reports whether VLAN v must not exist at the end: the plan deletes it, or it loses its last member.
func (g *vlanGoal) goes(t vlanTable, v model.VLANID) bool {
	if v == defaultVLAN {
		return false
	}
	leave, _ := g.takes(t, v)
	return g.deletes[v] || members(t.rows[v]).Minus(leave).IsEmpty() && members(g.want[v]).IsEmpty()
}

// missing returns the VLANs that the plan needs and that do not exist.
func (g *vlanGoal) missing(t vlanTable) []model.VLANID {
	var out []model.VLANID
	for _, v := range sortedKeys(g.want) {
		if !t.has(v) && !g.deletes[v] && !members(g.want[v]).IsEmpty() {
			out = append(out, v)
		}
	}
	return out
}

// settled reports whether port p has all its new VLANs and its new PVID. With makeRoom, a VLAN that waits
// for a free place in the table does not count, but the PVID of the port must not be v, the VLAN that the port
// leaves.
func (g *vlanGoal) settled(t vlanTable, p model.PortID, v model.VLANID, makeRoom bool) bool {
	waits := func(u model.VLANID) bool { return makeRoom && !t.has(u) }
	for u := range g.want {
		if tg, un := g.gives(t, u); tg.Union(un).Has(p) && !waits(u) {
			return false
		}
	}
	u, ok := g.pvid[p]
	return !ok || t.pvid[p] == u || waits(u) && t.pvid[p] != v
}

// mayLeave reports whether port p can lose VLAN v now.
func (g *vlanGoal) mayLeave(t vlanTable, p model.PortID, v model.VLANID, makeRoom bool) bool {
	return t.elsewhere(p, v) && g.settled(t, p, v, makeRoom)
}

func filter(s model.PortSet, keep func(model.PortID) bool) model.PortSet {
	var out model.PortSet
	for _, p := range s.Ports() {
		if keep(p) {
			out = out.Union(p.AsSet())
		}
	}
	return out
}

// next returns the next safe write, or nil when nothing is left or when nothing that is left is safe.
// tried has the writes that were sent: a write that did not work is not sent again.
func (g *vlanGoal) next(t vlanTable, tried map[string]bool) *vlanWrite {
	for ws := range g.writes(t) {
		if w := g.choose(t, ws, tried); w != nil {
			return w
		}
	}
	return nil
}

// tight reports whether the table does not have room for all VLANs that the plan still needs.
func (g *vlanGoal) tight(t vlanTable) bool { return len(g.missing(t)) > g.max-len(t.rows) }

// writes returns the writes that are safe in t, the one to do first at the start. Each element has one write,
// or several writes to choose from: when the table is tight, the first one can block the other ones.
func (g *vlanGoal) writes(t vlanTable) iter.Seq[[]*vlanWrite] {
	return func(yield func([]*vlanWrite) bool) {
		one := func(w *vlanWrite) bool { return yield([]*vlanWrite{w}) }
		if len(t.rows) < g.max {
			var creates []*vlanWrite
			for _, v := range g.missing(t) {
				creates = append(creates, g.create(v))
			}
			if g.tight(t) {
				if !yield(creates) {
					return
				}
				creates = nil
			}
			for _, w := range creates {
				if !one(w) {
					return
				}
			}
		}
		for _, v := range sortedKeys(g.want) {
			tg, un := g.gives(t, v)
			add := tg.Union(un)
			if !t.has(v) || add.IsEmpty() {
				continue
			}
			r := t.rows[v]
			r.Tagged, r.Untagged = r.Tagged.Union(tg).Minus(un), r.Untagged.Union(un)
			if !one(rowWrite(fmt.Sprintf("add ports %s to VLAN %d", add, v), r, add)) {
				return
			}
		}
		for _, p := range sortedKeys(g.pvid) {
			if w := g.setPVID(t, p); w != nil && !one(w) {
				return
			}
		}
		// From here on, a port loses something.
		rows := sortedKeys(t.rows)
		for _, v := range rows {
			if w := g.take(t, v); w != nil && !g.goes(t, v) && !one(w) {
				return
			}
		}
		for _, v := range rows {
			if g.deletable(t, v, false) && !one(g.remove(t, v)) {
				return
			}
		}
		if len(t.rows) >= g.max && g.tight(t) {
			var room []*vlanWrite
			for _, v := range rows {
				if g.deletable(t, v, true) {
					room = append(room, g.remove(t, v))
				}
			}
			if len(room) > 0 && !yield(room) {
				return
			}
		}
		// A VLAN that must go but has a port that cannot leave: the other ports leave.
		for _, v := range rows {
			if w := g.take(t, v); w != nil && g.goes(t, v) && !one(w) {
				return
			}
		}
	}
}

// maxSimulated limits how many tables choose looks at, so that a large plan does not take long.
const maxSimulated = 300

// choose returns the first of the writes after which all other ones have a safe way. If there is none, it
// returns the first write, but not after a write of ws failed: another one could take the last free place of
// the table, and then no later plan works. It returns nil when there is nothing to send.
func (g *vlanGoal) choose(t vlanTable, ws []*vlanWrite, tried map[string]bool) *vlanWrite {
	failed := slices.ContainsFunc(ws, func(w *vlanWrite) bool { return tried[w.desc] })
	if len(ws) > 1 {
		seen := map[string]bool{}
		for _, w := range ws {
			if !tried[w.desc] && g.completes(t, w, seen) {
				return w
			}
		}
	}
	if failed {
		return nil
	}
	return ws[0]
}

// completes reports whether the plan can be completed after w. seen has the tables that were looked at
// before, without success. It gives up when there are too many.
func (g *vlanGoal) completes(t vlanTable, w *vlanWrite, seen map[string]bool) bool {
	t = t.clone()
	for {
		w.effect(t)
		id := fmt.Sprint(t.rows, t.pvid)
		if seen[id] || len(seen) >= maxSimulated {
			return false
		}
		seen[id] = true
		var ws []*vlanWrite
		for ws = range g.writes(t) {
			break
		}
		switch len(ws) {
		case 0:
			return len(g.pending(t)) == 0
		case 1:
			w = ws[0]
		default:
			return slices.ContainsFunc(ws, func(w *vlanWrite) bool { return g.completes(t, w, seen) })
		}
	}
}

// take returns the write that takes VLAN v from the ports that can lose it now, or nil. A VLAN without members
// cannot exist, so there is no such write when the VLAN would have none.
func (g *vlanGoal) take(t vlanTable, v model.VLANID) *vlanWrite {
	leave, tag := g.takes(t, v)
	leave = filter(leave, func(p model.PortID) bool { return g.mayLeave(t, p, v, false) })
	tag = filter(tag, func(p model.PortID) bool { return g.settled(t, p, v, false) })
	r := t.rows[v]
	r.Tagged, r.Untagged = r.Tagged.Union(tag).Minus(leave), r.Untagged.Minus(tag).Minus(leave)
	if leave.Union(tag).IsEmpty() || members(r).IsEmpty() {
		return nil
	}
	var what []string
	if !leave.IsEmpty() {
		what = append(what, fmt.Sprintf("remove ports %s from VLAN %d", leave, v))
	}
	if !tag.IsEmpty() {
		what = append(what, fmt.Sprintf("tag ports %s in VLAN %d", tag, v))
	}
	w := rowWrite(strings.Join(what, " and "), r, leave.Union(tag))
	w.takes = true
	return w
}

// setPVID returns the write for the PVID of port p. It returns nil when there is nothing to do, or when the
// VLAN does not exist yet or does not have the port yet.
func (g *vlanGoal) setPVID(t vlanTable, p model.PortID) *vlanWrite {
	v, ok := g.pvid[p]
	if !ok || t.pvid[p] == v || !t.has(v) || members(g.want[v]).Has(p) && !members(t.rows[v]).Has(p) {
		return nil
	}
	return &vlanWrite{
		desc: fmt.Sprintf("set PVID of port %d to %d", p, v), keys: []key{pvidKey(p)},
		run: func(ctx context.Context, c *escp.Client) error {
			return c.SetPVIDs(ctx, []model.PortPVID{{Port: p, PVID: v}})
		},
		effect: func(t vlanTable) { t.pvid[p] = v },
	}
}

// deletable reports whether VLAN v must go and can go now.
func (g *vlanGoal) deletable(t vlanTable, v model.VLANID, makeRoom bool) bool {
	in := members(t.rows[v])
	return g.goes(t, v) && filter(in, func(p model.PortID) bool { return g.mayLeave(t, p, v, makeRoom) }) == in
}

// pending returns the changes that are not in effect in t.
func (g *vlanGoal) pending(t vlanTable) map[key]bool {
	out := map[key]bool{}
	mark := func(ks ...key) {
		for _, k := range ks {
			out[k] = true
		}
	}
	for v, w := range g.want {
		r := t.rows[v]
		mark(membershipKeys(w.Tagged.Minus(r.Tagged).Union(w.Untagged.Minus(r.Untagged)))...)
		if !t.has(v) && !members(w).IsEmpty() {
			mark(key{modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE, int32(v)})
		}
	}
	for v, r := range t.rows {
		mark(membershipKeys(members(r).Intersect(g.managed).Minus(members(g.want[v])))...)
		if g.deletes[v] {
			mark(key{modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE, int32(v)})
		}
	}
	for p, v := range g.pvid {
		if t.pvid[p] != v {
			mark(pvidKey(p))
		}
	}
	return out
}

// vlanResult is what writeVLANs did.
type vlanResult struct {
	table  vlanTable // the last known table
	tried  map[string]bool
	failed map[key]error // the first error of each key
	first  error         // the first error of all
	stop   error         // why the writes ended early: the apply was interrupted, or the table cannot be read
}

// writeVLANs brings the 802.1Q table to g. It starts with the reading q.
func (t *Target) writeVLANs(ctx context.Context, g *vlanGoal, q model.Dot1Q) *vlanResult {
	res := &vlanResult{table: tableOf(q), tried: map[string]bool{}, failed: map[key]error{}}
	// What was written since the last reading. A switch can accept a write and not keep it, so the driver reads
	// the rows before it moves a PVID, and the whole table before and after it takes a VLAN from a port.
	wroteRow, wrotePVID := false, false
	read := func() bool {
		q, err := t.c.Dot1Q(ctx)
		if err == nil && !q.Enabled {
			err = errors.New("the switch is not in 802.1Q mode any more")
		}
		if err != nil {
			res.stop = fmt.Errorf("read the VLAN table: %w", err)
			return false
		}
		res.table, wroteRow, wrotePVID = tableOf(q), false, false
		return true
	}
	for {
		w := g.next(res.table, res.tried)
		if wroteRow && (w == nil || w.takes || !w.rows) || wrotePVID && (w == nil || w.takes) {
			if !read() {
				return res
			}
			continue
		}
		if w == nil {
			return res
		}
		if err := ctx.Err(); err != nil {
			res.stop = err
			return res
		}
		res.tried[w.desc] = true
		err := w.run(ctx, t.c)
		if err == nil && !w.takes {
			w.effect(res.table)
			wroteRow, wrotePVID = wroteRow || w.rows, wrotePVID || !w.rows
			continue
		}
		if err != nil {
			err = fmt.Errorf("%s: %w", w.desc, err)
			if res.first == nil {
				res.first = err
			}
			for _, k := range w.keys {
				if res.failed[k] == nil {
					res.failed[k] = err
				}
			}
		}
		// The switch can have done a write that has no answer, so the driver must look.
		if !read() {
			return res
		}
	}
}

// explain says why the change k is not in effect in the table t.
func (g *vlanGoal) explain(k key, t vlanTable, res *vlanResult) string {
	if err := res.failed[k]; err != nil {
		return err.Error()
	}
	if res.stop != nil {
		return "skipped: " + res.stop.Error()
	}
	if g.tight(t) && res.first != nil {
		return fmt.Sprintf("skipped, because an earlier write failed and the VLAN table is almost full: %s", res.first)
	}
	full := func(v model.VLANID) string {
		if t.has(v) || res.tried[createDesc(v)] || len(t.rows) < g.max {
			return ""
		}
		return fmt.Sprintf("VLAN %d cannot be created: the table is full (%d VLANs), and no old VLAN can be deleted first: a port would be in no VLAN or lose the VLAN of its PVID. Take one VLAN away first, then add the new one", v, len(t.rows))
	}
	// why says what port p waits for.
	why := func(p model.PortID) string {
		for _, k := range append(membershipKeys(p.AsSet()), pvidKey(p)) {
			if err := res.failed[k]; err != nil {
				return err.Error()
			}
		}
		for _, v := range sortedKeys(g.want) {
			if s := full(v); s != "" && members(g.want[v]).Has(p) {
				return s
			}
		}
		return ""
	}
	switch k.kind {
	case modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE:
		if s := full(model.VLANID(k.n)); s != "" {
			return s
		}
	case modelv1.ChangeKind_CHANGE_KIND_PORT_PVID, modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP:
		if s := why(model.PortID(k.n)); s != "" {
			return fmt.Sprintf("skipped, port %d keeps its old setting: %s", k.n, s)
		}
		// The port can leave, but its VLAN would have no member until the other ports are in it.
		for _, v := range sortedKeys(t.rows) {
			leave, _ := g.takes(t, v)
			if leave.Has(model.PortID(k.n)) && leave == members(t.rows[v]) && !g.goes(t, v) {
				return fmt.Sprintf("skipped, port %d stays in VLAN %d: the VLAN would have no member ports, because an earlier write failed", k.n, v)
			}
		}
	case modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE:
		for _, p := range members(t.rows[model.VLANID(k.n)]).Ports() {
			if s := why(p); s != "" {
				return fmt.Sprintf("skipped, port %d still needs VLAN %d: %s", p, k.n, s)
			}
		}
	}
	return "not in effect after apply (verification failed)"
}
