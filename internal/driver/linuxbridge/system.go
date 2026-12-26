// SPDX-License-Identifier: BSD-2-Clause

package linuxbridge

import (
	"context"
	"fmt"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
)

// mgmtVLAN reads the VLAN of the management interface.
func (t *Target) mgmtVLAN(st *bridgeState) (int32, error) {
	if t.mgmtIf == t.bridge {
		return pvidOf(st.vlans), nil
	}
	if id, ok := st.uppers[t.mgmtIf]; ok {
		return id, nil
	}
	return 0, fmt.Errorf("mgmt_interface %s is neither the bridge %s nor a VLAN interface on it", t.mgmtIf, t.bridge)
}

// CurrentSystem reports the management VLAN only: 0 (unknown) without mgmt_interface.
func (t *Target) CurrentSystem(ctx context.Context, unit int32) (*modelv1.SystemConfig, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	if t.mgmtIf == "" {
		return &modelv1.SystemConfig{}, nil
	}
	st, err := t.readState(ctx)
	if err != nil {
		return nil, fmt.Errorf("linux-bridge current system: %w", err)
	}
	id, err := t.mgmtVLAN(st)
	if err != nil {
		return nil, fmt.Errorf("linux-bridge current system: %w", err)
	}
	return &modelv1.SystemConfig{MgmtVlan: id}, nil
}

// PlanSystem lists a change of the management VLAN, so that the refusal is visible. The driver
// does not manage NTP, timezone and syslog.
func (t *Target) PlanSystem(ctx context.Context, unit int32, desired *modelv1.SystemConfig) (*modelv1.SystemPlan, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	if desired.GetMgmtVlan() == 0 {
		return &modelv1.SystemPlan{}, nil
	}
	cur, err := t.CurrentSystem(ctx, unit)
	if err != nil {
		return nil, err
	}
	return &modelv1.SystemPlan{Changes: diff.System(cur, &modelv1.SystemConfig{MgmtVlan: desired.GetMgmtVlan()})}, nil
}

// ApplySystem refuses every change: the driver never writes system settings.
func (t *Target) ApplySystem(_ context.Context, unit int32, plan *modelv1.SystemPlan) (*modelv1.ApplyResult, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	res := &modelv1.ApplyResult{}
	for i := range plan.GetChanges() {
		res.Results = append(res.Results, &modelv1.ChangeResult{
			ChangeIndex: int32(i), Error: "this driver cannot change the management VLAN or other system settings",
		})
	}
	return res, nil
}
