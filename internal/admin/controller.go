// SPDX-License-Identifier: BSD-2-Clause

package admin

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	"github.com/dusansimic/unibridge/internal/controller"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	"github.com/dusansimic/unibridge/internal/store"
	"github.com/dusansimic/unibridge/internal/unifiapi"
)

// ControllerManager owns the connection to the controller API. controller.Manager implements it.
type ControllerManager interface {
	Get(ctx context.Context) (*adminv1.ControllerConnection, error)
	Save(ctx context.Context, api *adminv1.ControllerApi, etag, user string) (*adminv1.ControllerConnection, error)
	Delete(ctx context.Context, etag, user string) error
	Test(ctx context.Context, api *adminv1.ControllerApi, user string) (unifiapi.Info, error)
	Certificate(ctx context.Context, url string) (unifiapi.Certificate, error)
}

type controllerService struct{ s *Server }

// admin checks the caller and that the server has a connection to manage.
func (c *controllerService) admin(ctx context.Context) (identity, error) {
	id, err := requireAdmin(ctx)
	if err != nil {
		return identity{}, err
	}
	if c.s.controller == nil {
		return identity{}, connect.NewError(connect.CodeUnimplemented, errors.New("the controller connection is not available"))
	}
	return id, nil
}

// fail never gives CodeUnavailable or CodeUnauthenticated: the UI reads them as "unibridge does not answer" and "signed
// out".
func (c *controllerService) fail(err error) error {
	var invalid *controller.InvalidError
	var console *unifiapi.Error
	switch {
	case errors.As(err, &invalid):
		return connect.NewError(connect.CodeInvalidArgument, invalid)
	case errors.As(err, &console):
		return connect.NewError(connect.CodeFailedPrecondition, console)
	case errors.Is(err, store.ErrStale):
		return connect.NewError(connect.CodeAborted, errors.New("someone else changed the connection, load it again"))
	case errors.Is(err, store.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, errors.New("there is no connection"))
	case errors.Is(err, context.Canceled):
		return connect.NewError(connect.CodeCanceled, errors.New("canceled"))
	case errors.Is(err, context.DeadlineExceeded):
		return connect.NewError(connect.CodeDeadlineExceeded, errors.New("timeout"))
	}
	c.s.log.Error("controller request failed", "error", err)
	return connect.NewError(connect.CodeInternal, errors.New("internal error"))
}

func (c *controllerService) GetController(ctx context.Context, _ *connect.Request[adminv1.GetControllerRequest]) (*connect.Response[adminv1.GetControllerResponse], error) {
	if _, err := c.admin(ctx); err != nil {
		return nil, err
	}
	conn, err := c.s.controller.Get(ctx)
	if err != nil {
		return nil, c.fail(err)
	}
	return connect.NewResponse(&adminv1.GetControllerResponse{Controller: conn}), nil
}

func (c *controllerService) SaveController(ctx context.Context, req *connect.Request[adminv1.SaveControllerRequest]) (*connect.Response[adminv1.SaveControllerResponse], error) {
	me, err := c.admin(ctx)
	if err != nil {
		return nil, err
	}
	conn, err := c.s.controller.Save(ctx, req.Msg.GetApi(), req.Msg.GetEtag(), me.User.Username)
	if err != nil {
		return nil, c.fail(err)
	}
	return connect.NewResponse(&adminv1.SaveControllerResponse{Controller: conn}), nil
}

func (c *controllerService) DeleteController(ctx context.Context, req *connect.Request[adminv1.DeleteControllerRequest]) (*connect.Response[adminv1.DeleteControllerResponse], error) {
	me, err := c.admin(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.s.controller.Delete(ctx, req.Msg.GetEtag(), me.User.Username); err != nil {
		return nil, c.fail(err)
	}
	return connect.NewResponse(&adminv1.DeleteControllerResponse{}), nil
}

func (c *controllerService) TestController(ctx context.Context, req *connect.Request[adminv1.TestControllerRequest]) (*connect.Response[adminv1.TestControllerResponse], error) {
	me, err := c.admin(ctx)
	if err != nil {
		return nil, err
	}
	info, err := c.s.controller.Test(ctx, req.Msg.GetApi(), me.User.Username)
	if err != nil {
		return nil, c.fail(err)
	}
	return connect.NewResponse(&adminv1.TestControllerResponse{Version: info.Version, SiteName: info.SiteName}), nil
}

func (c *controllerService) GetControllerCertificate(ctx context.Context, req *connect.Request[adminv1.GetControllerCertificateRequest]) (*connect.Response[adminv1.GetControllerCertificateResponse], error) {
	if _, err := c.admin(ctx); err != nil {
		return nil, err
	}
	cert, err := c.s.controller.Certificate(ctx, req.Msg.GetUrl())
	if err != nil {
		return nil, c.fail(err)
	}
	return connect.NewResponse(&adminv1.GetControllerCertificateResponse{
		Fingerprint: cert.Fingerprint, Subject: cert.Subject, Issuer: cert.Issuer,
		NotBefore: ts(cert.NotBefore), NotAfter: ts(cert.NotAfter), Trusted: cert.Trusted,
	}), nil
}
