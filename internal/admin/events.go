// SPDX-License-Identifier: BSD-2-Clause

package admin

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
)

const (
	defaultEventLimit = 100
	maxEventLimit     = 500
)

type eventService struct{ s *Server }

func (e *eventService) ListEvents(ctx context.Context, req *connect.Request[adminv1.ListEventsRequest]) (*connect.Response[adminv1.ListEventsResponse], error) {
	limit := int(req.Msg.GetLimit())
	if limit < 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("negative limit"))
	}
	if limit == 0 {
		limit = defaultEventLimit
	}
	limit = min(limit, maxEventLimit)
	evs, err := e.s.store.ListEvents(ctx, req.Msg.GetUnitId(), limit, req.Msg.GetBeforeId())
	if err != nil {
		return nil, storeErr(err)
	}
	out := make([]*adminv1.Event, 0, len(evs))
	for _, x := range evs {
		out = append(out, eventToProto(x.UnitID, x.Kind, x.Message, x.ID, x.Data, x.At))
	}
	return connect.NewResponse(&adminv1.ListEventsResponse{Events: out}), nil
}

func (e *eventService) WatchEvents(ctx context.Context, _ *connect.Request[adminv1.WatchEventsRequest], stream *connect.ServerStream[adminv1.WatchEventsResponse]) error {
	ch, unsub := e.s.runtime.Subscribe()
	defer unsub()
	// connect-go sends response headers with the first message. An empty message (no event)
	// tells the client that the subscription is active. Clients must ignore messages without an event.
	if err := stream.Send(&adminv1.WatchEventsResponse{}); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-ch:
			if !ok {
				return nil
			}

			msg := &adminv1.WatchEventsResponse{Event: eventToProto(ev.UnitID, ev.Kind, ev.Message, ev.ID, ev.Data, ev.At)}
			if err := stream.Send(msg); err != nil {
				return err
			}
		}
	}
}
