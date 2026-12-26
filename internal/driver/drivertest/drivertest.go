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
//   - Describe lists one facet of the target or more, and the target implements each one.
//   - Each method of a listed facet accepts each unit. Core reads the facets of the target only, not those of a unit.
//     Only CurrentSystem can answer errors.ErrUnsupported.
//   - Each facet method returns an error for a unit that Describe does not list, also when the facet is not listed.
//     A context timeout or a lost connection to a driver server does not count as a refusal. Run cannot see other
//     timeouts, for example of a socket or a device library: these count as a refusal.
//   - Apply accepts a plan without changes that Plan returned.
//
// Run does not check that a refused Apply writes nothing, and it calls PlanSystem only with the current settings.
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
	if sw, ok := tg.(driver.SwitchFacet); ok {
		listed := slices.Contains(facets, modelv1.Facet_FACET_SWITCH)
		errs = append(errs, checkFacet(units, listed, func(from int32) []call { return switchCalls(ctx, sw, from) })...)
	} else if slices.Contains(facets, modelv1.Facet_FACET_SWITCH) {
		errs = append(errs, errors.New("Describe lists FACET_SWITCH, but the target is not a driver.SwitchFacet"))
	}
	if sys, ok := tg.(driver.SystemFacet); ok {
		listed := slices.Contains(facets, modelv1.Facet_FACET_SYSTEM)
		errs = append(errs, checkFacet(units, listed, func(from int32) []call { return systemCalls(ctx, sys, from) })...)
	} else if slices.Contains(facets, modelv1.Facet_FACET_SYSTEM) {
		errs = append(errs, errors.New("Describe lists FACET_SYSTEM, but the target is not a driver.SystemFacet"))
	}
	return errs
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

// unknownUnits returns numbers that are not in units: the ones next to a real unit and the limits of the type.
func unknownUnits(units []int32) []int32 {
	out := []int32{math.MinInt32, -1, 0, math.MaxInt32}
	for _, u := range units {
		out = append(out, u-1, u+1)
	}
	slices.Sort(out)
	return slices.DeleteFunc(slices.Compact(out), func(u int32) bool { return slices.Contains(units, u) })
}

// call is one facet method with fixed arguments. Only the unit changes.
type call struct {
	name        string
	run         func(unit int32) error
	unsupported bool // errors.ErrUnsupported is a valid answer for a real unit
	unknownOnly bool // do not run it for a real unit, it can write
}

// checkFacet runs the calls of one facet for the real and for the unknown units. calls(from) reads the arguments from
// the real unit from, or uses empty arguments when from is 0. The arguments for an unknown unit come from a real unit,
// so only the unit number is wrong.
func checkFacet(units []int32, listed bool, calls func(from int32) []call) []error {
	var errs []error
	from := int32(0) // stays 0 when Describe does not list the facet
	if listed {
		for _, from = range units {
			for _, c := range calls(from) {
				if c.unknownOnly {
					continue
				}
				if err := c.run(from); err != nil && (!c.unsupported || !errors.Is(err, errors.ErrUnsupported)) {
					errs = append(errs, fmt.Errorf("%s refuses unit %d, which Describe lists: %w", c.name, from, err))
				}
			}
		}
	}
	for _, c := range calls(from) {
		var accepted []int32
		for _, u := range unknownUnits(units) {
			err := c.run(u)
			switch {
			case err == nil:
				accepted = append(accepted, u)
			case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled), connect.CodeOf(err) == connect.CodeUnavailable:
				errs = append(errs, fmt.Errorf("%s does not refuse unit %d, it fails: %w", c.name, u, err))
			}
		}
		if len(accepted) > 0 {
			errs = append(errs, fmt.Errorf("%s accepts the units %v, but Describe lists only %v", c.name, accepted, units))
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
