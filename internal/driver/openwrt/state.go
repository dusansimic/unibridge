// SPDX-License-Identifier: BSD-2-Clause

package openwrt

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
)

// radioStatus is a radio in `ubus call network.wireless status`. The answer also has the keys: they are not read.
type radioStatus struct {
	Up          bool `json:"up"`
	Pending     bool `json:"pending"`
	Disabled    bool `json:"disabled"`
	RetryFailed bool `json:"retry_setup_failed"`
	Interfaces  []struct {
		Section string `json:"section"`
		Ifname  string `json:"ifname"`
		Config  struct {
			Mode string `json:"mode"`
			SSID string `json:"ssid"`
		} `json:"config"`
	} `json:"interfaces"`
}

func (t *Target) status(ctx context.Context) (map[string]radioStatus, error) {
	var out map[string]radioStatus
	if err := t.ubus(ctx, &out, "network.wireless", "status"); err != nil {
		return nil, err
	}
	return out, nil
}

// bssStatus is the answer of hostapd get_status.
type bssStatus struct {
	Status  string `json:"status"`
	BSSID   string `json:"bssid"`
	SSID    string `json:"ssid"`
	Airtime struct {
		Time        uint64 `json:"time"`
		Utilization int32  `json:"utilization"` // 0 to 255
	} `json:"airtime"`
}

const enabled = "ENABLED"

// isAP reports whether the mode of a wifi-iface is an access point, which is the default.
func isAP(mode string) bool { return mode == "" || mode == "ap" }

// bss asks hostapd about one interface. It has no answer for a WLAN that does not run.
//
// hostapd has a ubus object only for a WLAN that sends. While it looks for a channel or for radar, only its control
// socket answers. The result then has the state and nothing else.
func (t *Target) bss(ctx context.Context, ifname string) (bssStatus, bool) {
	var out bssStatus
	if t.ubus(ctx, &out, "hostapd."+ifname, "get_status") == nil {
		return out, true
	}
	if ctx.Err() != nil {
		return bssStatus{}, false
	}
	state := t.control(ctx, ifname)
	if state == "" || state == enabled { // enabled: the object comes in a moment
		return bssStatus{}, false
	}
	return bssStatus{Status: state}, true
}

// controlSeq makes the names of the control sockets unique.
var controlSeq atomic.Uint64

// hostapdState asks the control socket of hostapd for the state of an interface, for example ACS, DFS or ENABLED. It
// returns "" when there is no answer. The answer of STATUS has no key.
func hostapdState(ctx context.Context, socket string) string {
	// The address of this side is an abstract one: hostapd is not root and could not answer to a file of root.
	local := fmt.Sprintf("@unibridge-%d-%d", os.Getpid(), controlSeq.Add(1))
	d := net.Dialer{LocalAddr: &net.UnixAddr{Name: local, Net: "unixgram"}, Timeout: time.Second}
	conn, err := d.DialContext(ctx, "unixgram", socket)
	if err != nil {
		return ""
	}
	defer func() { _ = conn.Close() }()
	if conn.SetDeadline(time.Now().Add(time.Second)) != nil {
		return ""
	}
	if _, err := conn.Write([]byte("STATUS")); err != nil {
		return ""
	}
	buf := make([]byte, 8192)
	n, err := conn.Read(buf)
	if err != nil {
		return ""
	}
	for line := range strings.Lines(string(buf[:n])) {
		if state, ok := strings.CutPrefix(strings.TrimSpace(line), "state="); ok {
			return state
		}
	}
	return ""
}

type hostapdClients struct {
	Clients map[string]struct {
		Assoc      bool  `json:"assoc"`
		Authorized bool  `json:"authorized"`
		Signal     int32 `json:"signal"`
		Bytes      struct {
			Rx uint64 `json:"rx"`
			Tx uint64 `json:"tx"`
		} `json:"bytes"`
		Packets struct {
			Rx uint64 `json:"rx"`
			Tx uint64 `json:"tx"`
		} `json:"packets"`
		Rate struct {
			Rx int64 `json:"rx"` // in units of 10 bit/s
			Tx int64 `json:"tx"`
		} `json:"rate"`
	} `json:"clients"`
}

var (
	devChannelRe = regexp.MustCompile(`channel (\d+) \((\d+) MHz\), width: (\d+)`)
	devPowerRe   = regexp.MustCompile(`txpower (-?\d+)`)
	noiseRe      = regexp.MustCompile(`noise:\s+(-?\d+) dBm`)
	frequencyRe  = regexp.MustCompile(`frequency:\s+(\d+) MHz`)
	connectedRe  = regexp.MustCompile(`connected time:\s+(\d+) seconds`)
)

// radioFacts fills the channel, the width, the TX power and the noise from one interface of the radio.
func (t *Target) radioFacts(ctx context.Context, ifname string, st *modelv1.RadioState) {
	out, err := t.run(ctx, "", "iw", "dev", ifname, "info")
	if err != nil {
		return // the interface can go away between two calls
	}
	freq := ""
	if m := devChannelRe.FindStringSubmatch(string(out)); m != nil {
		st.Channel, freq, st.WidthMhz = atoi32(m[1]), m[2], atoi32(m[3])
	}
	if m := devPowerRe.FindStringSubmatch(string(out)); m != nil {
		st.TxPowerDbm = atoi32(m[1])
	}
	out, err = t.run(ctx, "", "iw", "dev", ifname, "survey", "dump")
	if err != nil {
		return
	}
	for _, block := range strings.Split(string(out), "Survey data from") {
		if f := frequencyRe.FindStringSubmatch(block); f != nil && f[1] == freq {
			if m := noiseRe.FindStringSubmatch(block); m != nil {
				st.NoiseDbm = atoi32(m[1])
			}
		}
	}
}

// connected returns the connection time of each station in seconds, by MAC.
func (t *Target) connected(ctx context.Context, ifname string) map[string]int64 {
	out, err := t.run(ctx, "", "iw", "dev", ifname, "station", "dump")
	if err != nil {
		return nil
	}
	res := map[string]int64{}
	for _, block := range strings.Split(string(out), "Station ")[1:] {
		mac, _, _ := strings.Cut(block, " ")
		if m := connectedRe.FindStringSubmatch(block); m != nil {
			res[strings.ToLower(mac)], _ = strconv.ParseInt(m[1], 10, 64)
		}
	}
	return res
}

func atoi32(s string) int32 {
	n, _ := strconv.ParseInt(s, 10, 32)
	return int32(n)
}

func (t *Target) counter(ifname, name string) uint64 {
	n, _ := strconv.ParseUint(t.readLine("/sys/class/net/"+ifname+"/statistics/"+name), 10, 64)
	return n
}

// CollectWireless reads the radios, the WLANs, the clients and the managed config.
func (t *Target) CollectWireless(ctx context.Context, unit int32) (*modelv1.WirelessSnapshot, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	snap, err := t.collect(ctx)
	if err == nil {
		err = ctx.Err() // a call that timed out looks like a WLAN that does not run
	}
	if err != nil {
		return nil, fmt.Errorf("openwrt collect: %w", err)
	}
	return snap, nil
}

func (t *Target) collect(ctx context.Context) (*modelv1.WirelessSnapshot, error) {
	cfg, _, err := t.show(ctx, "wireless", "")
	if err != nil {
		return nil, err
	}
	current, err := t.current(cfg)
	if err != nil {
		return nil, err
	}
	status, err := t.status(ctx)
	if err != nil {
		return nil, err
	}
	snap := &modelv1.WirelessSnapshot{At: timestamppb.Now(), Config: current}
	wlans := map[diff.WlanKey]*modelv1.WlanConfig{}
	for _, w := range current.Wlans {
		w.Passphrase = ""
		wlans[diff.KeyOfWlan(w)] = w
	}
	for i, name := range t.radios {
		radio := int32(i + 1)
		rs := status[name]
		state := &modelv1.RadioState{Index: radio, Up: rs.Up && !rs.Disabled && !rs.Pending && !rs.RetryFailed}
		snap.Radios = append(snap.Radios, state)
		type running struct {
			ifname string
			wlan   *modelv1.WlanState
		}
		var up []running
		reported := map[string]bool{}
		for _, iface := range rs.Interfaces {
			reported[iface.Section] = true
			if !isAP(iface.Config.Mode) {
				continue
			}
			ws := &modelv1.WlanState{Radio: radio, Ssid: iface.Config.SSID}
			if s := cfg.find(iface.Section); s != nil {
				if key, ok := t.managed(s); ok && key.Radio == radio {
					ws.Id = key.ID
					delete(wlans, key)
				}
			}
			snap.Wlans = append(snap.Wlans, ws)
			if iface.Ifname == "" {
				continue
			}
			bss, ok := t.bss(ctx, iface.Ifname)
			if !ok {
				continue
			}
			ws.Ssid, ws.Bssid, ws.Up = cmp.Or(bss.SSID, ws.Ssid), strings.ToLower(bss.BSSID), bss.Status == enabled
			ws.RxBytes, ws.TxBytes = t.counter(iface.Ifname, "rx_bytes"), t.counter(iface.Ifname, "tx_bytes")
			ws.RxPackets, ws.TxPackets = t.counter(iface.Ifname, "rx_packets"), t.counter(iface.Ifname, "tx_packets")
			if !ws.Up {
				continue
			}
			if bss.Airtime.Time > 0 && state.UtilizationPercent == nil {
				p := min(bss.Airtime.Utilization*100/255, 100)
				state.UtilizationPercent = &p
			}
			up = append(up, running{iface.Ifname, ws})
		}
		// netifd does not report the WLANs of a radio that is off. The ones of somebody else start with the radio, also
		// when they have no key.
		for _, s := range cfg {
			if s.typ != "wifi-iface" || reported[s.name] || !slices.Contains(s.devices(), name) || !isAP(s.get("mode")) || uciBool(s.get("disabled")) {
				continue
			}
			if key, ok := t.managed(s); !ok || key.Radio != radio {
				snap.Wlans = append(snap.Wlans, &modelv1.WlanState{Radio: radio, Ssid: s.get("ssid")})
			}
		}
		if len(up) > 0 {
			t.radioFacts(ctx, up[0].ifname, state)
		}
		for _, r := range up {
			if r.wlan.Id != "" {
				snap.Clients = append(snap.Clients, t.clients(ctx, r.ifname, r.wlan, state.NoiseDbm)...)
			}
		}
	}
	// The managed WLANs that netifd does not run, for example on a radio that is off.
	for _, w := range diff.SortedWlans(slices.Collect(maps.Values(wlans))) {
		snap.Wlans = append(snap.Wlans, &modelv1.WlanState{Radio: w.GetRadio(), Id: w.GetId(), Ssid: w.GetSsid()})
	}
	return snap, nil
}

// clients returns the associated clients of one WLAN. The counters are from the view of the access point.
func (t *Target) clients(ctx context.Context, ifname string, wlan *modelv1.WlanState, noise int32) []*modelv1.WirelessClient {
	var res hostapdClients
	if t.ubus(ctx, &res, "hostapd."+ifname, "get_clients") != nil || len(res.Clients) == 0 {
		return nil
	}
	since := t.connected(ctx, ifname)
	var out []*modelv1.WirelessClient
	for _, mac := range slices.Sorted(maps.Keys(res.Clients)) {
		c := res.Clients[mac]
		if !c.Assoc {
			continue
		}
		mac = strings.ToLower(mac)
		out = append(out, &modelv1.WirelessClient{
			Mac: mac, Radio: wlan.Radio, WlanId: wlan.Id, Bssid: wlan.Bssid, Authorized: c.Authorized,
			SignalDbm: c.Signal, NoiseDbm: noise,
			RxBytes: c.Bytes.Rx, TxBytes: c.Bytes.Tx, RxPackets: c.Packets.Rx, TxPackets: c.Packets.Tx,
			RxRateKbps: int32(c.Rate.Rx / 100), TxRateKbps: int32(c.Rate.Tx / 100), ConnectedSeconds: since[mac],
		})
	}
	return out
}
