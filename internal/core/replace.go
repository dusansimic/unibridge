// SPDX-License-Identifier: BSD-2-Clause

package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"oddparts.dev/unifi-emu/catalog"

	"github.com/dusansimic/unibridge/internal/config"
	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/store"
)

// ErrClosed is returned by ReplaceTarget after Close.
var ErrClosed = errors.New("core: engine is closed")

// ErrDriverStuck is returned by ReplaceTarget when the driver of the old target does not stop in time. The config was not
// changed, but the target does not run until the driver ends. Then the old config starts again.
var ErrDriverStuck = errors.New("the driver does not stop, so the target does not run now. It starts again when the driver ends. If it does not, restart unibridge")

// errRestarting is returned by ApprovePlan for a unit that stops because of an edit.
var errRestarting = fmt.Errorf("core: the unit restarts with a new config, try again: %w", store.ErrConflict)

// ErrUnsaved is returned by ReplaceTarget when the store does not take the result of the last apply.
var ErrUnsaved = errors.New("the result of the last apply is not saved yet, so the config was not changed. Try again later")

// ReplaceTarget changes one target while the engine runs. With next == nil it removes the target name. When there is no
// target with that name, it adds next at the end; else next takes the place of the old one. The other targets are not
// touched. next must have its defaults (config.Target.ApplyDefaults). The engine keeps it: do not change it after the
// call.
//
// The order is: check next, stop the old target (a running apply finishes first), call commit, start the new target.
// commit writes the new config to its store; it can be nil. When commit fails, the old config starts again and its
// error is returned. When the old target does not stop, or when the result of its last apply cannot be saved, commit
// does not run. commit must not call ReplaceTarget or Close. One call runs at a time, and Close waits for it.
func (e *Engine) ReplaceTarget(name string, next *config.Target, commit func() error) error {
	e.replaceMu.Lock()
	defer e.replaceMu.Unlock()

	e.mu.RLock()
	closed := e.closed
	var old *targetRT
	if i := e.indexOf(name); i >= 0 {
		old = e.targets[i]
	}
	e.mu.RUnlock()
	if closed {
		return ErrClosed
	}
	if next != nil {
		if next.Name != name {
			return fmt.Errorf("core: target %q cannot change its name to %q", name, next.Name)
		}
		err := next.Problem
		if err == nil {
			err = CheckTarget(next)
		}
		if err != nil {
			return fmt.Errorf("core: target %q: %w", name, err)
		}
	}

	if old != nil {
		if !old.stop() {
			old.log.Error("the driver does not stop, the edit failed")
			go e.restartWhenEnded(old)
			return fmt.Errorf("core: target %q: %w", name, ErrDriverStuck)
		}
		closeRecorders(old)
		if old.hasUnsaved() {
			e.reinstall(old)
			return fmt.Errorf("core: target %q: %w", name, ErrUnsaved)
		}
	}
	if commit != nil {
		if err := commit(); err != nil {
			if old != nil {
				e.reinstall(old)
			}
			return err
		}
	}
	var t *targetRT
	if next != nil {
		t = e.newTarget(next, e.storedUnit) // the rows as commit left them
	}
	e.install(name, t)
	return nil
}

// restartWhenEnded starts the config of a stuck target again when its driver ends, unless an edit or the shutdown came
// first. No WaitGroup counts it, because the shutdown must not wait for the driver.
func (e *Engine) restartWhenEnded(old *targetRT) {
	select {
	case <-old.ended:
	case <-e.closing:
		return
	}
	e.replaceMu.Lock()
	defer e.replaceMu.Unlock()
	e.mu.RLock()
	i := e.indexOf(old.cfg.Name)
	stale := e.closed || i < 0 || e.targets[i] != old
	e.mu.RUnlock()
	if stale {
		return
	}
	old.log.Info("the driver ended, the target starts again")
	closeRecorders(old)
	e.reinstall(old)
}

// reinstall starts the config of a target that has ended again, with the results that are not saved yet.
func (e *Engine) reinstall(old *targetRT) {
	t := e.newTarget(old.cfg, e.storedUnit)
	for i, u := range old.units { // the same config gives the same units
		t.units[i].unsaved, t.units[i].adoption = u.unsaved, u.adoption
		if u.unsaved != nil {
			t.units[i].wakeUp()
		}
	}
	e.install(old.cfg.Name, t)
}

// hasUnsaved reports whether the store does not have the result of the last apply of a unit. The target must have ended.
func (t *targetRT) hasUnsaved() bool {
	return slices.ContainsFunc(t.units, func(u *unitRT) bool { return u.unsaved != nil })
}

// Publish logs a stored event and sends it to the subscribers. It is for an event that does not come from a unit
// runtime, for example of a config change. An empty UnitID means no unit.
func (e *Engine) Publish(ev store.Event) {
	attrs := []any{"kind", ev.Kind, "message", ev.Message}
	if ev.UnitID != "" {
		attrs = append(attrs, "unit", ev.UnitID)
	}
	e.log.Info("event", attrs...)
	e.bus.publish(Event(ev))
}

// TargetProblem returns why a target does not run, nil when it runs or when there is no such target.
func (e *Engine) TargetProblem(name string) error {
	e.mu.RLock()
	i := e.indexOf(name)
	if i < 0 {
		e.mu.RUnlock()
		return nil
	}
	t := e.targets[i]
	e.mu.RUnlock()
	return t.failure()
}

// indexOf returns the position of the target name, or -1. The caller holds mu.
func (e *Engine) indexOf(name string) int {
	return slices.IndexFunc(e.targets, func(t *targetRT) bool { return t.cfg.Name == name })
}

// install puts t in the place of the target name (nil removes it) and starts it when the engine runs. The caller holds
// replaceMu and has stopped the old target.
func (e *Engine) install(name string, t *targetRT) {
	e.mu.Lock()
	defer e.mu.Unlock()
	switch i := e.indexOf(name); {
	case t == nil && i >= 0:
		e.targets = slices.Delete(e.targets, i, i+1)
	case t == nil:
	case i < 0:
		e.targets = append(e.targets, t)
	default:
		e.targets[i] = t
	}
	e.units = map[string]*unitRT{}
	for _, x := range e.targets {
		for _, u := range x.units {
			e.units[u.id] = u
		}
	}
	if t != nil && !e.closed && e.runCtx != nil && e.runCtx.Err() == nil {
		t.start(e.runCtx)
	}
}

// storedUnit returns the stored row of a unit, or an empty one. An empty row is the safe value: the first push is held,
// and the unit reads the row again before it starts.
func (e *Engine) storedUnit(id string) store.Unit {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	row, err := e.st.GetUnit(ctx, id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		e.log.Warn("loading the stored unit failed", "unit", id, "error", err)
	}
	return row
}

// newTarget builds the runtime of a target and does no device I/O. It does not fail: a target that cannot start has a
// problem, and each of its units shows it.
func (e *Engine) newTarget(tc *config.Target, row func(id string) store.Unit) *targetRT {
	problem := tc.Problem
	if problem == nil {
		problem = CheckTarget(tc)
	}
	// CheckTarget reports the errors of both.
	factory, _ := driver.Lookup(tc.Driver)
	user, pass, _ := tc.Credentials.Resolve(lookupEnv)
	t := &targetRT{
		e: e, cfg: tc, ended: make(chan struct{}), log: e.log.With("target", tc.Name, "driver", tc.Driver), factory: factory,
		dcfg: driver.TargetConfig{
			Name: tc.Name, Driver: tc.Driver, Address: tc.Address, Username: user, Password: pass,
			Options: tc.Options, ProtectedPorts: protectedDevicePorts(tc),
		},
		secrets: secretValues(tc, pass),
	}
	t.problem = t.maskErr(problem)
	seen := map[int32]bool{}
	for j := range tc.Units {
		uc := &tc.Units[j]
		if seen[uc.Index] {
			continue
		}
		seen[uc.Index] = true
		prof, _ := catalog.Profile(uc.Model) // empty for an unknown model, then the target has a problem
		u := newUnit(e, t, uc, prof, row(config.UnitID(tc.Name, uc.Index)))
		if t.problem != nil {
			u.lastError = t.problem.Error()
		}
		t.units = append(t.units, u)
	}
	if t.problem != nil && tc.Managed {
		t.log.Error("target cannot start", "error", t.problem)
	}
	return t
}

// closeRecorders closes the recorders of the units, all at once, because each one waits when the disk hangs.
func closeRecorders(targets ...*targetRT) {
	var wg sync.WaitGroup
	for _, t := range targets {
		for _, u := range t.units {
			if u.rec != nil {
				wg.Go(u.rec.Close)
			}
		}
	}
	wg.Wait()
}
