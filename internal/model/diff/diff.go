// SPDX-License-Identifier: BSD-2-Clause

// Package diff computes change lists between current and desired configs.
package diff

import (
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// Switch computes changes that turn current into desired (both in DEVICE port indices).
// Order: VLAN creates, port changes by port index, mirror, LAG, VLAN deletes.
// VLAN_DELETE gets the tag "vlan-in-use" when a port in current uses that VLAN.
func Switch(current, desired *modelv1.SwitchConfig) []*modelv1.Change {
	// TODO(stage2): implement.
	_, _ = current, desired
	return nil
}

// System computes changes that turn current into desired.
func System(current, desired *modelv1.SystemConfig) []*modelv1.Change {
	// TODO(stage2): implement.
	_, _ = current, desired
	return nil
}
