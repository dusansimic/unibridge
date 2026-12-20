// SPDX-License-Identifier: BSD-2-Clause

package admin

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
)

type unitService struct{ s *Server }

func (u *unitService) ListUnits(_ context.Context, _ *connect.Request[adminv1.ListUnitsRequest]) (*connect.Response[adminv1.ListUnitsResponse], error) {
	units := u.s.runtime.Units()
	out := make([]*adminv1.Unit, 0, len(units))
	for _, x := range units {
		out = append(out, unitToProto(x))
	}
	return connect.NewResponse(&adminv1.ListUnitsResponse{Units: out}), nil
}

func (u *unitService) GetUnit(_ context.Context, req *connect.Request[adminv1.GetUnitRequest]) (*connect.Response[adminv1.GetUnitResponse], error) {
	x, ok := u.s.runtime.Unit(req.Msg.GetId())
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("unit not found"))
	}
	return connect.NewResponse(&adminv1.GetUnitResponse{Unit: unitToProto(x)}), nil
}

func (u *unitService) ListUnhandledKeys(ctx context.Context, req *connect.Request[adminv1.ListUnhandledKeysRequest]) (*connect.Response[adminv1.ListUnhandledKeysResponse], error) {
	keys, err := u.s.store.ListUnhandledKeys(ctx, req.Msg.GetUnitId())
	if err != nil {
		return nil, storeErr(err)
	}
	out := make([]*adminv1.UnhandledKey, 0, len(keys))
	for _, k := range keys {
		out = append(out, &adminv1.UnhandledKey{
			UnitId: k.UnitID, Key: k.Key, FirstSeen: ts(k.FirstSeen), LastSeen: ts(k.LastSeen), Count: k.Count,
		})
	}
	return connect.NewResponse(&adminv1.ListUnhandledKeysResponse{Keys: out}), nil
}
