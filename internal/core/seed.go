// SPDX-License-Identifier: BSD-2-Clause

package core

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/class"
	"github.com/dusansimic/unibridge/internal/gate"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/store"
)

// SeedUnit is what a seed needs of a unit. unibridge applies no push to the unit while it is in use.
type SeedUnit struct {
	ID  string
	MAC string // the one that the controller knows
	// PortMap has the UniFi port of each device port, with the uplink and the protected UniFi ports.
	PortMap   class.PortMap
	Protected []int32 // device ports that no unit of the target can write
	Caps      *modelv1.Capabilities
	Config    *modelv1.SwitchConfig // read from the device now; a copy
	// HoldsFirstPush: the gate holds each first push of the unit.
	HoldsFirstPush bool
	// Write returns the context of the next write. Call it before each write. It does not end with the request. After an
	// error, no write can start.
	Write func() (context.Context, error)
}

// NotSeedableError means that a seed of the unit is not possible now.
type NotSeedableError struct{ Reason string }

func (e *NotSeedableError) Error() string { return e.Reason }

var errSeedStopping = &NotSeedableError{Reason: "unibridge is stopping"}

// BeforeFirstPush calls fn for an adopted unit that has no first push on its device yet. No push is applied to the unit
// until fn returns. The context of fn ends with ctx, at the start of a shutdown and after the time limit of an apply.
// fn must not call a method of the Engine that waits for the unit.
func (e *Engine) BeforeFirstPush(ctx context.Context, unitID string, fn func(context.Context, SeedUnit) error) error {
	u, ok := e.unit(unitID)
	if !ok {
		return fmt.Errorf("core: unknown unit %q: %w", unitID, store.ErrNotFound)
	}
	if u.t.problem != nil {
		return &NotSeedableError{Reason: "the unit cannot start: " + u.t.problem.Error()}
	}
	return u.beforeFirstPush(ctx, fn)
}

func (u *unitRT) beforeFirstPush(ctx context.Context, fn func(context.Context, SeedUnit) error) error {
	u.applyMu.Lock()
	defer u.applyMu.Unlock()
	switch {
	case u.e.quit.Err() != nil:
		return errSeedStopping
	case u.stopped:
		return &NotSeedableError{Reason: "the unit restarts with a new config, try again"}
	}
	// One time limit for the whole call, as for an apply: a stop of the target waits for it.
	writes, stopWrites := context.WithTimeout(u.e.applyCtx, u.e.tun.applyTimeout)
	defer stopWrites()
	end, _ := writes.Deadline()
	ctx, cancel := context.WithTimeout(ctx, u.e.tun.applyTimeout)
	defer cancel()
	defer context.AfterFunc(u.e.quit, cancel)()
	if err := u.finishUnsaved(); err != nil {
		return err
	}

	u.mu.RLock()
	r, sw, first, pm, mac, adoption := u.runner, u.sw, u.firstPush, u.portMap, u.mac, u.adoption
	u.mu.RUnlock()
	switch {
	case r == nil || sw == nil:
		return &NotSeedableError{Reason: "the unit is not ready or has no switch ports"}
	case !r.Adopted():
		return &NotSeedableError{Reason: "the controller has not adopted this unit"}
	case first:
		return &NotSeedableError{Reason: "the first push is on the device already, so a seed is not possible"}
	}

	var snap *modelv1.SwitchSnapshot
	err := u.loadCaps(ctx)
	if err == nil {
		cctx, stopCollect := context.WithTimeout(ctx, u.e.tun.collectTimeout)
		snap, err = sw.CollectPorts(cctx, u.index)
		stopCollect()
	}
	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("core: seed of unit %s: %w", u.id, ctx.Err())
	case err != nil:
		return &NotSeedableError{Reason: "reading the config of the device failed: " + validText(u.t.maskErr(err).Error())}
	case snap.GetConfig() == nil:
		return &NotSeedableError{Reason: "the driver does not report the port config of the device"}
	}

	return fn(ctx, SeedUnit{
		ID: u.id, MAC: mac, PortMap: pm, Protected: protectedDevicePorts(u.t.cfg),
		HoldsFirstPush: gate.Evaluate(u.gateCfg, gate.Input{FirstPush: true}).Hold,
		Caps:           proto.CloneOf(u.uc.Load().Caps), Config: proto.CloneOf(snap.GetConfig()),
		Write: func() (context.Context, error) {
			switch {
			case u.e.quit.Err() != nil:
				return nil, errSeedStopping
			case u.adoptionNow() != adoption:
				return nil, &NotSeedableError{Reason: "the controller forgot this unit"}
			case writes.Err() != nil || !time.Now().Before(end): // the timer of the context can be a little late
				return nil, &NotSeedableError{Reason: "the time limit of the seed has ended"}
			}
			return writes, nil
		},
	})
}
