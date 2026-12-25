// SPDX-License-Identifier: BSD-2-Clause

package admin

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	"github.com/dusansimic/unibridge/internal/store"
)

type planService struct{ s *Server }

func (p *planService) ListPlans(ctx context.Context, req *connect.Request[adminv1.ListPlansRequest]) (*connect.Response[adminv1.ListPlansResponse], error) {
	f := store.PlanFilter{UnitID: req.Msg.GetUnitId()}
	if req.Msg.GetStatus() != adminv1.PlanStatus_PLAN_STATUS_UNSPECIFIED {
		st, ok := planStatusFromProto(req.Msg.GetStatus())
		if !ok {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid status"))
		}
		f.Status = st
	}
	plans, err := p.s.store.ListPlans(ctx, f)
	if err != nil {
		return nil, storeErr(err)
	}
	out := make([]*adminv1.Plan, 0, len(plans))
	for _, x := range plans {
		out = append(out, planToProto(x))
	}
	return connect.NewResponse(&adminv1.ListPlansResponse{Plans: out}), nil
}

func (p *planService) GetPlan(ctx context.Context, req *connect.Request[adminv1.GetPlanRequest]) (*connect.Response[adminv1.GetPlanResponse], error) {
	x, err := p.s.store.GetPlan(ctx, req.Msg.GetId())
	if err != nil {
		return nil, storeErr(err)
	}
	return connect.NewResponse(&adminv1.GetPlanResponse{Plan: planToProto(x)}), nil
}

func (p *planService) ApprovePlan(ctx context.Context, req *connect.Request[adminv1.ApprovePlanRequest]) (*connect.Response[adminv1.ApprovePlanResponse], error) {
	me, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	id := req.Msg.GetId()
	cur, err := p.s.store.GetPlan(ctx, id)
	if err != nil {
		return nil, storeErr(err)
	}
	if cur.Status != store.PlanHeld {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("plan is not held"))
	}
	if err := p.s.runtime.ApprovePlan(ctx, id, me.User.Username); err != nil {
		p.s.log.Warn("approve plan failed", "plan_id", id, "unit", cur.UnitID, "user", me.User.Username, "error", err)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return nil, connect.NewError(connect.CodeNotFound, err)
		case errors.Is(err, store.ErrConflict):
			return nil, connect.NewError(connect.CodeFailedPrecondition, err)
		case errors.Is(err, context.Canceled):
			return nil, connect.NewError(connect.CodeCanceled, err)
		case errors.Is(err, context.DeadlineExceeded):
			return nil, connect.NewError(connect.CodeDeadlineExceeded, err)
		}
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	updated, err := p.s.store.GetPlan(ctx, id)
	if err != nil {
		return nil, storeErr(err)
	}
	return connect.NewResponse(&adminv1.ApprovePlanResponse{Plan: planToProto(updated)}), nil
}
