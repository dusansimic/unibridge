// SPDX-License-Identifier: BSD-2-Clause

// Package sim is a simulated switch and access point driver for development and tests.
//
// Options (TargetConfig.Options):
//
//	ports      number of ports (default 8)
//	radios     radios of a simulated access point, for example "2g,5g" (2g, 5g and 6g, each one time). Without
//	           ports, the target is one unit, an access point. With ports, unit 1 is the switch and unit 2 the
//	           access point
//	wlan_vlans VLANs that the access point has a network for, for example "0,20" (0 is untagged; default: every VLAN)
//	mgmt_wlan  SSID of the WLAN that the management uses: changes that can cut it get the tag "mgmt-path"
//	vlan_max   maximum number of VLANs (default 32)
//	mac        device MAC (default: derived from the target name)
//	link_flap  probability per collect that one port changes link state (default 0.05)
//	seed       random seed (default: derived from the target name)
//	config     switch config at the start: a SwitchConfig in protojson. Its VLANs are added to VLAN 1, and each listed port
//	           replaces the default port, for example
//	           {"vlans":[{"id":20}],"ports":[{"index":3,"enabled":true,"pvid":20,"untagged":[20]}]}
//	fail       "collect" makes every collect fail, "all" makes health and collect fail
//	fail_file  path of a file: while it exists, health and collect fail
package sim

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"os"
	"slices"
	"strconv"
	"sync"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/dusansimic/unibridge/internal/driver"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
)

// Name is the registered driver name.
const Name = "sim"

// Defaults.
const (
	DefaultPorts    = 8
	DefaultVLANMax  = 32
	DefaultLinkFlap = 0.05
	vlanIDMax       = 4094
)

// ErrFailed is returned by Health and Collect while a failure is simulated.
var ErrFailed = errors.New("sim: simulated failure")

func init() {
	driver.Register(Name, "Simulated in-memory switch for development and tests", func(_ context.Context, cfg driver.TargetConfig) (driver.Target, error) {
		return New(cfg)
	})
}

type portSim struct {
	linkUp  bool
	speed   int32
	counter modelv1.PortState // counters only
}

// Sim is the simulated target. It implements driver.Target, driver.SwitchFacet, driver.SystemFacet and
// driver.WirelessFacet. A method refuses a unit that does not have its facet.
type Sim struct {
	name      string
	mac       string
	ports     int
	vlanMax   int
	flap      float64
	failMode  string
	failFile  string
	protected map[int32]bool
	log       *slog.Logger

	units []*modelv1.UnitInfo // set by New, then read only

	failNow bool

	mu      sync.Mutex
	rnd     *rand.Rand
	pstate  []*portSim
	current *modelv1.SwitchConfig
	system  *modelv1.SystemConfig
	applies int
	ap      // the access point, empty without the option radios
}

// New builds a simulated target from cfg.
func New(cfg driver.TargetConfig) (*Sim, error) {
	h := sha256.Sum256([]byte("sim/" + cfg.Name))
	s := &Sim{
		name:      cfg.Name,
		ports:     DefaultPorts,
		vlanMax:   DefaultVLANMax,
		flap:      DefaultLinkFlap,
		protected: map[int32]bool{},
		log:       slog.Default().With("driver", Name, "target", cfg.Name),
	}
	for _, p := range cfg.ProtectedPorts {
		s.protected[p] = true
	}
	mac := net.HardwareAddr(slices.Clone(h[:6]))
	mac[0] &^= 0x03
	s.mac = mac.String()
	seed := binary.BigEndian.Uint64(h[8:16])

	o := cfg.Options
	var err error
	if v := o["ports"]; v != "" {
		if s.ports, err = strconv.Atoi(v); err != nil || s.ports < 1 || s.ports > 128 {
			return nil, fmt.Errorf("sim: option ports %q must be 1 to 128", v)
		}
	}
	if v := o["vlan_max"]; v != "" {
		if s.vlanMax, err = strconv.Atoi(v); err != nil || s.vlanMax < 1 {
			return nil, fmt.Errorf("sim: option vlan_max %q must be a positive number", v)
		}
	}
	if v := o["mac"]; v != "" {
		hw, err := net.ParseMAC(v)
		if err != nil || len(hw) != 6 {
			return nil, fmt.Errorf("sim: option mac %q is not a MAC address", v)
		}
		s.mac = hw.String()
	}
	if v := o["link_flap"]; v != "" {
		if s.flap, err = strconv.ParseFloat(v, 64); err != nil || s.flap < 0 || s.flap > 1 {
			return nil, fmt.Errorf("sim: option link_flap %q must be between 0 and 1", v)
		}
	}
	if v := o["seed"]; v != "" {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("sim: option seed %q must be a number", v)
		}
		seed = n
	}
	switch v := o["fail"]; v {
	case "", "collect", "all":
		s.failMode = v
	default:
		return nil, fmt.Errorf("sim: option fail %q must be collect or all", v)
	}
	s.failFile = o["fail_file"]
	if err := s.initAP(o["radios"], o["wlan_vlans"], o["mgmt_wlan"]); err != nil {
		return nil, err
	}
	s.initUnits(o["ports"] != "")
	s.rnd = rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)) //nolint:gosec // simulation only

	s.reset()
	if err := s.setStart(o["config"]); err != nil {
		return nil, err
	}
	return s, nil
}

// setStart changes the start config to the option config.
func (s *Sim) setStart(text string) error {
	if text == "" {
		return nil
	}
	start := &modelv1.SwitchConfig{}
	if err := protojson.Unmarshal([]byte(text), start); err != nil {
		return errors.New("sim: option config is not a SwitchConfig in protojson")
	}
	for _, v := range start.GetVlans() {
		if v.GetId() < 1 || v.GetId() > vlanIDMax {
			return fmt.Errorf("sim: option config: vlan id %d out of range", v.GetId())
		}
		if v.GetId() != 1 {
			s.current.Vlans = append(s.current.Vlans, v)
		}
	}
	slices.SortFunc(s.current.Vlans, func(a, b *modelv1.Vlan) int { return int(a.GetId() - b.GetId()) })
	for _, p := range start.GetPorts() {
		if p.GetIndex() < 1 || int(p.GetIndex()) > s.ports {
			return fmt.Errorf("sim: option config: port %d does not exist", p.GetIndex())
		}
		s.current.Ports[p.GetIndex()-1] = p
	}
	s.current.Mirror, s.current.Lags = start.GetMirror(), start.GetLags()
	return nil
}

func (s *Sim) reset() {
	s.pstate = make([]*portSim, s.ports)
	cfg := &modelv1.SwitchConfig{Vlans: []*modelv1.Vlan{{Id: 1, Name: "default"}}}
	for i := range s.pstate {
		idx := int32(i + 1)
		p := &portSim{}
		switch {
		case idx == 1:
			p.linkUp, p.speed = true, 1000
		case idx%4 == 2:
			p.linkUp, p.speed = true, 1000
		case idx%4 == 3:
			p.linkUp, p.speed = true, 100
		default:
			p.speed = 1000
		}
		s.pstate[i] = p
		cfg.Ports = append(cfg.Ports, &modelv1.PortConfig{
			Index:    idx,
			Enabled:  proto.Bool(true),
			Pvid:     proto.Int32(1),
			Untagged: []int32{1},
		})
	}
	s.current = cfg
	s.system = &modelv1.SystemConfig{MgmtVlan: 1}
}

// SetFail switches a simulated failure of health and collect on or off.
func (s *Sim) SetFail(fail bool) {
	s.mu.Lock()
	s.failNow = fail
	s.mu.Unlock()
}

// Applies returns the number of Apply calls that wrote something.
func (s *Sim) Applies() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applies
}

// Config returns a copy of the current in-memory switch config.
func (s *Sim) Config() *modelv1.SwitchConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return proto.Clone(s.current).(*modelv1.SwitchConfig)
}

// SystemConfig returns a copy of the current in-memory system config.
func (s *Sim) SystemConfig() *modelv1.SystemConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return proto.Clone(s.system).(*modelv1.SystemConfig)
}

func (s *Sim) failing(forHealth bool) bool {
	s.mu.Lock()
	now := s.failNow
	s.mu.Unlock()
	if now {
		return true
	}
	if s.failFile != "" {
		if _, err := os.Stat(s.failFile); err == nil {
			return true
		}
	}
	switch s.failMode {
	case "all":
		return true
	case "collect":
		return !forHealth
	}
	return false
}

// initUnits sets the units: a switch, an access point, or a switch (unit 1) and an access point (unit 2).
func (s *Sim) initUnits(hasPorts bool) {
	const sw, wl, sys = modelv1.Facet_FACET_SWITCH, modelv1.Facet_FACET_WIRELESS, modelv1.Facet_FACET_SYSTEM
	switch {
	case len(s.radios) == 0:
		s.units = []*modelv1.UnitInfo{{Index: 1, Mac: s.mac, Facets: []modelv1.Facet{sw, sys}}}
	case !hasPorts:
		s.units = []*modelv1.UnitInfo{{Index: 1, Mac: s.mac, Facets: []modelv1.Facet{wl, sys}}}
	default:
		// Its own MAC: it must also differ after the locally-administered bit is set.
		h := sha256.Sum256([]byte("sim/unit2/" + s.mac))
		mac := net.HardwareAddr(h[:6])
		mac[0] &^= 0x03
		s.units = []*modelv1.UnitInfo{
			{Index: 1, Mac: s.mac, Facets: []modelv1.Facet{sw, sys}},
			{Index: 2, Mac: mac.String(), Facets: []modelv1.Facet{wl, sys}},
		}
	}
}

// check refuses a unit that does not exist or does not have the facet.
func (s *Sim) check(unit int32, facet modelv1.Facet) error {
	for _, u := range s.units {
		if u.GetIndex() != unit {
			continue
		}
		if !slices.Contains(u.GetFacets(), facet) {
			return fmt.Errorf("sim: unit %d has no %s", unit, facet)
		}
		return nil
	}
	return fmt.Errorf("sim: no unit %d (this target has %d, the first is 1)", unit, len(s.units))
}

// Describe implements driver.Target.
func (s *Sim) Describe(context.Context) (*modelv1.TargetInfo, error) {
	info := &modelv1.TargetInfo{
		Name:     s.name,
		Driver:   Name,
		Vendor:   "unibridge",
		Model:    fmt.Sprintf("SIM-%d", s.ports),
		Firmware: "1.0.0-sim",
		Mac:      s.mac,
	}
	for _, u := range s.units {
		info.Units = append(info.Units, proto.CloneOf(u))
	}
	// The target lists the facets of all units.
	info.Facets = info.Units[0].Facets
	if len(s.units) > 1 {
		info.Facets = append(slices.Clone(info.Facets), modelv1.Facet_FACET_WIRELESS)
	}
	if s.units[0].GetFacets()[0] == modelv1.Facet_FACET_WIRELESS {
		info.Model = "SIM-AP"
	}
	return info, nil
}

// Health implements driver.Target.
func (s *Sim) Health(context.Context) error {
	if s.failing(true) {
		return ErrFailed
	}
	return nil
}

// Close implements driver.Target.
func (s *Sim) Close() error { return nil }

// SwitchInfo implements driver.SwitchFacet.
func (s *Sim) SwitchInfo(_ context.Context, unit int32) (*modelv1.SwitchInfo, error) {
	if err := s.check(unit, modelv1.Facet_FACET_SWITCH); err != nil {
		return nil, err
	}
	info := &modelv1.SwitchInfo{
		PortCount: int32(s.ports),
		Caps: &modelv1.Capabilities{
			Vlan_8021Q: true, VlanMax: int32(s.vlanMax), VlanIdMax: vlanIDMax,
			Pvid: true, PortEnable: true, PortSpeed: true, Mirror: true, LagStatic: true,
			ByteCounters: true, MgmtVlan: true, PortNames: true, PortNoVlan: true, PortTaggedOnly: true,
			LagVlans: true,
		},
	}
	for i := 1; i <= s.ports; i++ {
		info.Ports = append(info.Ports, &modelv1.PortInfo{
			Index: int32(i), Name: fmt.Sprintf("Port %d", i), Media: "GE",
			SpeedCapsMbps: []int32{10, 100, 1000}, IsUplinkCapable: true,
		})
	}
	return info, nil
}

// CollectPorts implements driver.SwitchFacet.
func (s *Sim) CollectPorts(_ context.Context, unit int32) (*modelv1.SwitchSnapshot, error) {
	if err := s.check(unit, modelv1.Facet_FACET_SWITCH); err != nil {
		return nil, err
	}
	if s.failing(false) {
		return nil, ErrFailed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.flap > 0 && s.rnd.Float64() < s.flap && s.ports > 1 {
		// Port 1 is the uplink and stays up.
		p := s.pstate[1+s.rnd.IntN(s.ports-1)]
		p.linkUp = !p.linkUp
	}
	snap := &modelv1.SwitchSnapshot{At: timestamppb.Now(), Config: proto.Clone(s.current).(*modelv1.SwitchConfig)}
	for i, p := range s.pstate {
		cfgPort := s.current.Ports[i]
		enabled := cfgPort.Enabled == nil || cfgPort.GetEnabled()
		up := p.linkUp && enabled
		if up {
			rx, tx := uint64(s.rnd.IntN(900)+10), uint64(s.rnd.IntN(900)+10)
			p.counter.RxPackets += rx
			p.counter.TxPackets += tx
			p.counter.RxBytes += rx * uint64(s.rnd.IntN(700)+64)
			p.counter.TxBytes += tx * uint64(s.rnd.IntN(700)+64)
			if s.rnd.IntN(200) == 0 {
				p.counter.RxErrors++
			}
		}
		st := &modelv1.PortState{
			Index: int32(i + 1), LinkUp: up, FullDuplex: up, Enabled: enabled,
			RxPackets: p.counter.RxPackets, TxPackets: p.counter.TxPackets,
			RxBytes: p.counter.RxBytes, TxBytes: p.counter.TxBytes,
			RxErrors: p.counter.RxErrors, TxErrors: p.counter.TxErrors,
		}
		if up {
			st.SpeedMbps = p.speed
		}
		snap.Ports = append(snap.Ports, st)
	}
	return snap, nil
}

// PlanPorts implements driver.SwitchFacet. It does not write.
func (s *Sim) PlanPorts(_ context.Context, unit int32, desired *modelv1.SwitchConfig) (*modelv1.SwitchPlan, error) {
	if err := s.check(unit, modelv1.Facet_FACET_SWITCH); err != nil {
		return nil, err
	}
	if desired == nil {
		return &modelv1.SwitchPlan{}, nil
	}
	s.mu.Lock()
	changes := diff.Switch(s.current, desired)
	for _, c := range changes {
		touches := s.protectedPortOf(c) != 0 ||
			c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE && s.protectedPortIn(c.GetVlan()) != 0
		if touches && !slices.Contains(c.Tags, "protected-port") {
			c.Tags = append(c.Tags, "protected-port")
		}
	}
	s.mu.Unlock()
	opaque, err := proto.Marshal(desired)
	if err != nil {
		return nil, fmt.Errorf("sim: encode plan: %w", err)
	}
	return &modelv1.SwitchPlan{Changes: changes, Opaque: opaque}, nil
}

// ApplyPorts implements driver.SwitchFacet. It is idempotent.
func (s *Sim) ApplyPorts(_ context.Context, unit int32, plan *modelv1.SwitchPlan) (*modelv1.ApplyResult, error) {
	if err := s.check(unit, modelv1.Facet_FACET_SWITCH); err != nil {
		return nil, err
	}
	var desired modelv1.SwitchConfig
	if err := proto.Unmarshal(plan.GetOpaque(), &desired); err != nil {
		return nil, fmt.Errorf("sim: decode plan: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res := &modelv1.ApplyResult{}
	wrote := false
	// The changes of a LAG are before the ones of its ports, see diff.Switch.
	for i, c := range plan.GetChanges() {
		r := &modelv1.ChangeResult{ChangeIndex: int32(i), Ok: true}
		err := s.waitsForLAG(c, &desired)
		if err == nil {
			err = s.applyChange(c, &desired)
		}
		if err != nil {
			r.Ok, r.Error = false, err.Error()
		} else {
			wrote = true
		}
		res.Results = append(res.Results, r)
	}
	if wrote {
		s.applies++
		s.log.Info("applied plan", "changes", len(plan.GetChanges()))
	}
	return res, nil
}

// protectedPortIn returns a protected port that carries the VLAN, or 0. The caller holds s.mu.
func (s *Sim) protectedPortIn(vlan int32) int32 {
	for _, p := range s.current.Ports {
		if s.protected[p.GetIndex()] && (p.GetTagAll() || slices.Contains(p.Untagged, vlan) || slices.Contains(p.Tagged, vlan)) {
			return p.GetIndex()
		}
	}
	return 0
}

// protectedPortOf returns a protected port that the change is about, or 0. A LAG change is about all ports of the old and
// the new LAG.
func (s *Sim) protectedPortOf(c *modelv1.Change) int32 {
	ports := []int32{c.GetPort()}
	if c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_LAG {
		ports = diff.PortsTouched(c)
	}
	for _, p := range ports {
		if s.protected[p] {
			return p
		}
	}
	return 0
}

// waitsForLAG returns an error for a change that needs a LAG which is not in effect: the port keeps its VLANs and is not
// enabled. The caller holds s.mu.
func (s *Sim) waitsForLAG(c *modelv1.Change, desired *modelv1.SwitchConfig) error {
	switch c.GetKind() {
	case modelv1.ChangeKind_CHANGE_KIND_PORT_PVID, modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP:
	case modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE:
		if c.GetNewValue() != "enabled" {
			return nil
		}
	default:
		return nil
	}
	for _, l := range desired.GetLags() {
		inEffect := func(have *modelv1.Lag) bool {
			return have.GetId() == l.GetId() && slices.Equal(slices.Sorted(slices.Values(have.GetPorts())), slices.Sorted(slices.Values(l.GetPorts())))
		}
		if slices.Contains(l.GetPorts(), c.GetPort()) && !slices.ContainsFunc(s.current.Lags, inEffect) {
			return fmt.Errorf("port %d is not changed, because LAG %d is not in effect", c.GetPort(), l.GetId())
		}
	}
	return nil
}

func (s *Sim) applyChange(c *modelv1.Change, desired *modelv1.SwitchConfig) error {
	if p := s.protectedPortOf(c); p != 0 {
		return fmt.Errorf("port %d is protected", p)
	}
	cur := s.current
	port := func() (*modelv1.PortConfig, *modelv1.PortConfig, error) {
		if c.GetPort() < 1 || int(c.GetPort()) > s.ports {
			return nil, nil, fmt.Errorf("port %d does not exist", c.GetPort())
		}
		var want *modelv1.PortConfig
		for _, p := range desired.GetPorts() {
			if p.GetIndex() == c.GetPort() {
				want = p
			}
		}
		if want == nil {
			return nil, nil, fmt.Errorf("port %d is not in the desired config", c.GetPort())
		}
		return cur.Ports[c.GetPort()-1], want, nil
	}
	switch c.GetKind() {
	case modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE:
		id := c.GetVlan()
		if id < 1 || id > vlanIDMax {
			return fmt.Errorf("vlan id %d out of range", id)
		}
		if slices.ContainsFunc(cur.Vlans, func(v *modelv1.Vlan) bool { return v.GetId() == id }) {
			return nil
		}
		if len(cur.Vlans) >= s.vlanMax {
			return fmt.Errorf("vlan limit %d reached", s.vlanMax)
		}
		name := ""
		for _, v := range desired.GetVlans() {
			if v.GetId() == id {
				name = v.GetName()
			}
		}
		// "Allow All" is about the VLANs of its own push. A port that this plan does not change must not get the new VLAN.
		for _, p := range cur.Ports {
			if !p.GetTagAll() {
				continue
			}
			p.TagAll = false
			for _, v := range cur.Vlans {
				if !slices.Contains(p.Untagged, v.GetId()) && !slices.Contains(p.Tagged, v.GetId()) {
					p.Tagged = append(p.Tagged, v.GetId())
				}
			}
		}
		cur.Vlans = append(cur.Vlans, &modelv1.Vlan{Id: id, Name: name})
		slices.SortFunc(cur.Vlans, func(a, b *modelv1.Vlan) int { return int(a.GetId() - b.GetId()) })
	case modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE:
		if c.GetVlan() == 1 {
			return errors.New("vlan 1 cannot be deleted")
		}
		if p := s.protectedPortIn(c.GetVlan()); p != 0 {
			return fmt.Errorf("vlan %d is on port %d, which is protected", c.GetVlan(), p)
		}
		cur.Vlans = slices.DeleteFunc(cur.Vlans, func(v *modelv1.Vlan) bool { return v.GetId() == c.GetVlan() })
		// No port keeps the VLAN. Else a port that the config does not manage is in it again when it comes back.
		gone := func(id int32) bool { return id == c.GetVlan() }
		for _, p := range cur.Ports {
			if !slices.ContainsFunc(p.Untagged, gone) && !slices.ContainsFunc(p.Tagged, gone) {
				continue
			}
			p.Untagged = slices.DeleteFunc(p.Untagged, gone)
			p.Tagged = slices.DeleteFunc(p.Tagged, gone)
			if gone(p.GetPvid()) {
				p.Pvid = nil
			}
			if p.NoVlan = !p.GetTagAll() && len(p.Untagged)+len(p.Tagged) == 0; p.NoVlan {
				p.Pvid = nil // it can still have the PVID of a VLAN that it is not in
			}
		}
	case modelv1.ChangeKind_CHANGE_KIND_PORT_PVID:
		have, want, err := port()
		if err != nil {
			return err
		}
		have.Pvid = want.Pvid
	case modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP:
		have, want, err := port()
		if err != nil {
			return err
		}
		have.Untagged = slices.Clone(want.Untagged)
		have.Tagged = slices.Clone(want.Tagged)
		have.TagAll = want.TagAll
		have.NoVlan = want.NoVlan
		if want.Pvid == nil && len(want.Untagged) == 0 {
			have.Pvid = nil // no VLAN or only tagged ones: untagged frames must not get into the old VLAN
		}
	case modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE:
		have, want, err := port()
		if err != nil {
			return err
		}
		have.Enabled = want.Enabled
	case modelv1.ChangeKind_CHANGE_KIND_PORT_SPEED:
		have, want, err := port()
		if err != nil {
			return err
		}
		have.SpeedMbps, have.FullDuplex = want.SpeedMbps, want.FullDuplex
		if want.SpeedMbps != nil && want.GetSpeedMbps() > 0 {
			s.pstate[c.GetPort()-1].speed = want.GetSpeedMbps()
		}
	case modelv1.ChangeKind_CHANGE_KIND_PORT_NAME:
		have, want, err := port()
		if err != nil {
			return err
		}
		have.Name = want.Name
	case modelv1.ChangeKind_CHANGE_KIND_MIRROR:
		cur.Mirror = proto.Clone(desired.GetMirror()).(*modelv1.Mirror)
	case modelv1.ChangeKind_CHANGE_KIND_LAG:
		id := diff.LAGID(c)
		cur.Lags = slices.DeleteFunc(cur.Lags, func(l *modelv1.Lag) bool { return l.GetId() == id })
		for _, l := range desired.GetLags() {
			if l.GetId() == id {
				cur.Lags = append(cur.Lags, proto.CloneOf(l))
			}
		}
	default:
		return fmt.Errorf("unsupported change kind %s", c.GetKind())
	}
	return nil
}

// CurrentSystem implements driver.SystemFacet.
func (s *Sim) CurrentSystem(_ context.Context, unit int32) (*modelv1.SystemConfig, error) {
	if err := s.check(unit, modelv1.Facet_FACET_SYSTEM); err != nil {
		return nil, err
	}
	if s.failing(false) {
		return nil, ErrFailed
	}
	return s.SystemConfig(), nil
}

// PlanSystem implements driver.SystemFacet. It does not write.
func (s *Sim) PlanSystem(_ context.Context, unit int32, desired *modelv1.SystemConfig) (*modelv1.SystemPlan, error) {
	if err := s.check(unit, modelv1.Facet_FACET_SYSTEM); err != nil {
		return nil, err
	}
	if desired == nil {
		return &modelv1.SystemPlan{}, nil
	}
	s.mu.Lock()
	changes := diff.System(s.system, desired)
	s.mu.Unlock()
	opaque, err := proto.Marshal(desired)
	if err != nil {
		return nil, fmt.Errorf("sim: encode plan: %w", err)
	}
	return &modelv1.SystemPlan{Changes: changes, Opaque: opaque}, nil
}

// ApplySystem implements driver.SystemFacet. It is idempotent.
func (s *Sim) ApplySystem(_ context.Context, unit int32, plan *modelv1.SystemPlan) (*modelv1.ApplyResult, error) {
	if err := s.check(unit, modelv1.Facet_FACET_SYSTEM); err != nil {
		return nil, err
	}
	var desired modelv1.SystemConfig
	if err := proto.Unmarshal(plan.GetOpaque(), &desired); err != nil {
		return nil, fmt.Errorf("sim: decode plan: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res := &modelv1.ApplyResult{}
	for i, c := range plan.GetChanges() {
		r := &modelv1.ChangeResult{ChangeIndex: int32(i), Ok: true}
		switch c.GetKind() {
		case modelv1.ChangeKind_CHANGE_KIND_SYSTEM_MGMT_VLAN:
			if desired.GetMgmtVlan() < 1 || desired.GetMgmtVlan() > vlanIDMax {
				r.Ok, r.Error = false, fmt.Sprintf("management vlan %d out of range", desired.GetMgmtVlan())
				break
			}
			s.system.MgmtVlan = desired.GetMgmtVlan()
		case modelv1.ChangeKind_CHANGE_KIND_SYSTEM_OTHER:
			s.system.NtpServers = slices.Clone(desired.GetNtpServers())
			s.system.Timezone = desired.GetTimezone()
			s.system.SyslogHosts = slices.Clone(desired.GetSyslogHosts())
		default:
			r.Ok, r.Error = false, fmt.Sprintf("unsupported change kind %s", c.GetKind())
		}
		res.Results = append(res.Results, r)
	}
	if len(plan.GetChanges()) > 0 {
		s.applies++
	}
	return res, nil
}

var (
	_ driver.Target        = (*Sim)(nil)
	_ driver.SwitchFacet   = (*Sim)(nil)
	_ driver.SystemFacet   = (*Sim)(nil)
	_ driver.WirelessFacet = (*Sim)(nil)
)
