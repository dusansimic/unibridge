// SPDX-License-Identifier: BSD-2-Clause

package admin

import (
	"context"
	"errors"
	"net"
	"strconv"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/dusansimic/unibridge/internal/admin/auth"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	"github.com/dusansimic/unibridge/internal/store"
)

type authService struct{ s *Server }

var (
	dummyOnce sync.Once
	dummyHash string
)

// dummyPasswordHash is verified when a user does not exist, to keep timing similar.
func dummyPasswordHash() string {
	dummyOnce.Do(func() { dummyHash, _ = auth.Hash("unibridge-dummy-password") })
	return dummyHash
}

func peerIP(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return host
}

func (a *authService) Login(ctx context.Context, req *connect.Request[adminv1.LoginRequest]) (*connect.Response[adminv1.LoginResponse], error) {
	s := a.s
	username := req.Msg.GetUsername()
	ip := peerIP(req.Peer().Addr)
	key := throttleKey(username, ip)
	if wait := s.throttle.retryAfter(key); wait > 0 {
		err := connect.NewError(connect.CodeResourceExhausted, errors.New("too many failed logins, try again later"))
		// Whole seconds, rounded up so that a retry at that time is not too early.
		err.Meta().Set("Retry-After", strconv.FormatInt(int64((wait+time.Second-1)/time.Second), 10))
		return nil, err
	}
	fail := func() error {
		s.throttle.failure(key)
		return connect.NewError(connect.CodeUnauthenticated, errors.New("invalid username or password"))
	}
	u, err := s.store.GetUserByUsername(ctx, username)
	hash := dummyPasswordHash()
	found := err == nil
	if found {
		hash = u.PasswordHash
	} else if !errors.Is(err, store.ErrNotFound) {
		s.log.Error("login: user lookup failed", "error", err)
		return nil, connect.NewError(connect.CodeInternal, errors.New("internal error"))
	}
	ok, verr := auth.Verify(req.Msg.GetPassword(), hash)
	if !found || verr != nil || !ok {
		return nil, fail()
	}
	s.throttle.reset(key)
	value, sess, err := s.sessions.create(ctx, u.ID, req.Header().Get("User-Agent"), ip)
	if err != nil {
		s.log.Error("login: create session failed", "error", err)
		return nil, connect.NewError(connect.CodeInternal, errors.New("internal error"))
	}
	if _, err := s.store.DeleteExpiredSessions(ctx, s.now()); err != nil {
		s.log.Warn("delete expired sessions failed", "error", err)
	}
	resp := connect.NewResponse(&adminv1.LoginResponse{User: userToProto(u)})
	resp.Header().Add("Set-Cookie", s.sessionCookie(value, int(s.sessions.ttl.Seconds())).String())
	s.log.Info("login", "user", u.Username, "session", publicID(sess.IDHash))
	return resp, nil
}

func (a *authService) Logout(ctx context.Context, _ *connect.Request[adminv1.LogoutRequest]) (*connect.Response[adminv1.LogoutResponse], error) {
	id, ok := identityFrom(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("authentication required"))
	}
	if err := a.s.store.DeleteSession(ctx, id.Session.IDHash); err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, storeErr(err)
	}
	resp := connect.NewResponse(&adminv1.LogoutResponse{})
	resp.Header().Add("Set-Cookie", a.s.sessionCookie("", -1).String())
	return resp, nil
}

func (a *authService) Me(ctx context.Context, _ *connect.Request[adminv1.MeRequest]) (*connect.Response[adminv1.MeResponse], error) {
	id, ok := identityFrom(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("authentication required"))
	}
	return connect.NewResponse(&adminv1.MeResponse{User: userToProto(id.User)}), nil
}
