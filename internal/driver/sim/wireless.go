// SPDX-License-Identifier: BSD-2-Clause

package sim

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/dusansimic/unibridge/internal/driver"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
)

const (
	maxWLANs    = 8
	foreignSSID = "sim-manual" // a WLAN on radio 1 that somebody else made: unibridge never manages it
	noiseDBm    = -95
)

// radioHW are the facts of one band.
var radioHW = map[string]struct {
	band               modelv1.WifiBand
	widths             []int32
	width, channel, tx int32 // the first width, the automatic channel and the maximum TX power
}{
	"2g": {modelv1.WifiBand_WIFI_BAND_2G4, []int32{20, 40}, 20, 6, 20},
	"5g": {modelv1.WifiBand_WIFI_BAND_5G, []int32{20, 40, 80, 160}, 80, 36, 23},
	"6g": {modelv1.WifiBand_WIFI_BAND_6G, []int32{20, 40, 80, 160}, 160, 37, 23},
}

// ap is the state of the access point. Sim.mu guards wifi, stations and wlanCount.
type ap struct {
	radios    []string // band of each radio; the index of a radio is its position plus 1
	mgmtWLAN  string
	wlanVLANs []int32                 // empty: every VLAN
	wifi      *modelv1.WirelessConfig // the managed config, with the passphrases
	stations  map[string]*station     // by MAC
	wlanCount map[diff.WlanKey]*counters
}

type counters struct{ rxBytes, txBytes, rxPackets, txPackets uint64 }

type station struct {
	since time.Time
	counters
}

func (s *Sim) initAP(radios, vlans, mgmtWLAN string) error {
	if radios == "" {
		return nil
	}
	if vlans != "" {
		for _, v := range strings.Split(vlans, ",") {
			id, err := strconv.ParseInt(strings.TrimSpace(v), 10, 32)
			if err != nil || id < 0 || id > vlanIDMax {
				return fmt.Errorf("sim: option wlan_vlans %q must list numbers from 0 to %d", vlans, vlanIDMax)
			}
			s.wlanVLANs = append(s.wlanVLANs, int32(id))
		}
	}
	s.mgmtWLAN = mgmtWLAN
	s.wifi = &modelv1.WirelessConfig{Country: "US"}
	s.stations, s.wlanCount = map[string]*station{}, map[diff.WlanKey]*counters{}
	for _, band := range strings.Split(radios, ",") {
		band = strings.TrimSpace(band)
		hw, ok := radioHW[band]
		if !ok || slices.Contains(s.radios, band) {
			return fmt.Errorf("sim: option radios %q must list 2g, 5g and 6g, each at most one time", radios)
		}
		s.radios = append(s.radios, band)
		s.wifi.Radios = append(s.wifi.Radios, &modelv1.RadioConfig{
			Radio: int32(len(s.radios)), Enabled: proto.Bool(true), Channel: proto.Int32(0),
			WidthMhz: proto.Int32(hw.width), TxPowerDbm: proto.Int32(0),
		})
	}
	return nil
}

// Wireless returns a copy of the current in-memory wireless config. It has the passphrases: it is for tests only.
func (s *Sim) Wireless() *modelv1.WirelessConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return proto.CloneOf(s.wifi)
}

func (s *Sim) wirelessInfo() *modelv1.WirelessInfo {
	info := &modelv1.WirelessInfo{Caps: &modelv1.WirelessCapabilities{
		MaxWlansPerRadio: maxWLANs, Wpa3: true, Vlan: true, Hidden: true, ClientIsolation: true, Channel: true,
		Width: true, TxPower: true, RadioEnable: true, Country: true, ClientCounters: true, VlanIds: slices.Clone(s.wlanVLANs),
	}}
	for i, band := range s.radios {
		hw := radioHW[band]
		info.Radios = append(info.Radios, &modelv1.RadioInfo{
			Index: int32(i + 1), Name: "radio" + strconv.Itoa(i), Band: hw.band, WidthsMhz: slices.Clone(hw.widths),
			MinTxPowerDbm: 1, MaxTxPowerDbm: hw.tx, Nss: 2,
		})
	}
	return info
}

// WirelessInfo implements driver.WirelessFacet.
func (s *Sim) WirelessInfo(_ context.Context, unit int32) (*modelv1.WirelessInfo, error) {
	if err := s.check(unit, modelv1.Facet_FACET_WIRELESS); err != nil {
		return nil, err
	}
	return s.wirelessInfo(), nil
}

// simMAC derives a stable unicast, locally-administered MAC from the parts and the target name.
func (s *Sim) simMAC(parts ...any) string {
	h := sha256.Sum256(fmt.Append(nil, append(parts, "/", s.name)...))
	mac := net.HardwareAddr(h[:6])
	mac[0] = mac[0]&^0x01 | 0x02
	return mac.String()
}

// CollectWireless implements driver.WirelessFacet.
func (s *Sim) CollectWireless(_ context.Context, unit int32) (*modelv1.WirelessSnapshot, error) {
	if err := s.check(unit, modelv1.Facet_FACET_WIRELESS); err != nil {
		return nil, err
	}
	if s.failing(false) {
		return nil, ErrFailed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	snap := &modelv1.WirelessSnapshot{At: timestamppb.New(now), Config: proto.CloneOf(s.wifi)}
	snap.Config.Wlans = diff.SortedWlans(snap.Config.Wlans)
	up := map[int32]bool{}
	for i, r := range s.wifi.Radios {
		st := &modelv1.RadioState{Index: r.GetRadio(), Up: r.GetEnabled()}
		if st.Up {
			hw := radioHW[s.radios[i]]
			up[st.Index] = true
			st.Channel, st.WidthMhz, st.TxPowerDbm, st.NoiseDbm = r.GetChannel(), r.GetWidthMhz(), r.GetTxPowerDbm(), noiseDBm
			if st.Channel == 0 {
				st.Channel = hw.channel
			}
			if st.TxPowerDbm == 0 {
				st.TxPowerDbm = hw.tx
			}
			st.UtilizationPercent = proto.Int32(int32(5 + s.rnd.IntN(25)))
		}
		snap.Radios = append(snap.Radios, st)
	}
	snap.Wlans = append(snap.Wlans, &modelv1.WlanState{Radio: 1, Ssid: foreignSSID, Bssid: s.simMAC("foreign"), Up: up[1]})
	for _, w := range snap.Config.Wlans {
		w.Passphrase = ""
		key := diff.KeyOfWlan(w)
		total := s.wlanCount[key]
		if total == nil {
			total = &counters{}
			s.wlanCount[key] = total
		}
		bssid := s.simMAC("bssid/", w.GetRadio(), "/", w.GetId())
		if up[w.GetRadio()] {
			snap.Clients = append(snap.Clients, s.clients(w, bssid, now, total)...)
		}
		snap.Wlans = append(snap.Wlans, &modelv1.WlanState{
			Radio: w.GetRadio(), Id: w.GetId(), Ssid: w.GetSsid(), Bssid: bssid, Up: up[w.GetRadio()],
			RxBytes: total.rxBytes, TxBytes: total.txBytes, RxPackets: total.rxPackets, TxPackets: total.txPackets,
		})
	}
	return snap, nil
}

// clients returns one or two clients of a WLAN and adds their new traffic to total. The caller holds mu.
func (s *Sim) clients(w *modelv1.WlanConfig, bssid string, now time.Time, total *counters) []*modelv1.WirelessClient {
	var out []*modelv1.WirelessClient
	seed := sha256.Sum256(fmt.Append(nil, s.name, "/", w.GetRadio(), "/", w.GetId()))
	for n := range 1 + int(seed[0]%2) {
		mac := s.simMAC("client/", w.GetRadio(), "/", w.GetId(), "/", n)
		c := s.stations[mac]
		if c == nil {
			c = &station{since: now}
			s.stations[mac] = c
		}
		rx, tx := uint64(s.rnd.IntN(900)+10), uint64(s.rnd.IntN(900)+10)
		rxB, txB := rx*uint64(s.rnd.IntN(700)+64), tx*uint64(s.rnd.IntN(700)+64)
		for _, to := range []*counters{&c.counters, total} {
			to.rxPackets += rx
			to.txPackets += tx
			to.rxBytes += rxB
			to.txBytes += txB
		}
		out = append(out, &modelv1.WirelessClient{
			Mac: mac, Radio: w.GetRadio(), WlanId: w.GetId(), Bssid: bssid,
			SignalDbm: int32(-40 - s.rnd.IntN(30)), NoiseDbm: noiseDBm,
			RxBytes: c.rxBytes, TxBytes: c.txBytes, RxPackets: c.rxPackets, TxPackets: c.txPackets,
			RxRateKbps: 433_000, TxRateKbps: 866_000,
			ConnectedSeconds: int64(now.Sub(c.since).Seconds()), Authorized: true,
		})
	}
	return out
}

// PlanWireless implements driver.WirelessFacet. It does not write.
func (s *Sim) PlanWireless(_ context.Context, unit int32, desired *modelv1.WirelessConfig) (*modelv1.WirelessPlan, error) {
	if err := s.check(unit, modelv1.Facet_FACET_WIRELESS); err != nil {
		return nil, err
	}
	if desired == nil {
		return &modelv1.WirelessPlan{}, nil
	}
	if err := diff.ValidateWireless(s.wirelessInfo(), desired); err != nil {
		return nil, &driver.RefusedError{Reason: err.Error()}
	}
	s.mu.Lock()
	changes := diff.Wireless(s.wifi, desired)
	for _, c := range changes {
		if s.cutsMgmt(c) {
			c.Tags = append(c.Tags, diff.TagMgmtPath)
		}
	}
	s.mu.Unlock()
	opaque, err := proto.Marshal(desired)
	if err != nil {
		return nil, fmt.Errorf("sim: encode plan: %w", err)
	}
	return &modelv1.WirelessPlan{Changes: changes, Opaque: opaque}, nil
}

// cutsMgmt reports whether a change can cut the management WLAN. The caller holds mu.
func (s *Sim) cutsMgmt(c *modelv1.Change) bool {
	if s.mgmtWLAN == "" {
		return false
	}
	// onRadio reports whether the management WLAN is on the radio; radio 0 is any radio.
	onRadio := func(radio int32) bool {
		if s.mgmtWLAN == foreignSSID && radio <= 1 {
			return true
		}
		return slices.ContainsFunc(s.wifi.Wlans, func(w *modelv1.WlanConfig) bool {
			return w.GetSsid() == s.mgmtWLAN && (radio == 0 || w.GetRadio() == radio)
		})
	}
	switch c.GetKind() {
	case modelv1.ChangeKind_CHANGE_KIND_WLAN_DELETE, modelv1.ChangeKind_CHANGE_KIND_WLAN_SSID,
		modelv1.ChangeKind_CHANGE_KIND_WLAN_SECURITY, modelv1.ChangeKind_CHANGE_KIND_WLAN_PASSPHRASE,
		modelv1.ChangeKind_CHANGE_KIND_WLAN_VLAN, modelv1.ChangeKind_CHANGE_KIND_WLAN_OPTION:
		return slices.ContainsFunc(s.wifi.Wlans, func(w *modelv1.WlanConfig) bool {
			return w.GetSsid() == s.mgmtWLAN && w.GetRadio() == c.GetRadio() && w.GetId() == c.GetWlan()
		})
	case modelv1.ChangeKind_CHANGE_KIND_RADIO_ENABLE, modelv1.ChangeKind_CHANGE_KIND_RADIO_CHANNEL,
		modelv1.ChangeKind_CHANGE_KIND_RADIO_WIDTH, modelv1.ChangeKind_CHANGE_KIND_RADIO_TX_POWER:
		return onRadio(c.GetRadio())
	case modelv1.ChangeKind_CHANGE_KIND_WIFI_COUNTRY:
		return onRadio(0)
	default:
		return false
	}
}

// ApplyWireless implements driver.WirelessFacet. It is idempotent. All settings of one WLAN are written together, so
// its changes succeed or fail together.
func (s *Sim) ApplyWireless(_ context.Context, unit int32, plan *modelv1.WirelessPlan) (*modelv1.ApplyResult, error) {
	if err := s.check(unit, modelv1.Facet_FACET_WIRELESS); err != nil {
		return nil, err
	}
	var desired modelv1.WirelessConfig
	if err := proto.Unmarshal(plan.GetOpaque(), &desired); err != nil {
		return nil, errors.New("sim: decode plan") // without the data, it has passphrases
	}
	// Again here: the plan comes from outside, and a WLAN must never be open by mistake.
	if err := diff.ValidateWireless(s.wirelessInfo(), &desired); err != nil {
		return nil, fmt.Errorf("sim: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res := &modelv1.ApplyResult{}
	done := map[diff.WlanKey]error{}
	wrote := false
	for i, c := range plan.GetChanges() {
		var (
			err     error
			changed bool
		)
		key := diff.WlanKey{Radio: c.GetRadio(), ID: c.GetWlan()}
		switch c.GetKind() {
		case modelv1.ChangeKind_CHANGE_KIND_WLAN_CREATE, modelv1.ChangeKind_CHANGE_KIND_WLAN_DELETE,
			modelv1.ChangeKind_CHANGE_KIND_WLAN_SSID, modelv1.ChangeKind_CHANGE_KIND_WLAN_SECURITY,
			modelv1.ChangeKind_CHANGE_KIND_WLAN_PASSPHRASE, modelv1.ChangeKind_CHANGE_KIND_WLAN_VLAN,
			modelv1.ChangeKind_CHANGE_KIND_WLAN_OPTION:
			var ok bool
			if err, ok = done[key]; !ok {
				changed, err = s.applyWlan(key, c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_WLAN_DELETE, &desired)
				done[key] = err
			}
		default:
			changed, err = s.applyRadio(c, &desired)
		}
		wrote = wrote || changed
		r := &modelv1.ChangeResult{ChangeIndex: int32(i), Ok: err == nil}
		if err != nil {
			r.Error = err.Error()
		}
		res.Results = append(res.Results, r)
	}
	if wrote {
		s.applies++
		s.log.Info("applied wireless plan", "changes", len(plan.GetChanges()))
	}
	return res, nil
}

// applyWlan makes one WLAN equal to the desired one, or deletes it. The caller holds mu.
func (s *Sim) applyWlan(key diff.WlanKey, remove bool, desired *modelv1.WirelessConfig) (bool, error) {
	is := func(w *modelv1.WlanConfig) bool { return diff.KeyOfWlan(w) == key }
	at := slices.IndexFunc(s.wifi.Wlans, is)
	var want *modelv1.WlanConfig
	if i := slices.IndexFunc(desired.Wlans, is); i >= 0 {
		want = desired.Wlans[i]
	}
	switch {
	case remove && want != nil:
		return false, fmt.Errorf("WLAN %q on radio %d is in the desired config", key.ID, key.Radio)
	case remove:
		if at < 0 {
			return false, nil
		}
		s.wifi.Wlans = slices.Delete(s.wifi.Wlans, at, at+1)
		delete(s.wlanCount, key)
	case want == nil:
		return false, fmt.Errorf("WLAN %q on radio %d is not in the desired config", key.ID, key.Radio)
	case at >= 0:
		if proto.Equal(s.wifi.Wlans[at], want) {
			return false, nil
		}
		s.wifi.Wlans[at] = proto.CloneOf(want)
	default:
		n := 0
		for _, w := range s.wifi.Wlans {
			if w.GetRadio() == key.Radio {
				n++
			}
		}
		if n >= maxWLANs {
			return false, fmt.Errorf("radio %d has %d WLANs, the maximum", key.Radio, maxWLANs)
		}
		s.wifi.Wlans = append(s.wifi.Wlans, proto.CloneOf(want))
	}
	return true, nil
}

// applyRadio writes one country or radio change. The caller holds mu.
func (s *Sim) applyRadio(c *modelv1.Change, desired *modelv1.WirelessConfig) (bool, error) {
	before := proto.CloneOf(s.wifi)
	if c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_WIFI_COUNTRY {
		if desired.GetCountry() == "" {
			return false, errors.New("no country in the desired config")
		}
		s.wifi.Country = desired.GetCountry()
		return !proto.Equal(before, s.wifi), nil
	}
	is := func(r *modelv1.RadioConfig) bool { return r.GetRadio() == c.GetRadio() }
	at, from := slices.IndexFunc(s.wifi.Radios, is), slices.IndexFunc(desired.Radios, is)
	if at < 0 || from < 0 {
		return false, fmt.Errorf("radio %d does not exist or is not in the desired config", c.GetRadio())
	}
	have, want := s.wifi.Radios[at], desired.Radios[from]
	var set bool
	switch c.GetKind() {
	case modelv1.ChangeKind_CHANGE_KIND_RADIO_ENABLE:
		if set = want.Enabled != nil; set {
			have.Enabled = proto.Bool(want.GetEnabled())
		}
	case modelv1.ChangeKind_CHANGE_KIND_RADIO_CHANNEL:
		if set = want.Channel != nil; set {
			have.Channel = proto.Int32(want.GetChannel())
		}
	case modelv1.ChangeKind_CHANGE_KIND_RADIO_WIDTH:
		if set = want.WidthMhz != nil; set {
			have.WidthMhz = proto.Int32(want.GetWidthMhz())
		}
	case modelv1.ChangeKind_CHANGE_KIND_RADIO_TX_POWER:
		if set = want.TxPowerDbm != nil; set {
			have.TxPowerDbm = proto.Int32(want.GetTxPowerDbm())
		}
	default:
		return false, fmt.Errorf("unsupported change kind %s", c.GetKind())
	}
	if !set {
		return false, fmt.Errorf("the desired config of radio %d does not set this value", c.GetRadio())
	}
	return !proto.Equal(before, s.wifi), nil
}
