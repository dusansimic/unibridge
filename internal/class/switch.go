// SPDX-License-Identifier: BSD-2-Clause

package class

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// VLAN id limits of 802.1Q. VLAN 4095 is reserved.
const (
	minVLANID = 1
	maxVLANID = 4094
)

var (
	// switch.vlan.<slot>.id|mode|status
	reVLANField = regexp.MustCompile(`^switch\.vlan\.(\d+)\.(id|mode|status)$`)
	// switch.vlan.<slot>.port.N.mode
	reVLANPort = regexp.MustCompile(`^switch\.vlan\.(\d+)\.port\.(\d+)\.mode$`)
	// switch.port.N.<field> for the fields the switch module reads.
	rePortField = regexp.MustCompile(`^switch\.port\.(\d+)\.(name|status|autoneg|speed|duplex|opmode|mirror_port|lag|pvid)$`)
)

func atoi(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0
	}
	return n
}

// vlanSlot is one `switch.vlan.<slot>.*` group.
type vlanSlot struct {
	id, mode, status string
	hasID            bool
}

// switchParse collects the switch keys of one push. build turns them into a
// desired SwitchConfig.
type switchParse struct {
	uc      UnitContext
	col     *collector
	any     bool
	slots   map[int]*vlanSlot
	members map[int]map[int]string // UniFi port -> VLAN slot -> mode
	ports   map[int]map[string]string
}

func newSwitchParse(uc UnitContext, col *collector) *switchParse {
	return &switchParse{
		uc:      uc,
		col:     col,
		slots:   map[int]*vlanSlot{},
		members: map[int]map[int]string{},
		ports:   map[int]map[string]string{},
	}
}

// accept claims the key if it is a switch key the module reads.
func (s *switchParse) accept(e entry) bool {
	if m := reVLANField.FindStringSubmatch(e.key); m != nil {
		slot := atoi(m[1])
		v := s.slots[slot]
		if v == nil {
			v = &vlanSlot{}
			s.slots[slot] = v
		}
		val := strings.TrimSpace(e.val)
		switch m[2] {
		case "id":
			v.id, v.hasID = val, true
		case "mode":
			v.mode = val
		case "status":
			v.status = val
		}
		s.any = true
		return true
	}
	if m := reVLANPort.FindStringSubmatch(e.key); m != nil {
		port, slot := atoi(m[2]), atoi(m[1])
		if s.members[port] == nil {
			s.members[port] = map[int]string{}
		}
		s.members[port][slot] = strings.TrimSpace(e.val)
		s.any = true
		return true
	}
	if m := rePortField.FindStringSubmatch(e.key); m != nil {
		port := atoi(m[1])
		if s.ports[port] == nil {
			s.ports[port] = map[string]string{}
		}
		s.ports[port][m[2]] = strings.TrimSpace(e.val)
		s.any = true
		return true
	}
	return false
}

// vlanTable is the accepted VLAN table of a push.
type vlanTable struct {
	byID     map[int32]bool
	bySlot   map[int]int32
	ids      []int32 // ascending
	nativeID int32   // the VLAN that Allow All carries untagged
}

func (s *switchParse) buildVLANs() vlanTable {
	caps := s.uc.Caps
	t := vlanTable{byID: map[int32]bool{}, bySlot: map[int]int32{}}
	slotNums := make([]int, 0, len(s.slots))
	for n := range s.slots {
		slotNums = append(slotNums, n)
	}
	sort.Ints(slotNums)

	type cand struct {
		slot     int
		id       int32
		untagged bool
	}
	var cands []cand
	seen := map[int32]bool{}
	for _, n := range slotNums {
		v := s.slots[n]
		key := fmt.Sprintf("switch.vlan.%d.id", n)
		if !v.hasID {
			continue
		}
		id := atoi(v.id)
		if id < minVLANID || id > maxVLANID {
			s.col.reject(key, "invalid VLAN id")
			continue
		}
		if v.status == "disabled" {
			continue
		}
		if seen[int32(id)] {
			s.col.reject(key, "VLAN id %d is listed twice", id)
			continue
		}
		seen[int32(id)] = true
		cands = append(cands, cand{n, int32(id), v.mode == "untagged"})
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].id < cands[j].id })

	if !caps.GetVlan_8021Q() {
		// No 802.1Q: only the default VLAN 1 exists. VLAN 1 is accepted as a
		// no-op; any other VLAN is rejected.
		for _, c := range cands {
			if c.id == 1 {
				t.bySlot[c.slot] = 1
				continue
			}
			s.col.reject(fmt.Sprintf("switch.vlan.%d.id", c.slot), "VLANs are not supported by this device")
		}
		return t
	}

	max := int(caps.GetVlanMax())
	idMax := caps.GetVlanIdMax()
	for _, c := range cands {
		key := fmt.Sprintf("switch.vlan.%d.id", c.slot)
		switch {
		case idMax > 0 && c.id > idMax:
			s.col.reject(key, "VLAN id %d is above the device limit %d", c.id, idMax)
			continue
		case max > 0 && len(t.ids) >= max:
			s.col.reject(key, "more than %d VLANs; the device supports at most %d", max, max)
			continue
		}
		t.byID[c.id] = true
		t.bySlot[c.slot] = c.id
		t.ids = append(t.ids, c.id)
		if c.untagged && t.nativeID == 0 {
			t.nativeID = c.id
		}
	}
	if t.nativeID == 0 && t.byID[1] {
		t.nativeID = 1
	}
	return t
}

// build returns the desired config, or nil when the push has no switch keys.
func (s *switchParse) build() *modelv1.SwitchConfig {
	if !s.any {
		return nil
	}
	caps := s.uc.Caps
	pm := s.uc.PortMap
	cfg := &modelv1.SwitchConfig{}
	table := s.buildVLANs()
	for _, id := range table.ids {
		cfg.Vlans = append(cfg.Vlans, &modelv1.Vlan{Id: id})
	}

	// Ports the push mentions that are outside the profile are invalid.
	for _, n := range sortedKeys(s.ports) {
		if n < 1 || (pm.ProfilePorts > 0 && int32(n) > pm.ProfilePorts) {
			s.col.reject(fmt.Sprintf("switch.port.%d", n), "port is outside the model profile")
		}
	}
	for _, n := range sortedKeys(s.members) {
		if n < 1 || (pm.ProfilePorts > 0 && int32(n) > pm.ProfilePorts) {
			s.col.reject(fmt.Sprintf("switch.vlan.*.port.%d.mode", n), "port is outside the model profile")
		}
	}

	modes := map[int32]portMode{}
	lags := s.buildLAGs(modes)
	mirror := s.buildMirror(modes)

	// Membership lines that name a VLAN slot with no accepted VLAN.
	for _, n := range sortedKeys(s.members) {
		if _, mapped := pm.ToDevice[int32(n)]; !mapped {
			continue
		}
		for _, slot := range sortedKeys(s.members[n]) {
			if _, ok := table.bySlot[slot]; ok {
				continue
			}
			if caps.GetVlan_8021Q() {
				s.col.reject(fmt.Sprintf("switch.vlan.%d.port.%d.mode", slot, n), "VLAN is not in the accepted VLAN table")
			}
		}
	}

	uports := make([]int32, 0, len(pm.ToDevice))
	for u := range pm.ToDevice {
		if u >= 1 && (pm.ProfilePorts == 0 || u <= pm.ProfilePorts) {
			uports = append(uports, u)
		}
	}
	slices.Sort(uports)
	for _, u := range uports {
		pc := s.buildPort(int(u), table, modes[u])
		pc.Index = pm.ToDevice[u]
		cfg.Ports = append(cfg.Ports, pc)
	}
	sort.Slice(cfg.Ports, func(i, j int) bool { return cfg.Ports[i].Index < cfg.Ports[j].Index })
	cfg.Lags = lags
	cfg.Mirror = mirror
	return cfg
}

// buildPort returns the desired config of one UniFi port. Missing keys mean
// the default: enabled, auto-negotiation and Allow All.
func (s *switchParse) buildPort(n int, table vlanTable, mode portMode) *modelv1.PortConfig {
	caps := s.uc.Caps
	f := s.ports[n]
	key := func(field string) string { return fmt.Sprintf("switch.port.%d.%s", n, field) }
	pc := &modelv1.PortConfig{}

	if caps.GetPortEnable() {
		pc.Enabled = ptr(true)
	}
	switch f["status"] {
	case "", "enabled":
	case "disabled":
		if caps.GetPortEnable() {
			pc.Enabled = ptr(false)
		} else {
			s.col.reject(key("status"), "disabling a port is not supported by this device")
		}
	default:
		s.col.reject(key("status"), "invalid value")
	}

	if caps.GetPortNames() {
		pc.Name = f["name"]
	}

	s.buildSpeed(n, f, pc)
	s.buildMembership(n, table, f, pc, mode)
	return pc
}

func (s *switchParse) buildSpeed(n int, f map[string]string, pc *modelv1.PortConfig) {
	caps := s.uc.Caps
	key := func(field string) string { return fmt.Sprintf("switch.port.%d.%s", n, field) }
	if caps.GetPortSpeed() {
		pc.SpeedMbps = ptr(int32(0))
	}
	switch f["autoneg"] {
	case "", "enabled":
		return
	case "disabled":
	default:
		s.col.reject(key("autoneg"), "invalid value")
		return
	}
	if !caps.GetPortSpeed() {
		s.col.reject(key("autoneg"), "forcing speed or duplex is not supported by this device")
		return
	}
	speed := atoi(f["speed"])
	if speed <= 0 {
		s.col.reject(key("speed"), "a forced speed needs a positive speed value")
		return
	}
	full := true
	switch f["duplex"] {
	case "", "enabled":
	case "disabled":
		full = false
	default:
		s.col.reject(key("duplex"), "invalid value")
		return
	}
	pc.SpeedMbps = ptr(int32(speed))
	pc.FullDuplex = ptr(full)
}

func (s *switchParse) buildMembership(n int, table vlanTable, f map[string]string, pc *modelv1.PortConfig, mode portMode) {
	caps := s.uc.Caps
	key := func(field string) string { return fmt.Sprintf("switch.port.%d.%s", n, field) }
	if !caps.GetVlan_8021Q() {
		if mode == modeRefused {
			keepVLANs(pc)
			return
		}
		// The port is always in VLAN 1. That is an error when the port has VLAN lines and none of them allows VLAN 1.
		lines := s.members[n]
		allowed, untagged := len(lines) == 0, len(lines) == 0
		for slot, m := range lines {
			if _, ok := table.bySlot[slot]; ok && (m == "untagged" || m == "tagged") {
				allowed, untagged = true, untagged || m == "untagged"
			}
		}
		if allowed && !untagged && (pc.Enabled == nil || pc.GetEnabled()) {
			s.col.reject(key("pvid"), "tagging VLAN 1 on a port is not supported by this device; the port keeps it untagged")
		}
		switch {
		case !allowed && pc.GetEnabled():
			s.col.reject(key("vlan"), "removing VLAN 1 from a port is not supported by this device; the port keeps it (a disabled port stays disabled), disable the port instead")
			keepClosed(pc)
		case !allowed:
			s.col.reject(key("vlan"), "removing VLAN 1 from a port is not supported by this device; the port keeps it")
		case mode == modeMirror && len(lines) == 0:
			keepClosed(pc) // as below: a mirror port needs no VLAN, and this one keeps VLAN 1
		}
		return
	}

	// The optional pvid key. The per-VLAN matrix is authoritative; the key
	// only matters without matrix lines. Real pushes seen so far never carry
	// it: the native VLAN is the VLAN with mode=untagged in the matrix.
	pvid := int32(0)
	if v, ok := f["pvid"]; ok {
		id := atoi(v)
		switch {
		case !caps.GetPvid():
			s.col.reject(key("pvid"), "PVID is not supported by this device")
		case id < minVLANID || id > maxVLANID:
			s.col.reject(key("pvid"), "invalid VLAN id")
		case !table.byID[int32(id)]:
			s.col.reject(key("pvid"), "VLAN %d is not in the VLAN table", id)
		default:
			pvid = int32(id)
		}
	}

	lines := s.members[n]
	var untagged, tagged []int32
	explicit := false // a line names an accepted VLAN and has a valid mode
	for _, slot := range sortedKeys(lines) {
		id, ok := table.bySlot[slot]
		if !ok {
			continue
		}
		switch lines[slot] {
		case "untagged":
			untagged = append(untagged, id)
			explicit = true
		case "tagged":
			tagged = append(tagged, id)
			explicit = true
		case "exclude":
			explicit = true
		default:
			s.col.reject(fmt.Sprintf("switch.vlan.%d.port.%d.mode", slot, n), "invalid value")
		}
	}
	slices.Sort(untagged)
	slices.Sort(tagged)

	switch {
	case mode == modeRefused:
		// The VLAN keys of the port, or their absence, are about the aggregate or the mirror session.
		keepVLANs(pc)
	case explicit && len(untagged)+len(tagged) == 0:
		// Every VLAN is blocked. An empty membership would mean "not managed".
		switch {
		case caps.GetPortNoVlan():
			pc.NoVlan = true
		case pc.GetEnabled():
			s.col.reject(key("vlan"), "blocking all VLANs on a port is not supported by this device; the port keeps its VLANs (a disabled port stays disabled), disable it instead")
			keepClosed(pc)
		default:
			s.col.reject(key("vlan"), "blocking all VLANs on a port is not supported by this device; the port keeps its VLANs")
		}
	case explicit:
		pc.Untagged, pc.Tagged = untagged, tagged
		pc.Pvid = s.choosePVID(untagged, pvid)
	case len(lines) > 0:
		// A port with only refused VLAN keys has no usable ones. That is not "Allow All": the port keeps its VLANs.
		keepVLANs(pc)
	case mode == modeLAG:
		// A member of an "Allow All" aggregate has no VLAN keys. The membership stays unset (not managed), so the
		// port keeps its VLANs. KeepClosed checks that UniFi allows them before the push enables the port.
	case mode == modeMirror, f["status"] == "disabled":
		// UniFi never sends VLAN keys for a mirror port. The port only sends copies of frames, so it needs no VLAN.
		// UniFi sends a port that blocks all VLANs as a disabled port without VLAN keys.
		// A driver that does not know no_vlan only sets the mirror or disables the port: the port keeps its VLANs.
		if pc.NoVlan = caps.GetPortNoVlan(); !pc.NoVlan {
			keepClosed(pc)
		}
	default:
		// No lines: UniFi "Allow All". Every VLAN tagged, native VLAN untagged.
		native := table.nativeID
		if pvid != 0 {
			native = pvid
		}
		pc.TagAll = true
		if native != 0 {
			pc.Untagged = []int32{native}
			pc.Pvid = s.choosePVID(pc.Untagged, 0)
		}
	}

	// Native network "none". The tagged VLANs are correct, so the port gets them also when this device cannot drop the
	// untagged frames. A port that the push disables drops them.
	taggedOnly := len(pc.GetUntagged()) == 0 && (pc.GetTagAll() || len(pc.GetTagged()) > 0)
	disabled := pc.Enabled != nil && !pc.GetEnabled()
	if taggedOnly && !disabled && !caps.GetPortTaggedOnly() {
		s.col.reject(key("pvid"), "a port without a native network is not supported by this device; untagged frames can still get into the last native network of the port, set an unused network as the native one instead")
	}
}

// choosePVID returns the PVID for a port, or nil when PVID is not supported
// or the port has no untagged VLAN. The explicit pvid wins when it is one of
// the untagged VLANs; otherwise the lowest untagged VLAN.
func (s *switchParse) choosePVID(untagged []int32, pvid int32) *int32 {
	if !s.uc.Caps.GetPvid() || len(untagged) == 0 {
		return nil
	}
	if pvid != 0 && slices.Contains(untagged, pvid) {
		return ptr(pvid)
	}
	return ptr(untagged[0])
}

// keepVLANs makes the VLANs of a port "not managed", so the port keeps the ones that it has, and the push does not
// enable it. It is for each port that asks for an aggregate or a mirror session that is refused, or that has only VLAN
// keys that are refused. "Allow All" would give such a port VLANs that UniFi did not ask for.
func keepVLANs(pc *modelv1.PortConfig) {
	pc.Untagged, pc.Tagged, pc.TagAll, pc.NoVlan, pc.Pvid = nil, nil, false, false, nil
	keepClosed(pc)
}

// keepClosed is for a port that keeps VLANs that UniFi blocks or did not ask for: the push must not open it when it is
// disabled now. It can still disable the port. KeepClosed makes the commit error.
func keepClosed(pc *modelv1.PortConfig) {
	if pc.GetEnabled() {
		pc.Enabled = nil
	}
}

// NeedsCurrentPorts reports whether KeepClosed needs the ports of the device.
func NeedsCurrentPorts(desired *modelv1.SwitchConfig, uc UnitContext) bool {
	return slices.ContainsFunc(desired.GetPorts(), func(pc *modelv1.PortConfig) bool {
		return uc.Caps.GetPortEnable() && (pc.Enabled == nil || opensWithOwnVLANs(pc, uc))
	})
}

// opensWithOwnVLANs reports whether pc enables a port and leaves the VLANs that it has: a port of an accepted
// aggregate without VLAN keys.
func opensWithOwnVLANs(pc *modelv1.PortConfig, uc UnitContext) bool {
	return uc.Caps.GetVlan_8021Q() && pc.GetEnabled() && !pc.GetNoVlan() && !pc.GetTagAll() && len(pc.GetUntagged())+len(pc.GetTagged()) == 0
}

// KeepClosed returns a commit error for each port that is disabled in current and that desired leaves disabled although
// UniFi asked to enable it. It changes desired: it also leaves a port of an aggregate as it is when the port has a VLAN
// that is not in the push. current is what the device has now.
func KeepClosed(desired *modelv1.SwitchConfig, current *modelv1.SwitchSnapshot, uc UnitContext) []CommitError {
	if !uc.Caps.GetPortEnable() {
		return nil
	}
	vlans := map[int32]bool{}
	for _, v := range desired.GetVlans() {
		vlans[v.GetId()] = true
	}
	cur := map[int32]*modelv1.PortConfig{}
	for _, pc := range current.GetConfig().GetPorts() {
		cur[pc.GetIndex()] = pc
	}
	isClosed := func(port int32) bool {
		if pc := cur[port]; pc != nil && pc.Enabled != nil {
			return !pc.GetEnabled()
		}
		return slices.ContainsFunc(current.GetPorts(), func(ps *modelv1.PortState) bool { return ps.GetIndex() == port && !ps.GetEnabled() })
	}
	var errs []CommitError
	for _, u := range slices.Sorted(maps.Keys(uc.PortMap.ToDevice)) {
		i := slices.IndexFunc(desired.GetPorts(), func(pc *modelv1.PortConfig) bool { return pc.GetIndex() == uc.PortMap.ToDevice[u] })
		if i < 0 {
			continue // a protected port
		}
		pc := desired.Ports[i]
		aggregate := opensWithOwnVLANs(pc, uc) && !onlyIn(cur[pc.GetIndex()], current.GetConfig().GetVlans(), vlans)
		if aggregate {
			pc.Enabled = nil
		}
		if pc.Enabled != nil || !isClosed(pc.GetIndex()) {
			continue // the push sets the state, or the port is open now
		}
		e := CommitError{Key: fmt.Sprintf("switch.port.%d.status", u)}
		switch {
		case aggregate:
			e.Message = "the port is disabled and stays disabled, because it can have a VLAN that UniFi does not have; enable it as a normal port first, then add it to the aggregate"
		case desired.GetMirror().GetDestination() == pc.GetIndex():
			e.Message = "the port is disabled and stays disabled, because this device cannot remove the VLANs of a mirror port; enable it as a normal port first, then make it a mirror port"
		default:
			e.Message = "the port is disabled and stays disabled, because this push cannot set its VLANs; see the other errors of this port"
		}
		errs = append(errs, e)
	}
	return errs
}

// onlyIn reports whether each VLAN of the port is in vlans. table are the VLANs of the device: a port with tag_all has all
// of them. It is false when the VLANs of the port are not known.
func onlyIn(pc *modelv1.PortConfig, table []*modelv1.Vlan, vlans map[int32]bool) bool {
	if pc.GetNoVlan() {
		return true
	}
	ids := slices.Concat(pc.GetUntagged(), pc.GetTagged())
	if pc.GetPvid() != 0 {
		ids = append(ids, pc.GetPvid())
	}
	if pc.GetTagAll() {
		for _, v := range table {
			ids = append(ids, v.GetId())
		}
	}
	return len(ids) > 0 && !slices.ContainsFunc(ids, func(id int32) bool { return !vlans[id] })
}

// portMode is the result of the opmode key of a port.
type portMode int

const (
	modeSwitch  portMode = iota
	modeLAG              // the port is in an accepted aggregate
	modeMirror           // the port is the destination of the accepted mirror session
	modeRefused          // the port asks for an aggregate or a mirror session that is refused; see keepVLANs
)

// buildLAGs returns the accepted LAGs in device indices. It sets the mode of
// each UniFi port that asks for an aggregate.
func (s *switchParse) buildLAGs(modes map[int32]portMode) []*modelv1.Lag {
	caps := s.uc.Caps
	pm := s.uc.PortMap
	groups := map[int][]int32{}
	for _, n := range sortedKeys(s.ports) {
		f := s.ports[n]
		if f["opmode"] != "aggregate" {
			continue
		}
		opKey := fmt.Sprintf("switch.port.%d.opmode", n)
		dev, mapped := pm.ToDevice[int32(n)]
		if !mapped {
			continue
		}
		modes[int32(n)] = modeRefused
		if !caps.GetLagStatic() && !caps.GetLacp() {
			s.col.reject(opKey, "link aggregation is not supported by this device")
			continue
		}
		id := atoi(f["lag"])
		if id <= 0 {
			s.col.reject(fmt.Sprintf("switch.port.%d.lag", n), "aggregate port without a valid aggregate id")
			continue
		}
		groups[id] = append(groups[id], dev)
		modes[int32(n)] = modeLAG
	}
	ids := sortedKeys(groups)
	var lags []*modelv1.Lag
	for _, id := range ids {
		ports := groups[id]
		if len(ports) < 2 {
			for u, d := range pm.ToDevice {
				if d == ports[0] {
					modes[u] = modeRefused
					s.col.reject(fmt.Sprintf("switch.port.%d.lag", u), "an aggregate needs at least two ports")
				}
			}
			continue
		}
		slices.Sort(ports)
		lags = append(lags, &modelv1.Lag{Id: int32(id), Ports: ports})
	}
	return lags
}

// buildMirror returns the mirror session: the port with opmode=mirror is the
// destination and its mirror_port is the source. nil means the push has no
// mirror port (mirroring off, expressed as destination 0). It sets the mode of
// each UniFi port that asks to be a mirror port.
func (s *switchParse) buildMirror(modes map[int32]portMode) *modelv1.Mirror {
	caps := s.uc.Caps
	pm := s.uc.PortMap
	if !caps.GetMirror() {
		for _, n := range sortedKeys(s.ports) {
			if s.ports[n]["opmode"] == "mirror" {
				if _, mapped := pm.ToDevice[int32(n)]; mapped {
					modes[int32(n)] = modeRefused
					s.col.reject(fmt.Sprintf("switch.port.%d.opmode", n), "port mirroring is not supported by this device")
				}
			}
		}
		return nil
	}
	var out *modelv1.Mirror
	for _, n := range sortedKeys(s.ports) {
		f := s.ports[n]
		if f["opmode"] != "mirror" {
			continue
		}
		dst, mapped := pm.ToDevice[int32(n)]
		if !mapped {
			continue
		}
		modes[int32(n)] = modeRefused
		srcKey := fmt.Sprintf("switch.port.%d.mirror_port", n)
		srcU := atoi(f["mirror_port"])
		src, srcMapped := pm.ToDevice[int32(srcU)]
		switch {
		case out != nil:
			s.col.reject(fmt.Sprintf("switch.port.%d.opmode", n), "only one mirror session is supported")
		case srcU <= 0:
			s.col.reject(srcKey, "mirror destination without a source port")
		case srcU == n:
			s.col.reject(srcKey, "a port cannot mirror itself")
		case !srcMapped:
			s.col.reject(srcKey, "source port %d does not exist on the device", srcU)
		default:
			out = &modelv1.Mirror{Destination: dst, Sources: []int32{src}}
			modes[int32(n)] = modeMirror
		}
	}
	if out == nil {
		// Mirroring is supported and the push has no valid mirror port: off.
		out = &modelv1.Mirror{}
	}
	return out
}

func sortedKeys[V any](m map[int]V) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Ints(out)
	return out
}

// FilterProtected removes changes to protected ports from desired and reports
// them as CommitErrors. It does not change its argument.
//
// "Protected" ports are PortMap.Protected, in UniFi indices. A protected
// port loses its whole PortConfig, so the drivers keep the port as it is.
// A protected port that the push only leaves at the UniFi default (enabled,
// auto speed, Allow All) is dropped without an error: the controller sends
// the default for every port, so an error would be permanent noise. Any other
// setting is reported. A LAG with a protected member and a mirror session
// that uses a protected port are dropped completely. The other ports of such
// a LAG and the destination of such a session keep their VLANs, are not enabled and are reported.
func FilterProtected(desired *modelv1.SwitchConfig, uc UnitContext) (*modelv1.SwitchConfig, []CommitError) {
	if desired == nil {
		return nil, nil
	}
	protDev := map[int32]int32{} // device index -> UniFi index
	for _, u := range uc.PortMap.Protected {
		if d, ok := uc.PortMap.ToDevice[u]; ok {
			protDev[d] = u
		}
	}
	if len(protDev) == 0 {
		return desired, nil
	}
	out := proto.Clone(desired).(*modelv1.SwitchConfig)
	var errs []CommitError
	touched := map[int32]bool{}

	kept := out.Ports[:0]
	for _, pc := range out.Ports {
		if _, ok := protDev[pc.GetIndex()]; !ok {
			kept = append(kept, pc)
			continue
		}
		if portTouched(pc) {
			touched[pc.GetIndex()] = true
		}
	}
	out.Ports = kept

	// The ports of a refused aggregate or mirror session that are not protected.
	type refusal struct{ field, message string }
	refused := map[int32]refusal{}
	var lags []*modelv1.Lag
	for _, l := range out.Lags {
		hit := false
		for _, p := range l.GetPorts() {
			if _, ok := protDev[p]; ok {
				hit = true
				touched[p] = true
			}
		}
		if !hit {
			lags = append(lags, l)
			continue
		}
		for _, p := range l.GetPorts() {
			if _, ok := protDev[p]; !ok {
				refused[p] = refusal{"lag", "an aggregate with a protected port is not applied"}
			}
		}
	}
	out.Lags = lags

	if m := out.GetMirror(); m.GetDestination() != 0 {
		hit := false
		for _, p := range append([]int32{m.GetDestination()}, m.GetSources()...) {
			if _, ok := protDev[p]; ok {
				hit = true
				touched[p] = true
			}
		}
		if hit {
			out.Mirror = nil
			if _, ok := protDev[m.GetDestination()]; !ok {
				refused[m.GetDestination()] = refusal{"mirror_port", "a mirror session with a protected port is not applied"}
			}
		}
	}

	for _, pc := range out.Ports {
		if _, ok := refused[pc.GetIndex()]; ok {
			keepVLANs(pc)
		}
	}
	for u, d := range uc.PortMap.ToDevice {
		if r, ok := refused[d]; ok {
			errs = append(errs, CommitError{Key: fmt.Sprintf("switch.port.%d.%s", u, r.field), Message: r.message})
		}
	}

	for dev := range touched {
		errs = append(errs, CommitError{
			Key:     fmt.Sprintf("switch.port.%d", protDev[dev]),
			Message: "protected port: configuration is not applied",
		})
	}
	sort.Slice(errs, func(i, j int) bool { return naturalLess(errs[i].Key, errs[j].Key) })
	return out, errs
}

// portTouched reports whether pc asks for more than the UniFi default.
func portTouched(pc *modelv1.PortConfig) bool {
	if pc.Enabled != nil && !*pc.Enabled {
		return true
	}
	if pc.GetSpeedMbps() != 0 || pc.FullDuplex != nil {
		return true
	}
	if pc.GetNoVlan() || len(pc.GetTagged()) > 0 || len(pc.GetUntagged()) > 1 {
		return true
	}
	// Explicit membership (not Allow All) restricts the port.
	if !pc.GetTagAll() && (len(pc.GetUntagged()) > 0 || len(pc.GetTagged()) > 0) {
		return true
	}
	return false
}
