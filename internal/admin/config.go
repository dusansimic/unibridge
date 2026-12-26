// SPDX-License-Identifier: BSD-2-Clause

package admin

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	"github.com/dusansimic/unibridge/internal/core"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	"github.com/dusansimic/unibridge/internal/store"
	"github.com/dusansimic/unibridge/internal/targets"
)

// ConfigManager changes the target config. targets.Manager implements it.
type ConfigManager interface {
	List(ctx context.Context) ([]*adminv1.Target, adminv1.FileTargets, error)
	Create(ctx context.Context, spec *adminv1.TargetSpec, confirmed bool, user string) (*adminv1.Target, error)
	Update(ctx context.Context, spec *adminv1.TargetSpec, etag string, confirmed bool, user string) (*adminv1.Target, error)
	Delete(ctx context.Context, name, etag string, confirmed bool, user string) error
}

type configService struct{ s *Server }

// admin checks the caller and that the server can change the config.
func (c *configService) admin(ctx context.Context) (identity, error) {
	id, err := requireAdmin(ctx)
	if err != nil {
		return identity{}, err
	}
	if c.s.config == nil {
		return identity{}, connect.NewError(connect.CodeUnimplemented, errors.New("config editing is not available"))
	}
	return id, nil
}

func (c *configService) fail(err error) error {
	var invalid *targets.InvalidError
	var confirm *targets.ConfirmError
	switch {
	case errors.As(err, &invalid):
		return connect.NewError(connect.CodeInvalidArgument, invalid)
	case errors.As(err, &confirm):
		out := connect.NewError(connect.CodeFailedPrecondition,
			errors.New("confirm the safety changes: send the request again with confirmed = true"))
		detail, derr := connect.NewErrorDetail(&adminv1.ConfirmationRequired{Changes: confirm.Changes})
		if derr != nil {
			c.s.log.Error("error detail", "error", derr)
			return connect.NewError(connect.CodeInternal, errors.New("internal error"))
		}
		out.AddDetail(detail)
		return out
	case errors.Is(err, store.ErrStale):
		return connect.NewError(connect.CodeAborted, errors.New("someone else changed this target, load it again"))
	case errors.Is(err, targets.ErrExists):
		return connect.NewError(connect.CodeAlreadyExists, errors.New("a target with this name exists already"))
	case errors.Is(err, store.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, errors.New("target not found"))
	case errors.Is(err, core.ErrDriverStuck):
		return connect.NewError(connect.CodeDeadlineExceeded, // not unavailable: that means that nobody answers
			errors.New("nothing was saved: the driver of this target does not stop. The target does not run now, and starts again with its old config when the driver ends. Then try again. If it does not start, restart unibridge"))
	case errors.Is(err, core.ErrUnsaved):
		return connect.NewError(connect.CodeDeadlineExceeded,
			errors.New("nothing was changed: the result of the last apply of this target is not saved yet. Try again later"))
	case errors.Is(err, context.Canceled):
		return connect.NewError(connect.CodeCanceled, errors.New("canceled"))
	}
	c.s.log.Error("config request failed", "error", err)
	return connect.NewError(connect.CodeInternal, errors.New("internal error"))
}

func (c *configService) ListTargets(ctx context.Context, _ *connect.Request[adminv1.ListTargetsRequest]) (*connect.Response[adminv1.ListTargetsResponse], error) {
	if _, err := c.admin(ctx); err != nil {
		return nil, err
	}
	list, file, err := c.s.config.List(ctx)
	if err != nil {
		return nil, c.fail(err)
	}
	return connect.NewResponse(&adminv1.ListTargetsResponse{Targets: list, FileTargets: file}), nil
}

func (c *configService) CreateTarget(ctx context.Context, req *connect.Request[adminv1.CreateTargetRequest]) (*connect.Response[adminv1.CreateTargetResponse], error) {
	me, err := c.admin(ctx)
	if err != nil {
		return nil, err
	}
	t, err := c.s.config.Create(ctx, req.Msg.GetSpec(), req.Msg.GetConfirmed(), me.User.Username)
	if err != nil {
		return nil, c.fail(err)
	}
	return connect.NewResponse(&adminv1.CreateTargetResponse{Target: t}), nil
}

func (c *configService) UpdateTarget(ctx context.Context, req *connect.Request[adminv1.UpdateTargetRequest]) (*connect.Response[adminv1.UpdateTargetResponse], error) {
	me, err := c.admin(ctx)
	if err != nil {
		return nil, err
	}
	t, err := c.s.config.Update(ctx, req.Msg.GetSpec(), req.Msg.GetEtag(), req.Msg.GetConfirmed(), me.User.Username)
	if err != nil {
		return nil, c.fail(err)
	}
	return connect.NewResponse(&adminv1.UpdateTargetResponse{Target: t}), nil
}

func (c *configService) DeleteTarget(ctx context.Context, req *connect.Request[adminv1.DeleteTargetRequest]) (*connect.Response[adminv1.DeleteTargetResponse], error) {
	me, err := c.admin(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.s.config.Delete(ctx, req.Msg.GetName(), req.Msg.GetEtag(), req.Msg.GetConfirmed(), me.User.Username); err != nil {
		return nil, c.fail(err)
	}
	return connect.NewResponse(&adminv1.DeleteTargetResponse{}), nil
}

func (c *configService) GetConfigOptions(ctx context.Context, _ *connect.Request[adminv1.GetConfigOptionsRequest]) (*connect.Response[adminv1.GetConfigOptionsResponse], error) {
	if _, err := c.admin(ctx); err != nil {
		return nil, err
	}
	return connect.NewResponse(targets.ConfigOptions()), nil
}
