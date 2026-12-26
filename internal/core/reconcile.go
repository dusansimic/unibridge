// SPDX-License-Identifier: BSD-2-Clause

package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/dusansimic/unibridge/internal/class"
	"github.com/dusansimic/unibridge/internal/driver"
	finform "github.com/dusansimic/unibridge/internal/frontend/inform"
	"github.com/dusansimic/unibridge/internal/gate"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
	"github.com/dusansimic/unibridge/internal/store"
)

// planSet is the driver plans for one config push. Result indexes refer to changes:
// the switch changes first, then the wireless changes, then the system changes.
type planSet struct {
	sw      *modelv1.SwitchPlan
	wl      *modelv1.WirelessPlan   // it can have passphrases: never store or log it
	wifi    *modelv1.WirelessConfig // what wl makes; it has passphrases: never store or log it
	sys     *modelv1.SystemPlan
	changes []*modelv1.Change // of a wireless unit: copies without secrets
	caps    proto.Message     // of the driver that made the plans
	// swRefused: the driver refused the port settings of the push.
	swRefused bool
	// noWifi: there is no Wi-Fi plan for the push of an access point: the driver refused the settings, or the push has none.
	noWifi bool
}

// isFirstPush reports whether the push counts as the first push. A push without its port or Wi-Fi plan does not,
// because the next one can bring all changes.
func (ps *planSet) isFirstPush() bool { return !ps.swRefused && !ps.noWifi }

// heldPlan is a plan that waits for approval. It lives in memory next to its database row.
type heldPlan struct {
	id       int64
	cfgver   string
	sha      string // cfgSHA of the system_cfg
	ps       *planSet
	rejected []class.CommitError
	reasons  []string
}

// outcome is the result of an apply. finish saves it, and then marks the push as applied.
type outcome struct {
	plan        store.Plan // ID 0: an automatic plan that has no row yet
	raw         string     // the system_cfg of the plan
	errs        []class.CommitError
	failed      int
	interrupted bool     // the shutdown stopped the writes
	firstPush   bool     // see planSet.isFirstPush
	fix         *wifiFix // for the failed WLAN changes, nil when there are none
	adoption    int      // of the push. After a forget, only the result counts
}

// storeTimeout limits the store calls that must not end with a request or with the engine.
const storeTimeout = 5 * time.Second

// planned is the result of planning a push.
type planned struct {
	ps        *planSet
	rejected  []class.CommitError
	unhandled []string
}

// planRetry is a push that could not be planned because of a temporary error. Only the reconcile loop uses it.
type planRetry struct {
	push  string        // cfgversion and cfgSHA; empty: no push failed
	delay time.Duration // before the next try
}

// parseError means the whole push could not be parsed.
type parseError struct{ err error }

func (e *parseError) Error() string { return "parse system_cfg: " + e.err.Error() }
func (e *parseError) Unwrap() error { return e.err }

// cfgSHA identifies the content of a push. The controller can send other content with the same cfgversion.
func cfgSHA(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// wakeForPending starts the work on a push that was pending, or on a plan that was held, when the process stopped.
func (u *unitRT) wakeForPending() {
	if _, _, ok := u.runner.Pending(); ok || u.heldID() != 0 {
		u.wakeUp()
	}
}

func (u *unitRT) reconcileLoop(ctx context.Context) {
	u.wakeForPending()
	var retry, noPush <-chan time.Time
	if u.waitsForPush() {
		noPush = time.After(u.e.tun.pushWait)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-noPush:
			if noPush = nil; u.waitsForPush() {
				if u.informState() == InformConnected {
					u.emit(EventError, "the controller has not sent the config after the start, so the WLANs are not checked: "+
						"change a setting of a WLAN in UniFi, so that it sends the config", nil)
				} else {
					noPush = time.After(u.e.tun.pushWait) // the controller does not answer
				}
			}
			continue
		case <-u.wake:
		case <-retry:
		case <-u.recovered:
			if retry == nil {
				continue
			}
		}
		if delay := u.round(ctx); delay > 0 {
			retry = time.After(delay)
		} else {
			retry = nil
		}
	}
}

// plan parses raw and asks the driver for plans. It does not write. Settings that the driver refuses go to rejected.
// An error other than a parseError is temporary.
func (u *unitRT) plan(ctx context.Context, raw string) (*planned, error) {
	if err := u.loadCaps(ctx); err != nil {
		return nil, err
	}
	// The gate decides with this value, so it must be what the device uses now.
	if err := u.loadMgmtVLAN(ctx, u.sys); err != nil {
		return nil, err
	}
	uc := *u.uc.Load()
	parse := class.ParseSystemCfg
	if u.wireless() {
		parse = class.ParseWirelessCfg
		uc.Country = u.wsnap.Load().GetConfig().GetCountry()
	}
	parsed, err := parse(raw, uc)
	if err != nil {
		return nil, &parseError{err}
	}
	out := &planned{ps: &planSet{caps: u.caps()}, rejected: slices.Clone(parsed.Rejected), unhandled: parsed.Unhandled}
	if parsed.Switch != nil {
		if class.NeedsCurrentPorts(parsed.Switch, uc) {
			snap, err := u.readPorts(ctx)
			if err != nil {
				return nil, fmt.Errorf("read the ports: %w", u.t.maskErr(err))
			}
			out.rejected = append(out.rejected, class.KeepClosed(parsed.Switch, snap, uc)...)
		}
		pctx, cancel := context.WithTimeout(ctx, u.e.tun.applyTimeout)
		p, err := u.sw.PlanPorts(pctx, u.index, parsed.Switch)
		cancel()
		if refused, ok := driver.Refused(err); ok {
			out.ps.swRefused = true
			out.rejected = append(out.rejected, class.CommitError{Key: "switch", Message: u.t.mask(refused.Reason)})
		} else if err != nil {
			return nil, fmt.Errorf("plan ports: %w", u.t.maskErr(err))
		} else {
			out.ps.sw = p
		}
	}
	out.ps.noWifi = u.wireless() && parsed.Wireless == nil
	if parsed.Wireless != nil {
		// Before the driver gets them: its errors and log lines must not show a passphrase.
		u.e.addPushSecrets(raw, parsed.Wireless)
		p, accepted, refused, err := u.planWireless(ctx, parsed.Wireless)
		if err != nil {
			return nil, fmt.Errorf("plan wireless: %w", u.t.maskErr(err))
		}
		out.ps.wl, out.ps.wifi, out.ps.noWifi = p, accepted, accepted == nil
		out.rejected = append(out.rejected, refused...)
	}
	if parsed.System != nil {
		if u.sys == nil {
			// The controller always pushes NTP, timezone and syslog keys. A target without a
			// system facet accepts them as no-ops, so they never make a plan or a commit error.
			// Only a management VLAN other than the current one (or 1) is a real request.
			if mv := parsed.System.GetMgmtVlan(); mv != 0 && mv != 1 && mv != uc.MgmtVLAN {
				out.rejected = append(out.rejected, class.CommitError{
					Key:     "switch.managementvlan",
					Message: fmt.Sprintf("this target cannot change the management VLAN (requested %d)", mv),
				})
			}
		} else {
			desired := parsed.System
			if mv := desired.GetMgmtVlan(); out.ps.swRefused && mv != 0 && mv != uc.MgmtVLAN {
				// The ports do not carry the new VLAN, so this change alone would cut the management path.
				desired.MgmtVlan = 0
				out.rejected = append(out.rejected, class.CommitError{
					Key: systemKey("mgmt_vlan"), Message: "not changed, because the port settings of the same push were refused",
				})
			}
			var refused []class.CommitError
			if out.ps.sys, refused, err = u.planSystem(ctx, desired, uc.MgmtVLAN); err != nil {
				return nil, fmt.Errorf("plan system: %w", u.t.maskErr(err))
			}
			out.rejected = append(out.rejected, refused...)
		}
	}
	out.ps.changes = slices.Concat(out.ps.sw.GetChanges(), out.ps.wl.GetChanges(), out.ps.sys.GetChanges())
	if u.wireless() {
		out.ps.changes = u.t.maskChanges(out.ps.changes)
	}
	out.ps.changes = validChanges(out.ps.changes)
	return out, nil
}

// readPorts reads the ports from the device. The last snapshot can be older than the last apply.
func (u *unitRT) readPorts(ctx context.Context) (*modelv1.SwitchSnapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, u.e.tun.collectTimeout)
	defer cancel()
	return u.sw.CollectPorts(ctx, u.index)
}

// planSystem asks the driver for a plan of the settings in desired. It leaves out the ones that the driver refuses and
// asks again, until the driver accepts the rest or nothing is left. Each round has fewer settings. mgmtVLAN is the
// current management VLAN. It changes desired.
func (u *unitRT) planSystem(ctx context.Context, desired *modelv1.SystemConfig, mgmtVLAN int32) (*modelv1.SystemPlan, []class.CommitError, error) {
	// All rounds share one timeout, so that tuning.stopTimeout stays a limit. The ports have their own one.
	ctx, cancel := context.WithTimeout(ctx, u.e.tun.applyTimeout)
	defer cancel()
	var rejected []class.CommitError
	m := desired.ProtoReflect()
	fields := m.Descriptor().Fields()
	for {
		var set []protoreflect.FieldDescriptor
		for i := range fields.Len() {
			if fd := fields.Get(i); m.Has(fd) {
				set = append(set, fd)
			}
		}
		if len(set) == 0 {
			return nil, rejected, nil // a setting without a value is not managed
		}
		p, err := u.sys.PlanSystem(ctx, u.index, desired)
		if err == nil {
			return p, rejected, nil
		}
		r, ok := driver.Refused(err)
		if !ok {
			return nil, nil, err
		}
		if fd := fields.ByName(protoreflect.Name(r.Setting)); fd != nil && m.Has(fd) {
			set = []protoreflect.FieldDescriptor{fd}
		}
		for _, fd := range set {
			// The controller sends the management VLAN in each push. The current one is not a request.
			if fd.Name() != "mgmt_vlan" || desired.GetMgmtVlan() != mgmtVLAN {
				rejected = append(rejected, class.CommitError{Key: systemKey(string(fd.Name())), Message: u.t.mask(r.Reason)})
			}
			m.Clear(fd)
		}
	}
}

// planFailed notes a temporary error for a push and sets the delay before the next try. Only the first failure of a
// push makes an event. It returns false when there is no next try, because the unit stops.
func (u *unitRT) planFailed(ctx context.Context, ver, raw string, err error) (retry bool) {
	if ctx.Err() != nil {
		return false
	}
	push := ver + "/" + cfgSHA(raw)
	if u.retry.push == push {
		u.retry.delay = min(2*u.retry.delay, u.e.tun.retryDelayMax)
	} else {
		u.retry = planRetry{push: push, delay: min(u.e.tun.retryDelay, u.e.tun.retryDelayMax)}
		u.emit(EventError, "planning the config push failed, trying again until it works: "+err.Error(), map[string]any{"cfgversion": ver})
	}
	u.log.Warn("planning failed, will retry", "error", err, "retry_in", u.retry.delay.String())
	return true
}

// round is one round of the loop: the pending config push, if any, and then the WLAN changes that failed. It returns the
// delay before the next round, 0 when nothing is left.
func (u *unitRT) round(ctx context.Context) time.Duration {
	var push time.Duration
	if u.reconcile(ctx) {
		push = u.retry.delay
	}
	fix := u.fixWifi(ctx)
	if push == 0 || fix == 0 {
		return max(push, fix)
	}
	return min(push, fix)
}

// reconcile handles the pending config push, if any. It returns true when it should be tried again after u.retry.delay.
func (u *unitRT) reconcile(ctx context.Context) (retry bool) {
	u.applyMu.Lock()
	defer u.applyMu.Unlock()
	defer func() {
		if !retry {
			u.retry = planRetry{}
		} else if u.retry.delay == 0 { // a store error and not a planning error
			u.retry.delay = min(u.e.tun.retryDelay, u.e.tun.retryDelayMax)
		}
	}()
	if u.stopped {
		return false
	}
	if u.finishUnsaved() != nil {
		u.retry = planRetry{} // the delay grows only for planning errors
		return true
	}
	adoption := u.adoptionNow()
	ver, raw, ok := u.runner.Pending()
	if !ok {
		if u.heldID() == 0 || u.waitsForPush() {
			return false
		}
		return u.supersedeHeld(ctx, "the controller went back to the applied config") != nil
	}
	pl, err := u.plan(ctx, raw)
	if u.adoptionNow() != adoption {
		return false // onForgotten starts the work on the next push
	}
	if err != nil {
		var pe *parseError
		if errors.As(err, &pe) {
			return u.rejectWhole(ctx, ver, raw, err) != nil
		}
		return u.planFailed(ctx, ver, raw, err)
	}
	u.noteUnhandled(ctx, pl.unhandled)

	ps := pl.ps
	if len(ps.changes) == 0 {
		if u.supersedeHeld(ctx, "the newest push needs no changes") != nil {
			return true
		}
		u.fix = nil
		u.setCommitErrors(pl.rejected)
		// An access point often gets its first WLAN some time after the adoption. That first change must still be held.
		if ps.isFirstPush() && !u.wireless() {
			u.markFirstPush(adoption)
		}
		if err := u.runner.MarkApplied(ver, raw); err != nil {
			u.log.Warn("mark applied failed", "error", err)
		}
		// No plan is stored for this push, so the event is the only place where an admin sees refused settings.
		msg, data := "config push needs no changes", map[string]any{"cfgversion": ver, "changes": 0}
		if len(pl.rejected) > 0 {
			names, refused := make([]string, 0, len(pl.rejected)), make([]map[string]any, 0, len(pl.rejected))
			for _, e := range pl.rejected {
				names = append(names, e.Key)
				// Not "key": the admin API masks fields with that name.
				refused = append(refused, map[string]any{"setting": e.Key, "message": e.Message})
			}
			msg += ", refused: " + strings.Join(names, ", ")
			data["refused"] = refused
		}
		u.emit(EventPlanApplied, msg, data)
		u.runner.Kick()
		return false
	}

	hold, reasons := u.checkGate(ctx, ps)
	if !hold {
		// A plan that waits for approval stays held, also when an edit or a restart changed the gate.
		waiting, ok, err := u.waitingPlan(ctx, ver, cfgSHA(raw))
		if err != nil {
			return u.planFailed(ctx, ver, raw, fmt.Errorf("read the held plan: %w", err))
		}
		if ok {
			hold, reasons = true, waiting.GateReasons
		}
	}
	if hold {
		if err := u.holdPlan(ctx, ver, cfgSHA(raw), ps, pl.rejected, reasons); err != nil {
			return u.planFailed(ctx, ver, raw, fmt.Errorf("store the held plan: %w", err))
		}
		return false
	}
	if u.supersedeHeld(ctx, "a newer push replaced it") != nil {
		return true
	}
	if ctx.Err() != nil {
		return false // the engine stops: the next start plans the push again
	}
	p := store.Plan{UnitID: u.id, CfgVersion: ver, SystemCfgSHA256: cfgSHA(raw), Changes: ps.changes, GateReasons: reasons}
	err = u.apply(p, raw, ps, pl.rejected, "auto", adoption)
	if err != nil && u.unsaved == nil && !errors.Is(err, ErrStalePlan) {
		return u.planFailed(ctx, ver, raw, err) // the apply did not start
	}
	u.retry = planRetry{}
	return err != nil
}

// checkGate returns whether the gate holds a plan now, and why.
func (u *unitRT) checkGate(ctx context.Context, ps *planSet) (hold bool, reasons []string) {
	uc := *u.uc.Load()
	u.mu.RLock()
	first := !u.firstPush
	u.mu.RUnlock()
	in := gate.Input{Switch: ps.sw, Wireless: ps.wl, System: ps.sys, FirstPush: first, MgmtVLAN: uc.MgmtVLAN}
	if gate.NeedsPorts(ps.sw) {
		if snap, err := u.readPorts(ctx); err != nil { // the ports stay unknown: the gate holds the plan
			u.log.Warn("reading the ports for the safety gate failed", "error", u.t.maskErr(err))
		} else {
			in.Ports = snap.GetConfig().GetPorts()
		}
	}
	dec := gate.Evaluate(u.gateCfg, in)
	reasons = make([]string, 0, len(dec.Reasons))
	for _, r := range dec.Reasons {
		reasons = append(reasons, string(r))
	}
	return dec.Hold, reasons
}

// holdPlan stores a held plan. A held plan for the same push is kept as it is when it shows the same to an admin: the
// changes with their old values, and the reasons. Other content gets its own plan, also when the changes are the same:
// approve accepts only the content of the plan. After an error the caller must try again, because an older plan can still
// be held.
func (u *unitRT) holdPlan(ctx context.Context, ver, sha string, ps *planSet, rejected []class.CommitError, reasons []string) error {
	old, err := u.e.st.ListPlans(ctx, store.PlanFilter{Status: store.PlanHeld, UnitID: u.id})
	if err != nil {
		return err
	}
	h := &heldPlan{cfgver: ver, sha: sha, ps: ps, rejected: rejected, reasons: reasons}
	// The store and not the memory tells which plan is held: after a restart the memory is empty.
	kept := slices.IndexFunc(old, func(p store.Plan) bool {
		return p.CfgVersion == ver && p.SystemCfgSHA256 == sha && sameView(p.Changes, ps.changes) && slices.Equal(p.GateReasons, reasons)
	})
	if kept >= 0 {
		h.id = old[kept].ID
		// The driver can refuse other settings now, for example after a restart.
		if errs := toStoreErrors(rejected); !slices.Equal(old[kept].CommitErrors, errs) {
			if err := u.e.st.SetPlanCommitErrors(ctx, h.id, errs); err != nil {
				return err
			}
		}
		old = slices.Delete(old, kept, kept+1)
	} else {
		// The new plan is stored before the old one is dropped: after an error the old plan still holds its push.
		p, err := u.e.st.CreatePlan(ctx, store.Plan{
			UnitID: u.id, CfgVersion: ver, SystemCfgSHA256: sha, Changes: ps.changes, GateReasons: reasons,
			Status: store.PlanHeld, CommitErrors: toStoreErrors(rejected),
		})
		if err != nil {
			return err
		}
		h.id = p.ID
	}
	u.held = h
	why := "a newer push replaced it"
	if len(old) > 0 && old[0].CfgVersion == ver && old[0].SystemCfgSHA256 == sha {
		why = "the same push has a new plan, because the config or the device changed"
	}
	err = u.supersedePlans(ctx, old, why)
	u.setHeldID(h.id) // now, so that the unit does not show the new plan while the old one is still held
	if kept < 0 {
		u.emit(EventPlanHeld, fmt.Sprintf("config push held for approval (%d changes): %v", len(ps.changes), reasons),
			map[string]any{"plan_id": h.id, "cfgversion": ver, "changes": len(ps.changes), "reasons": reasons})
	}
	return err
}

// waitsForPush reports whether an access point has no config since the start, because the database never has it. The
// controller sends it again. Until then nothing tells what the controller wants, so a held plan stays held.
func (u *unitRT) waitsForPush() bool {
	_, _, pending := u.runner.Pending()
	return u.wireless() && !pending && u.runner.Adopted() && u.runner.SessionState().SystemCfg == ""
}

func (u *unitRT) adoptionNow() int {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.adoption
}

func (u *unitRT) heldID() int64 {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.heldPlanID
}

func (u *unitRT) setHeldID(id int64) {
	u.mu.Lock()
	u.heldPlanID = id
	u.mu.Unlock()
}

// supersedeHeld marks held plans of the unit as superseded. After an error the plans are still held, so the caller must
// not go on with another push.
func (u *unitRT) supersedeHeld(ctx context.Context, why string) error {
	n, err := u.e.st.SupersedeHeld(ctx, u.id)
	if err != nil {
		u.log.Warn("supersede held plans failed", "error", err)
		return err
	}
	had := u.held != nil
	u.held = nil
	u.setHeldID(0)
	if n > 0 || had {
		u.emit(EventPlanSuperseded, "held plan superseded: "+why, map[string]any{"count": n})
	}
	return nil
}

// approve applies a held plan on request of a user. ctx is the one of the request: its end stops only the steps before the
// first write.
func (u *unitRT) approve(ctx context.Context, p store.Plan, user string) error {
	u.applyMu.Lock()
	defer u.applyMu.Unlock()
	if u.stopped {
		if u.e.quit.Err() != nil {
			return errStopping
		}
		return errRestarting
	}
	u.mu.RLock()
	r := u.runner
	u.mu.RUnlock()
	if r == nil {
		return fmt.Errorf("core: unit %s is not ready (target not open yet)", u.id)
	}
	if err := u.finishUnsaved(); err != nil {
		return err
	}
	adoption := u.adoptionNow()
	cur, err := u.e.st.GetPlan(ctx, p.ID)
	if err != nil {
		return fmt.Errorf("core: approve plan %d: %w", p.ID, err)
	}
	if cur.Status != store.PlanHeld {
		return fmt.Errorf("core: plan %d is %s, not held: %w", p.ID, cur.Status, store.ErrConflict)
	}
	ver, raw, ok := r.Pending()
	if !ok || ver != cur.CfgVersion || cfgSHA(raw) != cur.SystemCfgSHA256 {
		u.wakeUp() // plan the pending push now
		return fmt.Errorf("%w: the controller has pushed another config since", ErrStalePlan)
	}
	h := u.held
	if h != nil && h.id == cur.ID {
		if err := u.loadCaps(ctx); err != nil {
			return fmt.Errorf("core: approve plan %d: %w", p.ID, err)
		}
		if !proto.Equal(h.ps.caps, u.caps()) {
			// Another version of the driver runs now, and it can read the plan in another way.
			u.wakeUp()
			return fmt.Errorf("%w: the capabilities of the driver changed since the plan was made", ErrStalePlan)
		}
	}
	if h == nil || h.id != cur.ID || u.wireless() {
		// The plan was loaded from the database after a restart or an edit: plan again and compare. The admin must have seen
		// the state of the device and all reasons of the gate. A looser gate can have fewer reasons now.
		// For an access point always: the config of the device can have changed since, for example by a write that has
		// nothing to do with this plan. The driver then writes no old plan, and a failed radio change is not tried again.
		pl, err := u.plan(ctx, raw)
		if err != nil {
			return fmt.Errorf("core: plan again: %w", err)
		}
		_, reasons := u.checkGate(ctx, pl.ps)
		unseen := func(r string) bool { return !slices.Contains(cur.GateReasons, r) }
		if !sameView(pl.ps.changes, cur.Changes) || slices.ContainsFunc(reasons, unseen) {
			u.wakeUp() // makes the new plan
			return fmt.Errorf("%w: the config or the device changed since the plan was made", ErrStalePlan)
		}
		h = &heldPlan{id: cur.ID, cfgver: ver, sha: cur.SystemCfgSHA256, ps: pl.ps, rejected: pl.rejected}
	}
	if u.e.quit.Err() != nil {
		return errStopping
	}
	if err := ctx.Err(); err != nil { // the request has ended
		return fmt.Errorf("core: approve plan %d: %w", p.ID, err)
	}
	cur.Changes = h.ps.changes
	if err := u.apply(cur, raw, h.ps, h.rejected, user, adoption); err != nil {
		u.wakeUp() // save it again later
		return err
	}
	return nil
}

// apply writes a plan to the device and records the result. raw is the system_cfg of the plan. p is the held plan that a
// user approved, or a new one without an ID for an automatic apply. After an error the caller must arrange another round
// of the reconciler.
func (u *unitRT) apply(p store.Plan, raw string, ps *planSet, rejected []class.CommitError, by string, adoption int) error {
	err := finform.ErrNotPending // the controller forgot the unit since: this push is not the one of the new adoption
	if u.adoptionNow() == adoption {
		err = u.runner.StartWrite(p.CfgVersion, raw)
	}
	if errors.Is(err, finform.ErrNotPending) {
		return fmt.Errorf("%w: the controller has pushed another config since", ErrStalePlan)
	}
	if err != nil {
		u.log.Warn("the apply does not start", "error", err)
		return fmt.Errorf("core: the apply does not start: %w", err)
	}
	return u.conclude(p, raw, ps, u.execute(ps), rejected, by, adoption)
}

// execute applies the plans to the device. A hard driver error fails every change of that plan. It has its own time limit
// and does not end with a request.
func (u *unitRT) execute(ps *planSet) *modelv1.ApplyResult {
	actx, cancel := context.WithTimeout(u.e.applyCtx, u.e.tun.applyTimeout)
	defer cancel()
	out := &modelv1.ApplyResult{}
	add := func(r *modelv1.ApplyResult, err error, n, offset int) {
		if err != nil {
			for i := range n {
				out.Results = append(out.Results, &modelv1.ChangeResult{ChangeIndex: int32(offset + i), Error: validText(u.t.mask(err.Error()))})
			}
			return
		}
		for _, cr := range r.GetResults() {
			out.Results = append(out.Results, &modelv1.ChangeResult{
				ChangeIndex: cr.GetChangeIndex() + int32(offset), Ok: cr.GetOk(), Error: validText(u.t.mask(cr.GetError())),
			})
		}
	}
	nsw := len(ps.sw.GetChanges())
	if nsw > 0 {
		r, err := u.sw.ApplyPorts(actx, u.index, ps.sw)
		add(r, err, nsw, 0)
	}
	nwl := len(ps.wl.GetChanges())
	if nwl > 0 {
		r, err := u.wifi.ApplyWireless(actx, u.index, ps.wl)
		add(r, err, nwl, nsw)
		// A WLAN can still have its old settings when the driver says nothing about its change.
		for i := nsw; i < nsw+nwl; i++ {
			if !slices.ContainsFunc(out.Results, func(cr *modelv1.ChangeResult) bool { return cr.GetChangeIndex() == int32(i) }) {
				out.Results = append(out.Results, &modelv1.ChangeResult{ChangeIndex: int32(i), Error: "the driver gave no result for this change"})
			}
		}
	}
	if n := len(ps.sys.GetChanges()); n > 0 {
		r, err := u.sys.ApplySystem(actx, u.index, ps.sys)
		add(r, err, n, nsw+nwl)
	}
	if err := u.loadMgmtVLAN(u.e.applyCtx, u.sys); err != nil {
		u.log.Warn("reading the management VLAN after the apply failed", "error", err)
	}
	return out
}

// validText makes a text of a driver storable: protobuf refuses a string that is not UTF-8, on every try.
func validText(s string) string { return strings.ToValidUTF8(s, "?") }

func validChanges(changes []*modelv1.Change) []*modelv1.Change {
	for _, c := range changes {
		c.Field, c.OldValue, c.NewValue = validText(c.GetField()), validText(c.GetOldValue()), validText(c.GetNewValue())
		for i, tag := range c.GetTags() {
			c.Tags[i] = validText(tag)
		}
	}
	return changes
}

// conclude records the result of an applied plan and reports the push as done. The parameters are the ones of apply. After
// an error the result is not saved yet.
func (u *unitRT) conclude(p store.Plan, raw string, ps *planSet, res *modelv1.ApplyResult, rejected []class.CommitError, by string, adoption int) error {
	o := &outcome{plan: p, raw: raw, errs: slices.Clone(rejected), firstPush: ps.isFirstPush(), adoption: adoption}
	for _, cr := range res.GetResults() {
		if cr.GetOk() {
			continue
		}
		o.failed++
		if i := int(cr.GetChangeIndex()); i >= 0 && i < len(p.Changes) {
			o.errs = append(o.errs, class.CommitError{Key: u.changeKey(p.Changes[i]), Message: u.lagPrefix(p.Changes[i]) + cr.GetError()})
		}
	}
	o.interrupted = o.failed > 0 && u.e.applyCtx.Err() != nil
	if !o.interrupted { // else the next start plans the push again
		o.fix = newWifiFix(ps, res)
	}
	switch {
	case o.failed > 0:
		o.plan.Status = store.PlanFailed
	case p.ID == 0:
		o.plan.Status = store.PlanAutoApplied
	default:
		o.plan.Status = store.PlanApplied
	}
	o.plan.DecidedBy, o.plan.DecidedAt = by, u.e.tun.now()
	o.plan.Result, o.plan.CommitErrors = res, toStoreErrors(o.errs)
	return u.finish(o)
}

// finish saves an outcome. Only then it marks the push as applied: a push must never be applied with a plan that is still
// held. An outcome that cannot be saved is kept, and nothing else happens with the unit before it is saved.
func (u *unitRT) finish(o *outcome) error {
	if err := u.saveOutcome(o); err != nil {
		u.log.Warn("saving the result of an apply failed, will retry", "plan_id", o.plan.ID, "status", o.plan.Status, "error", err)
		if u.unsaved == nil {
			u.unsaved = o
			u.emit(EventError, "saving the result of an apply failed, will retry: "+err.Error(), map[string]any{"cfgversion": o.plan.CfgVersion})
		}
		return fmt.Errorf("core: the last apply has ended, but its result is not saved yet: %w", err)
	}
	u.unsaved = nil
	u.held = nil
	u.setHeldID(0)
	same := u.adoptionNow() == o.adoption
	if same {
		u.setCommitErrors(o.errs)
		if o.failed == 0 && o.firstPush {
			u.markFirstPush(o.adoption)
		}
	}
	u.mu.RLock()
	r := u.runner
	u.mu.RUnlock()
	if r != nil { // nil: the target restarted and did not open yet. The push stays pending and is planned again
		if err := r.MarkWritten(o.plan.CfgVersion, o.raw, same && !o.interrupted); err != nil {
			u.log.Warn("mark applied failed", "plan_id", o.plan.ID, "error", err)
		}
		if u.fix = nil; same && o.fix != nil {
			u.fix = o.fix
			u.wakeUp()
		}
		defer r.Kick()
	}
	changes, by := len(o.plan.Changes), o.plan.DecidedBy
	data := map[string]any{"plan_id": o.plan.ID, "cfgversion": o.plan.CfgVersion, "changes": changes, "failed": o.failed, "by": by}
	switch {
	case o.interrupted:
		u.emit(EventPlanFailed, fmt.Sprintf("config push interrupted by the shutdown with %d failed changes", o.failed), data)
	case o.failed > 0:
		u.emit(EventPlanFailed, fmt.Sprintf("config push applied with %d failed changes", o.failed), data)
	default:
		u.emit(EventPlanApplied, fmt.Sprintf("config push applied (%d changes) by %s", changes, by), data)
	}
	u.collectSoon()
	return nil
}

func (u *unitRT) saveOutcome(o *outcome) error {
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()
	if o.plan.ID == 0 {
		p, err := u.e.st.CreatePlan(ctx, o.plan)
		if err == nil {
			o.plan.ID = p.ID
		}
		return err
	}
	if err := u.e.st.SetPlanStatus(ctx, o.plan.ID, o.plan.Status, o.plan.DecidedBy, o.plan.Result); err != nil {
		return err
	}
	if err := u.e.st.SetPlanCommitErrors(ctx, o.plan.ID, o.plan.CommitErrors); err != nil {
		return err
	}
	// Another plan can only still be held here when superseding it failed before.
	n, err := u.e.st.SupersedeHeld(ctx, u.id)
	if n > 0 {
		u.emit(EventPlanSuperseded, "held plan superseded: a newer push replaced it", map[string]any{"count": n})
	}
	return err
}

// finishUnsaved tries again to save the result of the last apply, if it is not saved yet.
func (u *unitRT) finishUnsaved() error {
	if u.unsaved == nil {
		return nil
	}
	return u.finish(u.unsaved)
}

// saveUnsaved is the last try, when the target has stopped. ReplaceTarget gives a result that is still not saved to the
// next runtime of the unit; after a shutdown there is none.
func (u *unitRT) saveUnsaved() {
	u.applyMu.Lock()
	defer u.applyMu.Unlock()
	if u.finishUnsaved() != nil {
		p := u.unsaved.plan
		u.log.Error("the result of an apply is not saved, a shutdown loses it", "plan_id", p.ID, "status", p.Status, "cfgversion", p.CfgVersion, "by", p.DecidedBy)
	}
}

// rejectWhole answers a push that cannot be parsed: report it as a commit error and stop the resend.
func (u *unitRT) rejectWhole(ctx context.Context, ver, raw string, err error) error {
	u.log.Warn("config push rejected", "error", err)
	if serr := u.supersedeHeld(ctx, "the newest push could not be parsed"); serr != nil {
		return serr
	}
	u.setCommitErrors([]class.CommitError{{Key: "system_cfg", Message: err.Error()}})
	if merr := u.runner.MarkApplied(ver, raw); merr != nil {
		u.log.Warn("mark applied failed", "error", merr)
	}
	u.emit(EventError, "config push rejected: "+err.Error(), map[string]any{"cfgversion": ver})
	u.runner.Kick()
	return nil
}

// markFirstPush notes that a push of this adoption is on the device. It does nothing after a forget.
func (u *unitRT) markFirstPush(adoption int) {
	u.mu.Lock()
	changed := !u.firstPush && u.adoption == adoption
	u.firstPush = u.firstPush || changed
	u.mu.Unlock()
	if changed {
		u.persistRuntime()
	}
}

func (u *unitRT) setCommitErrors(errs []class.CommitError) {
	if len(errs) == 0 {
		u.commit.Store(nil)
		return
	}
	u.commit.Store(&errs)
}

// noteUnhandled counts keys no class module handles and reports each key once.
func (u *unitRT) noteUnhandled(ctx context.Context, keys []string) {
	for _, k := range keys {
		if err := u.e.st.TouchUnhandledKey(ctx, u.id, k, u.e.tun.now()); err != nil {
			u.log.Warn("saving an unhandled key failed", "error", err)
		}
		if !u.unhandledSeen[k] {
			u.unhandledSeen[k] = true
			u.emit(EventUnhandledKey, "system_cfg key not handled: "+k, map[string]any{"key": k})
		}
	}
}

// unifiPort maps a device port back to the UniFi port.
func (u *unitRT) unifiPort(devPort int32) int32 {
	u.mu.RLock()
	defer u.mu.RUnlock()
	for uni, dev := range u.portMap.ToDevice {
		if dev == devPort {
			return uni
		}
	}
	return devPort
}

// lagPorts returns the ports of the LAG that a LAG change makes, or of the one that it removes: in UniFi and on the device.
func (u *unitRT) lagPorts(c *modelv1.Change) (unifi, dev []int32) {
	value := c.GetNewValue()
	if value == diff.NoLAG {
		value = c.GetOldValue()
	}
	dev, _ = diff.LAGPorts(&modelv1.Change{OldValue: diff.NoLAG, NewValue: value})
	for _, p := range dev {
		unifi = append(unifi, u.unifiPort(p))
	}
	slices.Sort(unifi)
	return unifi, dev
}

// lagPrefix is the start of the error of a LAG change. The driver knows only the ports of the device, so it tells the UniFi
// ports when they have other numbers.
func (u *unitRT) lagPrefix(c *modelv1.Change) string {
	unifi, dev := u.lagPorts(c)
	if c.GetKind() != modelv1.ChangeKind_CHANGE_KIND_LAG || slices.Equal(unifi, dev) {
		return ""
	}
	list := func(ports []int32) string { return strings.ReplaceAll(strings.Trim(fmt.Sprint(ports), "[]"), " ", ",") }
	return fmt.Sprintf("aggregate of the UniFi ports %s (ports %s of the device): ", list(unifi), list(dev))
}

// changeKey names the UniFi system_cfg key a change came from, as well as it can be told.
func (u *unitRT) changeKey(c *modelv1.Change) string {
	switch {
	case c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_WIFI_COUNTRY:
		return "radio.countrycode"
	case c.GetWlan() != "":
		return fmt.Sprintf("wireless.%s.%s", c.GetWlan(), c.GetField())
	case c.GetRadio() != 0:
		return fmt.Sprintf("radio.%s.%s", u.radioName(c.GetRadio()), c.GetField())
	}
	port := u.unifiPort(c.GetPort())
	switch c.GetKind() {
	case modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE, modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE:
		return fmt.Sprintf("switch.vlan.%d", c.GetVlan())
	case modelv1.ChangeKind_CHANGE_KIND_PORT_PVID:
		return fmt.Sprintf("switch.port.%d.pvid", port)
	case modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP:
		return fmt.Sprintf("switch.port.%d.vlan", port)
	case modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE:
		return fmt.Sprintf("switch.port.%d.status", port)
	case modelv1.ChangeKind_CHANGE_KIND_PORT_SPEED:
		return fmt.Sprintf("switch.port.%d.speed", port)
	case modelv1.ChangeKind_CHANGE_KIND_PORT_NAME:
		return fmt.Sprintf("switch.port.%d.name", port)
	case modelv1.ChangeKind_CHANGE_KIND_MIRROR:
		return "switch.mirror"
	case modelv1.ChangeKind_CHANGE_KIND_LAG:
		if ports, _ := u.lagPorts(c); len(ports) > 0 {
			port = ports[0]
		}
		return fmt.Sprintf("switch.port.%d.lag", port)
	case modelv1.ChangeKind_CHANGE_KIND_SYSTEM_MGMT_VLAN:
		return systemKey("mgmt_vlan")
	}
	if c.GetPort() > 0 {
		return fmt.Sprintf("switch.port.%d", port)
	}
	return systemKey(c.GetField())
}

// systemKey names the UniFi system_cfg key of a SystemConfig field.
func systemKey(field string) string {
	switch field {
	case "mgmt_vlan":
		return "switch.managementvlan"
	case "ntp_servers":
		return "ntpclient"
	case "timezone":
		return "system.timezone"
	case "syslog_hosts":
		return "syslog.remote"
	}
	return "system"
}

func toStoreErrors(errs []class.CommitError) []store.CommitError {
	out := make([]store.CommitError, 0, len(errs))
	for _, e := range errs {
		out = append(out, store.CommitError{Key: e.Key, Message: e.Message})
	}
	return out
}

// sameChanges reports whether two change lists describe the same work.
func sameChanges(a, b []*modelv1.Change) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.GetKind() != y.GetKind() || x.GetPort() != y.GetPort() || x.GetVlan() != y.GetVlan() ||
			x.GetRadio() != y.GetRadio() || x.GetWlan() != y.GetWlan() ||
			x.GetField() != y.GetField() || x.GetNewValue() != y.GetNewValue() {
			return false
		}
	}
	return true
}

// sameView reports whether two change lists are the same work on the same device state.
func sameView(a, b []*modelv1.Change) bool {
	return sameChanges(a, b) && slices.EqualFunc(a, b, func(x, y *modelv1.Change) bool {
		return x.GetOldValue() == y.GetOldValue()
	})
}
