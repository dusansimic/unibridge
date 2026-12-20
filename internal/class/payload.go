// SPDX-License-Identifier: BSD-2-Clause

package class

import (
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// FillSwitch adds switch fields to an inform payload map: port_table, ethernet_table, uplink, switch_caps,
// udapi_version+udapi_caps (always together), num_port etc. info/snap are in DEVICE indices; output in UniFi indices.
// Profile ports with no device port are reported down/disabled. snap may be nil (report all down).
func FillSwitch(m map[string]any, uc UnitContext, info *modelv1.SwitchInfo, snap *modelv1.SwitchSnapshot) {
	// TODO(stage2): implement.
	_, _, _, _ = m, uc, info, snap
}

// CommitErrorsValue returns the value for the top-level "commit_errors" inform key.
func CommitErrorsValue(errs []CommitError) any {
	// TODO(stage2): implement.
	_ = errs
	return nil
}
