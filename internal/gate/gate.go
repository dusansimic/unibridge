// SPDX-License-Identifier: BSD-2-Clause

// Package gate decides whether a computed plan applies at once or is held for approval.
package gate

import (
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// Rule names a safety gate rule.
type Rule string

// Gate rules.
const (
	FirstPush   Rule = "first-push"
	WideChange  Rule = "wide-change"
	MgmtPath    Rule = "mgmt-path"
	VLANRemoval Rule = "vlan-removal"
)

// Config configures the gate of one unit. Defaults: Enabled=true, MaxPorts=2.
type Config struct {
	Enabled     bool
	MaxPorts    int
	AutoApprove []Rule
}

// Input is what the gate evaluates.
type Input struct {
	Switch    *modelv1.SwitchPlan
	System    *modelv1.SystemPlan
	FirstPush bool
	MgmtVLAN  int32
}

// Decision is the gate result.
type Decision struct {
	Hold    bool
	Reasons []Rule
}

// Evaluate applies the gate rules.
func Evaluate(cfg Config, in Input) Decision {
	// TODO(stage2): implement the rules from the spec.
	_, _ = cfg, in
	return Decision{}
}
