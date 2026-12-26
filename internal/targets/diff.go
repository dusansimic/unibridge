// SPDX-License-Identifier: BSD-2-Clause

package targets

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/dusansimic/unibridge/internal/config"
	"github.com/dusansimic/unibridge/internal/gate"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	"github.com/dusansimic/unibridge/internal/store"
)

// change is what an update of a target does.
type change struct {
	fields []string // the changed field paths; empty: nothing changes
	safety []*adminv1.SafetyChange
	reset  store.UnitReset
}

type side struct {
	spec *adminv1.TargetSpec
	cfg  config.Target
}

// compare finds the changes from old to next. newValue has the secrets that got a new value in the request.
func compare(old, next side, newValue map[string]bool) change {
	var c change
	name := next.cfg.Name
	field := func(path string, changed bool) bool {
		if changed {
			c.fields = append(c.fields, path)
		}
		return changed
	}
	safety := func(kind adminv1.SafetyChangeKind, unit int32, field, before, after string) {
		c.safety = append(c.safety, &adminv1.SafetyChange{
			Kind: kind, UnitIndex: unit, Field: field, Before: before, After: after,
		})
	}
	device := func(path, before, after string) {
		safety(adminv1.SafetyChangeKind_SAFETY_CHANGE_KIND_DEVICE, 0, path, before, after)
	}

	a, b := &old.cfg, &next.cfg
	if field("driver", a.Driver != b.Driver) {
		device("driver", a.Driver, b.Driver)
	}
	if field("address", a.Address != b.Address) {
		device("address", maskAddress(a.Address), maskAddress(b.Address))
	}
	field("username", old.spec.GetUsername() != next.spec.GetUsername())
	field("username_env", old.spec.GetUsernameEnv() != next.spec.GetUsernameEnv())
	secretChanged := func(path string, x, y *adminv1.Secret) bool {
		return newValue[path] || (x == nil) != (y == nil) || x.GetEnv() != y.GetEnv() || x.GetStored() != y.GetStored()
	}
	field(keyPassword, secretChanged(keyPassword, old.spec.GetPassword(), next.spec.GetPassword()))

	x, y := old.spec.GetOptions(), next.spec.GetOptions()
	for _, k := range union(x, y) {
		u, inOld := x[k]
		v, inNew := y[k]
		if field("options."+k, inOld != inNew || u != v) {
			device("options."+k, u, v)
		}
	}
	s, t := old.spec.GetSecretOptions(), next.spec.GetSecretOptions()
	for _, k := range union(s, t) {
		if field(keyOption+k, secretChanged(keyOption+k, s[k], t[k])) {
			device(keyOption+k, "", "") // never a value
		}
	}
	field("poll", a.Poll != b.Poll)
	field("unhealthy_after", a.UnhealthyAfter != b.UnhealthyAfter)
	allUnits := len(c.safety) > 0 // until here each safety change is one of the device

	oldUnits := map[int32]*config.Unit{}
	for i := range a.Units {
		oldUnits[a.Units[i].Index] = &a.Units[i]
	}
	var kept []int32
	for j := range b.Units {
		v := &b.Units[j]
		id := config.UnitID(name, v.Index)
		u, ok := oldUnits[v.Index]
		if !ok {
			field(fmt.Sprintf("units[%d]", j), true)
			c.reset.FirstPush = append(c.reset.FirstPush, id)
			// The unit can come back with an old adoption and a push that waits.
			c.safety = append(c.safety, openGates(*v)...)
			continue
		}
		kept = append(kept, v.Index)
		path := func(f string) string { return fmt.Sprintf("units[%d].%s", j, f) }
		first := allUnits
		unitChange := func(kind adminv1.SafetyChangeKind, f, before, after string) {
			safety(kind, v.Index, f, before, after)
		}
		identity := func(f, before, after string, changed bool) {
			if field(path(f), changed) {
				unitChange(adminv1.SafetyChangeKind_SAFETY_CHANGE_KIND_IDENTITY, f, before, after)
				first = true
			}
		}
		identity("model", u.Model, v.Model, u.Model != v.Model)
		identity("mac", u.MAC, v.MAC, !strings.EqualFold(normalMAC(u.MAC), normalMAC(v.MAC)))
		identity("serial", u.Serial, v.Serial, u.Serial != v.Serial)

		if up, vp := u.Ports.UplinkPort(), v.Ports.UplinkPort(); field(path("ports.uplink"), up != vp) {
			unitChange(adminv1.SafetyChangeKind_SAFETY_CHANGE_KIND_UPLINK, "ports.uplink", itoa(up), itoa(vp))
			first = true
		}
		if up, vp := u.Ports.EffectiveProtected(), v.Ports.EffectiveProtected(); field(path("ports.protected"), !slices.Equal(up, vp)) {
			unitChange(adminv1.SafetyChangeKind_SAFETY_CHANGE_KIND_PROTECTED_PORTS, "ports.protected", portList(up), portList(vp))
			first = true
		}
		if field(path("ports.map"), !maps.Equal(u.Ports.Map, v.Ports.Map)) {
			unitChange(adminv1.SafetyChangeKind_SAFETY_CHANGE_KIND_PORT_MAP, "ports.map", portMap(u.Ports.Map), portMap(v.Ports.Map))
			first = true
		}

		// The gate change is a safety change only when the gate holds fewer plans.
		g, h := u.Gate, v.Gate
		looser := func(f, before, after string) {
			unitChange(adminv1.SafetyChangeKind_SAFETY_CHANGE_KIND_GATE, f, before, after)
		}
		if field(path("gate.enabled"), g.GateEnabled() != h.GateEnabled()) && !h.GateEnabled() {
			looser("gate.enabled", "true", "false")
		}
		if field(path("gate.max_ports"), g.MaxPorts != h.MaxPorts) && h.MaxPorts > g.MaxPorts {
			looser("gate.max_ports", strconv.Itoa(g.MaxPorts), strconv.Itoa(h.MaxPorts))
		}
		if field(path("gate.auto_approve"), !slices.Equal(g.AutoApprove, h.AutoApprove)) &&
			slices.ContainsFunc(h.AutoApprove, func(r string) bool { return !slices.Contains(g.AutoApprove, r) }) {
			looser("gate.auto_approve", strings.Join(g.AutoApprove, ", "), strings.Join(h.AutoApprove, ", "))
		}
		if first {
			c.reset.FirstPush = append(c.reset.FirstPush, id)
		}
	}
	var keptOld []int32
	for i := range a.Units {
		u := &a.Units[i]
		if slices.Contains(kept, u.Index) {
			keptOld = append(keptOld, u.Index)
			continue
		}
		field(fmt.Sprintf("units[%d]", i), true)
		safety(adminv1.SafetyChangeKind_SAFETY_CHANGE_KIND_UNIT_REMOVED, u.Index, "units", u.Model, "")
		c.reset.DropHeld = append(c.reset.DropHeld, config.UnitID(name, u.Index))
	}
	field("units", !slices.Equal(kept, keptOld)) // a new order only
	c.fields = slices.Compact(c.fields)
	return c
}

// openGates returns a safety change for each of the new units whose gate does not hold the first push.
func openGates(units ...config.Unit) []*adminv1.SafetyChange {
	var out []*adminv1.SafetyChange
	add := func(u *config.Unit, field, after string) {
		out = append(out, &adminv1.SafetyChange{
			Kind: adminv1.SafetyChangeKind_SAFETY_CHANGE_KIND_GATE, UnitIndex: u.Index, Field: field, After: after,
		})
	}
	for i := range units {
		switch u := &units[i]; {
		case !u.Gate.GateEnabled():
			add(u, "gate.enabled", "false")
		case slices.Contains(u.Gate.AutoApprove, string(gate.FirstPush)):
			add(u, "gate.auto_approve", strings.Join(u.Gate.AutoApprove, ", "))
		}
	}
	return out
}

// union returns the keys of both maps, sorted.
func union[V any](a, b map[string]V) []string {
	out := slices.AppendSeq(slices.Collect(maps.Keys(a)), maps.Keys(b))
	slices.Sort(out)
	return slices.Compact(out)
}

func normalMAC(s string) string {
	if mac, ok := explicitMAC(s); ok {
		return mac
	}
	return s
}

func itoa(p int32) string { return strconv.Itoa(int(p)) }

func portList(ports []int32) string {
	out := make([]string, len(ports))
	for i, p := range ports {
		out[i] = itoa(p)
	}
	return strings.Join(out, ", ")
}

func portMap(m map[int32]int32) string {
	if len(m) == 0 {
		return "same numbers"
	}
	out := make([]string, 0, len(m))
	for _, k := range slices.Sorted(maps.Keys(m)) {
		out = append(out, itoa(k)+":"+itoa(m[k]))
	}
	return strings.Join(out, ", ")
}

var safetyLabels = map[string]string{
	"ports.uplink": "uplink", "ports.protected": "protected ports", "ports.map": "port map",
	"gate.enabled": "gate enabled", "gate.max_ports": "gate max_ports", "gate.auto_approve": "gate auto_approve",
}

// safetyText is the text of a safety change in the event, for example "lab-8/1: protected ports 1, 3 -> 1". All users can
// read the events, but only admins the config of the device, so the text has no value of an address or an option.
func safetyText(target string, c *adminv1.SafetyChange) string {
	who := target
	if c.GetUnitIndex() != 0 {
		who = config.UnitID(target, c.GetUnitIndex())
	}
	label, ok := safetyLabels[c.GetField()]
	if !ok {
		label = c.GetField()
	}
	value := func(s string) string {
		if s == "" {
			return "(not set)"
		}
		return s
	}
	switch {
	case c.GetKind() == adminv1.SafetyChangeKind_SAFETY_CHANGE_KIND_UNIT_REMOVED:
		return who + ": unit removed"
	case c.GetKind() == adminv1.SafetyChangeKind_SAFETY_CHANGE_KIND_DEVICE:
		return who + ": " + label + " changed"
	}
	return who + ": " + label + " " + value(c.GetBefore()) + " -> " + value(c.GetAfter())
}
