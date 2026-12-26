// SPDX-License-Identifier: BSD-2-Clause

// Package core holds the unit runtime types. The runtime implementation lives in
// other files of this package (stage 2).
package core

import (
	"context"
	"time"

	"github.com/dusansimic/unibridge/internal/class"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// Health is the collector health of a unit.
type Health int

// Health values.
const (
	HealthStarting Health = iota
	HealthHealthy
	HealthUnhealthy
)

// InformState is the state of the inform session of a unit.
type InformState int

// InformState values.
const (
	InformDefault InformState = iota // pending adoption
	InformAdopting
	InformConnected
	InformPaused // unhealthy, not informing
)

// Event kinds.
const (
	EventInformState       = "inform.state"
	EventAdopted           = "adopted"
	EventForgotten         = "forgotten"
	EventHealth            = "health"
	EventCfgPending        = "cfg.pending"
	EventPlanHeld          = "plan.held"
	EventPlanApplied       = "plan.applied"
	EventPlanFailed        = "plan.failed"
	EventPlanSuperseded    = "plan.superseded"
	EventCmdLocate         = "cmd.locate"
	EventCmdReboot         = "cmd.reboot"
	EventUpgradeFaked      = "upgrade.faked"
	EventUnhandledKey      = "unhandled.key"
	EventError             = "error"
	EventConfigImported    = "config.imported"
	EventConfigCreated     = "config.created"
	EventConfigUpdated     = "config.updated"
	EventConfigDeleted     = "config.deleted"
	EventControllerSaved   = "controller.saved"
	EventControllerDeleted = "controller.deleted"
	EventSeedApplied       = "seed.applied"
	EventSeedFailed        = "seed.failed"
)

// UnitKind says what a unit presents to the controller.
type UnitKind int

// UnitKind values. The UniFi model of the unit decides the kind.
const (
	KindSwitch UnitKind = iota
	KindWireless
)

// ForgetNewMAC is the "reason" in the data of an EventForgotten when the unit got a new MAC address.
const ForgetNewMAC = "new-mac"

// ForgetNewKind is the reason when the model of the unit changed between a switch and an access point.
const ForgetNewKind = "new-kind"

// UnitStatus is a point-in-time view of a unit.
type UnitStatus struct {
	ID, Name, Target, Driver, Model, ModelDisplay, MAC, Serial string
	Health                                                     Health
	Inform                                                     InformState
	Adopted                                                    bool
	LastInform, LastCollect                                    time.Time
	LastError                                                  string
	SwitchInfo                                                 *modelv1.SwitchInfo
	Snapshot                                                   *modelv1.SwitchSnapshot
	PortMap                                                    class.PortMap
	HeldPlanID                                                 int64
	ControllerURL                                              string
	Kind                                                       UnitKind
	WirelessInfo                                               *modelv1.WirelessInfo     // wireless units only
	Wireless                                                   *modelv1.WirelessSnapshot // wireless units only; no passphrases
	FirstPushDone                                              bool                      // a push of this adoption is on the device
}

// Event is a runtime event.
type Event struct {
	ID           int64
	UnitID, Kind string
	Message      string
	Data         map[string]any
	At           time.Time
}

// Runtime is the unit runtime used by the admin API.
type Runtime interface {
	Units() []UnitStatus
	Unit(id string) (UnitStatus, bool)
	ApprovePlan(ctx context.Context, planID int64, user string) error // applies held plan now, also when ctx ends after the start
	Subscribe() (<-chan Event, func())                                // live events; func unsubscribes
}
