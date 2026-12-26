// SPDX-License-Identifier: BSD-2-Clause

package drivertest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

const (
	facetSwitch = modelv1.Facet_FACET_SWITCH
	facetSystem = modelv1.Facet_FACET_SYSTEM
)

// fake is a driver with two units. It obeys all rules, except for the methods in lax and broken.
type fake struct {
	units      []*modelv1.UnitInfo
	facets     []modelv1.Facet
	lax        string // name of the method that does not check the unit
	broken     string // name of the method that refuses each unit
	unknownErr error  // the answer for an unknown unit; nil: "no unit N"
	currentErr error  // the answer of CurrentSystem for a real unit
	changes    int    // number of changes in each plan
	wrote      int    // number of changes that Apply wrote
}

func newFake() *fake {
	both := []modelv1.Facet{facetSwitch, facetSystem}
	return &fake{facets: both, units: []*modelv1.UnitInfo{{Index: 1, Facets: both}, {Index: 3, Facets: both}}}
}

func (f *fake) unit(method string, unit int32) error {
	switch {
	case f.broken == method:
		return errors.New("broken")
	case f.lax == method, slices.ContainsFunc(f.units, func(u *modelv1.UnitInfo) bool { return u.GetIndex() == unit }):
		return nil
	case f.unknownErr != nil:
		return f.unknownErr
	}
	return fmt.Errorf("no unit %d", unit)
}

func (f *fake) apply(method string, unit int32, opaque []byte, changes []*modelv1.Change) (*modelv1.ApplyResult, error) {
	if err := f.unit(method, unit); err != nil {
		return nil, err
	}
	f.wrote += len(changes)
	if f.lax != method && !slices.Equal(opaque, []byte{byte(unit), byte(len(changes))}) {
		return nil, errors.New("the plan is for another unit or has other changes")
	}
	return &modelv1.ApplyResult{}, nil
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

func (f *fake) PlanPorts(_ context.Context, unit int32, _ *modelv1.SwitchConfig) (*modelv1.SwitchPlan, error) {
	return &modelv1.SwitchPlan{Opaque: []byte{byte(unit), byte(f.changes)}, Changes: make([]*modelv1.Change, f.changes)}, f.unit("PlanPorts", unit)
}

func (f *fake) ApplyPorts(_ context.Context, unit int32, plan *modelv1.SwitchPlan) (*modelv1.ApplyResult, error) {
	return f.apply("ApplyPorts", unit, plan.GetOpaque(), plan.GetChanges())
}

func (f *fake) CurrentSystem(_ context.Context, unit int32) (*modelv1.SystemConfig, error) {
	if err := f.unit("CurrentSystem", unit); err != nil {
		return nil, err
	}
	return &modelv1.SystemConfig{}, f.currentErr
}

func (f *fake) PlanSystem(_ context.Context, unit int32, _ *modelv1.SystemConfig) (*modelv1.SystemPlan, error) {
	return &modelv1.SystemPlan{Opaque: []byte{byte(unit), byte(f.changes)}, Changes: make([]*modelv1.Change, f.changes)}, f.unit("PlanSystem", unit)
}

func (f *fake) ApplySystem(_ context.Context, unit int32, plan *modelv1.SystemPlan) (*modelv1.ApplyResult, error) {
	return f.apply("ApplySystem", unit, plan.GetOpaque(), plan.GetChanges())
}

func TestCorrectDriver(t *testing.T) {
	for name, mod := range map[string]func(*fake){
		"both facets": func(*fake) {},
		// The remote driver has the methods of both facets and refuses the ones that the server does not have.
		"unlisted facet":      func(f *fake) { f.facets, f.broken = []modelv1.Facet{facetSwitch}, "CurrentSystem" },
		"no facets of units":  func(f *fake) { f.units = []*modelv1.UnitInfo{{Index: 1}} },
		"unreadable settings": func(f *fake) { f.currentErr = fmt.Errorf("read: %w", errors.ErrUnsupported) },
		// A switch in the wrong VLAN mode always needs a change. Run must not write it.
		"plan with changes": func(f *fake) { f.changes = 2 },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake()
			mod(f)
			Run(t, f)
			if f.wrote != 0 {
				t.Errorf("Apply wrote %d changes, want none", f.wrote)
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
		"no units":            {func(f *fake) { f.units = nil }, "Describe: no units"},
		"unit 0":              {func(f *fake) { f.units[0].Index = 0 }, "unit index 0"},
		"duplicate units":     {func(f *fake) { f.units[0].Index = 3 }, "unit index 3 is not unique"},
		"no facets":           {func(f *fake) { f.facets = nil }, "the target has no facets"},
		"failed settings":     {func(f *fake) { f.currentErr = errors.New("down") }, "CurrentSystem refuses unit 1"},
		"timeout":             {func(f *fake) { f.unknownErr = context.DeadlineExceeded }, "SwitchInfo does not refuse unit 2"},
		"crash of the server": {func(f *fake) { f.unknownErr = connect.NewError(connect.CodeUnavailable, io.ErrUnexpectedEOF) }, "SwitchInfo does not refuse unit 2"},
	}
	methods := []string{"SwitchInfo", "CollectPorts", "PlanPorts", "ApplyPorts", "CurrentSystem", "PlanSystem", "ApplySystem"}
	for _, m := range methods {
		accepts := m + " accepts the units [-2147483648 -1 0 2 4 2147483647], but Describe lists only [1 3]"
		tests[m+" accepts all"] = testCase{func(f *fake) { f.lax = m }, accepts}
		tests[m+" accepts all, plan with changes"] = testCase{func(f *fake) { f.lax, f.changes = m, 1 }, accepts}
		// Core reads the facets of the target. A unit without its own list must not turn the check off.
		tests[m+" refuses all"] = testCase{func(f *fake) { f.broken, f.units[0].Facets = m, nil }, m + " refuses unit 1"}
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
