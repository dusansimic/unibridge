// SPDX-License-Identifier: BSD-2-Clause

package admin

import (
	"context"
	"errors"
	"strings"

	"connectrpc.com/connect"

	"github.com/dusansimic/unibridge/internal/admin/auth"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	"github.com/dusansimic/unibridge/internal/store"
)

const (
	minPasswordLen = 8
	maxPasswordLen = 256
	maxUsernameLen = 64
)

type userService struct{ s *Server }

func caller(ctx context.Context) (identity, error) {
	id, ok := identityFrom(ctx)
	if !ok {
		return identity{}, connect.NewError(connect.CodeUnauthenticated, errors.New("authentication required"))
	}
	return id, nil
}

func (u *userService) ListUsers(ctx context.Context, _ *connect.Request[adminv1.ListUsersRequest]) (*connect.Response[adminv1.ListUsersResponse], error) {
	if _, err := requireAdmin(ctx); err != nil {
		return nil, err
	}
	users, err := u.s.store.ListUsers(ctx)
	if err != nil {
		return nil, storeErr(err)
	}
	out := make([]*adminv1.User, 0, len(users))
	for _, x := range users {
		out = append(out, userToProto(x))
	}
	return connect.NewResponse(&adminv1.ListUsersResponse{Users: out}), nil
}

func validPassword(p string) error {
	if len(p) < minPasswordLen || len(p) > maxPasswordLen {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("password must be 8 to 256 bytes"))
	}
	return nil
}

func (u *userService) CreateUser(ctx context.Context, req *connect.Request[adminv1.CreateUserRequest]) (*connect.Response[adminv1.CreateUserResponse], error) {
	if _, err := requireAdmin(ctx); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Msg.GetUsername())
	if name == "" || len(name) > maxUsernameLen || strings.ContainsAny(name, " \t\r\n") {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid username"))
	}
	if err := validPassword(req.Msg.GetPassword()); err != nil {
		return nil, err
	}
	hash, err := auth.Hash(req.Msg.GetPassword())
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New("internal error"))
	}
	nu, err := u.s.store.CreateUser(ctx, name, hash, req.Msg.GetIsAdmin())
	if err != nil {
		return nil, storeErr(err)
	}
	return connect.NewResponse(&adminv1.CreateUserResponse{User: userToProto(nu)}), nil
}

func (u *userService) DeleteUser(ctx context.Context, req *connect.Request[adminv1.DeleteUserRequest]) (*connect.Response[adminv1.DeleteUserResponse], error) {
	if _, err := requireAdmin(ctx); err != nil {
		return nil, err
	}
	target, err := u.s.store.GetUserByID(ctx, req.Msg.GetId())
	if err != nil {
		return nil, storeErr(err)
	}
	if target.IsAdmin {
		users, err := u.s.store.ListUsers(ctx)
		if err != nil {
			return nil, storeErr(err)
		}
		admins := 0
		for _, x := range users {
			if x.IsAdmin {
				admins++
			}
		}
		if admins <= 1 {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("cannot delete the last admin"))
		}
	}
	if err := u.s.store.DeleteSessionsForUser(ctx, target.ID); err != nil {
		return nil, storeErr(err)
	}
	if err := u.s.store.DeleteUser(ctx, target.ID); err != nil {
		return nil, storeErr(err)
	}
	return connect.NewResponse(&adminv1.DeleteUserResponse{}), nil
}

func (u *userService) ChangePassword(ctx context.Context, req *connect.Request[adminv1.ChangePasswordRequest]) (*connect.Response[adminv1.ChangePasswordResponse], error) {
	me, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	if err := validPassword(req.Msg.GetNewPassword()); err != nil {
		return nil, err
	}
	target := me.User
	own := req.Msg.GetUserId() == 0 || req.Msg.GetUserId() == me.User.ID
	if !own {
		if _, err := requireAdmin(ctx); err != nil {
			return nil, err
		}
		target, err = u.s.store.GetUserByID(ctx, req.Msg.GetUserId())
		if err != nil {
			return nil, storeErr(err)
		}
	} else {
		ok, verr := auth.Verify(req.Msg.GetOldPassword(), me.User.PasswordHash)
		if verr != nil || !ok {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("old password is incorrect"))
		}
	}
	hash, err := auth.Hash(req.Msg.GetNewPassword())
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New("internal error"))
	}
	if err := u.s.store.UpdateUserPassword(ctx, target.ID, hash); err != nil {
		return nil, storeErr(err)
	}
	// Sign out every other session of that user.
	sessions, err := u.s.store.ListSessionsForUser(ctx, target.ID)
	if err != nil {
		return nil, storeErr(err)
	}
	for _, s := range sessions {
		if s.IDHash == me.Session.IDHash {
			continue
		}
		if err := u.s.store.DeleteSession(ctx, s.IDHash); err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, storeErr(err)
		}
	}
	return connect.NewResponse(&adminv1.ChangePasswordResponse{}), nil
}

func sessionToProto(s store.Session, username string, current bool) *adminv1.Session {
	return &adminv1.Session{
		Id: publicID(s.IDHash), UserId: s.UserID, Username: username,
		CreatedAt: ts(s.CreatedAt), LastSeenAt: ts(s.LastSeenAt), ExpiresAt: ts(s.ExpiresAt),
		UserAgent: s.UserAgent, Ip: s.IP, Current: current,
	}
}

func (u *userService) ListSessions(ctx context.Context, req *connect.Request[adminv1.ListSessionsRequest]) (*connect.Response[adminv1.ListSessionsResponse], error) {
	me, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	if req.Msg.GetAllUsers() {
		if req.Msg.GetUserId() != 0 {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("all_users and user_id cannot be used together"))
		}
		return u.listAllSessions(ctx, me)
	}
	uid := req.Msg.GetUserId()
	if uid == 0 {
		uid = me.User.ID
	}
	username := me.User.Username
	if uid != me.User.ID {
		if _, err := requireAdmin(ctx); err != nil {
			return nil, err
		}
		tu, err := u.s.store.GetUserByID(ctx, uid)
		if err != nil {
			return nil, storeErr(err)
		}
		username = tu.Username
	}
	list, err := u.s.store.ListSessionsForUser(ctx, uid)
	if err != nil {
		return nil, storeErr(err)
	}
	out := make([]*adminv1.Session, 0, len(list))
	for _, s := range list {
		out = append(out, sessionToProto(s, username, s.IDHash == me.Session.IDHash))
	}
	return connect.NewResponse(&adminv1.ListSessionsResponse{Sessions: out}), nil
}

// listAllSessions lists the sessions of every user. Admin only.
func (u *userService) listAllSessions(ctx context.Context, me identity) (*connect.Response[adminv1.ListSessionsResponse], error) {
	if _, err := requireAdmin(ctx); err != nil {
		return nil, err
	}
	users, err := u.s.store.ListUsers(ctx)
	if err != nil {
		return nil, storeErr(err)
	}
	names := make(map[int64]string, len(users))
	for _, usr := range users {
		names[usr.ID] = usr.Username
	}
	list, err := u.s.store.ListSessions(ctx)
	if err != nil {
		return nil, storeErr(err)
	}
	out := make([]*adminv1.Session, 0, len(list))
	for _, s := range list {
		out = append(out, sessionToProto(s, names[s.UserID], s.IDHash == me.Session.IDHash))
	}
	return connect.NewResponse(&adminv1.ListSessionsResponse{Sessions: out}), nil
}

func (u *userService) RevokeSession(ctx context.Context, req *connect.Request[adminv1.RevokeSessionRequest]) (*connect.Response[adminv1.RevokeSessionResponse], error) {
	me, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	id := req.Msg.GetId()
	if len(id) < sessionIDLen {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid session id"))
	}
	var list []store.Session
	if me.User.IsAdmin {
		list, err = u.s.store.ListSessions(ctx)
	} else {
		list, err = u.s.store.ListSessionsForUser(ctx, me.User.ID)
	}
	if err != nil {
		return nil, storeErr(err)
	}
	for _, s := range list {
		if publicID(s.IDHash) == id {
			if err := u.s.store.DeleteSession(ctx, s.IDHash); err != nil && !errors.Is(err, store.ErrNotFound) {
				return nil, storeErr(err)
			}
			return connect.NewResponse(&adminv1.RevokeSessionResponse{}), nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, errors.New("session not found"))
}
