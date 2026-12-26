// SPDX-License-Identifier: BSD-2-Clause

package seed

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/dusansimic/unibridge/internal/core"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
	"github.com/dusansimic/unibridge/internal/unifiapi"
)

// This file has the mapping between the port config of a device and the UniFi config. It does no I/O.

// The fields of a port override that a seed writes, in the order that a plan shows them.
const (
	fNative   = "native_networkconf_id"
	fTagged   = "tagged_vlan_mgmt"
	fForward  = "forward"
	fExcluded = "excluded_networkconf_ids"
	fAutoneg  = "autoneg"
	fSpeed    = "speed"
	fDuplex   = "full_duplex"

	fVoice      = "voice_networkconf_id"
	fMode       = "op_mode"
	fMembers    = "aggregate_members"   // of a LAG, in the override of its first port
	fNumMembers = "aggregate_num_ports" // the same in older versions: the number of ports
)

var writeFields = []string{fNative, fTagged, fForward, fExcluded, fAutoneg, fSpeed, fDuplex}

// newNetworkID stands for the id of a network that does not exist yet. An id of the console has no space.
const newNetworkID = "new vlan "

// input is everything that a plan comes from.
type input struct {
	unit      core.SeedUnit
	networks  []unifiapi.Network
	overrides []unifiapi.Override
	create    []int32 // VLANs that the admin selected
}

// newNetwork is a VLAN-only network that the seed makes.
type newNetwork struct {
	vlan int32
	name string
}

// portWrite changes the override of one port: it sets and deletes fields. All other fields stay.
type portWrite struct {
	unifiPort int32
	before    unifiapi.Override // nil: the port has no override
	set       map[string]json.RawMessage
	del       []string
}

// plan is what a seed shows and writes.
type plan struct {
	missing []*adminv1.SeedVlan
	changes []*modelv1.Change
	skipped []*adminv1.SeedSkippedPort
	notes   []string
	writes  []*adminv1.SeedWrite // the new networks, then the ports
	creates []newNetwork         // in the order of writes
	ports   []portWrite          // in the order of writes, after the networks
	// disabled: a port that is disabled on both sides after the seed has VLANs or a fixed speed on the device.
	disabled bool
}

// networkTable is the networks of a site that a port can use.
type networkTable struct {
	usable    []unifiapi.Network
	vlanOf    map[string]int32 // of each usable network
	idsByVLAN map[int32][]string
	names     map[string]string // of all networks
	standard  string            // id of the default network, "" when not exactly one
}

// vlanOf returns the VLAN of a network: only the default network has no VLAN of its own.
func vlanOf(n unifiapi.Network) int32 {
	if !n.VLANEnabled {
		return 1
	}
	return int32(n.VLAN)
}

func newNetworkTable(networks []unifiapi.Network) *networkTable {
	t := &networkTable{vlanOf: map[string]int32{}, idsByVLAN: map[int32][]string{}, names: map[string]string{}}
	var standard []string
	for _, n := range networks {
		t.names[n.ID] = n.Name
		switch n.Purpose {
		case "corporate", "guest", unifiapi.PurposeVLANOnly:
		default:
			continue // a WAN or a VPN is no network of a port
		}
		v := vlanOf(n)
		if v < 1 || v > 4094 || n.ID == "" {
			continue
		}
		t.usable = append(t.usable, n)
		t.vlanOf[n.ID] = v
		t.idsByVLAN[v] = append(t.idsByVLAN[v], n.ID)
		if !n.VLANEnabled {
			standard = append(standard, n.ID)
		}
	}
	if len(standard) == 1 {
		t.standard = standard[0]
	}
	return t
}

// id returns the one network of a VLAN.
func (t *networkTable) id(vlan int32) (string, bool) {
	if ids := t.idsByVLAN[vlan]; len(ids) == 1 {
		return ids[0], true
	}
	return "", false
}

// problem says why no network can be created for a VLAN that has no network to use, "" when it can.
func (t *networkTable) problem(vlan int32) string {
	switch {
	case len(t.idsByVLAN[vlan]) > 1:
		return "UniFi has more than one network with this VLAN"
	case vlan < 2 || vlan > 4094:
		return "unibridge cannot create a network for this VLAN"
	}
	return ""
}

// ---- the UniFi config of a port ----

// text returns a text field of an override, "" when it is not there. ok is false for another type.
func text(o unifiapi.Override, field string) (string, bool) {
	raw, has := o[field]
	if !has {
		return "", true
	}
	var s string
	err := json.Unmarshal(raw, &s)
	return s, err == nil
}

// flag returns a boolean field of an override, def when it is not there.
func flag(o unifiapi.Override, field string, def bool) (bool, bool) {
	raw, has := o[field]
	if !has {
		return def, true
	}
	var b bool
	err := json.Unmarshal(raw, &b)
	return b, err == nil
}

// number returns a whole number field of an override. It never goes through a float.
func number(o unifiapi.Override, field string) (int32, bool) {
	n, err := strconv.ParseInt(string(bytes.TrimSpace(o[field])), 10, 32)
	return int32(n), err == nil
}

// afterCreation returns the override o as it is after the seed made its networks: UniFi excludes a new network from each
// port that has a custom list.
func (t *networkTable) afterCreation(o unifiapi.Override) unifiapi.Override {
	mgmt, _ := text(o, fTagged)
	forward, _ := text(o, fForward)
	var list []string
	if mgmt != "custom" && forward != "customize" || o[fExcluded] != nil && json.Unmarshal(o[fExcluded], &list) != nil {
		return o
	}
	n := len(list)
	for _, u := range t.usable {
		if strings.HasPrefix(u.ID, newNetworkID) {
			list = append(list, u.ID)
		}
	}
	if len(list) == n {
		return o
	}
	out := maps.Clone(o)
	out[fExcluded] = raw(list)
	return out
}

// viewPort returns what the controller pushes to a port with the override o (nil: none), in the model of the device.
// reasons is not empty when unibridge cannot know that, and then the port config is nil.
func viewPort(o unifiapi.Override, t *networkTable) (*modelv1.PortConfig, []string) {
	var reasons []string
	unknown := false
	read := func(field string) string {
		s, ok := text(o, field)
		unknown = unknown || !ok
		return s
	}
	if read("portconf_id") != "" {
		reasons = append(reasons, "UniFi uses a port profile on this port")
	}
	if read(fVoice) != "" {
		reasons = append(reasons, "UniFi has a voice network on this port")
	}
	if mode := read(fMode); mode != "" && mode != "switch" {
		reasons = append(reasons, "UniFi uses this port for a LAG or a mirror")
	}
	forward, mgmt := read(fForward), read(fTagged)
	pc := &modelv1.PortConfig{Enabled: ptr(forward != "disabled"), SpeedMbps: ptr(int32(0))}

	native, none := t.standard, false // without the field it is the default network
	if _, has := o[fNative]; has {
		native = read(fNative)
		none = native == ""
	}
	if v, ok := t.vlanOf[native]; ok {
		pc.Untagged, pc.Pvid = []int32{v}, ptr(v)
	} else if !none && forward != "disabled" {
		unknown = true // the native network is one that a port cannot use, or there is no default network
	}

	switch {
	case forward == "disabled":
	case !slices.Contains([]string{"", "all", "native", "customize"}, forward),
		!slices.Contains([]string{"", "auto", "block_all", "custom"}, mgmt):
		unknown = true
	case mgmt == "block_all" || forward == "native":
	case mgmt == "custom" || forward == "customize":
		var excluded []string
		if raw, has := o[fExcluded]; has {
			unknown = json.Unmarshal(raw, &excluded) != nil || unknown
		}
		tagged := map[int32]bool{}
		for _, n := range t.usable {
			if v := t.vlanOf[n.ID]; n.ID != native && !slices.Contains(excluded, n.ID) && !slices.Contains(pc.Untagged, v) {
				tagged[v] = true
			}
		}
		pc.Tagged = slices.Sorted(maps.Keys(tagged))
	default:
		pc.TagAll = true
	}
	if forward == "disabled" {
		pc.Untagged, pc.Pvid = nil, nil
	}
	if noVLAN(pc) { // the controller pushes a port without a VLAN as a disabled port
		pc.Enabled, pc.NoVlan = ptr(false), true
	}

	autoneg, ok := flag(o, fAutoneg, true)
	unknown = unknown || !ok
	if !autoneg {
		speed, okSpeed := number(o, fSpeed)
		full, okFull := flag(o, fDuplex, true)
		unknown = unknown || !okSpeed || !okFull
		pc.SpeedMbps, pc.FullDuplex = ptr(speed), ptr(full)
	}
	if unknown {
		reasons = append(reasons, "unibridge cannot read the UniFi config of this port (membership not known)")
	}
	if len(reasons) > 0 {
		return nil, reasons
	}
	return pc, nil
}

// ---- the config of the device ----

// devicePort is the config of a device port in the terms that a seed compares: what the device does not support, or a
// disabled port does not need, is not set.
type devicePort struct {
	want     *modelv1.PortConfig
	disabled bool
}

func readDevicePort(pc *modelv1.PortConfig, vlans []*modelv1.Vlan, caps *modelv1.Capabilities) devicePort {
	d := devicePort{want: &modelv1.PortConfig{Index: pc.GetIndex()}}
	if caps.GetPortEnable() {
		d.disabled = pc.Enabled != nil && !pc.GetEnabled()
		d.want.Enabled = ptr(!d.disabled)
	}
	if d.disabled {
		return d
	}
	if caps.GetVlan_8021Q() {
		d.want.Untagged = sortedSet(pc.GetUntagged())
		tagged := slices.Clone(pc.GetTagged())
		if pc.GetTagAll() {
			for _, v := range vlans {
				tagged = append(tagged, v.GetId())
			}
		}
		d.want.Tagged = slices.DeleteFunc(sortedSet(tagged), func(v int32) bool { return slices.Contains(d.want.Untagged, v) })
		d.want.Pvid = pc.Pvid
		d.want.NoVlan = noVLAN(d.want) // the driver reports what the port has now: empty is no VLAN
	}
	if caps.GetPortSpeed() && pc.SpeedMbps != nil {
		d.want.SpeedMbps, d.want.FullDuplex = pc.SpeedMbps, pc.FullDuplex
	}
	return d
}

func noVLAN(pc *modelv1.PortConfig) bool {
	return !pc.GetTagAll() && len(pc.GetUntagged()) == 0 && len(pc.GetTagged()) == 0
}

// portDiff returns the changes from the UniFi config of a port to the config of the device.
func portDiff(view, device *modelv1.PortConfig, vlans []*modelv1.Vlan) []*modelv1.Change {
	return diff.Switch(
		&modelv1.SwitchConfig{Vlans: vlans, Ports: []*modelv1.PortConfig{view}},
		&modelv1.SwitchConfig{Ports: []*modelv1.PortConfig{device}})
}

// deviceVLANs returns each VLAN of the device with the ports that use it.
func deviceVLANs(cfg *modelv1.SwitchConfig, caps *modelv1.Capabilities) map[int32][]int32 {
	out := map[int32][]int32{}
	if !caps.GetVlan_8021Q() {
		return out
	}
	for _, v := range cfg.GetVlans() {
		out[v.GetId()] = nil
	}
	for _, p := range cfg.GetPorts() {
		used := slices.Concat(p.GetUntagged(), p.GetTagged())
		if p.GetPvid() != 0 {
			used = append(used, p.GetPvid())
		}
		if p.GetTagAll() {
			for _, v := range cfg.GetVlans() {
				used = append(used, v.GetId())
			}
		}
		for _, v := range sortedSet(used) {
			out[v] = append(out[v], p.GetIndex())
		}
	}
	for _, ports := range out {
		slices.Sort(ports)
	}
	return out
}

// ---- the plan ----

// missingVLANs lists the VLANs of the device without a network, and adds the selected ones to the plan and to
// the networks. It returns ErrStale when a selected VLAN is not one that can be created now.
func missingVLANs(in input, t *networkTable, p *plan) ([]unifiapi.Network, error) {
	networks := slices.Clone(in.networks)
	used := deviceVLANs(in.unit.Config, in.unit.Caps)
	create := map[int32]bool{}
	for _, v := range in.create {
		create[v] = true
	}
	for _, v := range slices.Sorted(maps.Keys(used)) {
		if _, ok := t.id(v); ok {
			continue
		}
		m := &adminv1.SeedVlan{Vlan: v, Name: fmt.Sprintf("VLAN %d", v), Ports: used[v], Problem: t.problem(v)}
		p.missing = append(p.missing, m)
		if !create[v] || m.Problem != "" {
			continue
		}
		delete(create, v)
		m.Create = true
		p.creates = append(p.creates, newNetwork{vlan: v, name: m.Name})
		p.writes = append(p.writes, &adminv1.SeedWrite{Vlan: v, Fields: []*adminv1.SeedField{
			{Name: "name", After: m.Name},
			{Name: "purpose", After: unifiapi.PurposeVLANOnly},
			{Name: "enabled", After: "true"},
			{Name: "vlan_enabled", After: "true"},
			{Name: "vlan", After: strconv.Itoa(int(v))},
		}})
		networks = append(networks, unifiapi.Network{
			ID: newNetworkID + strconv.Itoa(int(v)), Name: fmt.Sprintf("new network VLAN %d", v),
			Purpose: unifiapi.PurposeVLANOnly, VLANEnabled: true, VLAN: unifiapi.VLANID(v),
		})
	}
	if len(create) > 0 {
		return nil, fmt.Errorf("%w: a selected VLAN is not missing any more, or it cannot be created", ErrStale)
	}
	return networks, nil
}

// overridesByPort returns the override of each UniFi port. Two overrides of one port cannot be read.
func overridesByPort(overrides []unifiapi.Override) (byPort map[int32]unifiapi.Override, twice map[int32]bool) {
	byPort, twice = map[int32]unifiapi.Override{}, map[int32]bool{}
	for _, o := range overrides {
		if port, ok := number(o, "port_idx"); ok {
			_, dup := byPort[port]
			byPort[port], twice[port] = o, twice[port] || dup
		}
	}
	return byPort, twice
}

// lagPorts returns the UniFi ports that are part of a LAG in UniFi. Only the override of the first port says so.
func lagPorts(overrides []unifiapi.Override) map[int32]bool {
	out := map[int32]bool{}
	for _, o := range overrides {
		var members []int32
		_ = json.Unmarshal(o[fMembers], &members)
		if mode, _ := text(o, fMode); mode == "aggregate" {
			first, _ := number(o, "port_idx")
			n, _ := number(o, fNumMembers)
			for i := range min(max(n, 0), 64) {
				members = append(members, first+i)
			}
		}
		for _, m := range members {
			out[m] = true
		}
	}
	return out
}

// unknownNetworks returns the UniFi ports whose override has the id of a network that does not exist. UniFi replaces
// such an id when it gets the override again, so a write of any port would change these ports, too.
func unknownNetworks(overrides []unifiapi.Override, names map[string]string) []int32 {
	var out []int32
	for _, o := range overrides {
		var ids []string
		for f, value := range o { // also fields that unibridge does not know
			var id string
			var list []string
			switch {
			case strings.HasSuffix(f, "networkconf_id") && json.Unmarshal(value, &id) == nil:
				ids = append(ids, id)
			case strings.HasSuffix(f, "networkconf_ids") && json.Unmarshal(value, &list) == nil:
				ids = append(ids, list...)
			}
		}
		if slices.ContainsFunc(ids, func(id string) bool { _, ok := names[id]; return id != "" && !ok }) {
			port, _ := number(o, "port_idx")
			out = append(out, port)
		}
	}
	return sortedSet(out)
}

// deviceUses says why a port of the device is part of a mirror or a LAG, "" when it is not.
func deviceUses(cfg *modelv1.SwitchConfig, port int32) string {
	if m := cfg.GetMirror(); m.GetDestination() != 0 && (m.GetDestination() == port || slices.Contains(m.GetSources(), port)) {
		return "the device uses this port for a mirror"
	}
	for _, l := range cfg.GetLags() {
		if slices.Contains(l.GetPorts(), port) {
			return "the device uses this port for a LAG"
		}
	}
	return ""
}

// vlanReasons says why the VLANs of a port cannot be written.
func vlanReasons(d devicePort, t *networkTable) []string {
	var out []string
	w := d.want
	if len(w.GetUntagged()) > 1 {
		out = append(out, "more than one untagged VLAN")
	}
	if w.Pvid != nil && !slices.Contains(w.GetUntagged(), w.GetPvid()) {
		out = append(out, "the PVID is not the untagged VLAN")
	}
	if w.GetNoVlan() {
		out = append(out, "the port has no VLAN")
	}
	var none []string
	for _, v := range sortedSet(slices.Concat(w.GetUntagged(), w.GetTagged())) {
		if _, ok := t.id(v); ok {
			continue
		}
		if len(t.idsByVLAN[v]) > 1 {
			out = append(out, fmt.Sprintf("VLAN %d: %s", v, t.problem(v)))
		} else {
			none = append(none, strconv.Itoa(int(v)))
		}
	}
	if len(none) > 0 {
		out = append(out, "no UniFi network for VLAN "+strings.Join(none, ", "))
	}
	return out
}

func raw(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // a string, a number, a boolean or a list of strings
	}
	return b
}

// membershipFields sets the fields that give a port the VLANs of the device.
func membershipFields(w *portWrite, d devicePort, t *networkTable, caps *modelv1.Capabilities) {
	native := ""
	if len(d.want.GetUntagged()) == 1 {
		native, _ = t.id(d.want.GetUntagged()[0])
	}
	switch {
	case d.disabled:
		w.set[fNative], w.set[fTagged], w.set[fForward] = raw(""), raw("block_all"), raw("disabled")
		w.del = append(w.del, fExcluded)
	case !caps.GetVlan_8021Q(): // only to enable the port: back to the default
		w.del = append(w.del, fNative, fTagged, fForward, fExcluded)
	case len(d.want.GetTagged()) == 0:
		w.set[fNative], w.set[fTagged], w.set[fForward] = raw(native), raw("block_all"), raw("native")
		w.del = append(w.del, fExcluded)
	default:
		// UniFi stores the networks that the port does not carry.
		excluded := []string{}
		for _, n := range t.usable {
			if n.ID != native && !slices.Contains(d.want.GetTagged(), t.vlanOf[n.ID]) {
				excluded = append(excluded, n.ID)
			}
		}
		slices.Sort(excluded)
		w.set[fNative], w.set[fTagged], w.set[fForward], w.set[fExcluded] = raw(native), raw("custom"), raw("customize"), raw(excluded)
	}
}

func speedFields(w *portWrite, d devicePort) {
	if speed := d.want.GetSpeedMbps(); speed != 0 {
		w.set[fAutoneg], w.set[fSpeed], w.set[fDuplex] = raw(false), raw(speed), raw(true)
		return
	}
	w.set[fAutoneg] = raw(true)
	w.del = append(w.del, fSpeed, fDuplex)
}

// apply returns a copy of o with the changes of w.
func (w portWrite) apply(o unifiapi.Override) unifiapi.Override {
	out := maps.Clone(o)
	if out == nil {
		out = unifiapi.Override{"port_idx": raw(w.unifiPort)}
	}
	for _, f := range w.del {
		delete(out, f)
	}
	maps.Copy(out, w.set)
	return out
}

// fieldText shows the value of a field, with the names of networks in place of their ids.
func fieldText(field string, value json.RawMessage, t *networkTable) string {
	name := func(id string) string {
		if n, ok := t.names[id]; ok {
			return n
		}
		return "unknown network"
	}
	var s string
	var ids []string
	switch {
	case value == nil:
		return ""
	case field == fNative && json.Unmarshal(value, &s) == nil:
		if s == "" {
			return "none"
		}
		return name(s)
	case field == fExcluded && json.Unmarshal(value, &ids) == nil:
		if len(ids) == 0 {
			return "none"
		}
		for i := range ids {
			ids[i] = name(ids[i])
		}
		slices.Sort(ids)
		return strings.Join(ids, ", ")
	case json.Unmarshal(value, &s) == nil:
		return s
	}
	return string(value)
}

// writeOf returns the write of a port as the plan shows it, nil when no field changes.
func writeOf(w portWrite, port int32, t *networkTable) *adminv1.SeedWrite {
	before := t.afterCreation(w.before)
	after := w.apply(before)
	out := &adminv1.SeedWrite{Port: port, UnifiPort: w.unifiPort}
	for _, f := range writeFields {
		if !sameValue(f, before[f], after[f]) {
			out.Fields = append(out.Fields, &adminv1.SeedField{Name: f, Before: fieldText(f, before[f], t), After: fieldText(f, after[f], t)})
		}
	}
	if len(out.Fields) == 0 {
		return nil
	}
	return out
}

// makePlan compares the two configs port by port. It does not change its input.
func makePlan(in input) (*plan, error) {
	p := &plan{}
	cfg, caps := in.unit.Config, in.unit.Caps
	now := newNetworkTable(in.networks)
	networks, err := missingVLANs(in, now, p)
	if err != nil {
		return nil, err
	}
	t := newNetworkTable(networks) // with the new networks: that is what UniFi has at the time of the port writes
	var viewVLANs []*modelv1.Vlan
	for _, v := range slices.Sorted(maps.Keys(t.idsByVLAN)) {
		viewVLANs = append(viewVLANs, &modelv1.Vlan{Id: v})
	}

	overrides, twice := overridesByPort(in.overrides)
	lag := lagPorts(in.overrides)
	unifiOf := map[int32]int32{} // device port -> UniFi port
	for _, u := range slices.Sorted(maps.Keys(in.unit.PortMap.ToDevice)) {
		if d := in.unit.PortMap.ToDevice[u]; unifiOf[d] == 0 {
			unifiOf[d] = u
		}
	}
	ports := slices.Clone(cfg.GetPorts())
	slices.SortFunc(ports, func(a, b *modelv1.PortConfig) int { return cmp.Compare(a.GetIndex(), b.GetIndex()) })
	mapped := map[int32]bool{}
	for _, pc := range ports {
		port := pc.GetIndex()
		unifi, ok := unifiOf[port]
		if !ok {
			p.skip(port, 0, "the port is not in the port map")
			continue
		}
		mapped[port] = true
		var protected []string
		if unifi == in.unit.PortMap.Uplink || slices.Contains(in.unit.PortMap.Protected, unifi) ||
			slices.Contains(in.unit.Protected, port) {
			protected = []string{"protected port or uplink"}
		}
		view, reasons := viewPort(t.afterCreation(overrides[unifi]), t)
		if twice[unifi] {
			view, reasons = nil, []string{"UniFi has two overrides for this port"}
		}
		if view != nil && lag[unifi] {
			view, reasons = nil, []string{"UniFi uses this port for a LAG"}
		}
		if view == nil {
			p.skip(port, unifi, append(protected, reasons...)...)
			continue
		}
		view.Index = port
		d := readDevicePort(pc, cfg.GetVlans(), caps)
		loses := d.disabled && (len(pc.GetUntagged())+len(pc.GetTagged()) > 0 || pc.GetTagAll() || pc.GetSpeedMbps() != 0)
		if d.disabled && !view.GetEnabled() {
			p.disabled = p.disabled || loses
			continue // two disabled ports are equal
		}

		changes := portDiff(view, d.want, viewVLANs)
		var membership, speed bool
		for _, c := range changes {
			switch c.GetKind() {
			case modelv1.ChangeKind_CHANGE_KIND_PORT_SPEED:
				speed = true
			default: // PVID, membership and enable
				membership = true
			}
		}
		if len(changes) == 0 {
			continue
		}
		p.changes = append(p.changes, changes...)

		reasons = protected
		if use := deviceUses(cfg, port); use != "" {
			reasons = append(reasons, use)
		}
		if membership && !d.disabled && caps.GetVlan_8021Q() {
			reasons = append(reasons, vlanReasons(d, t)...)
		}
		if speed && d.want.GetSpeedMbps() != 0 && d.want.FullDuplex != nil && !d.want.GetFullDuplex() {
			reasons = append(reasons, "UniFi does not support half duplex")
		}
		if len(reasons) > 0 {
			p.skip(port, unifi, reasons...)
			continue
		}
		w := portWrite{unifiPort: unifi, before: overrides[unifi], set: map[string]json.RawMessage{}}
		if membership {
			membershipFields(&w, d, t, caps)
		}
		if speed {
			speedFields(&w, d)
		}
		write := writeOf(w, port, t)
		if write == nil {
			p.skip(port, unifi, "UniFi has these values already, but unibridge reads them in another way")
			continue
		}
		p.disabled = p.disabled || loses
		p.ports = append(p.ports, w)
		p.writes = append(p.writes, write)
	}
	for _, unifi := range slices.Sorted(maps.Keys(in.unit.PortMap.ToDevice)) {
		if port := in.unit.PortMap.ToDevice[unifi]; !mapped[port] {
			p.skip(port, unifi, "the driver does not report this port (membership not known)")
		}
	}
	if bad := unknownNetworks(merge(in.overrides, p.ports), t.names); len(bad) > 0 {
		p.dropPorts(bad)
	}
	p.notes = notes(cfg, p)
	return p, nil
}

func (p *plan) skip(port, unifiPort int32, reasons ...string) {
	p.skipped = append(p.skipped, &adminv1.SeedSkippedPort{Port: port, UnifiPort: unifiPort, Reasons: reasons})
}

// dropPorts turns all port writes into skipped ports, because the ports bad would change with them.
func (p *plan) dropPorts(bad []int32) {
	names := make([]string, len(bad))
	for i, b := range bad {
		names[i] = strconv.Itoa(int(b))
	}
	for _, w := range p.writes[len(p.creates):] {
		p.skip(w.GetPort(), w.GetUnifiPort(), "UniFi port "+strings.Join(names, ", ")+
			" uses a network that does not exist any more: a write of any port would change it. Set it in UniFi first")
	}
	p.writes, p.ports = p.writes[:len(p.creates)], nil
}

// notes lists what the seed does not copy although the device has it.
func notes(cfg *modelv1.SwitchConfig, p *plan) []string {
	ports := p.ports
	var out []string
	if cfg.GetMirror().GetDestination() != 0 {
		out = append(out, "The port mirror of the device is not copied.")
	}
	if len(cfg.GetLags()) > 0 {
		out = append(out, "The LAGs of the device are not copied.")
	}
	if slices.ContainsFunc(cfg.GetPorts(), func(p *modelv1.PortConfig) bool { return p.GetName() != "" }) {
		out = append(out, "Port names are not copied.")
	}
	out = append(out, "System settings, for example the management VLAN, are not copied.")
	if p.disabled {
		out = append(out, "A disabled port has no VLAN in UniFi, and its speed is not copied. "+
			"So the first push can remove its VLANs on the device and set its speed to automatic.")
	}
	if slices.ContainsFunc(ports, func(w portWrite) bool { return string(w.set[fTagged]) == `"custom"` }) {
		out = append(out, "A port with a custom list does not carry the networks that somebody creates later in UniFi: "+
			"UniFi excludes them. Ports with \"Allow All\" carry them.")
	}
	return out
}

// ---- comparison of overrides ----

// canonical decodes a value of an override for a comparison. Numbers stay as text. The order of the excluded networks
// does not matter, and a missing list is an empty one.
func canonical(field string, value json.RawMessage) any {
	if field == fExcluded {
		var ids []string
		if value == nil || json.Unmarshal(value, &ids) == nil {
			return strings.Join(sortedSet(ids), "\n")
		}
	}
	if value == nil {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(value))
	d.UseNumber()
	var out any
	if d.Decode(&out) != nil {
		return string(value)
	}
	b, err := json.Marshal(out) // sorted keys
	if err != nil {
		return string(value)
	}
	return string(b)
}

func sameValue(field string, a, b json.RawMessage) bool {
	return canonical(field, a) == canonical(field, b)
}

// sameOverride reports whether two overrides have the same content. nil is no override.
func sameOverride(a, b unifiapi.Override) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	keys := maps.Clone(a)
	if keys == nil {
		return true
	}
	maps.Copy(keys, b)
	for k := range keys {
		if !sameValue(k, a[k], b[k]) {
			return false
		}
	}
	return true
}

// ---- merge ----

// withIDs returns w with the ids of the new networks in place of their placeholders.
func (w portWrite) withIDs(ids map[string]string) portWrite {
	w.set = maps.Clone(w.set)
	var s string
	if json.Unmarshal(w.set[fNative], &s) == nil && ids[s] != "" {
		w.set[fNative] = raw(ids[s])
	}
	var list []string
	if json.Unmarshal(w.set[fExcluded], &list) == nil {
		for i, id := range list {
			list[i] = cmp.Or(ids[id], id)
		}
		slices.Sort(list)
		w.set[fExcluded] = raw(list)
	}
	return w
}

// changedPort returns the first port whose override is not the one of the plan any more. created has the ids of the new
// networks: UniFi excludes them from the ports that have a custom list, and that is no change of another person.
func changedPort(fresh []unifiapi.Override, ports []portWrite, created map[string]string) (int32, bool) {
	byPort, twice := overridesByPort(fresh)
	for _, w := range ports {
		if twice[w.unifiPort] || !sameOverride(without(byPort[w.unifiPort], created), w.before) {
			return w.unifiPort, true
		}
	}
	return 0, false
}

// without returns o with none of the created networks in its excluded networks.
func without(o unifiapi.Override, created map[string]string) unifiapi.Override {
	var list []string
	if len(created) == 0 || json.Unmarshal(o[fExcluded], &list) != nil {
		return o
	}
	out := maps.Clone(o)
	made := slices.Collect(maps.Values(created))
	out[fExcluded] = raw(slices.DeleteFunc(list, func(id string) bool { return slices.Contains(made, id) }))
	return out
}

// merge returns the fresh array of overrides with the writes in it. All other overrides and fields stay as they are.
func merge(fresh []unifiapi.Override, ports []portWrite) []unifiapi.Override {
	out := slices.Clone(fresh)
	for _, w := range ports {
		i := slices.IndexFunc(out, func(o unifiapi.Override) bool {
			port, ok := number(o, "port_idx")
			return ok && port == w.unifiPort
		})
		if i < 0 {
			out = append(out, w.apply(nil))
		} else {
			out[i] = w.apply(out[i])
		}
	}
	return out
}

// lost returns the ports of which the console did not keep a value that was sent.
func lost(sent, got []unifiapi.Override, ports []portWrite) (written map[int32]bool, others []int32) {
	byPort, _ := overridesByPort(got)
	wrote := map[int32]portWrite{}
	for _, w := range ports {
		wrote[w.unifiPort] = w
	}
	written = map[int32]bool{}
	for _, o := range sent {
		port, ok := number(o, "port_idx")
		if !ok {
			continue
		}
		g := byPort[port]
		kept := g != nil
		for field, v := range o {
			kept = kept && sameValue(field, v, g[field])
		}
		w, isWrite := wrote[port]
		for _, field := range w.del {
			// An empty list of excluded networks is the same as none.
			kept = kept && (g[field] == nil || field == fExcluded && sameValue(field, nil, g[field]))
		}
		switch {
		case kept:
		case isWrite:
			written[port] = true
		default:
			others = append(others, port)
		}
	}
	return written, others
}

func sortedSet[T cmp.Ordered](in []T) []T {
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}

func ptr[T any](v T) *T { return &v }
