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

	mu     sync.Mutex
	target driver.Target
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
		t.log.Warn("target close failed", "error", err)
	}
}

func facetSet(info *modelv1.TargetInfo) map[modelv1.Facet]bool {
	m := map[modelv1.Facet]bool{}
	for _, f := range info.GetFacets() {
		m[f] = true
	}
	return m
}
