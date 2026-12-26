// SPDX-License-Identifier: BSD-2-Clause

package seed

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/controller"
	"github.com/dusansimic/unibridge/internal/core"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/secretbox"
	"github.com/dusansimic/unibridge/internal/store"
)

// fakeEngine is core.Engine for one unit: it serializes the calls and checks what core checks.
type fakeEngine struct {
	mu        sync.Mutex
	unit      core.SeedUnit
	err       error         // of BeforeFirstPush, for example a first push that is done
	stopping  bool          // no new write starts
	limit     time.Duration // of the writes
	published []store.Event
}

func (e *fakeEngine) BeforeFirstPush(ctx context.Context, id string, fn func(context.Context, core.SeedUnit) error) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.err != nil {
		return e.err
	}
	if id != e.unit.ID {
		return store.ErrNotFound
	}
	writes, cancel := context.WithTimeout(context.Background(), e.limit)
	defer cancel()
	unit := e.unit
	unit.Config = proto.CloneOf(e.unit.Config)
	unit.Write = func() (context.Context, error) {
		if e.stopping {
			return nil, &core.NotSeedableError{Reason: "unibridge is stopping"}
		}
		return writes, nil
	}
	return fn(ctx, unit)
}

func (e *fakeEngine) Publish(ev store.Event) { e.published = append(e.published, ev) }

type env struct {
	t    *testing.T
	ctx  context.Context
	dir  string
	st   *store.SQLite
	conn *controller.Manager
	eng  *fakeEngine
	m    *Manager
	c    *fake
	log  bytes.Buffer
}

// newEnv has a switch with the uplink on port 1, an access port of VLAN 20 on port 2 and a trunk on port 3. The console
// has no network for VLAN 20 and 30, and port 4 has an override that must not change.
func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, ctx: context.Background(), dir: t.TempDir(), c: newFake(t)}
	e.c.setOverride(t, `{"port_idx":4,"name":"camera","big":9007199254740993,"native_networkconf_id":"n10","tagged_vlan_mgmt":"block_all","forward":"native"}`)
	st, err := store.OpenSQLite(e.ctx, filepath.Join(e.dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	e.st = st
	logger := slog.New(slog.NewTextHandler(&e.log, nil))
	e.conn = controller.New(controller.Options{Store: st, Box: secretbox.New(filepath.Join(e.dir, "t.db.key")), Logger: logger})
	_, err = e.conn.Save(e.ctx, &adminv1.ControllerApi{
		Url: e.c.url, Fingerprint: e.c.fingerprint, ApiKey: &adminv1.Secret{Value: testKey},
	}, "", "alice")
	if err != nil {
		t.Fatal(err)
	}
	unit := testUnit(devPort(1, ids(1)), devPort(2, ids(20)), devPort(3, ids(10), 20, 30), devPort(4, ids(10)))
	e.eng = &fakeEngine{unit: unit, limit: 30 * time.Second}
	e.m = New(Options{Store: st, Connection: e.conn, Engine: e.eng, Logger: logger})
	e.m.wait = func(ctx context.Context, _ time.Duration) error {
		e.c.runJobs()
		return ctx.Err()
	}
	return e
}

var both = []int32{20, 30}

func (e *env) plan(create []int32) *adminv1.SeedPlan {
	e.t.Helper()
	p, err := e.m.Plan(e.ctx, "sw/1", create)
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

// apply plans and applies with the VLANs 20 and 30.
func (e *env) apply(ctx context.Context) *adminv1.Seed {
	e.t.Helper()
	out, err := e.m.Apply(ctx, "sw/1", both, e.plan(both).GetDigest(), "alice")
	if err != nil {
		e.t.Fatal(err)
	}
	// The record and the answer are the same.
	rows, err := e.m.List(e.ctx, "sw/1")
	if err != nil || len(rows) == 0 || !proto.Equal(rows[0], out) {
		e.t.Fatalf("record %v %v, answer %v", rows, err, out)
	}
	return out
}

// result is the status of each write of a seed, one letter each: done, failed, unknown, skipped.
func result(s *adminv1.Seed) string {
	var out strings.Builder
	for _, w := range s.GetWrites() {
		out.WriteString(map[adminv1.SeedWriteStatus]string{1: "D", 2: "F", 3: "U", 4: "S"}[w.GetStatus()])
	}
	return out.String()
}

func (e *env) want(s *adminv1.Seed, status adminv1.SeedStatus, writes, errText string) {
	e.t.Helper()
	all := s.GetError()
	for _, w := range s.GetWrites() {
		all += " " + w.GetError()
	}
	if s.GetStatus() != status || result(s) != writes || !strings.Contains(all, errText) || s.GetFinishedAt() == nil ||
		s.GetCreatedBy() != "alice" {
		e.t.Fatalf("status %s, writes %s, error %q; want %s %s %q", s.GetStatus(), result(s), all, status, writes, errText)
	}
}

func (e *env) noWrite(err, want error) {
	e.t.Helper()
	if !errors.Is(err, want) {
		e.t.Fatalf("got %v, want %v", err, want)
	}
	if w := e.c.writes(); len(w) != 0 {
		e.t.Fatalf("writes %v", w)
	}
	if rows, err := e.m.List(e.ctx, "sw/1"); err != nil || len(rows) != 0 {
		e.t.Fatalf("records %v %v", rows, err)
	}
}

// noKey fails when the key is in the database, the log, an event or one of the values.
func (e *env) noKey(values ...any) {
	e.t.Helper()
	all := e.log.String() + fmt.Sprint(values...) + fmt.Sprint(e.eng.published)
	files, err := filepath.Glob(filepath.Join(e.dir, "t.db*"))
	if err != nil {
		e.t.Fatal(err)
	}
	for _, f := range files {
		if !strings.HasSuffix(f, ".key") {
			b, err := os.ReadFile(f) //nolint:gosec // a file of the test
			if err != nil {
				e.t.Fatal(err)
			}
			all += string(b)
		}
	}
	if strings.Contains(all, testKey) {
		e.t.Fatal("the API key is visible")
	}
}

const (
	applied = adminv1.SeedStatus_SEED_STATUS_APPLIED
	failed  = adminv1.SeedStatus_SEED_STATUS_FAILED
)

func TestPlanWritesNothing(t *testing.T) {
	e := newEnv(t)
	p := e.plan(nil)
	if p.GetSite() != "default" || p.GetControllerUrl() != e.c.url || p.GetDeviceName() != "lab switch" || p.GetDigest() == "" ||
		len(p.GetMissingVlans()) != 2 || len(p.GetWrites()) != 0 || len(p.GetSkipped()) != 3 {
		t.Fatalf("%v", p)
	}
	if again := e.plan(nil); !proto.Equal(p, again) {
		t.Fatal("the same config gives another plan")
	}
	if other := e.plan(both); other.GetDigest() == p.GetDigest() || len(other.GetWrites()) != 4 {
		t.Fatalf("%v", other)
	}
	_, err := e.m.Apply(e.ctx, "sw/1", nil, p.GetDigest(), "alice")
	e.noWrite(err, ErrNothing)
}

func TestApply(t *testing.T) {
	e := newEnv(t)
	camera := e.c.override(4)
	s := e.apply(e.ctx)
	e.want(s, applied, "DDDD", "")
	want := []string{"POST rest/networkconf", "POST rest/networkconf", "PUT rest/device/" + testDevice}
	if got := e.c.writes(); !slices.Equal(got, want) {
		t.Fatalf("writes %v", got)
	}
	if e.c.bodies[0] != `{"name":"VLAN 20","purpose":"vlan-only","enabled":true,"vlan_enabled":true,"vlan":20}` {
		t.Fatalf("network %s", e.c.bodies[0])
	}
	for port, want := range map[int32]string{
		1: "",
		2: `{"forward":"native","native_networkconf_id":"created-1","port_idx":2,"tagged_vlan_mgmt":"block_all","voice_networkconf_id":""}`,
		3: `{"excluded_networkconf_ids":["n1"],"forward":"customize","native_networkconf_id":"n10","port_idx":3,"tagged_vlan_mgmt":"custom","voice_networkconf_id":""}`,
		4: strings.TrimSuffix(camera, "}") + `,"voice_networkconf_id":""}`, // all other fields stay
	} {
		if got := e.c.override(port); got != want {
			t.Errorf("port %d: %s", port, got)
		}
	}
	// UniFi now has the config of the device: the first push changes nothing on the written ports. Only the uplink, which
	// is never written, still differs.
	p := e.plan(nil)
	if len(p.GetWrites()) != 0 || len(p.GetChanges()) != 1 || p.GetChanges()[0].GetPort() != 1 || len(p.GetMissingVlans()) != 0 {
		t.Fatalf("after the seed: %v", p)
	}

	ev := e.eng.published
	if len(ev) != 1 || ev[0].Kind != core.EventSeedApplied || ev[0].UnitID != "sw/1" || ev[0].ID == 0 ||
		ev[0].Message != "seed of the UniFi config applied: 4 of 4 writes done, by alice" {
		t.Fatalf("events %+v", ev)
	}
	// All users read events: they have no name of a network and no name of the device.
	if all := fmt.Sprint(ev[0].Message, ev[0].Data); strings.Contains(all, "VLAN 20") || strings.Contains(all, "lab switch") {
		t.Fatalf("event %s", all)
	}
	e.noKey(s, p)
}

func TestStale(t *testing.T) {
	e := newEnv(t)
	digest := e.plan(both).GetDigest()
	_, err := e.m.Apply(e.ctx, "sw/1", both, "0000", "alice")
	e.noWrite(err, ErrStale)
	// Another selection is another plan.
	_, err = e.m.Apply(e.ctx, "sw/1", ids(20), digest, "alice")
	e.noWrite(err, ErrStale)
	// A name that the admin saw changes.
	e.c.networks[1]["name"] = "renamed"
	_, err = e.m.Apply(e.ctx, "sw/1", both, digest, "alice")
	e.noWrite(err, ErrStale)
	// An override changes.
	digest = e.plan(both).GetDigest()
	e.c.setOverride(t, `{"port_idx":2,"x":1}`)
	_, err = e.m.Apply(e.ctx, "sw/1", both, digest, "alice")
	e.noWrite(err, ErrStale)
	// The connection is saved again, for example for another console.
	digest = e.plan(both).GetDigest()
	old, err := e.conn.Get(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	api := old.GetApi()
	api.ApiKey = &adminv1.Secret{Value: testKey}
	if _, err := e.conn.Save(e.ctx, api, old.GetEtag(), "bob"); err != nil {
		t.Fatal(err)
	}
	_, err = e.m.Apply(e.ctx, "sw/1", both, digest, "alice")
	e.noWrite(err, ErrStale)
	// The device changes.
	digest = e.plan(both).GetDigest()
	e.eng.unit.Config.Ports[1] = devPort(2, ids(30))
	_, err = e.m.Apply(e.ctx, "sw/1", both, digest, "alice")
	e.noWrite(err, ErrStale)
}

// Two admins apply the same plan: the second one does not write it again.
func TestApplyTwice(t *testing.T) {
	e := newEnv(t)
	digest := e.plan(both).GetDigest()
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Go(func() { _, errs[i] = e.m.Apply(e.ctx, "sw/1", both, digest, "alice") })
	}
	wg.Wait()
	if errs[0] != nil {
		errs[0], errs[1] = errs[1], errs[0]
	}
	if errs[0] != nil || !errors.Is(errs[1], ErrStale) || len(e.c.writes()) != 3 {
		t.Fatalf("%v %v", errs, e.c.writes())
	}
}

func TestNotAvailable(t *testing.T) {
	e := newEnv(t)
	digest := e.plan(both).GetDigest()
	// The first push was done between the plan and the apply.
	e.eng.err = &core.NotSeedableError{Reason: "the first push is on the device already"}
	_, err := e.m.Apply(e.ctx, "sw/1", both, digest, "alice")
	var not *core.NotSeedableError
	if !errors.As(err, &not) || len(e.c.writes()) != 0 {
		t.Fatalf("%v %v", err, e.c.writes())
	}
	e.eng.err = nil

	old, err := e.conn.Get(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.conn.Delete(e.ctx, old.GetEtag(), "alice"); err != nil {
		t.Fatal(err)
	}
	_, err = e.m.Apply(e.ctx, "sw/1", both, digest, "alice")
	e.noWrite(err, controller.ErrNoConnection)
}

func TestWriteFails(t *testing.T) {
	// The second network exists since the plan: here the fake refuses it.
	e := newEnv(t)
	e.c.post = func(n int, w http.ResponseWriter) bool {
		if n == 2 {
			refuse(w, http.StatusBadRequest, "api.err.VlanUsed")
		}
		return n == 2
	}
	s := e.apply(e.ctx)
	e.want(s, failed, "DFSS", "api.err.VlanUsed")
	if len(e.c.writes()) != 2 {
		t.Fatalf("writes %v", e.c.writes())
	}
	if ev := e.eng.published; len(ev) != 1 || ev[0].Kind != core.EventSeedFailed ||
		ev[0].Message != "seed of the UniFi config failed: 1 of 4 writes done, by alice" || ev[0].Data["skipped"] != 2 {
		t.Fatalf("events %+v", ev)
	}

	// The PUT is refused.
	e = newEnv(t)
	e.c.put = func(w http.ResponseWriter) bool {
		refuse(w, http.StatusBadRequest, "api.err.InvalidInterfaceSpeedDuplex")
		return true
	}
	e.want(e.apply(e.ctx), failed, "DDFF", "api.err.InvalidInterfaceSpeedDuplex")
}

// The console gets a write and gives no answer.
func TestNoAnswer(t *testing.T) {
	// The connection breaks after the console stored the ports.
	e := newEnv(t)
	e.c.stored = func() { panic(http.ErrAbortHandler) }
	e.want(e.apply(e.ctx), failed, "DDUU", "can be made or not")

	// The answer does not come in time.
	e = newEnv(t)
	release := make(chan struct{})
	defer close(release)
	e.c.post = func(int, http.ResponseWriter) bool { <-release; return true }
	digest := e.plan(both).GetDigest()
	e.eng.limit = 300 * time.Millisecond
	s, err := e.m.Apply(e.ctx, "sw/1", both, digest, "alice")
	if err != nil {
		t.Fatal(err)
	}
	e.want(s, failed, "USSS", "can be made or not")

	// A proxy answers for a console that can have done the write.
	e = newEnv(t)
	e.c.put = func(w http.ResponseWriter) bool {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, "<html>bad gateway</html>")
		return true
	}
	e.want(e.apply(e.ctx), failed, "DDUU", "HTTP status 502")
}

// The console changes a value without an error.
func TestReadBackDiffers(t *testing.T) {
	e := newEnv(t)
	e.c.stored = func() {
		e.c.mu.Lock()
		defer e.c.mu.Unlock()
		byPort, _ := overridesByPort(e.c.overrides)
		byPort[2]["native_networkconf_id"] = raw("n1")
	}
	s := e.apply(e.ctx)
	e.want(s, failed, "DDFD", "did not store")

	// A port that unibridge does not write changes.
	e = newEnv(t)
	e.c.stored = func() {
		e.c.mu.Lock()
		defer e.c.mu.Unlock()
		byPort, _ := overridesByPort(e.c.overrides)
		byPort[4]["name"] = raw("x")
	}
	e.want(e.apply(e.ctx), failed, "DDDD", "override of port 4")

	// The read back fails: the ports can be written or not.
	e = newEnv(t)
	digest := e.plan(both).GetDigest()
	e.c.getDev = func(_ int, w http.ResponseWriter) bool {
		if len(e.c.writes()) == 3 {
			refuse(w, http.StatusInternalServerError, "api.err.Unknown")
			return true
		}
		return false
	}
	s, err := e.m.Apply(e.ctx, "sw/1", both, digest, "alice")
	if err != nil {
		t.Fatal(err)
	}
	e.want(s, failed, "DDUU", "reading it back failed")
}

func TestSomeoneChangesAPortBeforeTheWrite(t *testing.T) {
	e := newEnv(t)
	e.c.post = func(n int, _ http.ResponseWriter) bool {
		if n == 2 {
			e.c.setOverride(t, `{"port_idx":3,"name":"someone"}`)
		}
		return false
	}
	e.want(e.apply(e.ctx), failed, "DDSS", "someone changed port 3")
	if slices.ContainsFunc(e.c.writes(), func(w string) bool { return strings.HasPrefix(w, "PUT") }) {
		t.Fatal("the ports are written")
	}

	// A change of another port stays in the write.
	e = newEnv(t)
	e.c.post = func(n int, _ http.ResponseWriter) bool {
		if n == 1 {
			e.c.setOverride(t, `{"port_idx":7,"name":"someone"}`)
		}
		return false
	}
	e.want(e.apply(e.ctx), applied, "DDDD", "")
	if got := e.c.override(7); got != `{"name":"someone","port_idx":7,"voice_networkconf_id":""}` {
		t.Fatalf("port 7: %s", got)
	}
}

// A new network would be on the trunk port, and no admin saw that. A removed one would give a port another network.
func TestSomeoneChangesTheNetworks(t *testing.T) {
	for name, change := range map[string]func(*fake){
		"new": func(f *fake) {
			f.networks = append(f.networks, map[string]any{"_id": "n77", "name": "x", "purpose": "vlan-only", "vlan_enabled": true, "vlan": 77})
		},
		"removed": func(f *fake) { f.networks = slices.Delete(f.networks, 1, 2) },
		"VLAN":    func(f *fake) { f.networks[1]["vlan"] = 11 },
	} {
		e := newEnv(t)
		e.m.wait = func(context.Context, time.Duration) error {
			e.c.mu.Lock()
			defer e.c.mu.Unlock()
			change(e.c)
			return nil
		}
		s := e.apply(e.ctx)
		if result(s) != "DDSS" || !strings.Contains(s.GetError(), "someone changed the networks") {
			t.Errorf("%s: %s %s", name, result(s), s.GetError())
		}
	}
	e := newEnv(t)
	e.m.wait = func(context.Context, time.Duration) error { e.c.networks[1]["name"] = "renamed"; return nil }
	e.want(e.apply(e.ctx), applied, "DDDD", "")
}

// A record that could not be saved at the end does not block the unit until the next start.
func TestOldRunningRecord(t *testing.T) {
	e := newEnv(t)
	for _, unit := range []string{"sw/1", "other/1"} {
		if _, err := e.st.CreateSeed(e.ctx, store.Seed{UnitID: unit, Status: store.SeedRunning, CreatedBy: "alice"}); err != nil {
			t.Fatal(err)
		}
	}
	e.plan(nil)
	for unit, want := range map[string]adminv1.SeedStatus{
		"sw/1": adminv1.SeedStatus_SEED_STATUS_INTERRUPTED, "other/1": adminv1.SeedStatus_SEED_STATUS_RUNNING,
	} {
		if got, err := e.m.List(e.ctx, unit); err != nil || len(got) != 1 || got[0].GetStatus() != want {
			t.Errorf("%s: %v %v", unit, got, err)
		}
	}
}

func TestGateState(t *testing.T) {
	e := newEnv(t)
	for _, held := range []bool{true, false} {
		e.eng.unit.HoldsFirstPush = held
		if e.plan(nil).GetFirstPushHeld() != held {
			t.Errorf("held %v", held)
		}
	}
}

// The console excludes a new network from the ports that have a custom list, a little after it made the network.
func TestNewNetworkOnCustomPorts(t *testing.T) {
	const port5 = `{"port_idx":5,"native_networkconf_id":"n1","tagged_vlan_mgmt":"custom","forward":"customize","excluded_networkconf_ids":["n10"]}`
	setup := func() *env {
		e := newEnv(t)
		// Port 2 has to carry the new VLAN 20, and port 5 is equal without it.
		e.eng.unit = testUnit(devPort(1, ids(1)), devPort(2, ids(1), 10, 20), devPort(4, ids(10)), devPort(5, ids(1)))
		e.c.setOverride(t, `{"port_idx":2,"name":"trunk","native_networkconf_id":"n1","tagged_vlan_mgmt":"custom","forward":"customize","excluded_networkconf_ids":[]}`)
		e.c.setOverride(t, port5)
		return e
	}
	apply := func(e *env) *adminv1.Seed {
		p := e.plan(ids(20))
		if len(p.GetWrites()) != 2 || p.GetWrites()[1].GetPort() != 2 {
			t.Fatalf("writes %v", p.GetWrites())
		}
		// The admin sees the value that UniFi has after the new network.
		if f := p.GetWrites()[1].GetFields(); len(f) != 1 || f[0].GetBefore() != "new network VLAN 20" || f[0].GetAfter() != "none" {
			t.Fatalf("fields %v", f)
		}
		s, err := e.m.Apply(e.ctx, "sw/1", ids(20), p.GetDigest(), "alice")
		if err != nil {
			t.Fatal(err)
		}
		return s
	}

	e := setup()
	e.want(apply(e), applied, "DD", "")
	if got := e.c.override(2); !strings.Contains(got, `"excluded_networkconf_ids":[]`) || !strings.Contains(got, `"name":"trunk"`) {
		t.Fatalf("port 2: %s", got)
	}
	if got := e.c.override(5); !strings.Contains(got, `"excluded_networkconf_ids":["n10","created-1"]`) {
		t.Fatalf("port 5: %s", got)
	}

	// A console that does it later than unibridge waits: the seed must not say that the port is written.
	e = setup()
	waits := 0
	e.m.wait = func(context.Context, time.Duration) error {
		if waits++; waits == 2 {
			e.c.runJobs()
		}
		return nil
	}
	e.want(apply(e), failed, "DF", "did not store")

	// The time limit ends in a wait.
	for n, want := range map[int]string{1: "DS", 2: "DU"} {
		e = setup()
		waits = 0
		e.m.wait = func(context.Context, time.Duration) error {
			if waits++; waits == n {
				return context.DeadlineExceeded
			}
			return nil
		}
		e.want(apply(e), failed, want, "deadline")
	}
}

func TestWait(t *testing.T) {
	if err := wait(context.Background(), time.Millisecond); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := wait(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// A seed with ports only reads the device again before its first write.
func TestPortsOnly(t *testing.T) {
	e := newEnv(t)
	e.eng.unit.Config = testUnit(devPort(1, ids(1)), devPort(2, ids(10))).Config
	p := e.plan(nil)
	e.c.getDev = func(n int, _ http.ResponseWriter) bool {
		if n == 3 { // 1 is the plan, 2 the one of the apply
			e.c.setOverride(t, `{"port_idx":2,"name":"someone"}`)
		}
		return false
	}
	s, err := e.m.Apply(e.ctx, "sw/1", nil, p.GetDigest(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	e.want(s, failed, "S", "someone changed port 2")
	if len(e.c.writes()) != 0 {
		t.Fatalf("writes %v", e.c.writes())
	}
}

func TestEndedRequest(t *testing.T) {
	// Before the first write, the end of the request stops the seed.
	e := newEnv(t)
	digest := e.plan(both).GetDigest()
	ctx, cancel := context.WithCancel(e.ctx)
	e.c.getDev = func(int, http.ResponseWriter) bool { cancel(); return false }
	_, err := e.m.Apply(ctx, "sw/1", both, digest, "alice")
	if err == nil || len(e.c.writes()) != 0 {
		t.Fatalf("%v %v", err, e.c.writes())
	}

	// After it, all writes go on.
	e = newEnv(t)
	ctx, cancel = context.WithCancel(e.ctx)
	defer cancel()
	e.c.post = func(int, http.ResponseWriter) bool { cancel(); return false }
	e.want(e.apply(ctx), applied, "DDDD", "")
}

func TestShutdown(t *testing.T) {
	e := newEnv(t)
	e.c.post = func(int, http.ResponseWriter) bool {
		e.eng.stopping = true // the engine has the lock: the write function reads it after this request
		return false
	}
	s := e.apply(e.ctx)
	e.want(s, failed, "DSSS", "stopping")
	if len(e.c.writes()) != 1 {
		t.Fatalf("writes %v", e.c.writes())
	}
}

// A seed that ran when unibridge stopped becomes "interrupted".
func TestLoad(t *testing.T) {
	e := newEnv(t)
	row, err := e.st.CreateSeed(e.ctx, store.Seed{
		UnitID: "sw/1", Status: store.SeedRunning, CreatedBy: "alice", Changes: []*modelv1.Change{{Port: 2}},
		Writes: []*adminv1.SeedWrite{
			{Vlan: 20, Status: adminv1.SeedWriteStatus_SEED_WRITE_STATUS_DONE},
			{Vlan: 30, Status: adminv1.SeedWriteStatus_SEED_WRITE_STATUS_UNKNOWN},
			{Port: 2},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	e.m.Load(e.ctx)
	got, err := e.m.List(e.ctx, "sw/1")
	if err != nil || len(got) != 1 || got[0].GetId() != row.ID {
		t.Fatal(got, err)
	}
	e.want(got[0], adminv1.SeedStatus_SEED_STATUS_INTERRUPTED, "DUS", "check the config in UniFi")
}

// The record is saved before each write: without it nothing is sent.
type brokenStore struct {
	store.SeedStore
	fail bool
}

func (b *brokenStore) UpdateSeed(ctx context.Context, s store.Seed, evs ...*store.Event) error {
	if b.fail {
		return errors.New("disk full")
	}
	return b.SeedStore.UpdateSeed(ctx, s, evs...)
}

func TestNoRecordNoWrite(t *testing.T) {
	e := newEnv(t)
	broken := &brokenStore{SeedStore: e.st, fail: true}
	e.m.o.Store = broken
	s, err := e.m.Apply(e.ctx, "sw/1", both, e.plan(both).GetDigest(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(e.c.writes()) != 0 || result(s) != "SSSS" || !strings.Contains(s.GetError(), "disk full") {
		t.Fatalf("%v %v", e.c.writes(), s)
	}
	if !strings.Contains(e.log.String(), "not saved") || len(e.eng.published) != 0 {
		t.Fatalf("log %s", e.log.String())
	}
}

// Text of the console has a limited length and never the key.
func TestConsoleText(t *testing.T) {
	e := newEnv(t)
	e.c.networks[1]["name"] = testKey + strings.Repeat("é", 500)
	p := e.plan(both)
	for _, w := range p.GetWrites() {
		for _, f := range w.GetFields() {
			if len([]rune(f.GetAfter())) > 128+64 { // a list of names has more than one
				t.Errorf("long field %d", len(f.GetAfter()))
			}
		}
	}
	e.noKey(p)
}
