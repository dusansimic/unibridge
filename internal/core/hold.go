// SPDX-License-Identifier: BSD-2-Clause

package core

import (
	"context"
	"errors"

	"github.com/dusansimic/unibridge/internal/store"
)

// waitingPlan returns the stored plan of this unit that waits for approval of this push: its cfgversion and its cfgSHA.
func (u *unitRT) waitingPlan(ctx context.Context, ver, sha string) (store.Plan, bool, error) {
	rows, err := u.e.st.ListPlans(ctx, store.PlanFilter{Status: store.PlanHeld, UnitID: u.id})
	if err != nil {
		return store.Plan{}, false, err
	}
	for _, p := range rows {
		if p.CfgVersion == ver && p.SystemCfgSHA256 == sha {
			return p, true, nil
		}
	}
	return store.Plan{}, false, nil
}

// supersedePlans marks these held plans as superseded. Unlike supersedeHeld it keeps the other held plans.
func (u *unitRT) supersedePlans(ctx context.Context, old []store.Plan, why string) error {
	var errs []error
	for _, p := range old {
		if err := u.e.st.SetPlanStatus(ctx, p.ID, store.PlanSuperseded, "", nil); err != nil {
			u.log.Warn("supersede held plan failed", "plan_id", p.ID, "error", err)
			errs = append(errs, err)
		}
	}
	if n := len(old) - len(errs); n > 0 {
		u.emit(EventPlanSuperseded, "held plan superseded: "+why, map[string]any{"count": n})
	}
	return errors.Join(errs...)
}
