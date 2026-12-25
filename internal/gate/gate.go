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
	System    *modelv1.SystemPlan
	FirstPush bool
	// MgmtVLAN is the VLAN that carries the management traffic now. 0 means unknown: then
	// every PVID and membership change counts as a change of the management path.
	MgmtVLAN int32
}

// Decision is the gate result.
type Decision struct {
	Hold    bool
	Reasons []Rule
}

// Evaluate applies the gate rules. The reasons come in a fixed order:
// first-push, wide-change, mgmt-path, vlan-removal, vlan-mode. A rule in AutoApprove is
// skipped, except vlan-mode, which always holds. A disabled gate never holds.
func Evaluate(cfg Config, in Input) Decision {
	if !cfg.Enabled {
		return Decision{}
	}
	changes := append(slices.Clone(in.Switch.GetChanges()), in.System.GetChanges()...)

	checks := []struct {
		rule Rule
		hit  bool
	}{
		{FirstPush, in.FirstPush},
		{WideChange, wideChange(cfg, changes)},
		{MgmtPath, mgmtPath(in.MgmtVLAN, changes)},
		{VLANRemoval, vlanRemoval(changes)},
		{VLANMode, vlanMode(changes)},
	}
	var d Decision
	for _, c := range checks {
		if c.hit && (c.rule == VLANMode || !slices.Contains(cfg.AutoApprove, c.rule)) {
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

// mgmtPath is true when a change moves the management VLAN, or changes how
// any port carries it (PVID or membership). With an unknown management VLAN
// (0) every PVID or membership change can cut the path, so each one counts.
func mgmtPath(mgmt int32, changes []*modelv1.Change) bool {
	for _, ch := range changes {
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
		default:
		}
	}
	return false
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
