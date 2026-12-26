// SPDX-License-Identifier: BSD-2-Clause

package driver

import (
	"slices"
	"testing"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

func TestUnitFacets(t *testing.T) {
	const sw, wl = modelv1.Facet_FACET_SWITCH, modelv1.Facet_FACET_WIRELESS
	info := &modelv1.TargetInfo{
		Facets: []modelv1.Facet{sw, wl},
		Units:  []*modelv1.UnitInfo{{Index: 1, Facets: []modelv1.Facet{sw}}, {Index: 2, Facets: []modelv1.Facet{wl}}, {Index: 3}},
	}
	for unit, want := range map[int32][]modelv1.Facet{1: {sw}, 2: {wl}, 3: {sw, wl}, 4: {sw, wl}} {
		if got := UnitFacets(info, unit); !slices.Equal(got, want) {
			t.Errorf("unit %d: %v, want %v", unit, got, want)
		}
	}
}
