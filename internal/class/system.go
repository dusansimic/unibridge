// SPDX-License-Identifier: BSD-2-Clause

package class

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

var (
	reNTP = regexp.MustCompile(`^ntpclient\.(\d+)\.(server|status)$`)
	// The management VLAN is switch.managementvlan in real pushes (no
	// mgmt.* key was ever seen), so the system module reads it.
	keyMgmtVLAN = "switch.managementvlan"
)

type ntpSlot struct {
	server  string
	enabled bool
}

// systemParse collects the system keys of one push.
type systemParse struct {
	uc  UnitContext
	col *collector
	any bool

	mgmt       string
	hasMgmt    bool
	tz, locTZ  string
	ntp        map[int]*ntpSlot
	sysEnabled bool
	sysIP      string
	sysPort    string
}

func newSystemParse(uc UnitContext, col *collector) *systemParse {
	return &systemParse{uc: uc, col: col, ntp: map[int]*ntpSlot{}}
}

// accept claims the system keys the module reads.
func (s *systemParse) accept(e entry) bool {
	val := strings.TrimSpace(e.val)
	if m := reNTP.FindStringSubmatch(e.key); m != nil {
		n := atoi(m[1])
		slot := s.ntp[n]
		if slot == nil {
			slot = &ntpSlot{}
			s.ntp[n] = slot
		}
		if m[2] == "server" {
			slot.server = val
		} else {
			slot.enabled = val == "enabled"
		}
		s.any = true
		return true
	}
	switch e.key {
	case keyMgmtVLAN:
		s.mgmt, s.hasMgmt = val, true
	case "system.timezone":
		s.tz = val
	case "locale.timezone":
		s.locTZ = val
	case "syslog.remote.status":
		// syslog.status and syslog.level are the device's own logging and are
		// pushed even with remote logging off.
		s.sysEnabled = val == "enabled"
	case "syslog.remote.ip":
		s.sysIP = val
	case "syslog.remote.port":
		s.sysPort = val
	default:
		return false
	}
	s.any = true
	return true
}

// build returns the desired system config, or nil when the push has no
// system keys. Fields the push does not carry stay at their zero value, which
// means "not managed".
func (s *systemParse) build() *modelv1.SystemConfig {
	if !s.any {
		return nil
	}
	cfg := &modelv1.SystemConfig{}
	if s.hasMgmt {
		id := atoi(s.mgmt)
		switch {
		case id < minVLANID || id > maxVLANID:
			s.col.reject(keyMgmtVLAN, "invalid VLAN id")
		case !s.uc.Caps.GetMgmtVlan():
			// VLAN 1 is the default, and the VLAN that the device uses now needs no change.
			if id != 1 && int32(id) != s.uc.MgmtVLAN {
				s.col.reject(keyMgmtVLAN, "changing the management VLAN is not supported by this device")
			}
		default:
			cfg.MgmtVlan = int32(id)
		}
	}
	nums := make([]int, 0, len(s.ntp))
	for n := range s.ntp {
		nums = append(nums, n)
	}
	sort.Ints(nums)
	for _, n := range nums {
		if slot := s.ntp[n]; slot.enabled && slot.server != "" {
			cfg.NtpServers = append(cfg.NtpServers, slot.server)
		}
	}
	cfg.Timezone = s.tz
	if cfg.Timezone == "" {
		cfg.Timezone = s.locTZ
	}
	if s.sysEnabled && s.sysIP != "" {
		host := s.sysIP
		if s.sysPort != "" && s.sysPort != "514" {
			host = fmt.Sprintf("%s:%s", host, s.sysPort)
		}
		cfg.SyslogHosts = []string{host}
	}
	return cfg
}
