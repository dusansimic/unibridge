// SPDX-License-Identifier: BSD-2-Clause

package tplinkess

import (
	"math/rand/v2"
	"slices"
	"strconv"
	"testing"

	"github.com/davidlukac/escp-go/model"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
)

const testPorts = 6

func randomTable(rnd *rand.Rand, pool []model.VLANID) vlanTable {
	t := vlanTable{rows: map[model.VLANID]model.Dot1QVLAN{}, pvid: map[model.PortID]model.VLANID{}}
	for p := model.PortID(1); p <= testPorts; p++ {
		perm := rnd.Perm(len(pool))[:1+rnd.IntN(min(3, len(pool)))]
		for i, n := range perm {
			r := t.rows[pool[n]]
			r.ID = pool[n]
			if i == 0 || rnd.IntN(4) == 0 {
				r.Untagged = r.Untagged.Union(p.AsSet())
			} else {
				r.Tagged = r.Tagged.Union(p.AsSet())
			}
			t.rows[pool[n]] = r
		}
		t.pvid[p] = pool[perm[0]]
	}
	return t
}

func stateFor(t vlanTable, size int) *state {
	st := &state{dot1q: model.Dot1Q{Enabled: true, MaxVLANs: size}}
	for _, v := range sortedKeys(t.rows) {
		st.dot1q.VLANs = append(st.dot1q.VLANs, t.rows[v])
	}
	for p := model.PortID(1); p <= testPorts; p++ {
		st.ports = append(st.ports, model.Port{ID: p, Enabled: true})
		st.dot1q.PVIDs = append(st.dot1q.PVIDs, model.PortPVID{Port: p, PVID: t.pvid[p]})
	}
	return st
}

// goalFor plans the way from cur to des, as PlanPorts does.
func goalFor(cur vlanTable, des *modelv1.SwitchConfig, size int) *vlanGoal {
	st := stateFor(cur, size)
	changes := slices.DeleteFunc(diff.Switch(st.config(), des), func(c *modelv1.Change) bool {
		return c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE && c.GetVlan() == defaultVLAN
	})
	b, err := buildSteps(st, des, scopeOf(changes), 0, nil)
	if err != nil {
		return nil
	}
	return b.vlans
}

// walk sends the writes of g to a switch that refuses write number bad, and checks the table after each one.
// It returns the last table and the number of writes.
func walk(t *testing.T, g *vlanGoal, from vlanTable, bad int) (vlanTable, int) {
	t.Helper()
	now, tried := from.clone(), map[string]bool{}
	var log []string
	for n := 1; ; n++ {
		w := g.next(now, tried)
		if w == nil {
			return now, n - 1
		}
		if n > 500 {
			t.Fatalf("no end: %q", log)
		}
		tried[w.desc] = true
		if n == bad {
			log = append(log, w.desc+" (refused)")
			continue
		}
		log = append(log, w.desc)
		w.effect(now)
		if len(now.rows) > g.max {
			t.Fatalf("%q: %d VLANs in a table for %d", log, len(now.rows), g.max)
		}
		for p := model.PortID(1); p <= testPorts; p++ {
			if !now.elsewhere(p, 0) {
				t.Fatalf("%q: port %d is in no VLAN", log, p)
			}
			if !members(now.rows[now.pvid[p]]).Has(p) {
				t.Fatalf("%q: port %d is not in the VLAN of its PVID %d", log, p, now.pvid[p])
			}
			for v, r := range now.rows {
				if members(r).Has(p) && !members(from.rows[v]).Has(p) && !members(g.want[v]).Has(p) {
					t.Fatalf("%q: port %d is in VLAN %d", log, p, v)
				}
			}
		}
	}
}

// Many random ways, also with a full table, and a refused write at each place: the table is safe after each
// write, and a new plan reaches the target.
func TestVLANWriteOrderRandom(t *testing.T) {
	const parts = 4
	for part := range uint64(parts) {
		t.Run(strconv.Itoa(int(part)), func(t *testing.T) {
			t.Parallel()
			testVLANWriteOrder(t, part, 600, parts)
		})
	}
}

func testVLANWriteOrder(t *testing.T, first, seeds, step uint64) {
	stuck, full := 0, 0
	for seed := first; seed < seeds; seed += step {
		rnd := rand.New(rand.NewPCG(seed, 1))
		from, to := randomTable(rnd, []model.VLANID{1, 2, 3, 4, 5}), randomTable(rnd, []model.VLANID{1, 4, 5, 6, 7})
		des := stateFor(to, 0).config()
		size := 32
		if rnd.IntN(2) == 0 {
			size = max(len(from.rows), len(to.rows))
		}
		g := goalFor(from, des, size)
		if g == nil {
			continue
		}
		end, writes := walk(t, g, from, 0)
		if len(g.pending(end)) > 0 {
			if size == 32 {
				t.Fatalf("seed %d: left: %v", seed, g.pending(end))
			}
			stuck++
			continue
		}
		if size < 32 {
			full++
		}
		for bad := 1; bad <= writes; bad++ {
			now, _ := walk(t, g, from, bad)
			for tries := 0; len(g.pending(now)) > 0; tries++ {
				again := goalFor(now, des, size)
				if tries == 3 || again == nil {
					t.Fatalf("seed %d: write %d was refused, a new plan does not reach the target: %v", seed, bad, g.pending(now))
				}
				now, _ = walk(t, again, now, 0)
			}
		}
	}
	t.Logf("small table: %d ways, %d without a safe way", full, stuck)
}

// Older versions could leave a port in no VLAN, with a PVID that does not exist. A new plan must repair it.
func TestPortInNoVLANGetsItsVLAN(t *testing.T) {
	from := vlanTable{rows: map[model.VLANID]model.Dot1QVLAN{1: {ID: 1, Untagged: 0b110111}}, pvid: map[model.PortID]model.VLANID{1: 1, 2: 1, 3: 1, 4: 20, 5: 1, 6: 1}}
	to := from.clone()
	to.rows[30] = model.Dot1QVLAN{ID: 30, Untagged: model.PortID(4).AsSet()}
	to.pvid[4] = 30
	g := goalFor(from, stateFor(to, 0).config(), 32)
	now, tried := from.clone(), map[string]bool{}
	for w := g.next(now, tried); w != nil; w = g.next(now, tried) {
		tried[w.desc] = true
		w.effect(now)
	}
	if left := g.pending(now); len(left) > 0 || len(tried) != 2 {
		t.Fatalf("writes: %v, left: %v", tried, left)
	}
}

func untagged(ports map[model.PortID]model.VLANID) vlanTable {
	t := vlanTable{rows: map[model.VLANID]model.Dot1QVLAN{}, pvid: map[model.PortID]model.VLANID{}}
	for p, v := range ports {
		r := t.rows[v]
		r.ID, r.Untagged = v, r.Untagged.Union(p.AsSet())
		t.rows[v], t.pvid[p] = r, v
	}
	return t
}

// The table has room for one more VLAN. When the driver uses it for VLAN 7, no old VLAN can go any more.
func TestTightTableOrder(t *testing.T) {
	from := untagged(map[model.PortID]model.VLANID{1: 3, 2: 5, 3: 1, 4: 1, 5: 1, 6: 1})
	to := untagged(map[model.PortID]model.VLANID{1: 8, 2: 9, 3: 7, 4: 1, 5: 1, 6: 1})
	g := goalFor(from, stateFor(to, 0).config(), 4)
	if end, _ := walk(t, g, from, 0); len(g.pending(end)) > 0 {
		t.Fatalf("left: %v", g.pending(end))
	}
}

// Port 2 is only in VLAN 2, and its new VLAN 4 waits for a free place in the table. Its PVID is no reason to
// wait, so only the rule that a port must have another VLAN keeps VLAN 2.
func TestLastVLANOfAPortStaysInAFullTable(t *testing.T) {
	from := untagged(map[model.PortID]model.VLANID{1: 1, 2: 2, 3: 3, 4: 1, 5: 1, 6: 1})
	from.pvid[2] = 1
	to := untagged(map[model.PortID]model.VLANID{1: 1, 2: 4, 3: 3, 4: 1, 5: 1, 6: 1})
	to.pvid[2] = 1
	g := goalFor(from, stateFor(to, 0).config(), 3)
	if w := g.next(from, map[string]bool{}); w != nil {
		t.Fatalf("%s: port 2 would be in no VLAN", w.desc)
	}
}

// The table has one free place, and the switch always refuses VLAN 7. VLAN 9 can still replace VLANs 2 and 3.
func TestRefusedVLANDoesNotBlockAnotherOne(t *testing.T) {
	ports := map[model.PortID]model.VLANID{1: 1, 2: 1, 3: 2, 4: 1, 5: 1, 6: 1}
	from := untagged(ports)
	from.rows[3] = model.Dot1QVLAN{ID: 3, Tagged: model.PortID(3).AsSet()}
	ports[3] = 9
	to := untagged(ports)
	to.rows[7] = model.Dot1QVLAN{ID: 7, Tagged: model.PortID(4).AsSet()}
	g := goalFor(from, stateFor(to, 0).config(), 4)
	now, tried := from.clone(), map[string]bool{}
	for w := g.next(now, tried); w != nil; w = g.next(now, tried) {
		if tried[w.desc] = true; w.desc != createDesc(7) {
			w.effect(now)
		}
	}
	if !tried[createDesc(7)] || !now.has(9) || now.has(2) || now.has(3) {
		t.Fatalf("writes: %v, table: %v", tried, now)
	}
}
