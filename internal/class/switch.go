// SPDX-License-Identifier: BSD-2-Clause

package class

import (
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// FilterProtected removes changes to protected ports from desired and reports them as CommitErrors.
func FilterProtected(desired *modelv1.SwitchConfig, uc UnitContext) (*modelv1.SwitchConfig, []CommitError) {
	// TODO(stage2): implement.
	_ = uc
	return desired, nil
}
