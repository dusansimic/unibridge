// SPDX-License-Identifier: BSD-2-Clause

// Package diff computes change lists between current and desired configs.
//
// A desired config can leave things unmanaged: a nil optional field, a port
// without membership, an empty VLAN table, a nil mirror and an empty system
// field all mean "do not change". A port that must be in no VLAN has no_vlan.
// Only a LAG list is always managed, so an empty list in desired removes the
// LAGs of current.
package diff

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// Tags and field names used in Change values.
const (
	TagVLANInUse = "vlan-in-use"
	// TagMgmtPath marks a change that can cut the way that the device uses for management.
	TagMgmtPath = "mgmt-path"
	// TagProtected marks a change that touches a protected port. The driver refuses it in Apply.
	TagProtected = "protected-port"
	// DefaultVLAN is never deleted: every 802.1Q device keeps VLAN 1.
	DefaultVLAN = 1
)

// Switch computes changes that turn current into desired (both in DEVICE port indices).
// Order: VLAN creates, LAG, port changes by port index, mirror, VLAN deletes. A LAG is before the ports, because its
// ports get their VLANs only when the LAG is in effect.
// Inside one port the order is PVID, membership, enable, speed, name.
// VLAN_DELETE gets the tag "vlan-in-use" when a port in current uses that VLAN.
// It returns nil when nothing differs.
func Switch(current, desired *modelv1.SwitchConfig) []*modelv1.Change {
	if desired == nil {
		return nil
	}
	if current == nil {
		current = &modelv1.SwitchConfig{}
	}
	var out []*modelv1.Change

	curVLANs := vlanSet(current.GetVlans())
	desVLANs := vlanSet(desired.GetVlans())
	manageVLANs := len(desired.GetVlans()) > 0

	if manageVLANs {
		for _, id := range sortedIDs(desVLANs) {
			if !curVLANs[id] {
				out = append(out, &modelv1.Change{
					Kind: modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE, Vlan: id, Field: "vlan", NewValue: strconv.Itoa(int(id)),
				})
			}
		}
	}

	out = append(out, lagChanges(current.GetLags(), desired.GetLags())...)

	curPorts := portsByIndex(current.GetPorts())
	for _, dp := range sortedPorts(desired.GetPorts()) {
		out = append(out, portChanges(curPorts[dp.GetIndex()], dp, current, desired)...)
	}

	out = append(out, mirrorChange(current.GetMirror(), desired.GetMirror())...)

	if manageVLANs {
		for _, id := range sortedIDs(curVLANs) {
			if desVLANs[id] || id == DefaultVLAN {
				continue
			}
			ch := &modelv1.Change{
				Kind: modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE, Vlan: id, Field: "vlan", OldValue: strconv.Itoa(int(id)),
			}
			if vlanInUse(current, id) {
				ch.Tags = []string{TagVLANInUse}
			}
			out = append(out, ch)
		}
	}
	return out
}

// portChanges returns the changes of one port. cur may be nil: a port that
// current does not list.
func portChanges(cur, des *modelv1.PortConfig, curCfg, desCfg *modelv1.SwitchConfig) []*modelv1.Change {
	idx := des.GetIndex()
	var out []*modelv1.Change
	add := func(kind modelv1.ChangeKind, field, oldV, newV string) {
		out = append(out, &modelv1.Change{Kind: kind, Port: idx, Field: field, OldValue: oldV, NewValue: newV})
	}

	if des.Pvid != nil && cur.GetPvid() != des.GetPvid() {
		add(modelv1.ChangeKind_CHANGE_KIND_PORT_PVID, "pvid", pvidString(cur), strconv.Itoa(int(des.GetPvid())))
	}

	if hasMembership(des) {
		curM := effectiveMembership(cur, curCfg.GetVlans())
		desM := effectiveMembership(des, desCfg.GetVlans())
		if !curM.equal(desM) {
			add(modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP, "membership", membershipString(cur, curM), membershipString(des, desM))
		}
	}

	if des.Enabled != nil {
		curEn := cur == nil || cur.Enabled == nil || cur.GetEnabled() // a port is enabled by default
		if curEn != des.GetEnabled() {
			add(modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE, "enabled", enableString(curEn), enableString(des.GetEnabled()))
		}
	}

	if des.SpeedMbps != nil {
		curS, desS := speedOf(cur), speedOf(des)
		if curS != desS {
			add(modelv1.ChangeKind_CHANGE_KIND_PORT_SPEED, "speed", curS.String(), desS.String())
		}
	}

	if des.GetName() != "" && des.GetName() != cur.GetName() {
		add(modelv1.ChangeKind_CHANGE_KIND_PORT_NAME, "name", cur.GetName(), des.GetName())
	}
	return out
}

func pvidString(pc *modelv1.PortConfig) string {
	if pc == nil || pc.Pvid == nil {
		return ""
	}
	return strconv.Itoa(int(pc.GetPvid()))
}

func enableString(on bool) string {
	if on {
		return "enabled"
	}
	return "disabled"
}

// speed is the forced link speed of a port. mbps 0 is auto-negotiation.
type speed struct {
	mbps int32
	full bool
}

func speedOf(pc *modelv1.PortConfig) speed {
	if pc == nil || pc.GetSpeedMbps() == 0 {
		return speed{}
	}
	return speed{mbps: pc.GetSpeedMbps(), full: pc.FullDuplex == nil || pc.GetFullDuplex()}
}

func (s speed) String() string {
	if s.mbps == 0 {
		return "auto"
	}
	d := "H"
	if s.full {
		d = "F"
	}
	return strconv.Itoa(int(s.mbps)) + d
}

// membership is the effective VLAN membership of a port.
type membership struct {
	untagged map[int32]bool
	tagged   map[int32]bool
}

func (m membership) equal(o membership) bool {
	return setEqual(m.untagged, o.untagged) && setEqual(m.tagged, o.tagged)
}

func setEqual(a, b map[int32]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

// hasMembership reports whether a desired port manages its membership.
func hasMembership(pc *modelv1.PortConfig) bool {
	return pc.GetNoVlan() || pc.GetTagAll() || len(pc.GetUntagged()) > 0 || len(pc.GetTagged()) > 0
}

// effectiveMembership resolves tag_all against the VLAN table of the same
// config: every VLAN of the table that is not untagged is tagged.
func effectiveMembership(pc *modelv1.PortConfig, vlans []*modelv1.Vlan) membership {
	m := membership{untagged: map[int32]bool{}, tagged: map[int32]bool{}}
	for _, id := range pc.GetUntagged() {
		m.untagged[id] = true
	}
	for _, id := range pc.GetTagged() {
		if !m.untagged[id] {
			m.tagged[id] = true
		}
	}
	if pc.GetTagAll() {
		for _, v := range vlans {
			if !m.untagged[v.GetId()] {
				m.tagged[v.GetId()] = true
			}
		}
	}
	return m
}

// membershipString renders a membership as "U:1 T:10,20". A tag_all port
// shows "T:*". A port with no VLAN shows "none".
func membershipString(pc *modelv1.PortConfig, m membership) string {
	var parts []string
	if u := sortedIDs(m.untagged); len(u) > 0 {
		parts = append(parts, "U:"+joinIDs(u))
	}
	if pc.GetTagAll() {
		parts = append(parts, "T:*")
	} else if t := sortedIDs(m.tagged); len(t) > 0 {
		parts = append(parts, "T:"+joinIDs(t))
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, " ")
}

// MembershipState is how a port carries one VLAN.
type MembershipState int

// Membership states of a port for one VLAN.
const (
	NotMember MembershipState = iota
	Untagged
	Tagged
)

// ParseMembership reads the string that a PORT_MEMBERSHIP change holds in
// OldValue and NewValue and reports how that string carries vlan. "T:*" carries
// every VLAN tagged. The zero state is NotMember for an unreadable string.
func ParseMembership(s string, vlan int32) MembershipState {
	state := NotMember
	for _, part := range strings.Fields(s) {
		kind, list, ok := strings.Cut(part, ":")
		if !ok {
			continue
		}
		switch kind {
		case "U":
			for _, id := range splitIDs(list) {
				if id == vlan {
					return Untagged
				}
			}
		case "T":
			if list == "*" {
				state = Tagged
				continue
			}
			for _, id := range splitIDs(list) {
				if id == vlan {
					state = Tagged
				}
			}
		}
	}
	return state
}

func mirrorString(m *modelv1.Mirror) string {
	if m.GetDestination() == 0 {
		return "off"
	}
	src := slices.Clone(m.GetSources())
	slices.Sort(src)
	return "dst=" + strconv.Itoa(int(m.GetDestination())) + " src=" + joinIDs(src)
}

// MirrorDestination reads the string that a MIRROR change holds in OldValue and NewValue and returns the destination
// port. It is 0 for "off" and for an unreadable string.
func MirrorDestination(s string) int32 {
	for _, f := range strings.Fields(s) {
		if v, ok := strings.CutPrefix(f, "dst="); ok {
			if n, err := strconv.ParseInt(v, 10, 32); err == nil {
				return int32(n)
			}
		}
	}
	return 0
}

func mirrorChange(cur, des *modelv1.Mirror) []*modelv1.Change {
	if des == nil {
		return nil
	}
	if mirrorString(cur) == mirrorString(des) {
		return nil
	}
	port := des.GetDestination()
	if port == 0 {
		port = cur.GetDestination()
	}
	return []*modelv1.Change{{
		Kind: modelv1.ChangeKind_CHANGE_KIND_MIRROR, Port: port, Field: "mirror",
		OldValue: mirrorString(cur), NewValue: mirrorString(des),
	}}
}

func lagString(l *modelv1.Lag) string {
	if l == nil {
		return NoLAG
	}
	p := slices.Clone(l.GetPorts())
	slices.Sort(p)
	return lagPortsPrefix + joinIDs(p)
}

func lagChanges(cur, des []*modelv1.Lag) []*modelv1.Change {
	curBy, desBy := map[int32]*modelv1.Lag{}, map[int32]*modelv1.Lag{}
	ids := map[int32]bool{}
	for _, l := range cur {
		curBy[l.GetId()], ids[l.GetId()] = l, true
	}
	for _, l := range des {
		desBy[l.GetId()], ids[l.GetId()] = l, true
	}
	var out []*modelv1.Change
	for _, id := range sortedIDs(ids) {
		c, d := curBy[id], desBy[id]
		if lagString(c) == lagString(d) {
			continue
		}
		out = append(out, &modelv1.Change{
			Kind: modelv1.ChangeKind_CHANGE_KIND_LAG, Port: lowestPort(c, d), Field: lagField + strconv.Itoa(int(id)),
			OldValue: lagString(c), NewValue: lagString(d),
		})
	}
	return out
}

const lagField = "lag:"

// LAGID returns the id of the LAG that a LAG change is about, or 0.
func LAGID(ch *modelv1.Change) int32 {
	n, err := strconv.ParseInt(strings.TrimPrefix(ch.GetField(), lagField), 10, 32)
	if err != nil || ch.GetKind() != modelv1.ChangeKind_CHANGE_KIND_LAG {
		return 0
	}
	return int32(n)
}

// LAGPorts returns the port of a LAG change and the ports of its old and new LAG, ascending. ok is false when the values are
// not the ones that Switch writes, or are the same: then other ports can be in the LAG too.
func LAGPorts(ch *modelv1.Change) (ports []int32, ok bool) {
	if ch.GetPort() > 0 {
		ports = append(ports, ch.GetPort())
	}
	for _, v := range []string{ch.GetOldValue(), ch.GetNewValue()} {
		if v == NoLAG || v == lagPortsPrefix { // a device can report a LAG without ports
			continue
		}
		list, found := strings.CutPrefix(v, lagPortsPrefix)
		if !found {
			return nil, false
		}
		for _, f := range strings.Split(list, ",") {
			n, err := strconv.ParseInt(f, 10, 32)
			if err != nil || n < 1 {
				return nil, false
			}
			ports = append(ports, int32(n))
		}
	}
	slices.Sort(ports)
	return slices.Compact(ports), ch.GetOldValue() != ch.GetNewValue()
}

// NoLAG is the value of a LAG change for a LAG that does not exist.
const NoLAG = "none"

const lagPortsPrefix = "ports="

func lowestPort(ls ...*modelv1.Lag) int32 {
	var low int32
	for _, l := range ls {
		for _, p := range l.GetPorts() {
			if low == 0 || p < low {
				low = p
			}
		}
	}
	return low
}

// PortsTouched returns the device ports that a change affects, ascending. A
// port change names its port; a mirror change names the destination and the
// sources; a LAG change names every member of the old and new LAG. VLAN and
// system changes name no port.
func PortsTouched(ch *modelv1.Change) []int32 {
	set := map[int32]bool{}
	switch ch.GetKind() {
	case modelv1.ChangeKind_CHANGE_KIND_PORT_PVID, modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP,
		modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE, modelv1.ChangeKind_CHANGE_KIND_PORT_SPEED,
		modelv1.ChangeKind_CHANGE_KIND_PORT_NAME:
		if ch.GetPort() > 0 {
			set[ch.GetPort()] = true
		}
	case modelv1.ChangeKind_CHANGE_KIND_MIRROR:
		if ch.GetPort() > 0 {
			set[ch.GetPort()] = true
		}
		for _, v := range []string{ch.GetOldValue(), ch.GetNewValue()} {
			for _, field := range strings.Fields(v) {
				if _, list, ok := strings.Cut(field, "="); ok {
					for _, id := range splitIDs(list) {
						set[id] = true
					}
				}
			}
		}
	case modelv1.ChangeKind_CHANGE_KIND_LAG:
		if ch.GetPort() > 0 {
			set[ch.GetPort()] = true
		}
		for _, v := range []string{ch.GetOldValue(), ch.GetNewValue()} {
			if _, list, ok := strings.Cut(v, lagPortsPrefix); ok {
				for _, id := range splitIDs(list) {
					set[id] = true
				}
			}
		}
	default:
	}
	return sortedIDs(set)
}

func vlanSet(vs []*modelv1.Vlan) map[int32]bool {
	out := make(map[int32]bool, len(vs))
	for _, v := range vs {
		out[v.GetId()] = true
	}
	return out
}

// vlanInUse reports whether a port of cfg carries the VLAN. A tag_all port
// carries every VLAN of the table.
func vlanInUse(cfg *modelv1.SwitchConfig, id int32) bool {
	for _, p := range cfg.GetPorts() {
		if p.GetTagAll() || p.GetPvid() == id || slices.Contains(p.GetUntagged(), id) || slices.Contains(p.GetTagged(), id) {
			return true
		}
	}
	return false
}

func portsByIndex(ps []*modelv1.PortConfig) map[int32]*modelv1.PortConfig {
	out := make(map[int32]*modelv1.PortConfig, len(ps))
	for _, p := range ps {
		out[p.GetIndex()] = p
	}
	return out
}

func sortedPorts(ps []*modelv1.PortConfig) []*modelv1.PortConfig {
	out := slices.Clone(ps)
	sort.SliceStable(out, func(i, j int) bool { return out[i].GetIndex() < out[j].GetIndex() })
	return out
}

func sortedIDs(set map[int32]bool) []int32 {
	out := make([]int32, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func joinIDs(ids []int32) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = strconv.Itoa(int(id))
	}
	return strings.Join(s, ",")
}

func splitIDs(list string) []int32 {
	var out []int32
	for _, f := range strings.Split(list, ",") {
		if n, err := strconv.ParseInt(strings.TrimSpace(f), 10, 32); err == nil {
			out = append(out, int32(n))
		}
	}
	return out
}

// System computes changes that turn current into desired. A zero field in
// desired is not managed. The management VLAN is a SYSTEM_MGMT_VLAN change;
// NTP servers, timezone and syslog hosts are SYSTEM_OTHER changes.
func System(current, desired *modelv1.SystemConfig) []*modelv1.Change {
	if desired == nil {
		return nil
	}
	var out []*modelv1.Change
	if desired.GetMgmtVlan() != 0 && desired.GetMgmtVlan() != current.GetMgmtVlan() {
		out = append(out, &modelv1.Change{
			Kind: modelv1.ChangeKind_CHANGE_KIND_SYSTEM_MGMT_VLAN, Vlan: desired.GetMgmtVlan(), Field: "mgmt_vlan",
			OldValue: zeroEmpty(current.GetMgmtVlan()), NewValue: strconv.Itoa(int(desired.GetMgmtVlan())),
		})
	}
	other := func(field, oldV, newV string) {
		out = append(out, &modelv1.Change{Kind: modelv1.ChangeKind_CHANGE_KIND_SYSTEM_OTHER, Field: field, OldValue: oldV, NewValue: newV})
	}
	if len(desired.GetNtpServers()) > 0 && !slices.Equal(desired.GetNtpServers(), current.GetNtpServers()) {
		other("ntp_servers", strings.Join(current.GetNtpServers(), ","), strings.Join(desired.GetNtpServers(), ","))
	}
	if desired.GetTimezone() != "" && desired.GetTimezone() != current.GetTimezone() {
		other("timezone", current.GetTimezone(), desired.GetTimezone())
	}
	if len(desired.GetSyslogHosts()) > 0 && !slices.Equal(desired.GetSyslogHosts(), current.GetSyslogHosts()) {
		other("syslog_hosts", strings.Join(current.GetSyslogHosts(), ","), strings.Join(desired.GetSyslogHosts(), ","))
	}
	return out
}

func zeroEmpty(v int32) string {
	if v == 0 {
		return ""
	}
	return fmt.Sprint(v)
}
