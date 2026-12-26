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

	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/dusansimic/unibridge/internal/class"
	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/gate"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/store"
)

// planSet is the driver plans for one config push. Result indexes refer to changes:
// the switch changes first, then the system changes.
type planSet struct {
	sw      *modelv1.SwitchPlan
	sys     *modelv1.SystemPlan
	changes []*modelv1.Change
	// swRefused: the driver refused the port settings of the push. The push does not count as the first push then,
	// because the next one can bring all port changes.
	swRefused bool
}

// heldPlan is a plan that waits for approval. It lives in memory next to its database row.
type heldPlan struct {
	id       int64
	cfgver   string
	sha      string // cfgSHA of the system_cfg
	ps       *planSet
	rejected []class.CommitError
	reasons  []string
}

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

// wakeForPending starts the planning of a push that was pending when the process stopped.
func (u *unitRT) wakeForPending() {
	if _, _, ok := u.runner.Pending(); ok {
		u.wakeUp()
	}
}

func (u *unitRT) reconcileLoop(ctx context.Context) {
	u.wakeForPending()
	var retry <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-u.wake:
		case <-retry:
		case <-u.recovered:
			if retry == nil {
				continue
			}
		}
		if u.reconcile(ctx) {
			retry = time.After(u.retry.delay)
		} else {
			retry = nil
		}
	}
}

// plan parses raw and asks the driver for plans. It does not write. Settings that the driver refuses go to rejected.
// An error other than a parseError is temporary.
func (u *unitRT) plan(ctx context.Context, raw string) (*planned, error) {
	// The gate decides with this value, so it must be what the device uses now.
	if err := u.loadMgmtVLAN(ctx, u.sys); err != nil {
		return nil, err
	}
	uc := *u.uc.Load()
	parsed, err := class.ParseSystemCfg(raw, uc)
	if err != nil {
		return nil, &parseError{err}
	}
	out := &planned{ps: &planSet{}, rejected: slices.Clone(parsed.Rejected), unhandled: parsed.Unhandled}
	if parsed.Switch != nil {
		if u.sw == nil {
			out.rejected = append(out.rejected, class.CommitError{Key: "switch", Message: "this target has no switch support"})
		} else {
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
	out.ps.changes = append(slices.Clone(out.ps.sw.GetChanges()), out.ps.sys.GetChanges()...)
	return out, nil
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
// push makes an event.
func (u *unitRT) planFailed(ver, raw string, err error) {
	push := ver + "/" + cfgSHA(raw)
	if u.retry.push == push {
		u.retry.delay = min(2*u.retry.delay, u.e.tun.retryDelayMax)
	} else {
		u.retry = planRetry{push: push, delay: min(u.e.tun.retryDelay, u.e.tun.retryDelayMax)}
		u.emit(EventError, "planning the config push failed, trying again until it works: "+err.Error(), map[string]any{"cfgversion": ver})
	}
	u.log.Warn("planning failed, will retry", "error", err, "retry_in", u.retry.delay.String())
}

// reconcile handles the pending config push, if any. It returns true when it should be tried again after u.retry.delay.
func (u *unitRT) reconcile(ctx context.Context) (retry bool) {
	u.applyMu.Lock()
	defer u.applyMu.Unlock()
	defer func() {
		if !retry {
			u.retry = planRetry{}
		}
	}()
	if u.stopped {
		return false
	}
	ver, raw, ok := u.runner.Pending()
	if !ok {
		return false
	}
	pl, err := u.plan(ctx, raw)
	if err != nil {
		var pe *parseError
		if errors.As(err, &pe) {
			u.rejectWhole(ctx, ver, raw, err)
			return false
		}
		if ctx.Err() != nil {
			return false
		}
		u.planFailed(ver, raw, err)
		return true
	}
	u.noteUnhandled(ctx, pl.unhandled)

	ps := pl.ps
	if len(ps.changes) == 0 {
		u.supersedeHeld(ctx, "the newest push needs no changes")
		u.setCommitErrors(pl.rejected)
		if !ps.swRefused {
			u.markFirstPush()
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

	hold, reasons := u.checkGate(ps)
	if !hold {
		// A plan that waits for approval stays held, also when an edit or a restart changed the gate.
		waiting, ok, err := u.waitingPlan(ctx, ver, cfgSHA(raw))
		if err != nil {
			u.planFailed(ver, raw, fmt.Errorf("read the held plan: %w", err))
			return true
		}
		if ok {
			hold, reasons = true, waiting.GateReasons
		}
	}
	if hold {
		u.holdPlan(ctx, ver, cfgSHA(raw), ps, pl.rejected, reasons)
		return false
	}
	u.supersedeHeld(ctx, "a newer push replaced it")
	res := u.execute(ctx, ps)
	if err := u.conclude(ctx, ver, raw, ps, res, pl.rejected, nil, "auto", reasons); err != nil {
		u.log.Warn("recording the applied plan failed", "error", err)
	}
	return false
}

// checkGate returns whether the gate holds a plan now, and why.
func (u *unitRT) checkGate(ps *planSet) (hold bool, reasons []string) {
	uc := *u.uc.Load()
	u.mu.RLock()
	first := !u.firstPush
	u.mu.RUnlock()
	dec := gate.Evaluate(u.gateCfg, gate.Input{Switch: ps.sw, System: ps.sys, FirstPush: first, MgmtVLAN: uc.MgmtVLAN})
	reasons = make([]string, 0, len(dec.Reasons))
	for _, r := range dec.Reasons {
		reasons = append(reasons, string(r))
	}
	return dec.Hold, reasons
}

// holdPlan stores a held plan. A held plan for the same push is kept as it is when it shows the same to an admin: the
// changes with their old values, and the reasons. Other content gets its own plan, also when the changes are the same:
// approve accepts only the content of the plan.
func (u *unitRT) holdPlan(ctx context.Context, ver, sha string, ps *planSet, rejected []class.CommitError, reasons []string) {
	if u.held != nil && u.held.cfgver == ver && u.held.sha == sha &&
		sameView(u.held.ps.changes, ps.changes) && slices.Equal(u.held.reasons, reasons) {
		u.held.ps, u.held.rejected = ps, rejected
		return
	}
	// After a restart the memory is empty but the database may still hold the plan.
	if u.held == nil {
		if rows, err := u.e.st.ListPlans(ctx, store.PlanFilter{Status: store.PlanHeld, UnitID: u.id}); err == nil && len(rows) == 1 &&
			rows[0].CfgVersion == ver && rows[0].SystemCfgSHA256 == sha &&
			sameView(rows[0].Changes, ps.changes) && slices.Equal(rows[0].GateReasons, reasons) {
			u.held = &heldPlan{id: rows[0].ID, cfgver: ver, sha: sha, ps: ps, rejected: rejected, reasons: reasons}
			u.setHeldID(rows[0].ID)
			return
		}
	}
	// The new plan is stored before the old one is dropped: after an error the old plan still holds its push.
	old, err := u.e.st.ListPlans(ctx, store.PlanFilter{Status: store.PlanHeld, UnitID: u.id})
	var p store.Plan
	if err == nil {
		p, err = u.e.st.CreatePlan(ctx, store.Plan{
			UnitID: u.id, CfgVersion: ver, SystemCfgSHA256: sha, Changes: ps.changes, GateReasons: reasons,
			Status: store.PlanHeld, CommitErrors: toStoreErrors(rejected),
		})
	}
	if err != nil {
		u.log.Error("storing the held plan failed", "error", err)
		u.emit(EventError, "storing the held plan failed: "+err.Error(), nil)
		return
	}
	why := "a newer push replaced it"
	if len(old) > 0 && old[0].CfgVersion == ver && old[0].SystemCfgSHA256 == sha {
		why = "the same push has a new plan, because the config or the device changed"
	}
	u.supersedePlans(ctx, old, why)
	u.held = &heldPlan{id: p.ID, cfgver: ver, sha: sha, ps: ps, rejected: rejected, reasons: reasons}
	u.setHeldID(p.ID)
	u.emit(EventPlanHeld, fmt.Sprintf("config push held for approval (%d changes): %v", len(ps.changes), reasons),
		map[string]any{"plan_id": p.ID, "cfgversion": ver, "changes": len(ps.changes), "reasons": reasons})
}

func (u *unitRT) setHeldID(id int64) {
	u.mu.Lock()
	u.heldPlanID = id
	u.mu.Unlock()
}

// supersedeHeld marks held plans of the unit as superseded.
func (u *unitRT) supersedeHeld(ctx context.Context, why string) {
	had := u.held != nil
	u.held = nil
	u.setHeldID(0)
	n, err := u.e.st.SupersedeHeld(ctx, u.id)
	if err != nil {
		u.log.Warn("supersede held plans failed", "error", err)
		return
	}
	if n > 0 || had {
		u.emit(EventPlanSuperseded, "held plan superseded: "+why, map[string]any{"count": n})
	}
}

// approve applies a held plan on request of a user.
func (u *unitRT) approve(ctx context.Context, p store.Plan, user string) error {
	u.applyMu.Lock()
	defer u.applyMu.Unlock()
	if u.stopped {
		return errRestarting
	}
	u.mu.RLock()
	r := u.runner
	u.mu.RUnlock()
	if r == nil {
		return fmt.Errorf("core: unit %s is not ready (target not open yet)", u.id)
	}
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
	if h == nil || h.id != cur.ID {
		// The plan was loaded from the database after a restart or an edit: plan again and compare. The admin must have seen
		// the state of the device and all reasons of the gate. A looser gate can have fewer reasons now.
		pl, err := u.plan(ctx, raw)
		if err != nil {
			return fmt.Errorf("core: plan again: %w", err)
		}
		_, reasons := u.checkGate(pl.ps)
		unseen := func(r string) bool { return !slices.Contains(cur.GateReasons, r) }
		if !sameView(pl.ps.changes, cur.Changes) || slices.ContainsFunc(reasons, unseen) {
			u.wakeUp() // makes the new plan
			return fmt.Errorf("%w: the config or the device changed since the plan was made", ErrStalePlan)
		}
		h = &heldPlan{id: cur.ID, cfgver: ver, sha: cur.SystemCfgSHA256, ps: pl.ps, rejected: pl.rejected}
	}
	res := u.execute(ctx, h.ps)
	return u.conclude(ctx, ver, raw, h.ps, res, h.rejected, &cur, user, nil)
}

// execute applies the plans to the device. A hard driver error fails every change of that plan.
func (u *unitRT) execute(ctx context.Context, ps *planSet) *modelv1.ApplyResult {
	actx, cancel := context.WithTimeout(ctx, u.e.tun.applyTimeout)
	defer cancel()
	out := &modelv1.ApplyResult{}
	add := func(r *modelv1.ApplyResult, err error, n, offset int) {
		if err != nil {
			for i := range n {
				out.Results = append(out.Results, &modelv1.ChangeResult{ChangeIndex: int32(offset + i), Error: u.t.mask(err.Error())})
			}
			return
		}
		for _, cr := range r.GetResults() {
			out.Results = append(out.Results, &modelv1.ChangeResult{
				ChangeIndex: cr.GetChangeIndex() + int32(offset), Ok: cr.GetOk(), Error: u.t.mask(cr.GetError()),
			})
		}
	}
	nsw := len(ps.sw.GetChanges())
	if nsw > 0 {
		r, err := u.sw.ApplyPorts(actx, u.index, ps.sw)
		add(r, err, nsw, 0)
	}
	if n := len(ps.sys.GetChanges()); n > 0 {
		r, err := u.sys.ApplySystem(actx, u.index, ps.sys)
		add(r, err, n, nsw)
	}
	if err := u.loadMgmtVLAN(ctx, u.sys); err != nil {
		u.log.Warn("reading the management VLAN after the apply failed", "error", err)
	}
	return out
}

// conclude records the result of an applied plan and reports the push as done. raw is the system_cfg of the plan.
// held is the stored plan being approved, nil for an automatic apply.
func (u *unitRT) conclude(ctx context.Context, ver, raw string, ps *planSet, res *modelv1.ApplyResult,
	rejected []class.CommitError, held *store.Plan, by string, reasons []string,
) error {
	errs := slices.Clone(rejected)
	failed := 0
	for _, cr := range res.GetResults() {
		if cr.GetOk() {
			continue
		}
		failed++
		if i := int(cr.GetChangeIndex()); i >= 0 && i < len(ps.changes) {
			errs = append(errs, class.CommitError{Key: u.changeKey(ps.changes[i]), Message: cr.GetError()})
		}
	}
	status := store.PlanApplied
	if held == nil {
		status = store.PlanAutoApplied
	}
	if failed > 0 {
		status = store.PlanFailed
	}

	var planID int64
	var storeErr error
	if held == nil {
		p, err := u.e.st.CreatePlan(ctx, store.Plan{
			UnitID: u.id, CfgVersion: ver, SystemCfgSHA256: cfgSHA(raw), Changes: ps.changes, GateReasons: reasons,
			Status: status, DecidedBy: by, DecidedAt: u.e.tun.now(), Result: res, CommitErrors: toStoreErrors(errs),
		})
		planID, storeErr = p.ID, err
	} else {
		planID = held.ID
		storeErr = u.e.st.SetPlanStatus(ctx, held.ID, status, by, res)
		if storeErr == nil {
			storeErr = u.e.st.SetPlanCommitErrors(ctx, held.ID, toStoreErrors(errs))
		}
	}

	u.held = nil
	u.setHeldID(0)
	u.setCommitErrors(errs)
	if failed == 0 && !ps.swRefused {
		u.markFirstPush()
	}
	if err := u.runner.MarkApplied(ver, raw); err != nil {
		u.log.Warn("mark applied failed", "plan_id", planID, "error", err)
	}
	data := map[string]any{"plan_id": planID, "cfgversion": ver, "changes": len(ps.changes), "failed": failed, "by": by}
	if failed > 0 {
		u.emit(EventPlanFailed, fmt.Sprintf("config push applied with %d failed changes", failed), data)
	} else {
		u.emit(EventPlanApplied, fmt.Sprintf("config push applied (%d changes) by %s", len(ps.changes), by), data)
	}
	u.collectSoon()
	u.runner.Kick()
	if storeErr != nil {
		return fmt.Errorf("core: record plan %d: %w", planID, storeErr)
	}
	return nil
}

// rejectWhole answers a push that cannot be parsed: report it as a commit error and stop the resend.
func (u *unitRT) rejectWhole(ctx context.Context, ver, raw string, err error) {
	u.log.Warn("config push rejected", "error", err)
	u.supersedeHeld(ctx, "the newest push could not be parsed")
	u.setCommitErrors([]class.CommitError{{Key: "system_cfg", Message: err.Error()}})
	if merr := u.runner.MarkApplied(ver, raw); merr != nil {
		u.log.Warn("mark applied failed", "error", merr)
	}
	u.emit(EventError, "config push rejected: "+err.Error(), map[string]any{"cfgversion": ver})
	u.runner.Kick()
}

func (u *unitRT) markFirstPush() {
	u.mu.Lock()
	changed := !u.firstPush
	u.firstPush = true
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

// changeKey names the UniFi system_cfg key a change came from, as well as it can be told.
func (u *unitRT) changeKey(c *modelv1.Change) string {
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
		return "switch.lag"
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
