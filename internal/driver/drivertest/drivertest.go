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

	"github.com/dusansimic/unibridge/internal/driver"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// timeout is the limit for the full check of one target.
const timeout = time.Minute

// Run fails the test for each rule that tg breaks. Use a fake device that answers: Run calls Apply, always with a plan
// that has no changes, so a correct driver writes nothing.
//
// Rules:
//   - Describe lists one unit or more. Each index is unique and 1 or higher, because the config cannot select unit 0.
//   - The target implements each facet that Describe lists.
//   - Each facet method accepts each unit that has the facet. A system method can also answer errors.ErrUnsupported.
//   - Each facet method returns an error for a unit that Describe does not list.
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
	sw, isSwitch := tg.(driver.SwitchFacet)
	if isSwitch {
		errs = append(errs, checkFacet(info, units, modelv1.Facet_FACET_SWITCH, func(from int32) []call { return switchCalls(ctx, sw, from) })...)
	} else if slices.Contains(info.GetFacets(), modelv1.Facet_FACET_SWITCH) {
		errs = append(errs, errors.New("Describe lists FACET_SWITCH, but the target is not a driver.SwitchFacet"))
	}
	sys, isSystem := tg.(driver.SystemFacet)
	if isSystem {
		errs = append(errs, checkFacet(info, units, modelv1.Facet_FACET_SYSTEM, func(from int32) []call { return systemCalls(ctx, sys, from) })...)
	} else if slices.Contains(info.GetFacets(), modelv1.Facet_FACET_SYSTEM) {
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
	name string
	run  func(unit int32) error
}

// checkFacet runs the calls of one facet for the real and for the unknown units. calls(from) reads the arguments from
// the real unit from, or uses empty arguments when from is 0. The arguments for an unknown unit come from a real unit
// that accepts them, so only the unit number is wrong.
func checkFacet(info *modelv1.TargetInfo, units []int32, f modelv1.Facet, calls func(from int32) []call) []error {
	var errs []error
	from := int32(0) // stays 0 when Describe does not list the facet; the methods must refuse unknown units also then
	for _, u := range info.GetUnits() {
		if !slices.Contains(info.GetFacets(), f) || !slices.Contains(u.GetFacets(), f) {
			continue
		}
		from = u.GetIndex()
		for _, c := range calls(from) {
			if err := c.run(from); err != nil && (f != modelv1.Facet_FACET_SYSTEM || !errors.Is(err, errors.ErrUnsupported)) {
				errs = append(errs, fmt.Errorf("%s refuses unit %d, which Describe lists: %w", c.name, from, err))
			}
		}
	}
	for _, c := range calls(from) {
		accepted := slices.DeleteFunc(unknownUnits(units), func(u int32) bool { return c.run(u) != nil })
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
		if p, err := sw.PlanPorts(ctx, from, desired); err == nil {
			plan.Opaque = p.GetOpaque()
		}
	}
	return []call{
		{"SwitchInfo", func(u int32) error { _, err := sw.SwitchInfo(ctx, u); return err }},
		{"CollectPorts", func(u int32) error { _, err := sw.CollectPorts(ctx, u); return err }},
		{"PlanPorts", func(u int32) error { _, err := sw.PlanPorts(ctx, u, desired); return err }},
		{"ApplyPorts", func(u int32) error { _, err := sw.ApplyPorts(ctx, u, plan); return err }},
	}
}

func systemCalls(ctx context.Context, sys driver.SystemFacet, from int32) []call {
	desired, plan := &modelv1.SystemConfig{}, &modelv1.SystemPlan{}
	if from != 0 {
		if cur, err := sys.CurrentSystem(ctx, from); err == nil && cur != nil {
			desired = cur
		}
		if p, err := sys.PlanSystem(ctx, from, desired); err == nil {
			plan.Opaque = p.GetOpaque()
		}
	}
	return []call{
		{"CurrentSystem", func(u int32) error { _, err := sys.CurrentSystem(ctx, u); return err }},
		{"PlanSystem", func(u int32) error { _, err := sys.PlanSystem(ctx, u, desired); return err }},
		{"ApplySystem", func(u int32) error { _, err := sys.ApplySystem(ctx, u, plan); return err }},
	}
}
