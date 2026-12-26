// SPDX-License-Identifier: BSD-2-Clause

package admin

import (
	"encoding/json"
	"errors"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/dusansimic/unibridge/internal/core"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/redact"
	"github.com/dusansimic/unibridge/internal/store"
)

func ts(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

func userToProto(u store.User) *adminv1.User {
	return &adminv1.User{Id: u.ID, Username: u.Username, IsAdmin: u.IsAdmin, CreatedAt: ts(u.CreatedAt)}
}

func healthToProto(h core.Health) adminv1.UnitHealth {
	switch h {
	case core.HealthStarting:
		return adminv1.UnitHealth_UNIT_HEALTH_STARTING
	case core.HealthHealthy:
		return adminv1.UnitHealth_UNIT_HEALTH_HEALTHY
	case core.HealthUnhealthy:
		return adminv1.UnitHealth_UNIT_HEALTH_UNHEALTHY
	}
	return adminv1.UnitHealth_UNIT_HEALTH_UNSPECIFIED
}

func informToProto(i core.InformState) adminv1.InformState {
	switch i {
	case core.InformDefault:
		return adminv1.InformState_INFORM_STATE_DEFAULT
	case core.InformAdopting:
		return adminv1.InformState_INFORM_STATE_ADOPTING
	case core.InformConnected:
		return adminv1.InformState_INFORM_STATE_CONNECTED
	case core.InformPaused:
		return adminv1.InformState_INFORM_STATE_PAUSED
	}
	return adminv1.InformState_INFORM_STATE_UNSPECIFIED
}

func unitToProto(u core.UnitStatus) *adminv1.Unit {
	p := &adminv1.Unit{
		Id: u.ID, Name: u.Name, Target: u.Target, Driver: u.Driver, Model: u.Model,
		ModelDisplay: u.ModelDisplay, Mac: u.MAC, Serial: u.Serial,
		Health: healthToProto(u.Health), InformState: informToProto(u.Inform), Adopted: u.Adopted,
		LastInform: ts(u.LastInform), LastCollect: ts(u.LastCollect), LastError: u.LastError,
		HeldPlanId: u.HeldPlanID, ControllerUrl: u.ControllerURL, FirstPushDone: u.FirstPushDone,
	}
	if u.Kind == core.KindWireless {
		p.Kind = adminv1.UnitKind_UNIT_KIND_ACCESS_POINT
		p.WirelessInfo, p.Wireless = u.WirelessInfo, withoutPassphrases(u.Wireless)
		return p
	}
	p.Kind = adminv1.UnitKind_UNIT_KIND_SWITCH
	p.SwitchInfo, p.Snapshot = u.SwitchInfo, u.Snapshot
	p.PortMap = &adminv1.PortMap{
		Uplink: u.PortMap.Uplink, Protected: append([]int32(nil), u.PortMap.Protected...),
		ProfilePortCount: u.PortMap.ProfilePorts,
	}
	return p
}

// withoutPassphrases returns a copy of snap with no passphrase. A snapshot of the core must not have one, but a driver
// with a bug must not make the admin API show it. The core shares snap, so it does not change.
func withoutPassphrases(snap *modelv1.WirelessSnapshot) *modelv1.WirelessSnapshot {
	if snap == nil {
		return nil
	}
	out := proto.CloneOf(snap)
	for _, w := range out.GetConfig().GetWlans() {
		w.Passphrase = ""
	}
	return out
}

var planStatusToProto = map[store.PlanStatus]adminv1.PlanStatus{
	store.PlanHeld:        adminv1.PlanStatus_PLAN_STATUS_HELD,
	store.PlanApplied:     adminv1.PlanStatus_PLAN_STATUS_APPLIED,
	store.PlanFailed:      adminv1.PlanStatus_PLAN_STATUS_FAILED,
	store.PlanSuperseded:  adminv1.PlanStatus_PLAN_STATUS_SUPERSEDED,
	store.PlanAutoApplied: adminv1.PlanStatus_PLAN_STATUS_AUTO_APPLIED,
}

func planStatusFromProto(s adminv1.PlanStatus) (store.PlanStatus, bool) {
	for k, v := range planStatusToProto {
		if v == s {
			return k, true
		}
	}
	return "", false
}

func planToProto(p store.Plan) *adminv1.Plan {
	var errs []*adminv1.CommitError
	for _, ce := range p.CommitErrors {
		errs = append(errs, &adminv1.CommitError{Key: ce.Key, Message: ce.Message})
	}
	return &adminv1.Plan{
		Id: p.ID, UnitId: p.UnitID, Cfgversion: p.CfgVersion,
		Status:  planStatusToProto[p.Status],
		Changes: p.Changes, GateReasons: p.GateReasons, CommitErrors: errs,
		CreatedAt: ts(p.CreatedAt), DecidedBy: p.DecidedBy, DecidedAt: ts(p.DecidedAt), Result: p.Result,
	}
}

// dataToStruct redacts secrets and converts event data to a protobuf Struct.
func dataToStruct(data map[string]any) *structpb.Struct {
	if len(data) == 0 {
		return nil
	}
	// Normalise through JSON so any Go value type converts.
	raw, err := json.Marshal(redact.Map(data))
	if err != nil {
		return nil
	}
	var norm map[string]any
	if err := json.Unmarshal(raw, &norm); err != nil {
		return nil
	}
	st, err := structpb.NewStruct(norm)
	if err != nil {
		return nil
	}
	return st
}

func eventToProto(unitID, kind, msg string, evID int64, data map[string]any, at time.Time) *adminv1.Event {
	return &adminv1.Event{Id: evID, UnitId: unitID, Kind: kind, Message: msg, Data: dataToStruct(data), At: ts(at)}
}

func storeErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, errors.New("not found"))
	case errors.Is(err, store.ErrConflict):
		return connect.NewError(connect.CodeAlreadyExists, errors.New("already exists"))
	}
	return connect.NewError(connect.CodeInternal, errors.New("internal error"))
}
