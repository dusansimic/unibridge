// SPDX-License-Identifier: BSD-2-Clause

// Package driver defines the driver registry and the Target/facet interfaces.
//
// Plan methods must not write to the device. Apply methods must be idempotent and
// must refuse (with a per-change error) any change that touches TargetConfig.ProtectedPorts.
package driver

import (
	"context"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// TargetConfig is the resolved configuration of one target.
type TargetConfig struct {
	Name, Driver, Address string
	Username, Password    string            // already resolved from env
	Options               map[string]string // driver-specific
	ProtectedPorts        []int32           // device port indices; drivers MUST refuse writes to these too
}

// Factory creates a Target.
type Factory func(ctx context.Context, cfg TargetConfig) (Target, error)

// Target is a managed device or a driver endpoint.
type Target interface {
	Describe(ctx context.Context) (*modelv1.TargetInfo, error)
	Health(ctx context.Context) error
	Close() error
}

// SwitchFacet is implemented by targets that can report and configure switch ports.
// Find it with a type assertion on Target.
//
// unit is the index of a unit from Describe. The first unit is 1, as in the config. Each method of SwitchFacet,
// SystemFacet and WirelessFacet must return an error for a unit that does not have the facet (see UnitFacets),
// also for a unit that Describe does not list. Package drivertest checks this.
type SwitchFacet interface {
	SwitchInfo(ctx context.Context, unit int32) (*modelv1.SwitchInfo, error)
	CollectPorts(ctx context.Context, unit int32) (*modelv1.SwitchSnapshot, error)
	// PlanPorts returns a RefusedError for a config that the device can never take. Core tries again after any other error.
	PlanPorts(ctx context.Context, unit int32, desired *modelv1.SwitchConfig) (*modelv1.SwitchPlan, error)
	ApplyPorts(ctx context.Context, unit int32, plan *modelv1.SwitchPlan) (*modelv1.ApplyResult, error)
}

// SystemFacet is implemented by targets that support system settings.
type SystemFacet interface {
	// CurrentSystem reads the system settings from the device. The safety gate needs MgmtVlan:
	// set it to the VLAN that carries the management traffic, or to 0 when it is not known.
	// The error matches errors.ErrUnsupported when the driver cannot read the settings.
	// In both cases the gate holds every PVID, membership and LAG change, each port that closes, and each delete of a VLAN in use.
	CurrentSystem(ctx context.Context, unit int32) (*modelv1.SystemConfig, error)
	// PlanSystem returns a RefusedError for a setting that the device can never take. Core then plans the push without
	// that setting. Core tries again after any other error.
	PlanSystem(ctx context.Context, unit int32, desired *modelv1.SystemConfig) (*modelv1.SystemPlan, error)
	ApplySystem(ctx context.Context, unit int32, plan *modelv1.SystemPlan) (*modelv1.ApplyResult, error)
}

// WirelessFacet is implemented by targets that can report and configure access point radios and WLANs.
//
//   - An unknown security is an error. A WLAN must never be open, also not for a moment, when the config asks for a
//     key: write all settings of one WLAN together or not at all.
//   - Snapshots, changes, results and errors never have a passphrase.
//   - A nil desired config means no changes. An empty one removes all WLANs that unibridge made.
type WirelessFacet interface {
	WirelessInfo(ctx context.Context, unit int32) (*modelv1.WirelessInfo, error)
	CollectWireless(ctx context.Context, unit int32) (*modelv1.WirelessSnapshot, error)
	// PlanWireless returns a RefusedError for a config that the device can never take. Core tries again after any other error.
	PlanWireless(ctx context.Context, unit int32, desired *modelv1.WirelessConfig) (*modelv1.WirelessPlan, error)
	ApplyWireless(ctx context.Context, unit int32, plan *modelv1.WirelessPlan) (*modelv1.ApplyResult, error)
}

// UnitFacets returns the facets of the unit. When the unit lists none, or info does not have the unit, it returns the
// facets of the target.
func UnitFacets(info *modelv1.TargetInfo, unit int32) []modelv1.Facet {
	for _, u := range info.GetUnits() {
		if u.GetIndex() == unit && len(u.GetFacets()) > 0 {
			return u.GetFacets()
		}
	}
	return info.GetFacets()
}
