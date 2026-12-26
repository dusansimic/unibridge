// SPDX-License-Identifier: BSD-2-Clause

package drivertest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

const (
	facetSwitch = modelv1.Facet_FACET_SWITCH
	facetSystem = modelv1.Facet_FACET_SYSTEM
)

// fake is a driver with two units. It obeys all rules, except for the methods in lax: these accept each unit.
type fake struct {
	units  []*modelv1.UnitInfo
	facets []modelv1.Facet
	lax    string // name of the method that does not check the unit
	broken string // name of the method that refuses each unit
	sysErr error  // what the system methods answer for a real unit
	wrote  int    // changes in the plans of Apply
}

func newFake() *fake {
	both := []modelv1.Facet{facetSwitch, facetSystem}
	return &fake{facets: both, units: []*modelv1.UnitInfo{{Index: 1, Facets: both}, {Index: 3, Facets: both}}}
}

func (f *fake) unit(method string, unit int32) error {
	if f.broken == method {
		return errors.New("broken")
	}
	if f.lax == method || slices.ContainsFunc(f.units, func(u *modelv1.UnitInfo) bool { return u.GetIndex() == unit }) {
		return nil
	}
	return fmt.Errorf("no unit %d", unit)
}

func (f *fake) system(method string, unit int32) error {
	if err := f.unit(method, unit); err != nil {
		return err
	}
	return f.sysErr
}

func (f *fake) Describe(context.Context) (*modelv1.TargetInfo, error) {
	return &modelv1.TargetInfo{Facets: f.facets, Units: f.units}, nil
}
func (f *fake) Health(context.Context) error { return nil }
func (f *fake) Close() error                 { return nil }

func (f *fake) SwitchInfo(_ context.Context, unit int32) (*modelv1.SwitchInfo, error) {
	return &modelv1.SwitchInfo{}, f.unit("SwitchInfo", unit)
}

func (f *fake) CollectPorts(_ context.Context, unit int32) (*modelv1.SwitchSnapshot, error) {
	return &modelv1.SwitchSnapshot{}, f.unit("CollectPorts", unit)
}

// PlanPorts always finds a change, as a switch in the wrong VLAN mode does.
func (f *fake) PlanPorts(_ context.Context, unit int32, _ *modelv1.SwitchConfig) (*modelv1.SwitchPlan, error) {
	return &modelv1.SwitchPlan{Opaque: []byte{byte(unit)}, Changes: []*modelv1.Change{{}}}, f.unit("PlanPorts", unit)
}

// ApplyPorts needs a plan of the same unit.
func (f *fake) ApplyPorts(_ context.Context, unit int32, plan *modelv1.SwitchPlan) (*modelv1.ApplyResult, error) {
	f.wrote += len(plan.GetChanges())
	if err := f.unit("ApplyPorts", unit); err != nil {
		return nil, err
	}
	if f.lax == "" && !slices.Equal(plan.GetOpaque(), []byte{byte(unit)}) {
		return nil, errors.New("the plan is for another unit")
	}
	return &modelv1.ApplyResult{}, nil
}

func (f *fake) CurrentSystem(_ context.Context, unit int32) (*modelv1.SystemConfig, error) {
	return &modelv1.SystemConfig{}, f.system("CurrentSystem", unit)
}

func (f *fake) PlanSystem(_ context.Context, unit int32, _ *modelv1.SystemConfig) (*modelv1.SystemPlan, error) {
	return &modelv1.SystemPlan{Changes: []*modelv1.Change{{}}}, f.system("PlanSystem", unit)
}

func (f *fake) ApplySystem(_ context.Context, unit int32, plan *modelv1.SystemPlan) (*modelv1.ApplyResult, error) {
	f.wrote += len(plan.GetChanges())
	return &modelv1.ApplyResult{}, f.system("ApplySystem", unit)
}

func TestCorrectDriver(t *testing.T) {
	switchOnly := []modelv1.Facet{facetSwitch}
	for name, mod := range map[string]func(*fake){
		"both facets": func(*fake) {},
		// The remote driver has the methods of both facets and refuses the ones that the server does not have.
		"unlisted facet":      func(f *fake) { f.facets, f.broken = switchOnly, "CurrentSystem" },
		"facet of one unit":   func(f *fake) { f.units[1].Facets = switchOnly },
		"unreadable settings": func(f *fake) { f.sysErr = fmt.Errorf("read: %w", errors.ErrUnsupported) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake()
			mod(f)
			Run(t, f)
			if f.wrote != 0 {
				t.Errorf("Apply got %d changes, want none", f.wrote)
			}
		})
	}
}

func TestBrokenDriver(t *testing.T) {
	type testCase struct {
		mod  func(*fake)
		want string
	}
	tests := map[string]testCase{
		"no units":        {func(f *fake) { f.units = nil }, "Describe: no units"},
		"unit 0":          {func(f *fake) { f.units[0].Index = 0 }, "unit index 0"},
		"duplicate units": {func(f *fake) { f.units[0].Index = 3 }, "unit index 3 is not unique"},
		"failed settings": {func(f *fake) { f.sysErr = errors.New("down") }, "CurrentSystem refuses unit 1"},
	}
	methods := []string{"SwitchInfo", "CollectPorts", "PlanPorts", "ApplyPorts", "CurrentSystem", "PlanSystem", "ApplySystem"}
	for _, m := range methods {
		tests[m+" accepts all"] = testCase{func(f *fake) { f.lax = m }, m + " accepts the units [-2147483648 -1 0 2 4 2147483647], but Describe lists only [1 3]"}
		tests[m+" refuses all"] = testCase{func(f *fake) { f.broken = m }, m + " refuses unit 1"}
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			f := newFake()
			tc.mod(f)
			got := errors.Join(check(t.Context(), f)...)
			if got == nil || !strings.Contains(got.Error(), tc.want) {
				t.Errorf("want an error with %q, got %v", tc.want, got)
			}
		})
	}
}

func TestMissingFacet(t *testing.T) {
	type target interface { // hides the facets
		Describe(context.Context) (*modelv1.TargetInfo, error)
		Health(context.Context) error
		Close() error
	}
	got := errors.Join(check(t.Context(), struct{ target }{newFake()})...)
	for _, want := range []string{"FACET_SWITCH", "FACET_SYSTEM"} {
		if got == nil || !strings.Contains(got.Error(), want) {
			t.Errorf("want an error with %q, got %v", want, got)
		}
	}
}
