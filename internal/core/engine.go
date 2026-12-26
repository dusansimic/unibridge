// SPDX-License-Identifier: BSD-2-Clause

package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dusansimic/unibridge/internal/config"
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
	stopGrace      time.Duration
	retryDelay     time.Duration
	retryDelayMax  time.Duration
	pushWait       time.Duration
	httpClient     *http.Client
	now            func() time.Time
	addSecrets     func(values ...string)
}

func defaultTuning() tuning {
	return tuning{
		openBackoffMin: time.Second,
		openBackoffMax: 30 * time.Second,
		collectTimeout: 20 * time.Second,
		applyTimeout:   60 * time.Second,
		stopGrace:      5 * time.Second, // a container has often only 10 s to stop
		retryDelay:     30 * time.Second,
		retryDelayMax:  5 * time.Minute,
		pushWait:       2 * time.Minute, // the longest inform interval that was seen is 30 s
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

// shutdownTimeout is how long the shutdown waits for the drivers. It fits into the stop time of deploy/compose.yaml.
const shutdownTimeout = 10 * time.Second

// stopTimeout is longer than each work of a unit that respects its timeouts: a plan of the ports and one of the system
// settings, an apply and five reads (capabilities, management VLAN, ports for the plan, ports for the safety gate,
// management VLAN after the apply).
func (t *tuning) stopTimeout() time.Duration { return 3*t.applyTimeout + 5*t.collectTimeout }

// WithStopGrace sets how long a shutdown waits for a running apply before it interrupts the apply.
func WithStopGrace(d time.Duration) Option { return func(t *tuning) { t.stopGrace = d } }

// WithRetryDelay sets the delay before a failed plan step is tried again. It doubles with each failure of the same push.
func WithRetryDelay(d time.Duration) Option { return func(t *tuning) { t.retryDelay = d } }

// WithPushWait sets how long an access point waits for its config after a start before an event says that it is missing.
func WithPushWait(d time.Duration) Option { return func(t *tuning) { t.pushWait = d } }

// WithMaxRetryDelay sets the limit of the growing retry delay.
func WithMaxRetryDelay(d time.Duration) Option { return func(t *tuning) { t.retryDelayMax = d } }

// WithHTTPClient sets the HTTP client used for informs.
func WithHTTPClient(c *http.Client) Option { return func(t *tuning) { t.httpClient = c } }

// WithAddSecrets sets the function that core calls with the passphrases of a Wi-Fi push before a driver gets them, so
// that the log masks them.
func WithAddSecrets(f func(values ...string)) Option { return func(t *tuning) { t.addSecrets = f } }

// Engine is the unit runtime. It implements Runtime.
type Engine struct {
	cfg *config.Config
	st  store.Store
	log *slog.Logger
	tun tuning
	bus *bus
	rec *record.Dir // nil: the record mode is off

	pushed pushSecrets

	// replaceMu is held while targets start or stop: ReplaceTarget, the start in Run and the shutdown.
	// The lock order is replaceMu, then unitRT.applyMu or mu. Nothing takes replaceMu or mu while it holds applyMu.
	replaceMu sync.Mutex

	// mu guards the fields below. It is never held during a call that can block.
	mu      sync.RWMutex
	targets []*targetRT // in the config order
	units   map[string]*unitRT
	runCtx  context.Context // nil until Run starts the targets
	cancel  context.CancelFunc
	closed  bool // no goroutine may start any more

	// applyCtx is the context of the device writes and of what belongs to them. It is not the one of Run, of a target or
	// of a request, because an apply that has started must end with a result. It ends stopGrace after the start of a
	// shutdown.
	applyCtx  context.Context
	stopApply context.CancelFunc
	// quit ends at the start of a shutdown. No apply starts after that.
	quit     context.Context
	stopping context.CancelFunc

	wg       sync.WaitGroup // the goroutines of the engine itself; each target has its own group
	shutOnce sync.Once
	closing  chan struct{} // closed when the shutdown starts
	closeBy  time.Time     // then no stop waits longer; read it only after closing
}

var _ Runtime = (*Engine)(nil)

// New builds the runtime from the config. It checks drivers and UniFi models and loads the
// stored unit state, but does no device I/O: Run opens the targets. A managed target with an error does not stop New:
// its units show the error and do nothing.
func New(ctx context.Context, cfg *config.Config, st store.Store, log *slog.Logger, opts ...Option) (*Engine, error) {
	if log == nil {
		log = slog.Default()
	}
	e := &Engine{cfg: cfg, st: st, log: log, tun: defaultTuning(), units: map[string]*unitRT{}, closing: make(chan struct{})}
	for _, o := range opts {
		o(&e.tun)
	}
	e.applyCtx, e.stopApply = context.WithCancel(context.Background())
	e.quit, e.stopping = context.WithCancel(context.Background())
	e.bus = newBus(st, log, e.tun.now)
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
		t := e.newTarget(tc, func(id string) store.Unit { return stored[id] })
		if t.problem != nil && !tc.Managed {
			return nil, fmt.Errorf("core: target %q: %w", tc.Name, t.problem)
		}
		for _, u := range t.units {
			if _, dup := e.units[u.id]; dup {
				return nil, fmt.Errorf("core: duplicate unit %s", u.id)
			}
			e.units[u.id] = u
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
	if !e.startAll(ctx, cancel) {
		return nil
	}
	<-ctx.Done()
	e.shutdown()
	return nil
}

// startAll starts the targets. It returns false when the engine is closed.
func (e *Engine) startAll(ctx context.Context, cancel context.CancelFunc) bool {
	e.replaceMu.Lock() // a ReplaceTarget that runs now ends first: its old target must not start again
	defer e.replaceMu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return false
	}
	e.runCtx, e.cancel = ctx, cancel
	for _, t := range e.targets {
		t.start(ctx)
	}
	e.wg.Go(func() { e.retentionLoop(ctx) })
	return true
}

// Close stops all goroutines, closes the targets and ends the event subscriptions. A running apply gets the stop grace
// time to end, and its result is saved.
// It is safe to call more than once, without Run, while Run starts and during ReplaceTarget.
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
		e.stopping()
		if cancel != nil {
			cancel()
		}
		limit := min(shutdownTimeout, e.tun.stopTimeout())
		e.closeBy = time.Now().Add(limit)
		close(e.closing)
		// The rest of the time is for a driver that ends its writes, and for the store.
		grace := time.AfterFunc(min(e.tun.stopGrace, limit/2), e.stopApply)
		defer grace.Stop()
		defer e.stopApply()
		// All targets stop now: a ReplaceTarget that waits for a stuck driver must not use up the time of the others.
		for _, t := range e.targetList() {
			t.beginStop()
		}
		// Waits for a running ReplaceTarget. It does not start a target any more, because closed is set.
		e.replaceMu.Lock()
		defer e.replaceMu.Unlock()
		e.wg.Wait()
		targets := e.targetList()
		var wg sync.WaitGroup
		for _, t := range targets {
			wg.Go(func() {
				if !t.stop() {
					t.log.Error("the driver does not stop, unibridge ends without it")
				}
			})
		}
		wg.Wait()
		closeRecorders(targets...)
		e.bus.close()
	})
}

func (e *Engine) targetList() []*targetRT {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return slices.Clone(e.targets)
}

// macInUse reports whether another unit has this MAC now.
func (e *Engine) macInUse(mac, except string) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for id, u := range e.units {
		u.mu.RLock()
		used := strings.EqualFold(u.mac, mac)
		u.mu.RUnlock()
		if used && id != except {
			return true
		}
	}
	return false
}

func (e *Engine) unit(id string) (*unitRT, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	u, ok := e.units[id]
	return u, ok
}

// Units implements Runtime. The order is the config order.
func (e *Engine) Units() []UnitStatus {
	var units []*unitRT
	for _, t := range e.targetList() {
		units = append(units, t.units...)
	}
	out := make([]UnitStatus, 0, len(units))
	for _, u := range units {
		out = append(out, u.status())
	}
	return out
}

// Unit implements Runtime.
func (e *Engine) Unit(id string) (UnitStatus, bool) {
	u, ok := e.unit(id)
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

// errStopping is returned by ApprovePlan after the start of a shutdown.
var errStopping = errors.New("core: unibridge is stopping")

// ApprovePlan implements Runtime: it applies a held plan now and reports the config push as done. The end of ctx stops it
// only before the first write to the device, as the start of a shutdown does.
func (e *Engine) ApprovePlan(ctx context.Context, planID int64, user string) error {
	if e.quit.Err() != nil {
		return errStopping
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(e.quit, cancel)()
	p, err := e.st.GetPlan(ctx, planID)
	if err != nil {
		return fmt.Errorf("core: approve plan %d: %w", planID, err)
	}
	if p.Status != store.PlanHeld {
		return fmt.Errorf("core: plan %d is %s, not held: %w", planID, p.Status, store.ErrConflict)
	}
	u, ok := e.unit(p.UnitID)
	if !ok {
		return fmt.Errorf("core: plan %d belongs to unknown unit %q: %w", planID, p.UnitID, store.ErrNotFound)
	}
	if u.t.problem != nil {
		return fmt.Errorf("core: unit %s cannot start: %w: %w", u.id, u.t.problem, store.ErrConflict)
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
		if IsAccessPoint(t.Units[i].Model) {
			continue // it has no ports, and its default uplink must not protect port 1 of a switch
		}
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
