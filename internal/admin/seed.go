// SPDX-License-Identifier: BSD-2-Clause

package admin

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	"github.com/dusansimic/unibridge/internal/controller"
	"github.com/dusansimic/unibridge/internal/core"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	"github.com/dusansimic/unibridge/internal/seed"
	"github.com/dusansimic/unibridge/internal/store"
	"github.com/dusansimic/unibridge/internal/unifiapi"
)

// SeedManager copies the port config of devices into the controller. seed.Manager implements it.
type SeedManager interface {
	Plan(ctx context.Context, unitID string, createVLANs []int32) (*adminv1.SeedPlan, error)
	Apply(ctx context.Context, unitID string, createVLANs []int32, digest, user string) (*adminv1.Seed, error)
	List(ctx context.Context, unitID string) ([]*adminv1.Seed, error)
}

type seedService struct{ s *Server }

// admin checks the caller and that the server has seeds.
func (x *seedService) admin(ctx context.Context) (identity, error) {
	id, err := requireAdmin(ctx)
	if err != nil {
		return identity{}, err
	}
	if x.s.seeds == nil {
		return identity{}, connect.NewError(connect.CodeUnimplemented, errors.New("the seed is not available"))
	}
	return id, nil
}

// fail never gives CodeUnavailable or CodeUnauthenticated, as the one of the controller service.
func (x *seedService) fail(err error) error {
	var unavailable *core.NotSeedableError
	var console *unifiapi.Error
	switch {
	case errors.Is(err, seed.ErrStale):
		return connect.NewError(connect.CodeAborted, err)
	case errors.As(err, &unavailable):
		return connect.NewError(connect.CodeFailedPrecondition, unavailable)
	case errors.As(err, &console):
		return connect.NewError(connect.CodeFailedPrecondition, console)
	case errors.Is(err, seed.ErrNothing), errors.Is(err, controller.ErrNoConnection):
		return connect.NewError(connect.CodeFailedPrecondition, err)
	case errors.Is(err, store.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, errors.New("unit not found"))
	case errors.Is(err, context.Canceled):
		return connect.NewError(connect.CodeCanceled, errors.New("canceled"))
	case errors.Is(err, context.DeadlineExceeded):
		return connect.NewError(connect.CodeDeadlineExceeded, errors.New("timeout"))
	}
	x.s.log.Error("seed request failed", "error", err)
	return connect.NewError(connect.CodeInternal, errors.New("internal error"))
}

func (x *seedService) PlanSeed(ctx context.Context, req *connect.Request[adminv1.PlanSeedRequest]) (*connect.Response[adminv1.PlanSeedResponse], error) {
	if _, err := x.admin(ctx); err != nil {
		return nil, err
	}
	plan, err := x.s.seeds.Plan(ctx, req.Msg.GetUnitId(), req.Msg.GetCreateVlans())
	if err != nil {
		return nil, x.fail(err)
	}
	return connect.NewResponse(&adminv1.PlanSeedResponse{Plan: plan}), nil
}

func (x *seedService) ApplySeed(ctx context.Context, req *connect.Request[adminv1.ApplySeedRequest]) (*connect.Response[adminv1.ApplySeedResponse], error) {
	me, err := x.admin(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	out, err := x.s.seeds.Apply(ctx, m.GetUnitId(), m.GetCreateVlans(), m.GetDigest(), me.User.Username)
	if err != nil {
		return nil, x.fail(err)
	}
	return connect.NewResponse(&adminv1.ApplySeedResponse{Seed: out}), nil
}

func (x *seedService) ListSeeds(ctx context.Context, req *connect.Request[adminv1.ListSeedsRequest]) (*connect.Response[adminv1.ListSeedsResponse], error) {
	if _, err := x.admin(ctx); err != nil {
		return nil, err
	}
	seeds, err := x.s.seeds.List(ctx, req.Msg.GetUnitId())
	if err != nil {
		return nil, x.fail(err)
	}
	return connect.NewResponse(&adminv1.ListSeedsResponse{Seeds: seeds}), nil
}
