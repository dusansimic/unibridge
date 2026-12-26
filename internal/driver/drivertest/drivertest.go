// SPDX-License-Identifier: BSD-2-Clause

// Package drivertest is the conformance test for drivers. Call Run from the test of each driver with an open target:
//
//	func TestConformance(t *testing.T) { drivertest.Run(t, openMyFake(t)) }
//
// It checks rules of docs/adding-a-driver.md that are the same for each driver.
package drivertest

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/driver"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// timeout is the limit for the full check of one target.
const timeout = time.Minute

// Run fails the test for each rule that tg breaks. Use a fake device that answers. A correct driver writes nothing: Run
// calls Apply for a real unit only when the plan has no changes, and else only for units that do not exist.
//
// Rules:
//   - Describe lists one unit or more. Each index is unique and 1 or higher, because the config cannot select unit 0.
//   - Describe lists one facet of the target or more. The target lists the facets of all its units and implements each
//     one.
//   - A unit has the facets of driver.UnitFacets: its own list, or the list of the target when it has none.
//   - Each method of a facet accepts each unit that has the facet. Only CurrentSystem can answer errors.ErrUnsupported.
//   - Each facet method returns an error for every other unit: one that Describe does not list, and a listed one
//     without the facet. A context timeout or a lost connection to a driver server does not count as a refusal. Run
//     cannot see other timeouts, for example of a socket or a device library: these count as a refusal.
//   - Apply accepts a plan without changes that Plan returned.
//   - CollectWireless returns no passphrase, and PlanWireless without a config (nil) plans no change.
//
// Run does not check that a refused Apply writes nothing, and it calls PlanSystem only with the current settings. It
// calls PlanWireless with the current config without the WLANs that have a key, because a snapshot has no passphrases.
func Run(t *testing.T, tg driver.Target) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	for _, err := range check(ctx, tg) {
		t.Error(err)
	}
}

// check returns one error for each broken rule.
func check(ctx context.Context, tg driver.Target) []error {
	info, err := tg.Describe(ctx)
	if err != nil {
		return []error{fmt.Errorf("Describe: %w", err)}
	}
	units, errs := unitIndices(info)
	if len(errs) > 0 {
		return errs // the unit numbers are not usable
	}
	facets := info.GetFacets()
	if len(facets) == 0 {
		errs = append(errs, errors.New("Describe: the target has no facets, core does not use it"))
	}
	for _, u := range info.GetUnits() {
		for _, f := range u.GetFacets() {
			if !slices.Contains(facets, f) {
				errs = append(errs, fmt.Errorf("Describe: unit %d lists %s, but the target does not", u.GetIndex(), f))
			}
		}
	}
	// facet checks one facet. calls is nil when the target does not implement it.
	facet := func(f modelv1.Facet, iface string, with []int32, calls func(from int32) []call) {
		switch {
		case calls != nil:
			errs = append(errs, checkFacet(units, with, calls)...)
		case len(with) > 0 || slices.Contains(facets, f):
			errs = append(errs, fmt.Errorf("Describe lists %s, but the target is not a %s", f, iface))
		}
	}
	var sw, sys, wifi func(from int32) []call
	if f, ok := tg.(driver.SwitchFacet); ok {
		sw = func(from int32) []call { return switchCalls(ctx, f, from) }
	}
	if f, ok := tg.(driver.SystemFacet); ok {
		sys = func(from int32) []call { return systemCalls(ctx, f, from) }
	}
	if f, ok := tg.(driver.WirelessFacet); ok {
		wifi = func(from int32) []call { return wirelessCalls(ctx, f, from) }
		errs = append(errs, checkWirelessRules(ctx, f, unitsWith(info, units, modelv1.Facet_FACET_WIRELESS))...)
	}
	facet(modelv1.Facet_FACET_SWITCH, "driver.SwitchFacet", unitsWith(info, units, modelv1.Facet_FACET_SWITCH), sw)
	facet(modelv1.Facet_FACET_SYSTEM, "driver.SystemFacet", unitsWith(info, units, modelv1.Facet_FACET_SYSTEM), sys)
	facet(modelv1.Facet_FACET_WIRELESS, "driver.WirelessFacet", unitsWith(info, units, modelv1.Facet_FACET_WIRELESS), wifi)
	return errs
}

// unitsWith returns the units that have the facet.
func unitsWith(info *modelv1.TargetInfo, units []int32, f modelv1.Facet) []int32 {
	return slices.DeleteFunc(slices.Clone(units), func(u int32) bool { return !slices.Contains(driver.UnitFacets(info, u), f) })
}

func unitIndices(info *modelv1.TargetInfo) (units []int32, errs []error) {
	for _, u := range info.GetUnits() {
		i := u.GetIndex()
		if i < 1 {
			errs = append(errs, fmt.Errorf("Describe: unit index %d: the first unit is 1, the config cannot select a lower one", i))
		}
		if slices.Contains(units, i) {
			errs = append(errs, fmt.Errorf("Describe: unit index %d is not unique", i))
		}
		units = append(units, i)
	}
	if len(units) == 0 {
		errs = append(errs, errors.New("Describe: no units"))
	}
	return units, errs
}

// refusedUnits returns the numbers that a facet must refuse: all but the units in with. It tries the units of the
// target, the numbers next to them and the limits of the type.
func refusedUnits(units, with []int32) []int32 {
	out := []int32{math.MinInt32, -1, 0, math.MaxInt32}
	for _, u := range units {
		out = append(out, u-1, u, u+1)
	}
	slices.Sort(out)
	return slices.DeleteFunc(slices.Compact(out), func(u int32) bool { return slices.Contains(with, u) })
}

// call is one facet method with fixed arguments. Only the unit changes.
type call struct {
	name        string
	run         func(unit int32) error
	unsupported bool // errors.ErrUnsupported is a valid answer for a real unit
	unknownOnly bool // do not run it for a real unit, it can write
}

// checkFacet runs the calls of one facet for the units in with, which have it, and for all other numbers. calls(from)
// reads the arguments from the unit from, or uses empty arguments when from is 0. The arguments for a refused unit come
// from a unit with the facet, so only the unit number is wrong.
func checkFacet(units, with []int32, calls func(from int32) []call) []error {
	var errs []error
	from := int32(0) // stays 0 when no unit has the facet
	for _, from = range with {
		for _, c := range calls(from) {
			if c.unknownOnly {
				continue
			}
			if err := c.run(from); err != nil && (!c.unsupported || !errors.Is(err, errors.ErrUnsupported)) {
				errs = append(errs, fmt.Errorf("%s refuses unit %d, which Describe lists: %w", c.name, from, err))
			}
		}
	}
	for _, c := range calls(from) {
		var accepted []int32
		for _, u := range refusedUnits(units, with) {
			err := c.run(u)
			switch {
			case err == nil:
				accepted = append(accepted, u)
			case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled), connect.CodeOf(err) == connect.CodeUnavailable:
				errs = append(errs, fmt.Errorf("%s does not refuse unit %d, it fails: %w", c.name, u, err))
			}
		}
		if len(accepted) > 0 {
			errs = append(errs, fmt.Errorf("%s accepts the units %v, but Describe lists its facet only for %v", c.name, accepted, with))
		}
	}
	return errs
}

func switchCalls(ctx context.Context, sw driver.SwitchFacet, from int32) []call {
	desired, plan := &modelv1.SwitchConfig{}, &modelv1.SwitchPlan{}
	if from != 0 { // an error here shows again when the calls run
		if snap, err := sw.CollectPorts(ctx, from); err == nil && snap.GetConfig() != nil {
			desired = snap.GetConfig()
		}
		if p, err := sw.PlanPorts(ctx, from, desired); err == nil && p != nil {
			plan = p
		}
	}
	return []call{
		{name: "SwitchInfo", run: func(u int32) error { _, err := sw.SwitchInfo(ctx, u); return err }},
		{name: "CollectPorts", run: func(u int32) error { _, err := sw.CollectPorts(ctx, u); return err }},
		{name: "PlanPorts", run: func(u int32) error { _, err := sw.PlanPorts(ctx, u, desired); return err }},
		{name: "ApplyPorts", run: func(u int32) error { _, err := sw.ApplyPorts(ctx, u, plan); return err }, unknownOnly: len(plan.GetChanges()) > 0},
	}
}

func systemCalls(ctx context.Context, sys driver.SystemFacet, from int32) []call {
	desired, plan := &modelv1.SystemConfig{}, &modelv1.SystemPlan{}
	if from != 0 {
		if cur, err := sys.CurrentSystem(ctx, from); err == nil && cur != nil {
			desired = cur
		}
		if p, err := sys.PlanSystem(ctx, from, desired); err == nil && p != nil {
			plan = p
		}
	}
	return []call{
		{name: "CurrentSystem", run: func(u int32) error { _, err := sys.CurrentSystem(ctx, u); return err }, unsupported: true},
		{name: "PlanSystem", run: func(u int32) error { _, err := sys.PlanSystem(ctx, u, desired); return err }},
		{name: "ApplySystem", run: func(u int32) error { _, err := sys.ApplySystem(ctx, u, plan); return err }, unknownOnly: len(plan.GetChanges()) > 0},
	}
}

func wirelessCalls(ctx context.Context, wifi driver.WirelessFacet, from int32) []call {
	desired, plan := &modelv1.WirelessConfig{}, &modelv1.WirelessPlan{}
	if from != 0 {
		if snap, err := wifi.CollectWireless(ctx, from); err == nil && snap.GetConfig() != nil {
			desired = openOnly(snap.GetConfig())
		}
		if p, err := wifi.PlanWireless(ctx, from, desired); err == nil && p != nil {
			plan = p
		}
	}
	return []call{
		{name: "WirelessInfo", run: func(u int32) error { _, err := wifi.WirelessInfo(ctx, u); return err }},
		{name: "CollectWireless", run: func(u int32) error { _, err := wifi.CollectWireless(ctx, u); return err }},
		{name: "PlanWireless", run: func(u int32) error { _, err := wifi.PlanWireless(ctx, u, desired); return err }},
		{name: "ApplyWireless", run: func(u int32) error { _, err := wifi.ApplyWireless(ctx, u, plan); return err }, unknownOnly: len(plan.GetChanges()) > 0},
	}
}

// openOnly returns cfg without the WLANs that have a key: the snapshot does not have it.
func openOnly(cfg *modelv1.WirelessConfig) *modelv1.WirelessConfig {
	out := proto.CloneOf(cfg)
	out.Wlans = slices.DeleteFunc(out.Wlans, func(w *modelv1.WlanConfig) bool {
		return w.GetSecurity() != modelv1.WlanSecurity_WLAN_SECURITY_OPEN
	})
	return out
}

// checkWirelessRules checks each unit with the facet for a passphrase in the snapshot, and for changes in a plan without
// a config. checkFacet reports a failed call.
func checkWirelessRules(ctx context.Context, wifi driver.WirelessFacet, units []int32) []error {
	var errs []error
	for _, u := range units {
		if p, err := wifi.PlanWireless(ctx, u, nil); err == nil && len(p.GetChanges()) > 0 {
			errs = append(errs, fmt.Errorf("PlanWireless without a config plans %d changes for unit %d, want none", len(p.GetChanges()), u))
		}
		snap, err := wifi.CollectWireless(ctx, u)
		if err != nil {
			continue
		}
		if slices.ContainsFunc(snap.GetConfig().GetWlans(), func(w *modelv1.WlanConfig) bool { return w.GetPassphrase() != "" }) {
			errs = append(errs, fmt.Errorf("CollectWireless returns a passphrase for unit %d", u))
		}
	}
	return errs
}
