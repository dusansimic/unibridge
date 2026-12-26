// SPDX-License-Identifier: BSD-2-Clause

// Package serve exposes any driver.Target over the ConnectRPC driver services
// (unibridge.driver.v1). The remote driver is the matching client.
//
// A facet that the target does not implement answers with connect.CodeUnimplemented.
package serve

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"

	"connectrpc.com/connect"

	"github.com/dusansimic/unibridge/internal/driver"
	driverv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/driver/v1"
	"github.com/dusansimic/unibridge/internal/gen/unibridge/driver/v1/driverv1connect"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// NewHandler mounts TargetService, SwitchService, SystemService and WirelessService for t.
// When token is not empty, every call needs the header "Authorization: Bearer <token>".
// An empty token turns authentication off; use that only on a unix socket.
func NewHandler(t driver.Target, token string) http.Handler {
	mux := http.NewServeMux()
	opts := []connect.HandlerOption{}
	if token != "" {
		opts = append(opts, connect.WithInterceptors(newAuth(token)))
	}
	s := &server{t: t}
	mux.Handle(driverv1connect.NewTargetServiceHandler(s, opts...))
	mux.Handle(driverv1connect.NewSwitchServiceHandler(s, opts...))
	mux.Handle(driverv1connect.NewSystemServiceHandler(s, opts...))
	mux.Handle(driverv1connect.NewWirelessServiceHandler(s, opts...))
	return mux
}

type server struct{ t driver.Target }

var (
	_ driverv1connect.TargetServiceHandler   = (*server)(nil)
	_ driverv1connect.SwitchServiceHandler   = (*server)(nil)
	_ driverv1connect.SystemServiceHandler   = (*server)(nil)
	_ driverv1connect.WirelessServiceHandler = (*server)(nil)
)

func (s *server) Describe(ctx context.Context, _ *connect.Request[driverv1.DescribeRequest]) (*connect.Response[driverv1.DescribeResponse], error) {
	info, err := s.t.Describe(ctx)
	if err != nil {
		return nil, toConnectErr(ctx, err)
	}
	return connect.NewResponse(&driverv1.DescribeResponse{Info: info}), nil
}

func (s *server) Health(ctx context.Context, _ *connect.Request[driverv1.HealthRequest]) (*connect.Response[driverv1.HealthResponse], error) {
	if err := s.t.Health(ctx); err != nil {
		return nil, toConnectErr(ctx, err)
	}
	return connect.NewResponse(&driverv1.HealthResponse{}), nil
}

func (s *server) sw(procedure string) (driver.SwitchFacet, error) {
	f, ok := s.t.(driver.SwitchFacet)
	if !ok {
		return nil, connect.NewError(connect.CodeUnimplemented, errors.New(procedure+": the target has no switch facet"))
	}
	return f, nil
}

func (s *server) sys(procedure string) (driver.SystemFacet, error) {
	f, ok := s.t.(driver.SystemFacet)
	if !ok {
		return nil, connect.NewError(connect.CodeUnimplemented, errors.New(procedure+": the target has no system facet"))
	}
	return f, nil
}

func (s *server) wifi(procedure string) (driver.WirelessFacet, error) {
	f, ok := s.t.(driver.WirelessFacet)
	if !ok {
		return nil, connect.NewError(connect.CodeUnimplemented, errors.New(procedure+": the target has no wireless facet"))
	}
	return f, nil
}

func (s *server) GetSwitchInfo(ctx context.Context, req *connect.Request[driverv1.GetSwitchInfoRequest]) (*connect.Response[driverv1.GetSwitchInfoResponse], error) {
	f, err := s.sw("GetSwitchInfo")
	if err != nil {
		return nil, err
	}
	info, err := f.SwitchInfo(ctx, req.Msg.GetUnit())
	if err != nil {
		return nil, toConnectErr(ctx, err)
	}
	return connect.NewResponse(&driverv1.GetSwitchInfoResponse{Info: info}), nil
}

func (s *server) CollectPorts(ctx context.Context, req *connect.Request[driverv1.CollectPortsRequest]) (*connect.Response[driverv1.CollectPortsResponse], error) {
	f, err := s.sw("CollectPorts")
	if err != nil {
		return nil, err
	}
	snap, err := f.CollectPorts(ctx, req.Msg.GetUnit())
	if err != nil {
		return nil, toConnectErr(ctx, err)
	}
	return connect.NewResponse(&driverv1.CollectPortsResponse{Snapshot: snap}), nil
}

func (s *server) PlanPorts(ctx context.Context, req *connect.Request[driverv1.PlanPortsRequest]) (*connect.Response[driverv1.PlanPortsResponse], error) {
	f, err := s.sw("PlanPorts")
	if err != nil {
		return nil, err
	}
	desired := req.Msg.GetDesired()
	if desired == nil {
		desired = &modelv1.SwitchConfig{}
	}
	plan, err := f.PlanPorts(ctx, req.Msg.GetUnit(), desired)
	if err != nil {
		return nil, planErr(ctx, err)
	}
	return connect.NewResponse(&driverv1.PlanPortsResponse{Plan: plan}), nil
}

func (s *server) ApplyPorts(ctx context.Context, req *connect.Request[driverv1.ApplyPortsRequest]) (*connect.Response[driverv1.ApplyPortsResponse], error) {
	f, err := s.sw("ApplyPorts")
	if err != nil {
		return nil, err
	}
	plan := req.Msg.GetPlan()
	if plan == nil {
		plan = &modelv1.SwitchPlan{}
	}
	res, err := f.ApplyPorts(ctx, req.Msg.GetUnit(), plan)
	if err != nil {
		return nil, toConnectErr(ctx, err)
	}
	return connect.NewResponse(&driverv1.ApplyPortsResponse{Result: res}), nil
}

func (s *server) CurrentSystem(ctx context.Context, req *connect.Request[driverv1.CurrentSystemRequest]) (*connect.Response[driverv1.CurrentSystemResponse], error) {
	f, err := s.sys("CurrentSystem")
	if err != nil {
		return nil, err
	}
	cfg, err := f.CurrentSystem(ctx, req.Msg.GetUnit())
	if err != nil {
		return nil, toConnectErr(ctx, err)
	}
	return connect.NewResponse(&driverv1.CurrentSystemResponse{Config: cfg}), nil
}

func (s *server) PlanSystem(ctx context.Context, req *connect.Request[driverv1.PlanSystemRequest]) (*connect.Response[driverv1.PlanSystemResponse], error) {
	f, err := s.sys("PlanSystem")
	if err != nil {
		return nil, err
	}
	desired := req.Msg.GetDesired()
	if desired == nil {
		desired = &modelv1.SystemConfig{}
	}
	plan, err := f.PlanSystem(ctx, req.Msg.GetUnit(), desired)
	if err != nil {
		return nil, planErr(ctx, err)
	}
	return connect.NewResponse(&driverv1.PlanSystemResponse{Plan: plan}), nil
}

func (s *server) ApplySystem(ctx context.Context, req *connect.Request[driverv1.ApplySystemRequest]) (*connect.Response[driverv1.ApplySystemResponse], error) {
	f, err := s.sys("ApplySystem")
	if err != nil {
		return nil, err
	}
	plan := req.Msg.GetPlan()
	if plan == nil {
		plan = &modelv1.SystemPlan{}
	}
	res, err := f.ApplySystem(ctx, req.Msg.GetUnit(), plan)
	if err != nil {
		return nil, toConnectErr(ctx, err)
	}
	return connect.NewResponse(&driverv1.ApplySystemResponse{Result: res}), nil
}

// planErr is toConnectErr for the Plan calls. A refusal gets a SettingRefused detail, because the client does not trust
// a code alone.
func planErr(ctx context.Context, err error) error {
	refused, ok := driver.Refused(err)
	if !ok {
		return toConnectErr(ctx, err)
	}
	out := connect.NewError(connect.CodeFailedPrecondition, err)
	d, derr := connect.NewErrorDetail(&driverv1.SettingRefused{Setting: refused.Setting, Reason: refused.Reason})
	if derr != nil {
		return connect.NewError(connect.CodeInternal, errors.Join(err, derr))
	}
	out.AddDetail(d)
	return out
}

func (s *server) GetWirelessInfo(ctx context.Context, req *connect.Request[driverv1.GetWirelessInfoRequest]) (*connect.Response[driverv1.GetWirelessInfoResponse], error) {
	f, err := s.wifi("GetWirelessInfo")
	if err != nil {
		return nil, err
	}
	info, err := f.WirelessInfo(ctx, req.Msg.GetUnit())
	if err != nil {
		return nil, toConnectErr(ctx, err)
	}
	return connect.NewResponse(&driverv1.GetWirelessInfoResponse{Info: info}), nil
}

func (s *server) CollectWireless(ctx context.Context, req *connect.Request[driverv1.CollectWirelessRequest]) (*connect.Response[driverv1.CollectWirelessResponse], error) {
	f, err := s.wifi("CollectWireless")
	if err != nil {
		return nil, err
	}
	snap, err := f.CollectWireless(ctx, req.Msg.GetUnit())
	if err != nil {
		return nil, toConnectErr(ctx, err)
	}
	return connect.NewResponse(&driverv1.CollectWirelessResponse{Snapshot: snap}), nil
}

func (s *server) PlanWireless(ctx context.Context, req *connect.Request[driverv1.PlanWirelessRequest]) (*connect.Response[driverv1.PlanWirelessResponse], error) {
	f, err := s.wifi("PlanWireless")
	if err != nil {
		return nil, err
	}
	// Not as for a switch: an empty config removes WLANs, so a request without a config stays nil.
	plan, err := f.PlanWireless(ctx, req.Msg.GetUnit(), req.Msg.GetDesired())
	if err != nil {
		return nil, planErr(ctx, err)
	}
	return connect.NewResponse(&driverv1.PlanWirelessResponse{Plan: plan}), nil
}

func (s *server) ApplyWireless(ctx context.Context, req *connect.Request[driverv1.ApplyWirelessRequest]) (*connect.Response[driverv1.ApplyWirelessResponse], error) {
	f, err := s.wifi("ApplyWireless")
	if err != nil {
		return nil, err
	}
	plan := req.Msg.GetPlan()
	if plan == nil {
		plan = &modelv1.WirelessPlan{}
	}
	res, err := f.ApplyWireless(ctx, req.Msg.GetUnit(), plan)
	if err != nil {
		return nil, toConnectErr(ctx, err)
	}
	return connect.NewResponse(&driverv1.ApplyWirelessResponse{Result: res}), nil
}

// toConnectErr keeps connect errors and maps context errors and errors.ErrUnsupported to their codes.
// Every other error becomes CodeInternal with the original message.
func toConnectErr(ctx context.Context, err error) error {
	var ce *connect.Error
	switch {
	case errors.As(err, &ce):
		return err
	case errors.Is(err, context.DeadlineExceeded):
		return connect.NewError(connect.CodeDeadlineExceeded, err)
	case errors.Is(err, context.Canceled), ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled):
		return connect.NewError(connect.CodeCanceled, err)
	case errors.Is(err, errors.ErrUnsupported):
		return connect.NewError(connect.CodeUnimplemented, err)
	default:
		return connect.NewError(connect.CodeInternal, err)
	}
}

// auth checks the bearer token on every call. It compares SHA-256 digests with a
// constant-time compare, so neither the content nor the length leaks.
type auth struct{ digest [sha256.Size]byte }

func newAuth(token string) *auth { return &auth{digest: sha256.Sum256([]byte(token))} }

func (a *auth) check(h http.Header) error {
	v := h.Get("Authorization")
	got, ok := strings.CutPrefix(v, "Bearer ")
	if !ok {
		got = ""
	}
	sum := sha256.Sum256([]byte(got))
	if subtle.ConstantTimeCompare(sum[:], a.digest[:]) != 1 || !ok {
		return connect.NewError(connect.CodeUnauthenticated, errors.New("missing or wrong bearer token"))
	}
	return nil
}

func (a *auth) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		if err := a.check(req.Header()); err != nil {
			return nil, err
		}
		return next(ctx, req)
	}
}

func (a *auth) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (a *auth) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		if err := a.check(conn.RequestHeader()); err != nil {
			return err
		}
		return next(ctx, conn)
	}
}
