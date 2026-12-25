// SPDX-License-Identifier: BSD-2-Clause

package admin

import (
	"context"
	"errors"
	"net/http"

	"connectrpc.com/connect"

	"github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1/adminv1connect"
)

type authInterceptor struct{ s *Server }

func (s *Server) authInterceptor() connect.Interceptor { return &authInterceptor{s: s} }

func (a *authInterceptor) check(ctx context.Context, procedure string, hdr http.Header) (context.Context, error) {
	if procedure == adminv1connect.AuthServiceLoginProcedure {
		return ctx, nil
	}
	id, err := a.s.sessions.authenticate(ctx, hdr)
	if err != nil {
		if errors.Is(err, errNoSession) {
			return ctx, connect.NewError(connect.CodeUnauthenticated, errors.New("authentication required"))
		}
		a.s.log.Error("session lookup failed", "error", err)
		return ctx, connect.NewError(connect.CodeInternal, errors.New("internal error"))
	}
	return withIdentity(ctx, id), nil
}

func (a *authInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		ctx, err := a.check(ctx, req.Spec().Procedure, req.Header())
		if err != nil {
			return nil, err
		}
		return next(ctx, req)
	}
}

func (a *authInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (a *authInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		ctx, err := a.check(ctx, conn.Spec().Procedure, conn.RequestHeader())
		if err != nil {
			return err
		}
		return next(ctx, conn)
	}
}

// requireAdmin returns the caller and fails unless it is an admin.
func requireAdmin(ctx context.Context) (identity, error) {
	id, ok := identityFrom(ctx)
	if !ok {
		return identity{}, connect.NewError(connect.CodeUnauthenticated, errors.New("authentication required"))
	}
	if !id.User.IsAdmin {
		return identity{}, connect.NewError(connect.CodePermissionDenied, errors.New("admin only"))
	}
	return id, nil
}
