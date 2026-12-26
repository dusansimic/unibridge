// SPDX-License-Identifier: BSD-2-Clause

package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"oddparts.dev/unifi-emu/catalog"

	"github.com/dusansimic/unibridge/internal/class"
	"github.com/dusansimic/unibridge/internal/config"
	"github.com/dusansimic/unibridge/internal/driver"
	finform "github.com/dusansimic/unibridge/internal/frontend/inform"
	"github.com/dusansimic/unibridge/internal/gate"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/record"
	"github.com/dusansimic/unibridge/internal/store"
)

var errWirelessUnit = errors.New("this unit is a wireless access point, unibridge does not support wireless units yet: remove it from the units of the target")

// healthSaveEvery limits how often the last inform time is written to the database.
const healthSaveEvery = 30 * time.Second

type unitRT struct {
	e    *Engine
	t    *targetRT
	cfg  *config.Unit
	prof catalog.ModelProfile
	log  *slog.Logger // with the unit, the target and the driver

	id, name       string
	index          int32
	gateCfg        gate.Config
	poll           time.Duration
	unhealthyAfter int

	// Cached state read by the inform payload provider. Never needs I/O.
	snap   atomic.Pointer[modelv1.SwitchSnapshot]
	uc     atomic.Pointer[class.UnitContext]
	commit atomic.Pointer[[]class.CommitError]

	mu          sync.RWMutex
	runner      *finform.Runner
	info        *modelv1.SwitchInfo
	sw          driver.SwitchFacet
	sys         driver.SystemFacet
	tgt         driver.Target
	driverName  string
	mac, serial string
	health      Health
	fails       int
	lastCollect time.Time
	lastInform  time.Time
	lastSaved   time.Time
	lastError   string
	heldPlanID  int64
	firstPush   bool
	adoption    int // counts the forgets: work that started before a forget must not mark anything after it
	adopted     *bool
	portMap     class.PortMap
	// sysNotOnUnit: the target has the system facet, but this unit does not list it. Set by prepare, then read only.
	sysNotOnUnit bool

	// persistMu keeps the order of the writes of the runtime state: an older state never replaces a newer one.
	persistMu sync.Mutex

	// applyMu serializes the reconciler, approvals and forget handling.
	applyMu       sync.Mutex
	stopped       bool // the target stops: nothing more is applied
	held          *heldPlan
	retry         planRetry
	unsaved       *outcome // the store does not have it yet, so its push is not marked as applied
	unhandledSeen map[string]bool

	wake       chan struct{}
	collectNow chan struct{}
	recovered  chan struct{}    // the device answers again: a push that waits for a retry is planned now
	rec        *record.Recorder // nil: the record mode is off
}

func newUnit(e *Engine, t *targetRT, cfg *config.Unit, prof catalog.ModelProfile, row store.Unit) *unitRT {
	id := config.UnitID(t.cfg.Name, cfg.Index)
	name := t.cfg.Name
	if len(t.cfg.Units) > 1 {
		name = fmt.Sprintf("%s-%d", t.cfg.Name, cfg.Index)
	}
	gc := gate.Config{Enabled: cfg.Gate.GateEnabled(), MaxPorts: cfg.Gate.MaxPorts}
	for _, r := range cfg.Gate.AutoApprove {
		gc.AutoApprove = append(gc.AutoApprove, gate.Rule(r))
	}
	u := &unitRT{
		e: e, t: t, cfg: cfg, prof: prof, log: t.log.With("unit", id), id: id, name: name, index: cfg.Index, gateCfg: gc,
		poll: t.cfg.Poll, unhealthyAfter: t.cfg.UnhealthyAfter, driverName: t.cfg.Driver,
		wake: make(chan struct{}, 1), collectNow: make(chan struct{}, 1), recovered: make(chan struct{}, 1),
		unhandledSeen: map[string]bool{},
		firstPush:     row.FirstPushDone, adopted: row.Adopted, lastInform: row.LastInformAt,
		mac: row.MAC, serial: row.Serial,
	}
	if u.fixedMAC() {
		if m, err := finform.ResolveMAC(cfg.MAC, "", t.cfg.Name, cfg.Index); err == nil {
			u.mac = m
		}
	}
	if cfg.Serial != config.Auto && cfg.Serial != "" {
		u.serial = cfg.Serial
	}
	if e.rec != nil {
		u.rec = e.rec.Unit(fmt.Sprintf("%s-%d", t.cfg.Name, cfg.Index), "unit", id, "target", t.cfg.Name, "driver", t.cfg.Driver)
	}
	return u
}

// fixedMAC reports whether the config gives the MAC.
func (u *unitRT) fixedMAC() bool { return u.cfg.MAC != "" && u.cfg.MAC != config.Auto }

func (u *unitRT) emit(kind, msg string, data map[string]any) {
	attrs := []any{"kind", kind, "message", msg}
	for _, k := range []string{"plan_id", "by"} { // by: the user who approved the plan
		if v, ok := data[k]; ok {
			attrs = append(attrs, k, v)
		}
	}
	u.log.Info("event", attrs...)
	u.e.bus.emit(u.id, kind, msg, data)
}

func (u *unitRT) setOpenError(err error) {
	u.mu.Lock()
	u.lastError = err.Error()
	u.mu.Unlock()
}

func (u *unitRT) wakeUp() {
	select {
	case u.wake <- struct{}{}:
	default:
	}
}

func (u *unitRT) collectSoon() {
	select {
	case u.collectNow <- struct{}{}:
	default:
	}
}

// buildPortMap maps UniFi ports to device ports. The default is the identity for the ports
// both the profile and the device have.
func buildPortMap(cfg *config.Unit, prof catalog.ModelProfile, info *modelv1.SwitchInfo) class.PortMap {
	pm := class.PortMap{
		ProfilePorts: int32(len(prof.Ports)),
		ToDevice:     map[int32]int32{},
		Uplink:       cfg.Ports.UplinkPort(),
		Protected:    cfg.Ports.EffectiveProtected(), // the uplink is always protected
	}
	if len(cfg.Ports.Map) > 0 {
		for k, v := range cfg.Ports.Map {
			pm.ToDevice[k] = v
		}
		return pm
	}
	devPorts := pm.ProfilePorts
	if info != nil {
		devPorts = min(devPorts, info.GetPortCount())
	}
	for i := int32(1); i <= devPorts; i++ {
		pm.ToDevice[i] = i
	}
	return pm
}

// prepare reads the device facts and builds the inform runner. It does not start any goroutine.
func (u *unitRT) prepare(ctx context.Context, tg driver.Target, info *modelv1.TargetInfo) error {
	facets := driver.UnitFacets(info, u.index)
	// Core presents switches only. A unit that is only an access point stays off and says why. The other units run.
	if !slices.Contains(facets, modelv1.Facet_FACET_SWITCH) && slices.Contains(facets, modelv1.Facet_FACET_WIRELESS) {
		u.log.Error("unit cannot start", "error", errWirelessUnit)
		u.setOpenError(errWirelessUnit)
		return nil
	}
	var (
		sw   driver.SwitchFacet
		sys  driver.SystemFacet
		sinf *modelv1.SwitchInfo
		err  error
	)
	if f, ok := tg.(driver.SwitchFacet); ok && slices.Contains(facets, modelv1.Facet_FACET_SWITCH) {
		sw = f
		if sinf, err = sw.SwitchInfo(ctx, u.index); err != nil {
			return fmt.Errorf("switch info: %w", err)
		}
	}
	if f, ok := tg.(driver.SystemFacet); ok && slices.Contains(facets, modelv1.Facet_FACET_SYSTEM) {
		sys = f
	}
	u.sysNotOnUnit = sys == nil && slices.Contains(info.GetFacets(), modelv1.Facet_FACET_SYSTEM)
	deviceMAC := info.GetMac()
	for _, ui := range info.GetUnits() {
		if ui.GetIndex() == u.index && ui.GetMac() != "" {
			deviceMAC = ui.GetMac()
		}
	}
	st := u.e.st
	mac := u.cfg.MAC
	if hw, err := net.ParseMAC(deviceMAC); !u.fixedMAC() && (err != nil || len(hw) != 6) {
		// The driver reports no MAC, now or never: the unit stays the device that the controller knows. Only a unit
		// without a stored MAC gets the fallback from its name, or one whose MAC another unit took over.
		switch row, err := st.GetUnit(ctx, u.id); {
		case err == nil && row.MAC != "" && !u.e.macInUse(row.MAC, u.id):
			mac = row.MAC
		case err != nil && !errors.Is(err, store.ErrNotFound):
			return fmt.Errorf("load unit: %w", err)
		}
	}
	informURL := u.e.cfg.Controller.InformURL
	ident, err := finform.ResolveIdentity(finform.IdentityInput{
		Target: u.t.cfg.Name, Index: u.index, Hostname: u.name, Model: u.cfg.Model,
		MAC: mac, Serial: u.cfg.Serial, DeviceMAC: deviceMAC, IP: finform.OutboundIP(informURL),
	})
	if err != nil {
		return err
	}
	oldMAC, err := u.resetForNewMAC(ctx, ident.Descriptor.MAC) // set when the adoption was reset
	if err != nil {
		return err
	}
	if err := st.UpsertUnit(ctx, store.Unit{
		ID: u.id, Target: u.t.cfg.Name, Index: u.index, MAC: ident.Descriptor.MAC,
		Serial: ident.Descriptor.Serial, Model: ident.Descriptor.Model,
	}); err != nil {
		return fmt.Errorf("save unit: %w", err)
	}
	if oldMAC != "" {
		u.mu.Lock()
		u.adoption++ // a result from before the restart must not mark anything for the new device
		u.mu.Unlock()
		u.log.Warn("the unit has a new MAC, the adoption is reset", "old_mac", oldMAC, "mac", ident.Descriptor.MAC)
		u.emit(EventForgotten, "new MAC address: the controller sees a new device, the adoption is reset",
			map[string]any{"reason": ForgetNewMAC})
	}
	row, err := st.GetUnit(ctx, u.id)
	if err != nil {
		return fmt.Errorf("load unit: %w", err)
	}
	var resume *finform.SavedState
	if row.SessionState != "" {
		var s finform.SavedState
		if err := json.Unmarshal([]byte(row.SessionState), &s); err != nil {
			u.log.Warn("stored session state is unreadable, starting unadopted", "error", err)
		} else {
			resume = &s
		}
	}
	held, err := st.ListPlans(ctx, store.PlanFilter{Status: store.PlanHeld, UnitID: u.id, Limit: 1})
	if err != nil {
		return fmt.Errorf("load held plan: %w", err)
	}
	keys, err := st.ListUnhandledKeys(ctx, u.id)
	if err != nil {
		return fmt.Errorf("load unhandled keys: %w", err)
	}

	pm := buildPortMap(u.cfg, ident.Profile, sinf)
	uc := class.UnitContext{Model: ident.Descriptor.Model, PortMap: pm, Caps: sinf.GetCaps()}
	u.uc.Store(&uc)
	// A failed read does not stop the start: the VLAN stays unknown and plan reads it again.
	if err := u.loadMgmtVLAN(ctx, sys); err != nil {
		u.log.Warn("reading the management VLAN failed", "error", err)
	} else if u.uc.Load().MgmtVLAN == 0 {
		u.log.Warn("the driver does not report the management VLAN, every PVID and VLAN membership change needs approval")
	}

	opts := finform.Options{
		Descriptor: ident.Descriptor,
		InformURL:  informURL,
		Fill:       u.fill(sinf),
		Resume:     resume,
		OnChange:   u.saveSession,
		OnEvent:    u.onRunnerEvent,
		OnState: func(finform.State) {
			u.persistRuntime()
		},
		OnInform:     u.onInform,
		OnCfgPending: func(string) { u.wakeUp() },
		OnCfgBack:    u.wakeUp,
		HTTPClient:   u.e.tun.httpClient,
		Interval:     u.e.tun.informInterval,
		ForgetAfter:  u.e.cfg.Controller.ForgetAfter,
		Now:          u.e.tun.now,
		Logger:       u.log,
	}
	if u.rec != nil {
		opts.Record = u.rec.Record
	}
	runner := finform.NewRunner(opts)
	// No informs until the first successful collect.
	runner.Pause()

	u.mu.Lock()
	u.runner, u.info, u.sw, u.sys, u.tgt = runner, sinf, sw, sys, tg
	u.mac, u.serial = ident.Descriptor.MAC, ident.Descriptor.Serial
	// The process can end between the save of a forget and the save of the first-push mark.
	u.firstPush, u.adopted = row.FirstPushDone && runner.Adopted(), row.Adopted
	u.portMap = pm
	u.lastError = ""
	u.heldPlanID = 0
	if len(held) > 0 {
		u.heldPlanID = held[0].ID
	}
	u.mu.Unlock()

	u.applyMu.Lock()
	for _, k := range keys {
		u.unhandledSeen[k.Key] = true
	}
	u.applyMu.Unlock()
	return nil
}

// resetForNewMAC drops the adoption and the held plans when the stored MAC of the unit is not mac: for the controller it
// is a new device, so the inform key and the first-push mark belong to another one. It returns the old MAC when it did
// that. Call it before the new MAC is stored: after an error the old MAC stays and the reset runs again.
func (u *unitRT) resetForNewMAC(ctx context.Context, mac string) (old string, err error) {
	row, err := u.e.st.GetUnit(ctx, u.id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return "", nil
	case err != nil:
		return "", fmt.Errorf("load unit: %w", err)
	case row.MAC == "" || strings.EqualFold(row.MAC, mac):
		return "", nil
	}
	if err := u.e.st.ResetAdoption(ctx, u.id); err != nil {
		return "", fmt.Errorf("reset adoption: %w", err)
	}
	if _, err := u.e.st.SupersedeHeld(ctx, u.id); err != nil {
		return "", fmt.Errorf("supersede held plans: %w", err)
	}
	return row.MAC, nil
}

// loadCaps reads the capabilities again. A driver server can be replaced while unibridge runs, and an older one
// ignores the fields that it does not know: with the old capabilities, unibridge would not see that.
func (u *unitRT) loadCaps(ctx context.Context) error {
	if u.sw == nil {
		return nil
	}
	rctx, cancel := context.WithTimeout(ctx, u.e.tun.collectTimeout)
	defer cancel()
	info, err := u.sw.SwitchInfo(rctx, u.index)
	if err != nil {
		return fmt.Errorf("switch info: %w", u.t.maskErr(err))
	}
	uc := *u.uc.Load()
	uc.Caps = info.GetCaps()
	u.uc.Store(&uc)
	u.mu.Lock()
	u.info = info
	u.mu.Unlock()
	return nil
}

// loadMgmtVLAN reads the management VLAN from the device into the unit context. After an
// error, or when the driver cannot report it, the VLAN is 0 (unknown), never a guess.
func (u *unitRT) loadMgmtVLAN(ctx context.Context, sys driver.SystemFacet) error {
	uc := *u.uc.Load()
	uc.MgmtVLAN = 0
	var err error
	switch {
	case u.sysNotOnUnit: // the device can have another management VLAN than the default, so it stays unknown
	case sys == nil && !uc.Caps.GetMgmtVlan():
		// The driver declares that the device has no management VLAN setting: it is always the default.
		uc.MgmtVLAN = 1
	case sys != nil:
		rctx, cancel := context.WithTimeout(ctx, u.e.tun.collectTimeout)
		defer cancel()
		var cur *modelv1.SystemConfig
		if cur, err = sys.CurrentSystem(rctx, u.index); err == nil {
			uc.MgmtVLAN = cur.GetMgmtVlan()
		}
	}
	u.uc.Store(&uc)
	if err != nil && !errors.Is(err, errors.ErrUnsupported) {
		return fmt.Errorf("read system settings: %w", u.t.maskErr(err))
	}
	return nil
}

// fill returns the payload provider. It only reads cached state.
func (u *unitRT) fill(info *modelv1.SwitchInfo) func(map[string]any, time.Time) {
	return func(m map[string]any, _ time.Time) {
		if uc := u.uc.Load(); uc != nil {
			class.FillSwitch(m, *uc, info, u.snap.Load())
		}
		if ce := u.commit.Load(); ce != nil && len(*ce) > 0 {
			if v := class.CommitErrorsValue(*ce); v != nil {
				m["commit_errors"] = v
			}
		}
	}
}

func (u *unitRT) saveSession(st finform.SavedState) error {
	b, err := json.Marshal(st) //nolint:gosec // the inform key must be stored to keep the adoption
	if err != nil {
		return fmt.Errorf("encode session state: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return u.e.st.SaveSessionState(ctx, u.id, string(b))
}

func (u *unitRT) onInform(at time.Time) {
	u.mu.Lock()
	u.lastInform = at
	healthy := u.health == HealthHealthy
	save := at.Sub(u.lastSaved) >= healthSaveEvery
	if save {
		u.lastSaved = at
	}
	u.mu.Unlock()
	if save {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := u.e.st.SetHealth(ctx, u.id, healthy, at); err != nil {
			u.log.Warn("save inform time failed", "error", err)
		}
	}
}

// persistRuntime saves the first-push flag, adoption and inform state.
func (u *unitRT) persistRuntime() {
	u.persistMu.Lock()
	defer u.persistMu.Unlock()
	u.mu.Lock()
	r := u.runner
	if r == nil {
		u.mu.Unlock()
		return
	}
	adopted := r.Adopted()
	u.adopted = &adopted
	first := u.firstPush
	u.mu.Unlock()
	state := u.informState().String()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := u.e.st.SetRuntimeState(ctx, u.id, first, &adopted, state); err != nil {
		u.log.Warn("save runtime state failed", "error", err)
	}
}

func (u *unitRT) onRunnerEvent(kind, msg string, data map[string]any) {
	u.emit(kind, msg, data)
	switch kind {
	case finform.EventAdopted:
		u.persistRuntime()
	case finform.EventForgotten:
		// At once, because onForgotten waits for a running apply, and the unit can get its next first push before that.
		u.mu.Lock()
		u.adoption++
		u.firstPush = false
		u.mu.Unlock()
		u.persistRuntime()
		// The caller is the runner goroutine, which the group counts, so the stop waits for this one too.
		u.t.wg.Go(u.onForgotten)
	}
}

// onForgotten drops the held plan and the commit errors of the adoption.
func (u *unitRT) onForgotten() {
	u.applyMu.Lock()
	defer u.applyMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = u.finishUnsaved() // it logs the error
	u.held = nil
	u.commit.Store(nil)
	if n, err := u.e.st.SupersedeHeld(ctx, u.id); err != nil {
		u.log.Warn("supersede held plans failed", "error", err)
		u.wakeUp() // the reconciler tries it again
	} else {
		u.setHeldID(0)
		if n > 0 {
			u.emit(EventPlanSuperseded, "held plan dropped: the controller forgot the unit", nil)
		}
	}
	u.wakeForPending() // a push of the next adoption
}

// start runs the unit goroutines.
func (u *unitRT) start(ctx context.Context) {
	u.mu.RLock()
	r := u.runner
	u.mu.RUnlock()
	if r == nil { // prepare refused the unit
		return
	}
	for _, f := range []func(){
		func() { r.Run(ctx) },
		func() { u.collectLoop(ctx) },
		func() { u.reconcileLoop(ctx) },
	} {
		u.t.wg.Go(f)
	}
}

// ---- collector ----

func (u *unitRT) collectLoop(ctx context.Context) {
	t := time.NewTicker(u.poll)
	defer t.Stop()
	for {
		u.collectOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-u.collectNow:
		}
	}
}

func (u *unitRT) collectOnce(ctx context.Context) {
	cctx, cancel := context.WithTimeout(ctx, u.e.tun.collectTimeout)
	defer cancel()
	var (
		snap *modelv1.SwitchSnapshot
		err  error
	)
	if u.sw != nil {
		snap, err = u.sw.CollectPorts(cctx, u.index)
	} else {
		err = u.tgt.Health(cctx)
	}
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		u.collectFailed(u.t.maskErr(err))
		return
	}
	if snap != nil {
		u.snap.Store(snap)
	}
	u.collectOK()
}

func (u *unitRT) collectOK() {
	u.mu.Lock()
	prev := u.health
	u.health = HealthHealthy
	u.fails = 0
	u.lastCollect = u.e.tun.now()
	u.lastError = ""
	r := u.runner
	u.mu.Unlock()
	if prev == HealthHealthy {
		return
	}
	r.Resume()
	select {
	case u.recovered <- struct{}{}:
	default:
	}
	u.emit(EventHealth, "unit is healthy", map[string]any{"health": "healthy"})
	u.saveHealth(true)
	u.persistRuntime()
}

func (u *unitRT) collectFailed(err error) {
	u.mu.Lock()
	u.fails++
	u.lastError = err.Error()
	becameUnhealthy := u.fails >= u.unhealthyAfter && u.health != HealthUnhealthy
	if becameUnhealthy {
		u.health = HealthUnhealthy
	}
	r := u.runner
	fails := u.fails
	u.mu.Unlock()
	u.log.Warn("collect failed", "error", err, "consecutive", fails)
	if !becameUnhealthy {
		return
	}
	r.Pause()
	u.emit(EventHealth, "unit is unhealthy, informing stopped: "+err.Error(), map[string]any{"health": "unhealthy", "error": err.Error()})
	u.saveHealth(false)
	u.persistRuntime()
}

func (u *unitRT) saveHealth(healthy bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := u.e.st.SetHealth(ctx, u.id, healthy, time.Time{}); err != nil && !errors.Is(err, context.Canceled) {
		u.log.Warn("save health failed", "error", err)
	}
}

// ---- status ----

func (u *unitRT) informState() InformState {
	u.mu.RLock()
	r, h := u.runner, u.health
	u.mu.RUnlock()
	if r == nil {
		return InformDefault
	}
	if h == HealthUnhealthy && r.Paused() {
		return InformPaused
	}
	switch r.State() {
	case finform.StateAdopting:
		return InformAdopting
	case finform.StateConnected:
		return InformConnected
	}
	return InformDefault
}

// String names an inform state for storage.
func (s InformState) String() string {
	switch s {
	case InformDefault:
		return "default"
	case InformAdopting:
		return "adopting"
	case InformConnected:
		return "connected"
	case InformPaused:
		return "paused"
	}
	return "unknown"
}

func (u *unitRT) status() UnitStatus {
	st := UnitStatus{
		ID: u.id, Name: u.name, Target: u.t.cfg.Name, Driver: u.driverName,
		Model: u.cfg.Model, ModelDisplay: u.prof.ModelDisplay,
		Snapshot: u.snap.Load(),
	}
	st.Inform = u.informState()
	u.mu.RLock()
	defer u.mu.RUnlock()
	st.MAC, st.Serial = u.mac, u.serial
	st.Health = u.health
	st.LastInform, st.LastCollect, st.LastError = u.lastInform, u.lastCollect, u.lastError
	st.SwitchInfo = u.info
	st.PortMap = u.portMap
	st.HeldPlanID = u.heldPlanID
	if u.runner != nil {
		st.Adopted = u.runner.Adopted()
		st.ControllerURL = u.runner.InformURL()
	} else {
		st.Adopted = u.adopted != nil && *u.adopted
		st.ControllerURL = u.e.cfg.Controller.InformURL
	}
	return st
}
