// SPDX-License-Identifier: BSD-2-Clause

package openwrt

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// wlanWant is a WLAN that must run. An unspecified security marks a WLAN of somebody else: it is not checked.
type wlanWant struct {
	section, ssid string
	security      modelv1.WlanSecurity
}

// radioWant is what one radio must do after an apply.
type radioWant struct {
	off   bool
	wlans []wlanWant
	gone  []string // sections that must not run any more
}

// running are the access point sections that run before an apply, by radio.
type running struct {
	foreign map[string][]wlanWant // of somebody else: a change of the radio must not stop them
	all     map[string][]string   // also those of the driver
	up      map[string]bool       // radios that run, also without an access point
}

// renamed returns r with the names that the sections without a name have now. The driver never adds or removes such a
// section, so their order stays. After a change by another program, r stays as it is.
func (r running) renamed(old, now uciConfig) running {
	unnamed := func(c uciConfig) (out []string) {
		for _, s := range c {
			if anonymous.MatchString(s.name) {
				out = append(out, s.name)
			}
		}
		return out
	}
	from, to := unnamed(old), unnamed(now)
	if len(from) != len(to) {
		return r
	}
	name := func(s string) string {
		if i := slices.Index(from, s); i >= 0 {
			return to[i]
		}
		return s
	}
	out := running{foreign: map[string][]wlanWant{}, all: map[string][]string{}, up: r.up}
	for radio, wlans := range r.foreign {
		for _, w := range wlans {
			w.section = name(w.section)
			out.foreign[radio] = append(out.foreign[radio], w)
		}
	}
	for radio, sections := range r.all {
		for _, s := range sections {
			out.all[radio] = append(out.all[radio], name(s))
		}
	}
	return out
}

func (t *Target) running(ctx context.Context, cfg uciConfig, radios []string) (running, error) {
	status, err := t.status(ctx)
	if err != nil {
		return running{}, err
	}
	out := running{foreign: map[string][]wlanWant{}, all: map[string][]string{}, up: map[string]bool{}}
	for _, name := range radios {
		out.up[name] = status[name].Up && !status[name].Disabled
		for _, iface := range status[name].Interfaces {
			if !isAP(iface.Config.Mode) || iface.Ifname == "" {
				continue
			}
			if bss, ok := t.bss(ctx, iface.Ifname); !ok || bss.Status != enabled {
				continue
			}
			out.all[name] = append(out.all[name], iface.Section)
			ours := false
			if s := cfg.find(iface.Section); s != nil {
				_, ours = t.managed(s)
			}
			if !ours {
				out.foreign[name] = append(out.foreign[name], wlanWant{section: iface.Section})
			}
		}
	}
	return out, ctx.Err()
}

// expect makes the list of what the touched radios must do with the config cfg. before has
// the sections that could run before: the ones of the old config and the new ones.
func (t *Target) expect(cfg, before uciConfig, touched []string, foreign map[string][]wlanWant) map[string]radioWant {
	out := map[string]radioWant{}
	for _, name := range touched {
		want := radioWant{off: uciBool(cfg.find(name).get("disabled"))}
		if !want.off {
			for _, s := range cfg {
				if key, ok := t.managed(s); ok && t.radios[key.Radio-1] == name && !uciBool(s.get("disabled")) {
					want.wlans = append(want.wlans, wlanWant{s.name, s.get("ssid"), securityOf(s.get("encryption"))})
				}
			}
			want.wlans = append(want.wlans, foreign[name]...)
		}
		for _, s := range before {
			if key, ok := t.managed(s); ok && t.radios[key.Radio-1] == name && !slices.Contains(want.gone, s.name) {
				if now := cfg.find(s.name); now == nil || uciBool(now.get("disabled")) {
					want.gone = append(want.gone, s.name)
				}
			}
		}
		out[name] = want
	}
	return out
}

const (
	problemMissing   = "the WLAN does not run"
	problemStarting  = "the WLAN did not finish its start"
	problemDFS       = "the radio still checks for radar"
	problemSSID      = "the WLAN runs with another SSID"
	problemOpen      = "the WLAN runs without a key"
	problemSecurity  = "the WLAN runs with another security"
	problemUnchecked = "cannot check the security of the running WLAN"
	problemPresent   = "the WLAN still runs"

	radioPending = "pending"
	radioFailed  = "failed"
	radioDown    = "down"
)

// verdict is the state of one radio compared with its radioWant.
type verdict struct {
	radio    string            // "" when netifd has set up the radio
	wlans    map[string]string // section -> problem
	starting bool              // hostapd still scans
	dfs      bool              // hostapd checks for radar, which can take minutes
}

// excused reports whether a problem is the normal state of a radio that checks for radar.
func (v verdict) excused(problem string) bool {
	return v.dfs && (problem == problemDFS || problem == problemMissing || problem == problemStarting)
}

// openPolls is the number of polls after which a WLAN without a key is not only a moment of its start.
const openPolls = 3

// open reports whether a WLAN runs without the key that it needs.
func (v verdict) open() bool {
	return v.radio == "" && slices.Contains(slices.Collect(maps.Values(v.wlans)), problemOpen)
}

func (v verdict) ok() bool { return v.radio == "" && len(v.wlans) == 0 }

// comesUp reports whether the radio runs its WLANs.
func (v verdict) comesUp() bool {
	if v.radio != "" {
		return false
	}
	for _, p := range v.wlans {
		if (p == problemMissing || p == problemStarting) && !v.excused(p) {
			return false
		}
	}
	return true
}

// problem is the first thing that is wrong on the radio, or nil.
func (v verdict) problem(radio string) error {
	if v.radio != "" {
		return fmt.Errorf("%s does not run", radio)
	}
	for _, section := range slices.Sorted(maps.Keys(v.wlans)) {
		if p := v.wlans[section]; !v.excused(p) {
			return errors.New(radio + ": " + p)
		}
	}
	return nil
}

// settled reports whether more polls cannot change the result. n is the number of polls with the same verdict.
func (v verdict) settled(n int) bool {
	switch {
	case v.ok():
		return n >= 2
	case v.radio == radioPending:
		return false
	case v.radio == radioFailed, v.open():
		return n >= openPolls
	case v.radio == "" && v.dfs && v.comesUp():
		return n >= 5
	case v.starting:
		return false
	default:
		return n >= 10
	}
}

func openSections(radios map[string]verdict) []string {
	var out []string
	for _, v := range radios {
		for section, p := range v.wlans {
			if p == problemOpen {
				out = append(out, section)
			}
		}
	}
	slices.Sort(out)
	return out
}

// wait polls until each radio does what it must do, or can not do it, or the time is over. With first it does
// not wait for the other radios when a WLAN runs open.
func (t *Target) wait(ctx context.Context, want map[string]radioWant, first bool) map[string]verdict {
	ctx, cancel := context.WithTimeout(ctx, t.waitLimit)
	defer cancel()
	out := map[string]verdict{}
	for name := range want {
		out[name] = verdict{radio: radioPending}
	}
	last, count := map[string]string{}, map[string]int{}
	for {
		select {
		case <-ctx.Done():
			return out
		case <-time.After(t.poll):
		}
		status, err := t.status(ctx)
		if err != nil {
			continue // the reload can make ubus slow to answer
		}
		conf := t.hostapdConf()
		now := map[string]verdict{}
		for name, w := range want {
			now[name] = t.check(ctx, w, status[name], conf)
		}
		if ctx.Err() != nil {
			return out // a call that timed out looks like a WLAN that does not run
		}
		done := true
		for name, v := range now {
			out[name] = v
			if key := fmt.Sprint(v); key != last[name] {
				last[name], count[name] = key, 0
			}
			count[name]++
			done = done && v.settled(count[name])
		}
		open := first && slices.ContainsFunc(slices.Collect(maps.Keys(now)), func(name string) bool {
			return count[name] >= openPolls && now[name].open()
		})
		if done || open {
			return out
		}
	}
}

func (t *Target) check(ctx context.Context, want radioWant, st radioStatus, conf map[string]modelv1.WlanSecurity) verdict {
	v := verdict{wlans: map[string]string{}}
	ifnames := map[string]string{}
	for _, iface := range st.Interfaces {
		ifnames[iface.Section] = iface.Ifname
	}
	switch {
	case st.Pending:
		v.radio = radioPending
	case want.off && !st.Disabled:
		v.radio = radioPending
	case want.off:
		return v
	case st.RetryFailed:
		v.radio = radioFailed
	case !st.Up || st.Disabled:
		v.radio = radioDown
	}
	if v.radio != "" {
		return v
	}
	for _, section := range want.gone {
		if _, ok := ifnames[section]; ok {
			v.wlans[section] = problemPresent
		}
	}
	for _, w := range want.wlans {
		ifname := ifnames[w.section]
		if ifname == "" {
			v.wlans[w.section] = problemMissing
			continue
		}
		keyed := w.security != modelv1.WlanSecurity_WLAN_SECURITY_UNSPECIFIED && w.security != modelv1.WlanSecurity_WLAN_SECURITY_OPEN
		running, known := conf[ifname]
		bss, ok := t.bss(ctx, ifname)
		switch {
		case keyed && known && running == modelv1.WlanSecurity_WLAN_SECURITY_OPEN:
			v.wlans[w.section] = problemOpen
		case !ok:
			v.wlans[w.section] = problemMissing
		case bss.Status == "DFS":
			v.dfs = true
			v.wlans[w.section] = problemDFS
		case bss.Status == "ACS" || bss.Status == "HT_SCAN" || bss.Status == "COUNTRY_UPDATE":
			v.starting = true
			v.wlans[w.section] = problemStarting
		case bss.Status != enabled:
			v.wlans[w.section] = problemMissing
		case w.security == modelv1.WlanSecurity_WLAN_SECURITY_UNSPECIFIED:
		case bss.SSID != w.ssid:
			v.wlans[w.section] = problemSSID
		default:
			if !known {
				running, known = t.iwinfo(ctx, ifname)
			}
			switch {
			case !known:
				v.wlans[w.section] = problemUnchecked
			case keyed && running == modelv1.WlanSecurity_WLAN_SECURITY_OPEN:
				v.wlans[w.section] = problemOpen
			case running != w.security:
				v.wlans[w.section] = problemSecurity
			}
		}
	}
	return v
}

// securityFrom names the security of a running WLAN from its key management.
func securityFrom(keyed, psk, sae bool) modelv1.WlanSecurity {
	switch {
	case !keyed:
		return modelv1.WlanSecurity_WLAN_SECURITY_OPEN
	case psk && sae:
		return modelv1.WlanSecurity_WLAN_SECURITY_WPA2_WPA3_PSK
	case sae:
		return modelv1.WlanSecurity_WLAN_SECURITY_WPA3_SAE
	case psk:
		return modelv1.WlanSecurity_WLAN_SECURITY_WPA2_PSK
	}
	return modelv1.WlanSecurity_WLAN_SECURITY_UNSPECIFIED
}

// hostapdConf reads the security of each interface from the files that netifd writes for hostapd. The files have the
// keys, so only the wpa lines are read.
func (t *Target) hostapdConf() map[string]modelv1.WlanSecurity {
	out := map[string]modelv1.WlanSecurity{}
	files, _ := filepath.Glob(t.path("/var/run/hostapd-*.conf"))
	for _, file := range files {
		data, err := os.ReadFile(file) //nolint:gosec // a name from the pattern above
		if err != nil {
			continue
		}
		ifname := ""
		var wpa, psk, sae bool
		add := func() {
			if ifname != "" {
				out[ifname] = securityFrom(wpa, psk, sae)
			}
		}
		for line := range strings.Lines(string(data)) {
			key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
			switch key {
			case "interface", "bss":
				add()
				ifname, wpa, psk, sae = value, false, false, false
			case "wpa":
				wpa = value != "0"
			case "wpa_key_mgmt":
				for _, m := range strings.Fields(value) {
					psk = psk || strings.Contains(m, "PSK")
					sae = sae || strings.Contains(m, "SAE")
				}
			}
		}
		add()
	}
	return out
}

// iwinfo asks for the security of one interface, when there is no hostapd file for it.
func (t *Target) iwinfo(ctx context.Context, ifname string) (modelv1.WlanSecurity, bool) {
	var out struct {
		Encryption *struct {
			Enabled        bool     `json:"enabled"`
			Authentication []string `json:"authentication"`
		} `json:"encryption"`
	}
	// The name comes from netifd. It has no character that JSON must escape.
	err := t.ubus(ctx, &out, "iwinfo", "info", `{"device":"`+ifname+`"}`)
	if err != nil || out.Encryption == nil {
		return 0, false
	}
	e := out.Encryption
	return securityFrom(e.Enabled, slices.Contains(e.Authentication, "psk"), slices.Contains(e.Authentication, "sae")), true
}
