// SPDX-License-Identifier: BSD-2-Clause

// Package gate decides whether a computed plan applies at once or is held for approval.
package gate

import (
	"slices"
	"strconv"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
)

// Rule names a safety gate rule.
type Rule string

// Gate rules.
const (
	FirstPush   Rule = "first-push"
	WideChange  Rule = "wide-change"
	MgmtPath    Rule = "mgmt-path"
	VLANRemoval Rule = "vlan-removal"
	// VLANMode holds a plan that switches the device VLAN mode (for example to 802.1Q).
	// This resets the VLAN table of the device. The rule cannot be skipped with AutoApprove.
	VLANMode Rule = "vlan-mode"
	// Country holds a plan that changes the Wi-Fi country: it changes the allowed channels and TX powers. The rule
	// cannot be skipped with AutoApprove.
	Country Rule = "country"
)

// TagVLANModeChange is the change tag that a driver sets on a VLAN mode change.
const TagVLANModeChange = "vlan-mode-change"

// Default gate settings.
const (
	DefaultMaxPorts = 2
)

// Config configures the gate of one unit. Defaults: Enabled=true, MaxPorts=2.
type Config struct {
	Enabled     bool
	MaxPorts    int
	AutoApprove []Rule
}

// DefaultConfig returns the default gate configuration: enabled, hold a plan
// that changes more than 2 ports, no rule skipped.
func DefaultConfig() Config {
	return Config{Enabled: true, MaxPorts: DefaultMaxPorts}
}

// Input is what the gate evaluates.
type Input struct {
	Switch    *modelv1.SwitchPlan
	Wireless  *modelv1.WirelessPlan
	System    *modelv1.SystemPlan
	FirstPush bool
	// MgmtVLAN is the VLAN that carries the management traffic now. 0 means unknown: then
	// every PVID and membership change, and every port that ClosesPort names, counts as a change of
	// the management path.
	MgmtVLAN int32
	// Ports are the ports as the device has them now. They are needed only for a plan that
	// ClosesPort. A port whose VLANs are not known counts as a port of the management VLAN.
	Ports []*modelv1.PortConfig
}

// Decision is the gate result.
type Decision struct {
	Hold    bool
	Reasons []Rule
}

// Evaluate applies the gate rules. The reasons come in a fixed order:
// first-push, wide-change, mgmt-path, vlan-removal, vlan-mode, country. A rule in AutoApprove is
// skipped, except vlan-mode and country, which always hold. A disabled gate never holds.
func Evaluate(cfg Config, in Input) Decision {
	if !cfg.Enabled {
		return Decision{}
	}
	changes := slices.Concat(in.Switch.GetChanges(), in.Wireless.GetChanges(), in.System.GetChanges())

	checks := []struct {
		rule Rule
		hit  bool
	}{
		{FirstPush, in.FirstPush},
		{WideChange, wideChange(cfg, changes)},
		{MgmtPath, mgmtPath(in.MgmtVLAN, in.Ports, changes)},
		{VLANRemoval, vlanRemoval(changes)},
		{VLANMode, vlanMode(changes)},
		{Country, countryChange(changes)},
	}
	var d Decision
	for _, c := range checks {
		if c.hit && (c.rule == VLANMode || c.rule == Country || !slices.Contains(cfg.AutoApprove, c.rule)) {
			d.Reasons = append(d.Reasons, c.rule)
		}
	}
	d.Hold = len(d.Reasons) > 0
	return d
}

// wideChange is true when the changes touch more than cfg.MaxPorts distinct
// ports. System changes touch no port.
func wideChange(cfg Config, changes []*modelv1.Change) bool {
	ports := map[int32]bool{}
	for _, ch := range changes {
		for _, p := range diff.PortsTouched(ch) {
			ports[p] = true
		}
	}
	return len(ports) > cfg.MaxPorts
}

// mgmtPath is true when a change has the mgmt-path tag, when it moves or
// deletes the management VLAN, or changes how any port carries it (PVID,
// membership, or a port that is disabled or becomes a mirror port). With an
// unknown management VLAN (0) each of these changes can cut the path, so each
// one counts. Only the delete of a VLAN that no port uses is safe then.
func mgmtPath(mgmt int32, ports []*modelv1.PortConfig, changes []*modelv1.Change) bool {
	for _, ch := range changes {
		if slices.Contains(ch.GetTags(), diff.TagMgmtPath) {
			return true
		}
		switch ch.GetKind() {
		case modelv1.ChangeKind_CHANGE_KIND_SYSTEM_MGMT_VLAN:
			return true
		case modelv1.ChangeKind_CHANGE_KIND_PORT_PVID:
			if mgmt == 0 || ch.GetVlan() == mgmt || ch.GetOldValue() == strconv.Itoa(int(mgmt)) || ch.GetNewValue() == strconv.Itoa(int(mgmt)) {
				return true
			}
		case modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP:
			if mgmt == 0 || ch.GetVlan() == mgmt || diff.ParseMembership(ch.GetOldValue(), mgmt) != diff.ParseMembership(ch.GetNewValue(), mgmt) {
				return true
			}
		case modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE, modelv1.ChangeKind_CHANGE_KIND_MIRROR:
			if closes(ch) && (mgmt == 0 || carries(ports, ch.GetPort(), mgmt)) {
				return true
			}
		case modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE:
			if ch.GetVlan() == mgmt || mgmt == 0 && slices.Contains(ch.GetTags(), diff.TagVLANInUse) {
				return true
			}
		default:
		}
	}
	return false
}

// closes reports whether the port of ch can lose its normal traffic: the change disables it, or makes it the destination
// of a mirror session.
func closes(ch *modelv1.Change) bool {
	switch ch.GetKind() {
	case modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE:
		return ch.GetNewValue() != "enabled"
	case modelv1.ChangeKind_CHANGE_KIND_MIRROR:
		return ch.GetNewValue() != "off" && diff.MirrorDestination(ch.GetOldValue()) != ch.GetPort()
	default:
		return false
	}
}

// ClosesPort reports whether p disables a port or makes it a mirror port. Evaluate needs Input.Ports then.
func ClosesPort(p *modelv1.SwitchPlan) bool { return slices.ContainsFunc(p.GetChanges(), closes) }

// carries reports whether the port is in the VLAN. It is true when the VLANs of the port are not known.
func carries(ports []*modelv1.PortConfig, port, vlan int32) bool {
	for _, pc := range ports {
		if pc.GetIndex() != port {
			continue
		}
		known := pc.GetNoVlan() || pc.Pvid != nil || len(pc.GetUntagged())+len(pc.GetTagged()) > 0
		return !known || pc.GetTagAll() || pc.GetPvid() == vlan ||
			slices.Contains(pc.GetUntagged(), vlan) || slices.Contains(pc.GetTagged(), vlan)
	}
	return true
}

// vlanRemoval is true when a change deletes a VLAN that a port uses now.
func vlanRemoval(changes []*modelv1.Change) bool {
	for _, ch := range changes {
		if ch.GetKind() == modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE && slices.Contains(ch.GetTags(), diff.TagVLANInUse) {
			return true
		}
	}
	return false
}

// vlanMode is true when a change carries the vlan-mode-change tag.
func vlanMode(changes []*modelv1.Change) bool {
	for _, ch := range changes {
		if slices.Contains(ch.GetTags(), TagVLANModeChange) {
			return true
		}
	}
	return false
}

// countryChange is true when a change sets another Wi-Fi country.
func countryChange(changes []*modelv1.Change) bool {
	return slices.ContainsFunc(changes, func(ch *modelv1.Change) bool {
		return ch.GetKind() == modelv1.ChangeKind_CHANGE_KIND_WIFI_COUNTRY
	})
}
