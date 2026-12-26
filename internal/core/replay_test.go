// SPDX-License-Identifier: BSD-2-Clause

package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"oddparts.dev/unifi-emu/inform"

	"github.com/dusansimic/unibridge/internal/config"
	_ "github.com/dusansimic/unibridge/internal/driver/sim"
	finform "github.com/dusansimic/unibridge/internal/frontend/inform"
	"github.com/dusansimic/unibridge/internal/record"
	"github.com/dusansimic/unibridge/internal/redact"
	"github.com/dusansimic/unibridge/internal/store"
)

var updateReplay = flag.Bool("update", false, "rewrite the golden.json files of the replay sets")

// replaySet is set.json: what the replay must know and the recorded files do not have.
type replaySet struct {
	Source      string `json:"source"`       // which controller, how it was recorded
	ForgetAfter int    `json:"forget_after"` // controller.forget_after of the recorded unibridge
}

// replayStep is the outcome of one recorded reply. Replies without an outcome are not in golden.json.
type replayStep struct {
	File string `json:"file"` // "restart" for the start of unibridge before the next file
	// The new plan: its status is "none" for a push without a plan, and "kept" when a held plan is still the right one.
	CfgVersion   string              `json:"cfgversion,omitempty"`
	Plan         string              `json:"plan,omitempty"`
	GateReasons  []string            `json:"gate_reasons,omitempty"`
	Changes      []string            `json:"changes,omitempty"`
	CommitErrors []store.CommitError `json:"commit_errors,omitempty"`
	// The held plan after the approval. It can be the plan of an earlier step.
	Approved       string              `json:"approved,omitempty"`
	ApprovedErrors []store.CommitError `json:"approved_errors,omitempty"`
	Events         []string            `json:"events,omitempty"`
}

// TestReplay plays the recorded replies of each testdata/network-*/ set through the inform session, the reconciler and
// the sim driver. docs/upgrade-unifi.md tells how to record a set.
func TestReplay(t *testing.T) {
	sets, err := filepath.Glob(filepath.Join("..", "..", "testdata", "network-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(sets) == 0 {
		t.Fatal("no testdata/network-*/ set found")
	}
	for _, dir := range sets {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			t.Parallel()
			replay(t, dir)
		})
	}
}

func replay(t *testing.T, dir string) {
	set, files, trips := loadReplaySet(t, dir)
	steps := play(t, set, files, trips)
	if !slices.ContainsFunc(steps, func(s replayStep) bool { return s.CfgVersion != "" }) {
		t.Fatal("the set has no config push")
	}
	checkReplayGolden(t, filepath.Join(dir, "golden.json"), steps)
}

// play replays the round trips and returns the steps that have an outcome.
func play(t *testing.T, set replaySet, files []string, trips []record.File) (steps []replayStep) {
	t.Helper()
	ctl := &replayController{t: t}
	red := redact.NewFixtureCheck() // an error message that the recorder masks is masked here too
	start := replayUnits(t, set, trips[0], ctl)
	p := &replayPlayer{t: t}
	p.start(start())
	for i, trip := range trips {
		if trip.Restart {
			p.stop()
			p.start(start())
			steps = p.finish(steps, replayStep{File: "restart"}, "")
		}
		if _, _, waiting := p.u.runner.Pending(); waiting != trip.CfgWaiting {
			t.Fatalf("%s: a config push waits in the unit: %v, in the recorded unit: %v (an approval during an inform is not supported: record again)",
				files[i], waiting, trip.CfgWaiting)
		}
		ctl.reply(trip)
		p.u.runner.InformOnce(t.Context())
		p.u.e.wg.Wait() // onForgotten
		if ctl.sent == nil {
			t.Fatalf("%s: the unit sent no inform", files[i])
		}
		// The unit must be in the same state as the recorded one.
		for _, k := range []string{"model", "default", "cfgversion", "inform_url"} {
			if ctl.sent[k] != trip.Sent[k] {
				t.Fatalf("%s: the unit sent %s=%v, the recorded unit sent %v", files[i], k, ctl.sent[k], trip.Sent[k])
			}
		}
		// A pending unit can still send old errors: the engine clears them a moment after the forget.
		if got, want := refusedSettings(red.Map(ctl.sent)), refusedSettings(trip.Sent); trip.Sent["default"] == false && !slices.Equal(got, want) {
			t.Fatalf("%s: the unit reported commit errors for %v, the recorded unit for %v", files[i], got, want)
		}
		// The next inform has the version of an applied push. But a reply with only mgmt_cfg can set the version of a push
		// that still waits, so the recorder tells that.
		applied := ""
		if i+1 < len(trips) && !trips[i+1].CfgWaiting {
			applied, _ = trips[i+1].Sent["cfgversion"].(string)
		}
		steps = p.finish(steps, replayStep{File: files[i]}, applied)
	}
	p.stop()
	return steps
}

// replayPlayer does the work of the reconcile loop and of the admin.
type replayPlayer struct {
	t           *testing.T
	u           *unitRT
	events      <-chan Event
	unsubscribe func()
	lastPlan    int64
	gcm         bool
}

func (p *replayPlayer) start(u *unitRT) {
	p.u = u
	p.events, p.unsubscribe = u.e.Subscribe()
	u.wakeForPending() // as in reconcileLoop
}

func (p *replayPlayer) stop() {
	p.t.Helper()
	if n := p.u.e.DroppedEvents(); n > 0 {
		p.t.Fatalf("%d events are lost. Does the set have many unknown config keys? Add them to internal/redact/fixture.go", n)
	}
	p.unsubscribe()
}

// finish plans a new push, approves the held plan and collects the outcome. applied is the cfgversion that the recorded
// unit has applied before its next inform: the recorded admin approved the held plan if it is the one of the plan.
func (p *replayPlayer) finish(steps []replayStep, step replayStep, applied string) []replayStep {
	p.t.Helper()
	u, st := p.u, p.u.e.st
	select {
	case <-u.wake: // as in reconcileLoop
		step.CfgVersion, _, _ = u.runner.Pending()
		if u.reconcile(p.t.Context()) {
			p.t.Fatalf("%s: planning failed", step.File)
		}
		plan := newestPlan(p.t, u, p.lastPlan)
		switch {
		case plan != nil:
			p.lastPlan = plan.ID
			step.Plan, step.GateReasons, step.CommitErrors = string(plan.Status), plan.GateReasons, plan.CommitErrors
			for _, c := range plan.Changes {
				step.Changes = append(step.Changes, fmt.Sprintf("%s port=%d vlan=%d %s: %q -> %q",
					strings.TrimPrefix(c.GetKind().String(), "CHANGE_KIND_"), c.GetPort(), c.GetVlan(), c.GetField(), c.GetOldValue(), c.GetNewValue()))
			}
		case u.held != nil:
			step.Plan, step.CommitErrors = "kept", toStoreErrors(u.held.rejected) // the push can refuse other settings now
		default:
			step.Plan = "none"
			if ce := u.commit.Load(); ce != nil {
				step.CommitErrors = toStoreErrors(*ce)
			}
		}
	default:
	}
	if u.held != nil && applied == u.held.cfgver {
		id := u.held.id
		if err := u.e.ApprovePlan(p.t.Context(), id, "replay"); err != nil {
			p.t.Fatalf("%s: %v", step.File, err)
		}
		plan, err := st.GetPlan(p.t.Context(), id)
		if err != nil {
			p.t.Fatal(err)
		}
		step.Approved, step.ApprovedErrors = string(plan.Status), plan.CommitErrors
	}
	for len(p.events) > 0 {
		ev := <-p.events
		text := ev.Kind + ": " + ev.Message
		if strings.HasPrefix(ev.Message, "undecodable reply") {
			p.t.Fatalf("%s: %s", step.File, ev.Message)
		}
		if ev.Kind == EventForgotten {
			text += fmt.Sprintf(" (%v)", ev.Data["reason"])
		}
		step.Events = append(step.Events, text)
	}
	if now := u.runner.SessionState().UseAESGCM; now != p.gcm {
		p.gcm = now
		step.Events = append(step.Events, fmt.Sprintf("session: use_aes_gcm=%v", now))
	}
	if step.Plan != "" || step.Approved != "" || step.Events != nil {
		steps = append(steps, step)
	}
	return steps
}

// The controller sends a push again after a restart. The unit then plans it at the start, and the admin can approve the
// plan from before the restart.
func TestReplayRestartWithHeldPlan(t *testing.T) {
	t.Parallel()
	set, files, trips := loadReplaySet(t, "../../testdata/network-10.6.109")
	again := trips[2] // the first push
	again.Restart, again.CfgWaiting = true, true
	trips = slices.Insert(trips[:4:4], 3, again)
	files = slices.Insert(files[:4:4], 3, "again")
	var got []string
	for _, s := range play(t, set, files, trips) {
		got = append(got, s.File+" "+s.Plan+" "+s.Approved)
	}
	want := []string{files[1] + "  ", files[2] + " held ", "restart kept ", "again  applied"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// A reply with only mgmt_cfg can set the version of a held push. The next inform has that version, but the plan is not
// approved.
func TestReplayVersionWithoutApproval(t *testing.T) {
	t.Parallel()
	set, files, trips := loadReplaySet(t, "../../testdata/network-10.6.109")
	mgmt := trips[2] // the first push
	mgmt.CfgWaiting = true
	mgmt.Reply = maps.Clone(mgmt.Reply)
	delete(mgmt.Reply, "system_cfg")
	noop := trips[3] // its inform has the version of the push
	waits := noop
	waits.CfgWaiting = true
	trips = append(trips[:3:3], mgmt, waits, noop)
	files = append(files[:3:3], "mgmt", "waits", "noop")
	var got []string
	for _, s := range play(t, set, files, trips) {
		got = append(got, s.File+" "+s.Plan+" "+s.Approved)
	}
	want := []string{files[1] + "  ", files[2] + " held ", "waits  applied"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// The session needs the version in mgmt_cfg. When it is masked, the next informs have the same masked version, so only the
// check of the file can find it.
func TestReplayMaskedVersion(t *testing.T) {
	t.Parallel()
	_, _, trips := loadReplaySet(t, "../../testdata/network-10.6.109")
	f, red := trips[1], redact.NewFixtureCheck() // the adoption
	if err := checkReplayFile(red, f); err != nil {
		t.Fatal(err)
	}
	f.Reply = maps.Clone(f.Reply)
	cfg := f.Reply["mgmt_cfg"].(string)
	f.Reply["mgmt_cfg"] = regexp.MustCompile(`(?m)^cfgversion=.*$`).ReplaceAllString(cfg, "cfgversion="+redact.Mask)
	if f.Reply["mgmt_cfg"] == cfg {
		t.Fatal("the adoption has no version")
	}
	if err := checkReplayFile(red, f); err == nil {
		t.Fatal("the masked version is not found")
	}
}

// The same push can come again with other refused settings. The held plan stays, but its errors are new.
func TestReplayKeptPlanErrors(t *testing.T) {
	t.Parallel()
	set, files, trips := loadReplaySet(t, "../../testdata/network-10.6.109")
	again := trips[2] // the first push
	again.CfgWaiting = true
	again.Reply = maps.Clone(again.Reply)
	again.Reply["system_cfg"] = again.Reply["system_cfg"].(string) + "\nswitch.stp.status=enabled"
	steps := play(t, set, append(files[:3:3], "again"), append(trips[:3:3], again))
	last := steps[len(steps)-1]
	want := []store.CommitError{{Key: "switch.stp.status", Message: "not supported by this device"}}
	if last.Plan != "kept" || !slices.Equal(last.CommitErrors, want) {
		t.Fatalf("got %+v", last)
	}
}

// A push with the default key does not adopt the unit.
func TestReplayDefaultKey(t *testing.T) {
	t.Parallel()
	set, files, trips := loadReplaySet(t, "../../testdata/network-10.6.109")
	push := trips[1] // the adoption
	push.Reply = maps.Clone(push.Reply)
	cfg := push.Reply["mgmt_cfg"].(string)
	push.Reply["mgmt_cfg"] = strings.Replace(cfg, "authkey="+redact.Mask, "authkey="+redact.DefaultKeyMask, 1)
	if push.Reply["mgmt_cfg"] == cfg {
		t.Fatal("the adoption has no key")
	}
	for _, s := range play(t, set, files[:2], []record.File{trips[0], push}) {
		if slices.ContainsFunc(s.Events, func(e string) bool { return strings.HasPrefix(e, EventAdopted) }) {
			t.Fatalf("the unit is adopted: %+v", s)
		}
	}
}

// Only a row of HTTP 400 answers is a forget. An inform without an answer and a restart end the row, and an answer after a
// redirect is not a part of it. So the recording must have them.
func TestReplayForgetRow(t *testing.T) {
	t.Parallel()
	set, _, trips := loadReplaySet(t, "../../testdata/network-10.6.109")
	set.ForgetAfter = 2
	ctl := &replayController{t: t}
	start := replayUnits(t, set, trips[0], ctl)
	u := start()
	adopted := func(answers ...record.File) bool {
		for _, a := range answers {
			if a.Restart {
				u = start()
			}
			ctl.reply(a)
			u.runner.InformOnce(t.Context())
			u.e.wg.Wait() // onForgotten
		}
		return u.runner.SessionState().Adopted
	}
	bad, none, moved := record.File{Status: 400}, record.File{}, record.File{Status: 400, Redirected: true}
	restarted := record.File{Status: 400, Restart: true}
	if !adopted(trips[:3]...) {
		t.Fatal("the unit is not adopted")
	}
	if !adopted(bad, none, bad, moved, bad, restarted, none) {
		t.Fatal("the unit was forgotten without a row of HTTP 400 answers")
	}
	if adopted(bad, bad) {
		t.Fatal("the unit was not forgotten")
	}
}

// refusedSettings returns the commit_errors in an inform.
func refusedSettings(sent map[string]any) []string {
	var list []string
	errs, _ := sent["commit_errors"].([]any)
	for _, e := range errs {
		m, _ := e.(map[string]any)
		list = append(list, fmt.Sprintf("%v: %v", m["key"], m["message"]))
	}
	return list
}

func newestPlan(t *testing.T, u *unitRT, after int64) *store.Plan {
	t.Helper()
	plans, err := u.e.st.ListPlans(t.Context(), store.PlanFilter{UnitID: u.id})
	if err != nil {
		t.Fatal(err)
	}
	var newest *store.Plan
	for i := range plans {
		if plans[i].ID > after && (newest == nil || plans[i].ID > newest.ID) {
			newest = &plans[i]
		}
	}
	return newest
}

// loadReplaySet reads a set and checks that it is complete and redacted.
func loadReplaySet(t *testing.T, dir string) (set replaySet, files []string, trips []record.File) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	red := redact.NewFixtureCheck()
	for _, e := range entries {
		switch e.Name() {
		case "set.json":
			readJSON(t, filepath.Join(dir, e.Name()), &set)
			continue
		case "golden.json":
			continue
		}
		m := record.FileName.FindStringSubmatch(e.Name())
		if m == nil {
			t.Fatalf("%s is not a file of a replay set", e.Name())
		}
		if n, _ := strconv.Atoi(m[1]); n != len(files)+1 {
			t.Fatalf("round trip %04d is missing: the recording is not complete", len(files)+1)
		}
		var f record.File
		readJSON(t, filepath.Join(dir, e.Name()), &f)
		if err := checkReplayFile(red, f); err != nil {
			t.Fatalf("%s: %v", e.Name(), err)
		}
		files, trips = append(files, strings.TrimSuffix(e.Name(), ".json")), append(trips, f)
	}
	if len(files) == 0 {
		t.Fatal("the set has no round trips")
	}
	if set.Source == "" || set.ForgetAfter == 0 {
		t.Fatal("set.json must have source and forget_after")
	}
	return set, files, trips
}

// checkReplayFile checks that a file is redacted, and that the replay has all that it needs.
func checkReplayFile(red *redact.Fixture, f record.File) error {
	if !reflect.DeepEqual(red.Map(f.Sent), f.Sent) || !reflect.DeepEqual(red.Map(f.Reply), f.Reply) {
		return errors.New("it has values that the redaction would mask")
	}
	if errs := refusedSettings(f.Sent); slices.ContainsFunc(errs, func(s string) bool { return strings.HasSuffix(s, ": "+redact.Mask) }) {
		return fmt.Errorf("the message of a commit error is masked, so it cannot be compared: %v", errs)
	}
	// Without the text of these fields, the session does another thing than the recorded unit, or nothing.
	masked := ""
	for _, k := range []string{
		"_type", "cmd", "uri", "interval", "port", "port_idx", "unit_id", "source_interface", "outlet_table", "cfgversion", "version",
		"request_id", "blocked_sta", "mac", "mgmt_cfg", "system_cfg",
	} {
		if f.Reply[k] == redact.Mask {
			masked = k
		}
	}
	// The same version is also masked in the next informs, so the comparison with them cannot find this.
	mgmt, _ := f.Reply["mgmt_cfg"].(string)
	if slices.Contains(strings.Split(mgmt, "\n"), "cfgversion="+redact.Mask) {
		masked = "cfgversion in mgmt_cfg"
	}
	if masked != "" {
		return fmt.Errorf("%s is masked, but the session needs it: add its form to internal/redact/fixture.go", masked)
	}
	return nil
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	// The decoder skips some data, for example the first of two equal fields and all text after the object. The
	// repository is public, so nothing can stay unchecked.
	var got, want bytes.Buffer
	if err := json.Compact(&got, b); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	enc := json.NewEncoder(&want)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	if got.String() != strings.TrimSuffix(want.String(), "\n") {
		t.Fatalf("%s has data that the test does not read, or its fields have another order", path)
	}
}

func checkReplayGolden(t *testing.T, path string, steps []replayStep) {
	t.Helper()
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(steps); err != nil {
		t.Fatal(err)
	}
	if *updateReplay {
		if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if !bytes.Equal(want, b.Bytes()) {
		t.Errorf("golden mismatch for %s (run with -update after review)\n--- got ---\n%s", path, b.Bytes())
	}
}

// replayUnits returns a function that starts the unit of the recordings: a sim switch as in scripts/e2e.sh. Its loops do
// not run: the test does each step, so a replay needs no timers. Another call is a restart of unibridge: only the database
// stays.
func replayUnits(t *testing.T, set replaySet, first record.File, ctl *replayController) func() *unitRT {
	t.Helper()
	cfg, err := config.Parse(fmt.Appendf(nil, `
controller: { inform_url: %q, forget_after: %d }
targets:
  - name: replay
    driver: sim
    options: { ports: "8", link_flap: "0" }
    units:
      - { index: 1, model: US8, ports: { uplink: 1, protected: [1] } }
`, first.Sent["inform_url"], set.ForgetAfter), func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.OpenSQLite(t.Context(), filepath.Join(t.TempDir(), "u.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	var e *Engine
	return func() *unitRT {
		if e != nil {
			_ = e.Close()
		}
		var u *unitRT
		e, u = replayUnit(t, cfg, st, ctl)
		return u
	}
}

func replayUnit(t *testing.T, cfg *config.Config, st store.Store, ctl *replayController) (*Engine, *unitRT) {
	t.Helper()
	e, err := New(t.Context(), cfg, st, slog.New(slog.DiscardHandler), WithHTTPClient(&http.Client{Transport: ctl}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	tg := e.targets[0]
	dev, err := tg.factory(t.Context(), tg.dcfg)
	if err != nil {
		t.Fatal(err)
	}
	info, err := dev.Describe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	u := tg.units[0]
	if err := u.prepare(t.Context(), dev, info); err != nil {
		t.Fatal(err)
	}
	u.collectOnce(context.Background()) // a healthy unit starts to inform
	ctl.runner = u.runner
	return e, u
}

// replayController answers each inform with a recorded reply. It is the HTTP transport of the unit, so
// that a recorded URL can never make the test contact another host.
type replayController struct {
	t      *testing.T
	runner *finform.Runner
	next   record.File
	keys   int
	sent   map[string]any // the inform after reply, nil when there was none

	redirect bool // the next answer is a redirect
}

func (c *replayController) reply(f record.File) { c.next, c.sent, c.redirect = f, nil, f.Redirected }

func (c *replayController) RoundTrip(req *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	st := c.runner.SessionState()
	in, err := inform.Decode(body, st.Key)
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(in.Payload))
	d.UseNumber()
	if err := d.Decode(&c.sent); err != nil {
		return nil, err
	}
	if c.next.Status == 0 {
		return nil, errors.New("no answer in the recording")
	}
	if c.redirect {
		c.redirect = false
		return &http.Response{
			Status: "307", StatusCode: http.StatusTemporaryRedirect, Request: req,
			Header: http.Header{"Location": {req.URL.String()}}, Body: http.NoBody,
		}, nil
	}
	// A body without a reply was not saved, but its length matters for the forget check.
	out := make([]byte, c.next.BodyBytes)
	if c.next.Reply != nil {
		pkt := &inform.Packet{MAC: in.MAC, Payload: c.unmaskKeys(c.next.Reply)}
		encode := pkt.Encode
		if st.UseAESGCM {
			encode = pkt.EncodeGCM
		}
		if out, err = encode(st.Key); err != nil {
			return nil, err
		}
	}
	return &http.Response{
		Status: strconv.Itoa(c.next.Status), StatusCode: c.next.Status, Request: req,
		Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(out)),
	}, nil
}

// unmaskKeys returns the reply with a test key in place of a masked inform key. Each reply gets another key.
func (c *replayController) unmaskKeys(reply map[string]any) []byte {
	c.keys++
	key := fmt.Sprintf("%032x", c.keys)
	m := map[string]any{}
	for k, v := range reply {
		m[k] = v
	}
	switch m["key"] {
	case redact.Mask:
		m["key"] = key
	case redact.DefaultKeyMask:
		m["key"] = inform.DefaultKey
	}
	if s, ok := m["mgmt_cfg"].(string); ok {
		m["mgmt_cfg"] = strings.NewReplacer(
			"authkey="+redact.Mask, "authkey="+key,
			"authkey="+redact.DefaultKeyMask, "authkey="+inform.DefaultKey,
		).Replace(s)
	}
	b, err := json.Marshal(m)
	if err != nil {
		c.t.Error(errors.New("encode the recorded reply"), err)
	}
	return b
}
