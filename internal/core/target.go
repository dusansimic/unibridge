// SPDX-License-Identifier: BSD-2-Clause

package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/dusansimic/unibridge/internal/config"
	"github.com/dusansimic/unibridge/internal/driver"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// targetRT is the runtime of one configured target.
type targetRT struct {
	e       *Engine
	cfg     *config.Target
	log     *slog.Logger // with the target and the driver
	factory driver.Factory
	dcfg    driver.TargetConfig
	units   []*unitRT
	problem error    // why the target cannot start; then no goroutine runs
	secrets []string // values that are masked in the errors of the driver

	// cancel and wg are the life of the target. wg counts each goroutine of the target and of its units.
	// Engine.replaceMu serializes start and stop.
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu     sync.Mutex
	target driver.Target
}

// start opens the target and runs its units until stop, or until parent ends.
func (t *targetRT) start(parent context.Context) {
	if t.problem != nil {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	t.cancel = cancel
	t.wg.Go(func() { t.run(ctx) })
}

// stop ends the target. It waits for a running apply or approve, so that an apply is never cut in the middle. Then it
// ends all goroutines and closes the driver target. A driver that ignores its context makes stop wait: a second driver
// target for the same device must not open before the first one is closed.
func (t *targetRT) stop() {
	for _, u := range t.units {
		u.applyMu.Lock()
		u.stopped = true // from now on reconcile and approve do not write
		u.applyMu.Unlock()
	}
	if t.cancel != nil {
		t.cancel()
	}
	t.wg.Wait()
	t.close()
}

// run opens the target, retrying with backoff, then starts its units.
func (t *targetRT) run(ctx context.Context) {
	backoff := t.e.tun.openBackoffMin
	for ctx.Err() == nil {
		err := t.open(ctx)
		if err == nil {
			return
		}
		if ctx.Err() != nil {
			return
		}
		err = t.maskErr(err)
		t.log.Warn("target open failed, will retry", "error", err, "retry_in", backoff.String())
		for _, u := range t.units {
			u.setOpenError(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, t.e.tun.openBackoffMax)
	}
}

func (t *targetRT) open(ctx context.Context) error {
	octx, cancel := context.WithTimeout(ctx, t.e.tun.applyTimeout)
	defer cancel()
	tg, err := t.factory(octx, t.dcfg)
	if err != nil {
		return fmt.Errorf("open target: %w", err)
	}
	// A driver can ignore its context. A target that opened after the stop is closed again and not used.
	if err := ctx.Err(); err != nil {
		_ = tg.Close()
		return err
	}
	info, err := tg.Describe(octx)
	if err != nil {
		_ = tg.Close()
		return fmt.Errorf("describe target: %w", err)
	}
	for _, u := range t.units {
		if err := u.prepare(octx, tg, info); err != nil {
			_ = tg.Close()
			return fmt.Errorf("prepare unit %s: %w", u.id, err)
		}
	}
	if err := ctx.Err(); err != nil {
		_ = tg.Close()
		return err
	}
	t.mu.Lock()
	t.target = tg
	t.mu.Unlock()
	t.log.Info("target open", "model", info.GetModel(), "units", len(t.units))
	for _, u := range t.units {
		u.start(ctx)
	}
	return nil
}

func (t *targetRT) close() {
	t.mu.Lock()
	tg := t.target
	t.target = nil
	t.mu.Unlock()
	if tg == nil {
		return
	}
	if err := tg.Close(); err != nil && !errors.Is(err, context.Canceled) {
		t.log.Warn("target close failed", "error", t.maskErr(err))
	}
}

func facetSet(info *modelv1.TargetInfo) map[modelv1.Facet]bool {
	m := map[modelv1.Facet]bool{}
	for _, f := range info.GetFacets() {
		m[f] = true
	}
	return m
}
