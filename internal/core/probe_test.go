// SPDX-License-Identifier: BSD-2-Clause

package core_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/config"
	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/sim"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// gate stops a driver call until the test releases it. The call ignores its context, as a slow device can.
type gate struct {
	entered, release chan struct{}
	enter, open      sync.Once
}

func newGate() *gate { return &gate{entered: make(chan struct{}), release: make(chan struct{})} }

func (g *gate) wait() {
	g.enter.Do(func() { close(g.entered) })
	<-g.release
}

func (g *gate) Release() { g.open.Do(func() { close(g.release) }) }

func (g *gate) awaitEntry(t *testing.T) {
	t.Helper()
	select {
	case <-g.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the driver call did not start")
	}
}

// probe is what the driver "probe" saw, and what it must do. Each test makes its own.
type probe struct {
	mu      sync.Mutex
	active  map[string]int // open driver targets, and calls of the factory, by target name
	overlap bool           // two of them existed at the same time for one name
	opens   map[string]int
	closes  map[string]int
	cfgs    map[string]driver.TargetConfig // of the last open
	devs    map[string]*sim.Sim            // of the last open
	log     []string                       // "apply-end" and "close", in their order
	ctxErr  error                          // of the context at the end of a gated apply

	openGate, applyGate                    *gate
	openErr, collectErr, planErr, applyErr error
	infoErr                                error
	changeErr                              string // every change of an apply fails with this text
	noMAC                                  bool   // the driver does not report the MAC of the device
}

var probeNow atomic.Pointer[probe]

func newProbe(t *testing.T) *probe {
	t.Helper()
	p := &probe{
		active: map[string]int{}, opens: map[string]int{}, closes: map[string]int{},
		cfgs: map[string]driver.TargetConfig{}, devs: map[string]*sim.Sim{},
	}
	probeNow.Store(p)
	t.Cleanup(func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, g := range []*gate{p.openGate, p.applyGate} {
			if g != nil {
				g.Release()
			}
		}
	})
	return p
}

func (p *probe) set(f func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f()
}

func (p *probe) count(m map[string]int, name string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return m[name]
}

func (p *probe) protected(name string) []int32 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.cfgs[name].ProtectedPorts)
}

func (p *probe) dev(name string) *sim.Sim {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.devs[name]
}

func (p *probe) overlapped() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.overlap
}

// checkClosed fails when a driver target is still open.
func (p *probe) checkClosed(t *testing.T) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	for name, n := range p.active {
		if n != 0 {
			t.Fatalf("%d driver targets of %q are open", n, name)
		}
	}
	if p.overlap {
		t.Fatal("two driver targets of one name were open at the same time")
	}
}

type probeTarget struct {
	*sim.Sim
	p    *probe
	name string
	once sync.Once
}

func init() {
	driver.Register("probe", "sim driver that a test can watch and stop", func(_ context.Context, cfg driver.TargetConfig) (driver.Target, error) {
		p := probeNow.Load()
		p.mu.Lock()
		p.opens[cfg.Name]++
		p.active[cfg.Name]++
		p.overlap = p.overlap || p.active[cfg.Name] > 1
		g, openErr := p.openGate, p.openErr
		p.openGate = nil // only one open waits
		p.mu.Unlock()
		if g != nil {
			g.wait()
		}
		var s *sim.Sim
		err := openErr
		if err == nil {
			s, err = sim.New(cfg)
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		if err != nil {
			p.active[cfg.Name]--
			return nil, err
		}
		p.cfgs[cfg.Name], p.devs[cfg.Name] = cfg, s
		return &probeTarget{Sim: s, p: p, name: cfg.Name}, nil
	})
}

func (t *probeTarget) Close() error {
	t.once.Do(func() {
		t.p.mu.Lock()
		defer t.p.mu.Unlock()
		t.p.active[t.name]--
		t.p.closes[t.name]++
		t.p.log = append(t.p.log, "close")
	})
	return nil
}

func (t *probeTarget) Describe(ctx context.Context) (*modelv1.TargetInfo, error) {
	info, err := t.Sim.Describe(ctx)
	t.p.mu.Lock()
	defer t.p.mu.Unlock()
	if err != nil || !t.p.noMAC {
		return info, err
	}
	info = proto.CloneOf(info)
	info.Mac = ""
	for _, u := range info.GetUnits() {
		u.Mac = ""
	}
	return info, nil
}

func (t *probeTarget) SwitchInfo(ctx context.Context, unit int32) (*modelv1.SwitchInfo, error) {
	t.p.mu.Lock()
	err := t.p.infoErr
	t.p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return t.Sim.SwitchInfo(ctx, unit)
}

func (t *probeTarget) CollectPorts(ctx context.Context, unit int32) (*modelv1.SwitchSnapshot, error) {
	t.p.mu.Lock()
	err := t.p.collectErr
	t.p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return t.Sim.CollectPorts(ctx, unit)
}

func (t *probeTarget) PlanPorts(ctx context.Context, unit int32, want *modelv1.SwitchConfig) (*modelv1.SwitchPlan, error) {
	t.p.mu.Lock()
	err := t.p.planErr
	t.p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return t.Sim.PlanPorts(ctx, unit, want)
}

func (t *probeTarget) ApplyPorts(ctx context.Context, unit int32, plan *modelv1.SwitchPlan) (*modelv1.ApplyResult, error) {
	t.p.mu.Lock()
	g, err, changeErr := t.p.applyGate, t.p.applyErr, t.p.changeErr
	t.p.mu.Unlock()
	if g != nil {
		g.wait()
		t.p.set(func() { t.p.ctxErr, t.p.log = ctx.Err(), append(t.p.log, "apply-end") })
	}
	if err != nil {
		return nil, err
	}
	if changeErr != "" {
		res := &modelv1.ApplyResult{}
		for i := range plan.GetChanges() {
			res.Results = append(res.Results, &modelv1.ChangeResult{ChangeIndex: int32(i), Error: changeErr})
		}
		return res, nil
	}
	return t.Sim.ApplyPorts(ctx, unit, plan)
}

var errCommit = errors.New("the database is full")

// probeTargetCfg is a target of the driver "probe" with one unit. Each call makes new slices and maps.
func probeTargetCfg(name string, protected ...int32) config.Target {
	tc := config.Target{
		Name: name, Driver: "probe", Managed: true,
		Options: map[string]string{"ports": "8", "seed": "1", "link_flap": "0"},
		Units:   []config.Unit{{Index: 1, Model: "US8", Ports: config.Ports{Uplink: 1, Protected: protected}}},
	}
	tc.ApplyDefaults()
	tc.Poll, tc.UnhealthyAfter = 40*time.Millisecond, 2
	return tc
}

// informCounter is a controller that adopts nothing and counts the informs of each MAC. Several units can use it.
type informCounter struct {
	url string

	mu  sync.Mutex
	got map[string]int
}

func newInformCounter(t *testing.T) *informCounter {
	t.Helper()
	c := &informCounter{got: map[string]int{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err == nil && len(b) >= 14 { // "TNBU", a version of 4 bytes, then the MAC
			c.mu.Lock()
			c.got[net.HardwareAddr(b[8:14]).String()]++
			c.mu.Unlock()
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	c.url = srv.URL + "/inform"
	return c
}

func (c *informCounter) count(mac string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.got[mac]
}
