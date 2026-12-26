// SPDX-License-Identifier: BSD-2-Clause

package class

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// maxCfgBytes is the largest system_cfg the parser accepts. Real pushes are
// below 100 KiB even for 54-port switches.
const maxCfgBytes = 4 << 20

// entry is one `key=value` line of system_cfg.
type entry struct {
	key, val string
	conflict bool // the key repeats with another value
}

// splitCfg splits system_cfg into key/value entries. Blank lines, comment
// lines (`# ...`) and lines without `=` are skipped. When a key repeats, the
// last value wins and the key keeps the position of its first appearance; the
// entry records when the values differ. The value is all that follows the
// first `=`, only a final \r goes.
func splitCfg(raw string) []entry {
	var out []entry
	pos := map[string]int{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			continue
		}
		if i, seen := pos[k]; seen {
			out[i].conflict = out[i].conflict || out[i].val != v
			out[i].val = v
			continue
		}
		pos[k] = len(out)
		out = append(out, entry{key: k, val: v})
	}
	return out
}

var numericSegment = regexp.MustCompile(`^\d+$`)

// CollapseKey replaces every numeric segment of a key with `*`, so
// `switch.port.3.foo` becomes `switch.port.*.foo`. Reports of unhandled keys
// use it so that one feature does not fill the table with one row per index.
func CollapseKey(key string) string {
	parts := strings.Split(key, ".")
	for i, p := range parts {
		if numericSegment.MatchString(p) {
			parts[i] = "*"
		}
	}
	return strings.Join(parts, ".")
}

// ignoredKeys is the allow-list of keys that every push carries and that the
// bridge can safely accept as no-ops. They are never reported as unhandled.
// Each entry says why it is harmless.
var ignoredKeys = []*regexp.Regexp{
	// Controller and site identity; nothing to configure on the device.
	regexp.MustCompile(`^unifi\.`),
	// Analytics opt-in of the device firmware.
	regexp.MustCompile(`^system\.analytics\.`),
	// Web UI locale (the timezone twin is read by the system module first).
	regexp.MustCompile(`^locale\.`),
	// Device user accounts, SSH keys and SSH daemon: the bridge has no shell.
	regexp.MustCompile(`^users\.`),
	regexp.MustCompile(`^sshd\.`),
	// Network stack of the emulated UniFi device (management IP, DHCP
	// client, routes, DNS). The real device keeps its own network settings.
	regexp.MustCompile(`^(vlan|bridge)\.status$`),
	regexp.MustCompile(`^netconf\.`),
	regexp.MustCompile(`^dhcpc\.`),
	regexp.MustCompile(`^route\.`),
	regexp.MustCompile(`^resolv\.`),
	// Local logging switches: the device logs on its own.
	regexp.MustCompile(`^syslog\.(status|level)$`),
	// The master NTP switch; the servers are read by the system module.
	regexp.MustCompile(`^ntpclient\.status$`),
	// Power source, wireless event multicast key, MTU, multicast flood
	// defaults, EtherLight: pushed to every UniFi switch, no bridge meaning.
	regexp.MustCompile(`^switch\.power_source\.`),
	regexp.MustCompile(`^switch\.wevent\.`),
	regexp.MustCompile(`^switch\.mtu$`),
	regexp.MustCompile(`^switch\.multicast\.`),
	regexp.MustCompile(`^switch\.etherlight\.`),
	// STP tuning, only meaningful when STP is on. The on/off keys are in
	// unsupportedKeys.
	regexp.MustCompile(`^switch\.stp\.(version|priority)$`),
	// LLDP-MED is informational; the bridge does not run LLDP-MED.
	regexp.MustCompile(`^switch\.port\.\d+\.lldpmed\.`),
	// Sub-settings that only have meaning with a feature that is rejected
	// when it is turned on (storm control, port security, 802.1X).
	regexp.MustCompile(`^switch\.port\.\d+\.stormctrl\.(type|bcast|mcast|ucast)$`),
	regexp.MustCompile(`^switch\.port\.\d+\.port-security\.mac\.\d+$`),
	regexp.MustCompile(`^switch\.dot1x\.dynvlan$`),
	regexp.MustCompile(`^switch\.port\.\d+\.dot1x\.idle_timeout$`),
	// Per-VLAN IGMP tuning; the on/off key is in unsupportedKeys.
	regexp.MustCompile(`^switch\.vlan\.\d+\.(igmp_[a-z_]+|forward_unknown_multicast)$`),
}

func isIgnored(key string) bool {
	return slices.ContainsFunc(ignoredKeys, func(re *regexp.Regexp) bool { return re.MatchString(key) })
}

// unsupported is a feature key that the bridge cannot apply. It is rejected
// only when its value asks for the feature; the neutral (default) values are
// silent, because UniFi sends them for every port.
type unsupported struct {
	re      *regexp.Regexp
	neutral []string
	// supported, if set, reports whether the capabilities cover the key;
	// then the key is a silent no-op.
	supported func(*modelv1.Capabilities) bool
}

var unsupportedKeys = []unsupported{
	{re: regexp.MustCompile(`^switch\.stp\.status$`), neutral: []string{"disabled"}},
	{re: regexp.MustCompile(`^switch\.port\.\d+\.stp\.port_mode$`), neutral: []string{"enabled"}},
	{re: regexp.MustCompile(`^switch\.port\.\d+\.stp\.edge$`), neutral: []string{"auto"}},
	{re: regexp.MustCompile(`^switch\.port\.\d+\.stp\.bpdu_guard$`), neutral: []string{"disabled"}},
	{re: regexp.MustCompile(`^switch\.port\.\d+\.keepalive$`), neutral: []string{"disabled"}},
	{re: regexp.MustCompile(`^switch\.port\.\d+\.ld_mode$`), neutral: []string{"disabled"}},
	{re: regexp.MustCompile(`^switch\.port\.\d+\.port-security$`), neutral: []string{"disabled"}},
	{re: regexp.MustCompile(`^switch\.port\.\d+\.isolation$`), neutral: []string{"disabled"}},
	{re: regexp.MustCompile(`^switch\.port\.\d+\.egress_rate_limit_kbps$`), neutral: []string{"", "0"}},
	{re: regexp.MustCompile(`^switch\.port\.\d+\.stormctrl\.status$`), neutral: []string{"disabled"}},
	{re: regexp.MustCompile(`^switch\.port\.\d+\.fec$`), neutral: []string{"", "disabled"}},
	{re: regexp.MustCompile(`^switch\.dot1x\.status$`), neutral: []string{"disabled"}},
	{re: regexp.MustCompile(`^switch\.port\.\d+\.dot1x\.mode$`), neutral: []string{"", "force_authorized"}},
	{re: regexp.MustCompile(`^switch\.dhcp_snoop\.status$`), neutral: []string{"disabled"}},
	{re: regexp.MustCompile(`^switch\.snmp\.status$`), neutral: []string{"disabled"}},
	{re: regexp.MustCompile(`^switch\.jumboframes$`), neutral: []string{"disabled"}},
	{re: regexp.MustCompile(`^switch\.routing_enabled$`), neutral: []string{"false"}},
	{
		// The SwitchConfig model has no IGMP field yet, so a device that claims
		// IGMP snooping gets its on/off key accepted and not applied.
		re:        regexp.MustCompile(`^switch\.vlan\.\d+\.igmp_snooping$`),
		neutral:   []string{"false"},
		supported: func(c *modelv1.Capabilities) bool { return c.GetIgmpGlobal() },
	},
}

// checkUnsupported reports whether key is an unsupported feature key. The
// first result is true when the key matched (it is then claimed and not
// unhandled); the second is true when the value asks for the feature.
func checkUnsupported(e entry, caps *modelv1.Capabilities) (matched, reject bool) {
	for _, u := range unsupportedKeys {
		if !u.re.MatchString(e.key) {
			continue
		}
		if u.supported != nil && u.supported(caps) {
			return true, false
		}
		return true, !slices.Contains(u.neutral, strings.TrimSpace(e.val))
	}
	return false, false
}

// collector gathers the rejected keys during one parse.
type collector struct{ rejected []CommitError }

func (c *collector) reject(key, format string, args ...any) {
	c.rejected = append(c.rejected, CommitError{Key: key, Message: fmt.Sprintf(format, args...)})
}

// ParseSystemCfg splits system_cfg into lines and routes each key by prefix:
//
//   - `switch.*` (VLANs, ports) goes to the switch module, except
//     `switch.managementvlan`, which goes to the system module;
//   - `system.*`, `locale.timezone`, `ntpclient.*`, `syslog.*` go to the
//     system module;
//   - keys in the ignore allow-list are accepted as no-ops;
//   - feature keys the bridge cannot apply are rejected when they ask for the
//     feature;
//   - all other keys are returned as Unhandled, collapsed with CollapseKey.
//
// The desired switch config is in DEVICE port indices and complete for every
// mapped port. ParseSystemCfg also applies FilterProtected. The returned
// error is not nil only for input that is not a system_cfg at all.
func ParseSystemCfg(raw string, uc UnitContext) (*Parsed, error) {
	if len(raw) > maxCfgBytes {
		return nil, fmt.Errorf("system_cfg is %d bytes, more than the %d byte limit", len(raw), maxCfgBytes)
	}
	var (
		col       collector
		sw        = newSwitchParse(uc, &col)
		sys       = newSystemParse(uc, &col)
		unhandled = map[string]struct{}{}
	)
	for _, e := range splitCfg(raw) {
		switch {
		case sw.accept(e):
		case sys.accept(e):
		default:
			if matched, reject := checkUnsupported(e, uc.Caps); matched {
				if reject {
					col.reject(e.key, "not supported by this device")
				}
				continue
			}
			if isIgnored(e.key) {
				continue
			}
			unhandled[CollapseKey(e.key)] = struct{}{}
		}
	}

	p := &Parsed{System: sys.build()}
	if desired := sw.build(); desired != nil {
		filtered, errs := FilterProtected(desired, uc)
		p.Switch = filtered
		col.rejected = append(col.rejected, errs...)
	}
	p.finish(col.rejected, unhandled)
	return p, nil
}

// finish adds the rejected and the unhandled keys to p, in a fixed order.
func (p *Parsed) finish(rejected []CommitError, unhandled map[string]struct{}) {
	p.Rejected = rejected
	sort.SliceStable(p.Rejected, func(i, j int) bool {
		a, b := p.Rejected[i], p.Rejected[j]
		if a.Key != b.Key {
			return naturalLess(a.Key, b.Key)
		}
		return a.Message < b.Message
	})
	for k := range unhandled {
		p.Unhandled = append(p.Unhandled, k)
	}
	sort.Strings(p.Unhandled)
}

// naturalLess orders strings so that `switch.port.2.x` sorts before
// `switch.port.10.x`.
func naturalLess(a, b string) bool {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		if as[i] == bs[i] {
			continue
		}
		if numericSegment.MatchString(as[i]) && numericSegment.MatchString(bs[i]) {
			ai, bi := atoi(as[i]), atoi(bs[i])
			if ai != bi {
				return ai < bi
			}
		}
		return as[i] < bs[i]
	}
	return len(as) < len(bs)
}

func ptr[T any](v T) *T { return &v }
