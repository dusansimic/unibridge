// SPDX-License-Identifier: BSD-2-Clause

package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"oddparts.dev/unifi-emu/catalog"

	"github.com/dusansimic/unibridge/internal/config"
	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/record"
	"github.com/dusansimic/unibridge/internal/store"
)

// Option tunes an Engine. The defaults suit production; tests shorten the timings.
type Option func(*tuning)

type tuning struct {
	informInterval time.Duration
	openBackoffMin time.Duration
	openBackoffMax time.Duration
	collectTimeout time.Duration
	applyTimeout   time.Duration
	retryDelay     time.Duration
	httpClient     *http.Client
	now            func() time.Time
}

func defaultTuning() tuning {
	return tuning{
		openBackoffMin: time.Second,
		openBackoffMax: 30 * time.Second,
		collectTimeout: 20 * time.Second,
		applyTimeout:   60 * time.Second,
		retryDelay:     30 * time.Second,
		now:            time.Now,
	}
}

// WithInformInterval sets the initial inform interval of every unit (the controller can change it).
func WithInformInterval(d time.Duration) Option { return func(t *tuning) { t.informInterval = d } }

// WithOpenBackoff sets the retry backoff for opening a target.
func WithOpenBackoff(minimum, maximum time.Duration) Option {
	return func(t *tuning) { t.openBackoffMin, t.openBackoffMax = minimum, maximum }
}

// WithTimeouts sets the timeouts of one collect and one apply.
func WithTimeouts(collect, apply time.Duration) Option {
	return func(t *tuning) { t.collectTimeout, t.applyTimeout = collect, apply }
}

// WithRetryDelay sets the delay before a failed plan step is tried again.
func WithRetryDelay(d time.Duration) Option { return func(t *tuning) { t.retryDelay = d } }

// WithHTTPClient sets the HTTP client used for informs.
func WithHTTPClient(c *http.Client) Option { return func(t *tuning) { t.httpClient = c } }

// Engine is the unit runtime. It implements Runtime.
type Engine struct {
	cfg *config.Config
	st  store.Store
	log *slog.Logger
	tun tuning
	bus *bus
	rec *record.Dir // nil: the record mode is off

	targets []*targetRT
	units   map[string]*unitRT
	order   []string

	wg       sync.WaitGroup
	mu       sync.Mutex
	cancel   context.CancelFunc
	closed   bool // no goroutine may start any more
	shutOnce sync.Once
}

var _ Runtime = (*Engine)(nil)

// New builds the runtime from the config. It checks drivers and UniFi models and loads the
// stored unit state, but does no device I/O: Run opens the targets.
func New(ctx context.Context, cfg *config.Config, st store.Store, log *slog.Logger, opts ...Option) (*Engine, error) {
	if log == nil {
		log = slog.Default()
	}
	e := &Engine{cfg: cfg, st: st, log: log, tun: defaultTuning(), units: map[string]*unitRT{}}
	for _, o := range opts {
		o(&e.tun)
	}
	e.bus = newBus(st, e.tun.now)
	if dir := cfg.Debug.RecordDir; dir != "" {
		log.Warn("the record mode is on: every inform and its reply is saved, with secrets masked. Switch it off after the recording",
			"record_dir", dir)
		e.rec = record.Open(dir, log)
	}

	stored := map[string]store.Unit{}
	rows, err := st.ListUnits(ctx)
	if err != nil {
		return nil, fmt.Errorf("core: load units: %w", err)
	}
	for _, r := range rows {
		stored[r.ID] = r
	}

	for i := range cfg.Targets {
		tc := &cfg.Targets[i]
		factory, err := driver.Lookup(tc.Driver)
		if err != nil {
			return nil, fmt.Errorf("core: target %q: %w", tc.Name, err)
		}
		user, pass, err := tc.Credentials.Resolve(lookupEnv)
		if err != nil {
			return nil, fmt.Errorf("core: target %q: %w", tc.Name, err)
		}
		t := &targetRT{
			e: e, cfg: tc, log: log.With("target", tc.Name, "driver", tc.Driver), factory: factory,
			dcfg: driver.TargetConfig{
				Name: tc.Name, Driver: tc.Driver, Address: tc.Address, Username: user, Password: pass,
				Options: tc.Options, ProtectedPorts: protectedDevicePorts(tc),
			},
		}
		for j := range tc.Units {
			uc := &tc.Units[j]
			prof, ok := catalog.Profile(uc.Model)
			if !ok {
				return nil, fmt.Errorf("core: target %q unit %d: unknown UniFi model %q", tc.Name, uc.Index, uc.Model)
			}
			if prof.Type != "usw" {
				return nil, fmt.Errorf("core: target %q unit %d: model %q is a %q, only switches (usw) are supported", tc.Name, uc.Index, uc.Model, prof.Type)
			}
			id := config.UnitID(tc.Name, uc.Index)
			if _, dup := e.units[id]; dup {
				return nil, fmt.Errorf("core: duplicate unit %s", id)
			}
			u := newUnit(e, t, uc, prof, stored[id])
			t.units = append(t.units, u)
			e.units[id] = u
			e.order = append(e.order, id)
		}
		e.targets = append(e.targets, t)
	}
	return e, nil
}

// Run opens the targets and runs all units until ctx ends. It blocks, then shuts down.
// After Close it does nothing.
func (e *Engine) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.cancel = cancel
	// Count all goroutines before a concurrent Close can start to wait for them.
	e.wg.Add(len(e.targets) + 1)
	e.mu.Unlock()

	for _, t := range e.targets {
		go func() {
			defer e.wg.Done()
			t.run(ctx)
		}()
	}
	go func() {
		defer e.wg.Done()
		e.retentionLoop(ctx)
	}()

	<-ctx.Done()
	e.shutdown()
	return nil
}

// Close stops all goroutines, closes the targets and ends the event subscriptions.
// It is safe to call more than once, without Run, and while Run starts.
func (e *Engine) Close() error {
	e.shutdown()
	return nil
}

func (e *Engine) shutdown() {
	e.shutOnce.Do(func() {
		e.mu.Lock()
		e.closed = true
		cancel := e.cancel
		e.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		e.wg.Wait()
		for _, t := range e.targets {
			t.close()
		}
		var recs sync.WaitGroup // together, because each one waits when the disk hangs
		for _, u := range e.units {
			if u.rec != nil {
				recs.Go(u.rec.Close)
			}
		}
		recs.Wait()
		e.bus.close()
	})
}

// Units implements Runtime. The order is the config order.
func (e *Engine) Units() []UnitStatus {
	out := make([]UnitStatus, 0, len(e.order))
	for _, id := range e.order {
		out = append(out, e.units[id].status())
	}
	return out
}

// Unit implements Runtime.
func (e *Engine) Unit(id string) (UnitStatus, bool) {
	u, ok := e.units[id]
	if !ok {
		return UnitStatus{}, false
	}
	return u.status(), true
}

// Subscribe implements Runtime.
func (e *Engine) Subscribe() (<-chan Event, func()) { return e.bus.subscribe() }

// DroppedEvents returns how many events were dropped for slow subscribers.
func (e *Engine) DroppedEvents() uint64 { return e.bus.dropped.Load() }

// ErrStalePlan is returned by ApprovePlan when the plan no longer matches the pending push.
var ErrStalePlan = fmt.Errorf("core: plan is stale: %w", store.ErrConflict)

// ApprovePlan implements Runtime: it applies a held plan now and reports the config push as done.
func (e *Engine) ApprovePlan(ctx context.Context, planID int64, user string) error {
	p, err := e.st.GetPlan(ctx, planID)
	if err != nil {
		return fmt.Errorf("core: approve plan %d: %w", planID, err)
	}
	if p.Status != store.PlanHeld {
		return fmt.Errorf("core: plan %d is %s, not held: %w", planID, p.Status, store.ErrConflict)
	}
	u, ok := e.units[p.UnitID]
	if !ok {
		return fmt.Errorf("core: plan %d belongs to unknown unit %q: %w", planID, p.UnitID, store.ErrNotFound)
	}
	return u.approve(ctx, p, user)
}

func (e *Engine) retentionLoop(ctx context.Context) {
	run := func() {
		if e.cfg.Events.Retention <= 0 {
			return
		}
		n, err := e.st.DeleteEventsOlderThan(ctx, e.tun.now().Add(-e.cfg.Events.Retention))
		if err != nil && !errors.Is(err, context.Canceled) {
			e.log.Warn("event retention cleanup failed", "error", err)
		} else if n > 0 {
			e.log.Info("old events deleted", "count", n)
		}
	}
	run()
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			run()
		}
	}
}

// protectedDevicePorts returns the device ports that no unit of the target may write.
func protectedDevicePorts(t *config.Target) []int32 {
	seen := map[int32]bool{}
	var out []int32
	for i := range t.Units {
		for _, p := range t.Units[i].Ports.EffectiveProtected() {
			d := p
			if m, ok := t.Units[i].Ports.Map[p]; ok {
				d = m
			}
			if !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
		}
	}
	return out
}
