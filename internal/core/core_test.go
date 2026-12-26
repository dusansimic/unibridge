// SPDX-License-Identifier: BSD-2-Clause

package core_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"oddparts.dev/unifi-emu/inform"
	"oddparts.dev/unifi-emu/informtest"

	"github.com/dusansimic/unibridge/internal/config"
	"github.com/dusansimic/unibridge/internal/core"
	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/sim"
	"github.com/dusansimic/unibridge/internal/redact"
	"github.com/dusansimic/unibridge/internal/store"
	devctldata "github.com/dusansimic/unibridge/testdata/devctl"
)

const (
	testKey  = "00112233445566778899aabbccddeeff"
	testKey2 = "ffeeddccbbaa99887766554433221100"
)

// pushController is a fake controller for one device: it adopts the device, then pushes the
// current system_cfg until the device reports the push's cfgversion.
type pushController struct {
	*informtest.Controller
	mu     sync.Mutex
	ver    string
	cfg    string
	adopts int
}

func newPushController(t *testing.T) *pushController {
	t.Helper()
	pc := &pushController{Controller: informtest.New(t)}
	pc.FallbackFunc(func(in informtest.Inform) informtest.Reply {
		pc.mu.Lock()
		if in.Key == inform.DefaultKey {
			key := testKey
			if pc.adopts++; pc.adopts > 1 {
				key = testKey2 // a re-adoption gets a new key
			}
			pc.mu.Unlock()
			return informtest.JSON(fmt.Sprintf(`{"_type":"setparam","cfgversion":"c0","mgmt_cfg":"authkey=%s\nuse_aes_gcm=true\ncfgversion=c0"}`, key))
		}
		ver, cfg := pc.ver, pc.cfg
		pc.mu.Unlock()
		if ver != "" && in.Fields["cfgversion"] != ver {
			return informtest.JSON(fmt.Sprintf(`{"_type":"setparam","cfgversion":%q,"system_cfg":%q,"mgmt_cfg":"cfgversion=%s"}`, ver, cfg, ver))
		}
		return informtest.JSON(`{"_type":"noop"}`)
	})
	return pc
}

func (pc *pushController) push(ver, cfg string) {
	pc.mu.Lock()
	pc.ver, pc.cfg = ver, cfg
	pc.mu.Unlock()
}

func (pc *pushController) reported() any {
	l, ok := pc.LastInform()
	if !ok {
		return nil
	}
	return l.Fields["cfgversion"]
}

func demoCfg(t *testing.T) string {
	t.Helper()
	b, err := fs.ReadFile(devctldata.FS, "demo.cfg")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

type harness struct {
	t     *testing.T
	e     *core.Engine
	st    *store.SQLite
	ctl   *pushController
	dir   string
	cfg   *config.Config
	opts  []core.Option
	stop  context.CancelFunc
	done  chan struct{}
	evMu  sync.Mutex
	evs   []core.Event
	unsub func()
	side  *sidecar     // nil: the driver runs in the engine process
	log   slog.Handler // nil: no log
	wrap  store.Store  // the store of the engine; nil: st
}

func testConfig(t *testing.T, informURL, failFile string) *config.Config {
	t.Helper()
	y := fmt.Sprintf(`
controller:
  inform_url: %s
events:
  retention: 1h
targets:
  - name: lab
    driver: simcap
    options:
      ports: "8"
      seed: "1"
      link_flap: "0"
      fail_file: %q
    units:
      - index: 1
        model: US8
        mac: auto
        serial: auto
        ports: { uplink: 1, protected: [1] }
`, informURL, failFile)
	cfg, err := config.Parse([]byte(y), func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	cfg.Targets[0].Poll = 40 * time.Millisecond
	cfg.Targets[0].UnhealthyAfter = 2
	return cfg
}

// start runs an engine with the in-process sim driver. The sim target is captured through a
// wrapper driver registered once.
func start(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.launch()
	return h
}

// newHarness builds a harness with the in-process sim driver and does not start the engine.
func newHarness(t *testing.T) *harness {
	t.Helper()
	ctl := newPushController(t)
	h := &harness{t: t, ctl: ctl, dir: t.TempDir()}
	h.cfg = testConfig(t, ctl.URL(), filepath.Join(h.dir, "fail"))
	st, err := store.OpenSQLite(t.Context(), filepath.Join(h.dir, "u.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h.st = st
	h.opts = []core.Option{
		core.WithInformInterval(15 * time.Millisecond),
		core.WithOpenBackoff(10*time.Millisecond, 50*time.Millisecond),
		core.WithRetryDelay(100 * time.Millisecond),
	}
	return h
}

func (h *harness) launch() {
	h.t.Helper()
	log := h.log
	if log == nil {
		log = slog.DiscardHandler
	}
	st := h.wrap
	if st == nil {
		st = h.st
	}
	e, err := core.New(h.t.Context(), h.cfg, st, slog.New(log), h.opts...)
	if err != nil {
		h.t.Fatal(err)
	}
	h.e = e
	ch, unsub := e.Subscribe()
	h.unsub = unsub
	go func() {
		for ev := range ch {
			h.evMu.Lock()
			h.evs = append(h.evs, ev)
			h.evMu.Unlock()
		}
	}()
	ctx, cancel := context.WithCancel(h.t.Context())
	h.stop = cancel
	h.done = make(chan struct{})
	go func() {
		defer close(h.done)
		_ = e.Run(ctx)
	}()
	h.t.Cleanup(h.shutdown)
}

func (h *harness) shutdown() {
	h.stop()
	_ = h.e.Close()
	<-h.done
}

func (h *harness) kinds() []string {
	h.evMu.Lock()
	defer h.evMu.Unlock()
	out := make([]string, 0, len(h.evs))
	for _, e := range h.evs {
		out = append(out, e.Kind)
	}
	return out
}

func (h *harness) count(kind string) int {
	n := 0
	for _, k := range h.kinds() {
		if k == kind {
			n++
		}
	}
	return n
}

// waitCount waits until the harness has n events of the kind, and fails on more than n. An event arrives on its own
// goroutine after the state change that it reports, so a test that has seen the new state must still wait for it.
func (h *harness) waitCount(kind string, n int) {
	h.t.Helper()
	waitFor(h.t, fmt.Sprintf("%d %s events", n, kind), func() bool { return h.count(kind) >= n })
	if got := h.count(kind); got != n {
		h.t.Fatalf("want %d %s events, got %d: %v", n, kind, got, h.kinds())
	}
}

func (h *harness) unit() core.UnitStatus {
	u, ok := h.e.Unit("lab/1")
	if !ok {
		h.t.Fatal("unit lab/1 missing")
	}
	return u
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func (h *harness) waitConnected() {
	h.t.Helper()
	waitFor(h.t, "unit connected", func() bool {
		u := h.unit()
		return u.Health == core.HealthHealthy && u.Inform == core.InformConnected && u.Snapshot != nil
	})
}

func (h *harness) plans(status store.PlanStatus) []store.Plan {
	h.t.Helper()
	p, err := h.st.ListPlans(h.t.Context(), store.PlanFilter{Status: status})
	if err != nil {
		h.t.Fatal(err)
	}
	return p
}

// simTarget returns the sim instance of the target. The driver wrapper keeps the last one.
var (
	simMu   sync.Mutex
	simLast *sim.Sim
)

func init() {
	// A wrapper around the sim driver that exposes the created instance to the tests.
	driver.Register("simcap", "sim driver that exposes its instance to tests", func(_ context.Context, cfg driver.TargetConfig) (driver.Target, error) {
		s, err := sim.New(cfg)
		if err != nil {
			return nil, err
		}
		simMu.Lock()
		simLast = s
		simMu.Unlock()
		return s, nil
	})
}

func lastSim() *sim.Sim {
	simMu.Lock()
	defer simMu.Unlock()
	return simLast
}

// sim returns the device, in this process or behind the sidecar.
func (h *harness) sim() testDevice {
	if h.side != nil {
		return h.side.dev
	}
	return lastSim()
}

func TestAdoptionHealthAndPayload(t *testing.T) { inBothModes(t, testAdoptionHealthAndPayload) }

func testAdoptionHealthAndPayload(t *testing.T, h *harness) {
	h.waitConnected()
	u := h.unit()
	if !u.Adopted || u.MAC == "" || u.Serial == "" || u.Model != "US8" || u.SwitchInfo.GetPortCount() != 8 || u.PortMap.Uplink != 1 {
		t.Fatalf("bad status %+v", u)
	}
	if u.ControllerURL != h.ctl.URL() || u.LastInform.IsZero() || u.LastCollect.IsZero() {
		t.Fatalf("bad status times/url %+v", u)
	}
	l, _ := h.ctl.LastInform()
	pt, ok := l.Fields["port_table"].([]any)
	if !ok || len(pt) == 0 {
		t.Fatalf("no port_table in the payload: %v", l.Fields["port_table"])
	}
	row, err := h.st.GetUnit(t.Context(), "lab/1")
	if err != nil || row.SessionState == "" || row.Adopted == nil || !*row.Adopted {
		t.Fatalf("unit not persisted: %+v %v", row, err)
	}
	waitFor(t, "adopted and health events", func() bool {
		return h.count(core.EventAdopted) > 0 && h.count(core.EventHealth) > 0
	})
	if len(h.e.Units()) != 1 {
		t.Fatal("Units() must list the unit")
	}
	if _, ok := h.e.Unit("nope/1"); ok {
		t.Fatal("unknown unit")
	}
}

func TestUnhealthyPausesInformAndRecovers(t *testing.T) {
	h := start(t)
	h.waitConnected()
	fail := filepath.Join(h.dir, "fail")
	if err := os.WriteFile(fail, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "unhealthy", func() bool { return h.unit().Health == core.HealthUnhealthy })
	waitFor(t, "paused", func() bool { return h.unit().Inform == core.InformPaused })
	time.Sleep(80 * time.Millisecond) // an inform in flight may still finish
	n := h.ctl.Count()
	time.Sleep(250 * time.Millisecond)
	if h.ctl.Count() != n {
		t.Fatalf("informs while unhealthy: %d -> %d", n, h.ctl.Count())
	}
	if h.unit().LastError == "" {
		t.Fatal("want last error")
	}
	_ = os.Remove(fail)
	waitFor(t, "healthy again", func() bool { return h.unit().Health == core.HealthHealthy })
	waitFor(t, "informing again", func() bool { return h.ctl.Count() > n })
	// The engine changes the state before it sends the event.
	waitFor(t, "healthy, unhealthy and healthy events", func() bool { return h.count(core.EventHealth) >= 3 })
}

func TestFirstPushHeldThenApproved(t *testing.T) { inBothModes(t, testFirstPushHeldThenApproved) }

func testFirstPushHeldThenApproved(t *testing.T, h *harness) {
	h.waitConnected()
	h.ctl.push("v1", demoCfg(t))

	waitFor(t, "held plan", func() bool { return h.unit().HeldPlanID != 0 })
	held := h.plans(store.PlanHeld)
	if len(held) != 1 || held[0].CfgVersion != "v1" || !contains(held[0].GateReasons, "first-push") || len(held[0].Changes) == 0 {
		t.Fatalf("bad held plan %+v", held)
	}
	if h.unit().HeldPlanID != held[0].ID {
		t.Fatal("HeldPlanID mismatch")
	}
	// The device keeps the old cfgversion and the device config is untouched.
	time.Sleep(100 * time.Millisecond)
	if h.ctl.reported() != "c0" {
		t.Fatalf("cfgversion moved while held: %v", h.ctl.reported())
	}
	if h.sim().Applies() != 0 {
		t.Fatal("nothing may be written while held")
	}
	h.waitCount(core.EventPlanHeld, 1)
	waitFor(t, "config pending event", func() bool { return h.count(core.EventCfgPending) > 0 })

	if err := h.e.ApprovePlan(t.Context(), held[0].ID, "alice"); err != nil {
		t.Fatal(err)
	}
	cfg := h.sim().Config()
	if len(cfg.Vlans) != 3 || cfg.Ports[2].GetPvid() != 10 || cfg.Ports[4].GetPvid() != 20 || cfg.Ports[6].GetEnabled() {
		t.Fatalf("approved config not applied: %v", cfg)
	}
	// Port 1 is protected: the uplink stays as it was.
	if cfg.Ports[0].GetPvid() != 1 || len(cfg.Ports[0].Tagged) != 0 {
		t.Fatalf("protected port changed: %v", cfg.Ports[0])
	}
	got, err := h.st.GetPlan(t.Context(), held[0].ID)
	if err != nil || got.Status != store.PlanApplied || got.DecidedBy != "alice" || got.Result == nil {
		t.Fatalf("plan not recorded: %+v %v", got, err)
	}
	waitFor(t, "cfgversion v1 reported", func() bool { return h.ctl.reported() == "v1" })
	if h.unit().HeldPlanID != 0 {
		t.Fatal("held plan id must clear")
	}
	row, _ := h.st.GetUnit(t.Context(), "lab/1")
	if !row.FirstPushDone {
		t.Fatal("first push flag must persist")
	}
	// The protected-port rejection reaches the next inform as commit_errors.
	waitFor(t, "commit_errors", func() bool {
		l, _ := h.ctl.LastInform()
		return l.Fields["commit_errors"] != nil
	})
	l, _ := h.ctl.LastInform()
	if !strings.Contains(fmt.Sprint(l.Fields["commit_errors"]), "port.1") {
		t.Fatalf("commit_errors should name port 1: %v", l.Fields["commit_errors"])
	}
	if len(got.CommitErrors) == 0 {
		t.Fatal("plan must keep the commit errors")
	}
	h.waitCount(core.EventPlanApplied, 1)
	// A second approve fails: the plan is no longer held.
	if err := h.e.ApprovePlan(t.Context(), held[0].ID, "alice"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("want ErrConflict, got %v", err)
	}
	if err := h.e.ApprovePlan(t.Context(), 9999, "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestNewPushSupersedesHeldPlan(t *testing.T) {
	h := start(t)
	h.waitConnected()
	h.ctl.push("v1", demoCfg(t))
	waitFor(t, "first held", func() bool { return h.unit().HeldPlanID != 0 })
	first := h.unit().HeldPlanID

	other := strings.ReplaceAll(demoCfg(t), "switch.port.7.status=disabled", "switch.port.7.status=enabled")
	h.ctl.push("v2", other)
	waitFor(t, "second held", func() bool { id := h.unit().HeldPlanID; return id != 0 && id != first })

	old, _ := h.st.GetPlan(t.Context(), first)
	if old.Status != store.PlanSuperseded {
		t.Fatalf("first plan: %s", old.Status)
	}
	held := h.plans(store.PlanHeld)
	if len(held) != 1 || held[0].CfgVersion != "v2" {
		t.Fatalf("held %+v", held)
	}
	h.waitCount(core.EventPlanSuperseded, 1)
	if err := h.e.ApprovePlan(t.Context(), first, "bob"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("approving a superseded plan: %v", err)
	}
	if err := h.e.ApprovePlan(t.Context(), held[0].ID, "bob"); err != nil {
		t.Fatal(err)
	}
	if !lastSim().Config().Ports[6].GetEnabled() {
		t.Fatal("the newer plan must be applied")
	}
}

func TestSmallChangeAutoApplies(t *testing.T) { inBothModes(t, testSmallChangeAutoApplies) }

func testSmallChangeAutoApplies(t *testing.T, h *harness) {
	h.waitConnected()
	// First push: approve it so the flag is set.
	h.ctl.push("v1", demoCfg(t))
	waitFor(t, "held", func() bool { return h.unit().HeldPlanID != 0 })
	if err := h.e.ApprovePlan(t.Context(), h.unit().HeldPlanID, "alice"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "v1 reported", func() bool { return h.ctl.reported() == "v1" })

	// One port changes: below the wide-change limit, not the management VLAN.
	h.ctl.push("v2", strings.ReplaceAll(demoCfg(t), "switch.port.5.status=enabled", "switch.port.5.status=disabled"))
	waitFor(t, "v2 reported", func() bool { return h.ctl.reported() == "v2" })
	if h.unit().HeldPlanID != 0 {
		t.Fatal("a small change must not be held")
	}
	auto := h.plans(store.PlanAutoApplied)
	if len(auto) != 1 || auto[0].CfgVersion != "v2" || auto[0].DecidedBy != "auto" {
		t.Fatalf("auto plans %+v", auto)
	}
	if h.sim().Config().Ports[4].GetEnabled() {
		t.Fatal("port 5 must be disabled")
	}
}

// A push that only asks for a protected port makes no plan. The refusal must still reach the admin and the controller.
func TestRefusedOnlyPushIsReported(t *testing.T) { inBothModes(t, testRefusedOnlyPushIsReported) }

func testRefusedOnlyPushIsReported(t *testing.T, h *harness) {
	h.waitConnected()
	// Without its VLAN lines port 1 has the UniFi default, so the first push has nothing to refuse.
	cfg := regexp.MustCompile(`(?m)^switch\.vlan\.\d+\.port\.1\.mode=.*\n`).ReplaceAllString(demoCfg(t), "")
	h.ctl.push("v1", cfg)
	waitFor(t, "held", func() bool { return h.unit().HeldPlanID != 0 })
	if err := h.e.ApprovePlan(t.Context(), h.unit().HeldPlanID, "alice"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "v1 reported", func() bool { return h.ctl.reported() == "v1" })
	if l, _ := h.ctl.LastInform(); l.Fields["commit_errors"] != nil {
		t.Fatalf("the first push must have no commit errors: %v", l.Fields["commit_errors"])
	}
	before, applies := h.sim().Config(), h.sim().Applies()

	h.ctl.push("v2", strings.ReplaceAll(cfg, "switch.port.1.status=enabled", "switch.port.1.status=disabled"))
	waitFor(t, "v2 reported", func() bool { return h.ctl.reported() == "v2" })
	if !proto.Equal(before, h.sim().Config()) || h.sim().Applies() != applies {
		t.Fatal("the push must not write to the device")
	}
	// The engine reports the cfgversion before it saves the event.
	var ev store.Event
	waitFor(t, "the plan.applied event of v2", func() bool {
		evs, err := h.st.ListEvents(t.Context(), "lab/1", 100, 0)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(evs, func(e store.Event) bool {
			return e.Kind == core.EventPlanApplied && e.Data["cfgversion"] == "v2"
		})
		if i >= 0 {
			ev = evs[i]
		}
		return i >= 0
	})
	// The admin API redacts the event data.
	if !strings.Contains(ev.Message, "switch.port.1") ||
		!strings.Contains(fmt.Sprint(redact.Map(ev.Data)["refused"]), "switch.port.1") {
		t.Fatalf("the event must name the refused port: %q %v", ev.Message, ev.Data)
	}
	l, _ := h.ctl.LastInform()
	if !strings.Contains(fmt.Sprint(l.Fields["commit_errors"]), "switch.port.1") {
		t.Fatalf("commit_errors must name port 1: %v", l.Fields["commit_errors"])
	}
}

func TestUnhandledKeyReportedOnce(t *testing.T) {
	h := start(t)
	h.waitConnected()
	cfg := "weird.thing.1=on\n" + demoCfg(t)
	h.ctl.push("v1", cfg)
	waitFor(t, "held", func() bool { return h.unit().HeldPlanID != 0 })
	h.ctl.push("v2", cfg+"# again\n")
	waitFor(t, "v2 held", func() bool {
		p := h.plans(store.PlanHeld)
		return len(p) == 1 && p[0].CfgVersion == "v2"
	})
	keys, err := h.st.ListUnhandledKeys(t.Context(), "lab/1")
	if err != nil || len(keys) == 0 {
		t.Fatalf("no unhandled keys: %v %v", keys, err)
	}
	waitFor(t, "touched twice", func() bool {
		k, _ := h.st.ListUnhandledKeys(t.Context(), "lab/1")
		return len(k) > 0 && k[0].Count >= 2
	})
	h.waitCount(core.EventUnhandledKey, len(keys)) // one event per key
}

func TestResumeKeepsAdoptionAndHeldPlan(t *testing.T) {
	inBothModes(t, testResumeKeepsAdoptionAndHeldPlan)
}

func testResumeKeepsAdoptionAndHeldPlan(t *testing.T, h *harness) {
	h.waitConnected()
	h.ctl.push("v1", demoCfg(t))
	waitFor(t, "held", func() bool { return h.unit().HeldPlanID != 0 })
	id := h.unit().HeldPlanID
	h.shutdown()
	before := h.ctl.Count()

	h2 := &harness{t: t, ctl: h.ctl, dir: h.dir, cfg: h.cfg, st: h.st, opts: h.opts, side: h.side}
	h2.launch()
	h2.waitConnected()
	for _, in := range h.ctl.Informs()[before:] {
		if in.Key == inform.DefaultKey {
			t.Fatal("a resumed unit must not inform on the default key")
		}
	}
	waitFor(t, "held plan restored", func() bool { return h2.unit().HeldPlanID == id })
	if n := len(h2.plans(store.PlanHeld)); n != 1 {
		t.Fatalf("the held plan must be reused, got %d held plans", n)
	}
	if err := h2.e.ApprovePlan(t.Context(), id, "alice"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "v1 reported", func() bool { return h.ctl.reported() == "v1" })
}

func TestForgetClearsHeldAndFirstPush(t *testing.T) { inBothModes(t, testForgetClearsHeldAndFirstPush) }

func testForgetClearsHeldAndFirstPush(t *testing.T, h *harness) {
	h.waitConnected()
	h.ctl.push("v1", demoCfg(t))
	waitFor(t, "held", func() bool { return h.unit().HeldPlanID != 0 })
	id := h.unit().HeldPlanID
	h.ctl.push("", "")
	h.ctl.Forget(informtest.ForgetNetwork11())
	waitFor(t, "forgotten", func() bool { return h.count(core.EventForgotten) > 0 })
	waitFor(t, "plan superseded", func() bool {
		p, _ := h.st.GetPlan(t.Context(), id)
		return p.Status == store.PlanSuperseded
	})
	waitFor(t, "re-adopted", func() bool { return h.unit().Inform == core.InformConnected })
	if h.unit().HeldPlanID != 0 {
		t.Fatal("held id must clear")
	}
}

// The setdefault reply never arrives: unibridge sees only HTTP 400 for the forgotten key.
func TestMissedForgetClearsHeldAndFirstPush(t *testing.T) {
	h := start(t)
	h.waitConnected()
	h.ctl.push("v1", demoCfg(t))
	waitFor(t, "held", func() bool { return h.unit().HeldPlanID != 0 })
	id := h.unit().HeldPlanID
	if err := h.e.ApprovePlan(t.Context(), id, "tester"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "first push done", func() bool {
		row, err := h.st.GetUnit(t.Context(), "lab/1")
		return err == nil && row.FirstPushDone
	})
	h.shutdown()
	h.ctl.Forget(informtest.Forget{Version: "missed", RejectForgottenKey: true})
	h.launch()
	waitFor(t, "forgotten", func() bool { return h.count(core.EventForgotten) > 0 })
	waitFor(t, "first push held again", func() bool {
		u := h.unit()
		return u.Inform == core.InformConnected && u.HeldPlanID != 0 && u.HeldPlanID != id
	})
	if row, err := h.st.GetUnit(t.Context(), "lab/1"); err != nil || row.FirstPushDone {
		t.Fatalf("the first-push mark must be clear: %+v %v", row, err)
	}
}

func TestNewRejectsBadConfig(t *testing.T) {
	h := start(t)
	cfg := *h.cfg
	cfg.Targets = append([]config.Target(nil), h.cfg.Targets...)
	cfg.Targets[0].Driver = "nonexistent"
	if _, err := core.New(t.Context(), &cfg, h.st, slog.New(slog.DiscardHandler)); err == nil || !strings.Contains(err.Error(), "nonexistent") {
		t.Fatalf("want unknown driver error, got %v", err)
	}
	cfg.Targets[0].Driver = "sim"
	cfg.Targets[0].Units = []config.Unit{{Index: 1, Model: "NO-SUCH-MODEL", MAC: "auto", Serial: "auto", Gate: config.GateCfg{MaxPorts: 2}}}
	if _, err := core.New(t.Context(), &cfg, h.st, slog.New(slog.DiscardHandler)); err == nil || !strings.Contains(err.Error(), "NO-SUCH-MODEL") {
		t.Fatalf("want unknown model error, got %v", err)
	}
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}
