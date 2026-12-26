// SPDX-License-Identifier: BSD-2-Clause

package inform

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"oddparts.dev/unifi-emu/inform"
	"oddparts.dev/unifi-emu/informtest"

	"github.com/dusansimic/unibridge/internal/record"
)

const testKey = "00112233445566778899aabbccddeeff"

func adoptReply(cfgversion string) string {
	return fmt.Sprintf(`{"_type":"setparam","cfgversion":%q,"mgmt_cfg":"authkey=%s\nuse_aes_gcm=true\ncfgversion=%s"}`, cfgversion, testKey, cfgversion)
}

// adoptingController adopts on the first default-key inform and answers noop afterwards.
func adoptingController(t *testing.T) *informtest.Controller {
	t.Helper()
	c := informtest.New(t)
	c.FallbackFunc(func(in informtest.Inform) informtest.Reply {
		if in.Key == inform.DefaultKey {
			return informtest.JSON(adoptReply("c0"))
		}
		return informtest.JSON(`{"_type":"noop","interval":10}`)
	})
	return c
}

type recorder struct {
	mu     sync.Mutex
	events []string
	msgs   []string
	data   []map[string]any
	states []State
	cfgs   []string
}

func (r *recorder) opts(o Options) Options {
	o.OnEvent = func(kind, msg string, data map[string]any) {
		r.mu.Lock()
		r.events = append(r.events, kind)
		r.msgs = append(r.msgs, msg)
		r.data = append(r.data, data)
		r.mu.Unlock()
	}
	o.OnState = func(s State) {
		r.mu.Lock()
		r.states = append(r.states, s)
		r.mu.Unlock()
	}
	o.OnCfgPending = func(v string) {
		r.mu.Lock()
		r.cfgs = append(r.cfgs, v)
		r.mu.Unlock()
	}
	return o
}

func (r *recorder) has(kind string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, k := range r.events {
		if k == kind {
			return true
		}
	}
	return false
}

// reasons returns the reason of each forgotten event.
func (r *recorder) reasons() []any {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []any
	for i, k := range r.events {
		if k == EventForgotten {
			out = append(out, r.data[i]["reason"])
		}
	}
	return out
}

func testIdentity(t *testing.T) Identity {
	t.Helper()
	id, err := ResolveIdentity(IdentityInput{Target: "lab", Index: 1, Hostname: "lab-1", Model: "US8", MAC: "02:aa:bb:cc:dd:01", Serial: "auto", IP: "10.0.0.2"})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func startRunner(t *testing.T, o Options) *Runner {
	t.Helper()
	if o.Interval == 0 {
		o.Interval = 10 * time.Millisecond
	}
	r := NewRunner(o)
	go r.Run(t.Context())
	return r
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func TestAdoptionEndToEnd(t *testing.T) {
	c := adoptingController(t)
	rec := &recorder{}
	id := testIdentity(t)
	var filled atomic.Int32
	var saved atomic.Value
	r := startRunner(t, rec.opts(Options{
		Descriptor: id.Descriptor,
		InformURL:  c.URL(),
		Fill: func(m map[string]any, _ time.Time) {
			filled.Add(1)
			m["unibridge_test"] = "yes"
		},
		OnChange: func(st SavedState) error { saved.Store(st.SessionState); return nil },
	}))
	waitFor(t, "connected", func() bool { return r.State() == StateConnected })

	if !r.Adopted() || r.SessionState().Key != testKey || !r.SessionState().UseAESGCM {
		t.Fatalf("session not adopted: %+v", r.SessionState())
	}
	st, ok := saved.Load().(inform.SessionState)
	if !ok || st.Key != testKey || !st.Adopted {
		t.Fatalf("state was not saved: %+v", st)
	}
	informs := c.Informs()
	first, last := informs[0], informs[len(informs)-1]
	if first.Key != inform.DefaultKey || first.GCM || first.Fields["default"] != true {
		t.Fatalf("first inform must be pending on the default key: %+v", first.Fields)
	}
	waitFor(t, "adopted informs", func() bool {
		l, _ := c.LastInform()
		return l.Key == testKey && l.GCM && l.Fields["state"] == float64(4)
	})
	_ = last
	l, _ := c.LastInform()
	if l.Fields["default"] != false || l.Fields["unibridge_test"] != "yes" || l.Fields["serial"] != "02AABBCCDD01" || l.Fields["ip"] != "10.0.0.2" {
		t.Fatalf("bad adopted payload %v", l.Fields)
	}
	if filled.Load() == 0 {
		t.Fatal("Fill was not called")
	}
	if !rec.has(EventAdopted) || !rec.has(EventInformState) {
		t.Fatalf("missing events %v", rec.events)
	}
	if r.LastInform().IsZero() || r.LastError() != "" {
		t.Fatalf("lastInform=%v lastErr=%q", r.LastInform(), r.LastError())
	}
	// The runner reports connected before it applies the interval of the same reply.
	waitFor(t, "the interval from the noop", func() bool { return r.Interval() == 10*time.Second })
}

func TestPauseResume(t *testing.T) {
	c := adoptingController(t)
	r := startRunner(t, Options{Descriptor: testIdentity(t).Descriptor, InformURL: c.URL()})
	waitFor(t, "connected", func() bool { return r.State() == StateConnected })
	// The noop reply set the interval to 10s; kick to keep informing quickly.
	r.Pause()
	time.Sleep(50 * time.Millisecond) // let an in-flight inform finish
	n := c.Count()
	r.Kick()
	time.Sleep(150 * time.Millisecond)
	if c.Count() != n || !r.Paused() {
		t.Fatalf("informs while paused: %d -> %d", n, c.Count())
	}
	r.Resume()
	waitFor(t, "inform after resume", func() bool { return c.Count() > n })
}

func TestStartsPausedWhenPausedBeforeRun(t *testing.T) {
	c := adoptingController(t)
	r := NewRunner(Options{Descriptor: testIdentity(t).Descriptor, InformURL: c.URL(), Interval: 10 * time.Millisecond})
	r.Pause()
	go r.Run(t.Context())
	time.Sleep(100 * time.Millisecond)
	if c.Count() != 0 {
		t.Fatalf("got %d informs while paused", c.Count())
	}
	r.Resume()
	waitFor(t, "first inform", func() bool { return c.Count() > 0 })
}

func TestConfigPushPendingAndMarkApplied(t *testing.T) {
	c := informtest.New(t)
	push := `{"_type":"setparam","cfgversion":"v2","system_cfg":"switch.port.1.status=enabled\n","mgmt_cfg":"cfgversion=v2"}`
	c.FallbackFunc(func(in informtest.Inform) informtest.Reply {
		switch {
		case in.Key == inform.DefaultKey:
			return informtest.JSON(adoptReply("c0"))
		case in.Fields["cfgversion"] == "c0":
			return informtest.JSON(push)
		default:
			return informtest.JSON(`{"_type":"noop"}`)
		}
	})
	rec := &recorder{}
	r := startRunner(t, rec.opts(Options{Descriptor: testIdentity(t).Descriptor, InformURL: c.URL()}))
	waitFor(t, "pending", func() bool {
		_, _, ok := r.Pending()
		return ok
	})
	v, cfg, _ := r.Pending()
	if v != "v2" || !strings.Contains(cfg, "switch.port.1.status") {
		t.Fatalf("pending %q %q", v, cfg)
	}
	// The runner calls OnCfgPending after the push is pending, so wait for the call.
	waitFor(t, "OnCfgPending v2", func() bool {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		return slices.Equal(rec.cfgs, []string{"v2"})
	})
	// Still the old cfgversion while the push is held: the controller keeps re-sending it.
	time.Sleep(60 * time.Millisecond)
	if l, _ := c.LastInform(); l.Fields["cfgversion"] != "c0" {
		t.Fatalf("cfgversion moved before MarkApplied: %v", l.Fields["cfgversion"])
	}
	// The controller can send other content with the same cfgversion: it is not applied.
	if err := r.MarkApplied("v2", "other=1\n"); err != nil {
		t.Fatal(err)
	}
	if v, got, ok := r.Pending(); !ok || v != "v2" || got != cfg {
		t.Fatalf("other content marked the push as applied: pending %q %v", v, ok)
	}
	if err := r.MarkApplied("v2", cfg); err != nil {
		t.Fatal(err)
	}
	r.Kick()
	waitFor(t, "cfgversion v2", func() bool {
		l, _ := c.LastInform()
		return l.Fields["cfgversion"] == "v2"
	})
	if _, _, ok := r.Pending(); ok {
		t.Fatal("pending must be cleared")
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.cfgs) != 1 {
		t.Fatalf("re-sent push must not trigger again: %v", rec.cfgs)
	}
}

func TestCommandsKickAndEmitEvents(t *testing.T) {
	c := informtest.New(t)
	var sent atomic.Int32
	c.FallbackFunc(func(in informtest.Inform) informtest.Reply {
		if in.Key == inform.DefaultKey {
			return informtest.JSON(adoptReply("c0"))
		}
		switch sent.Add(1) {
		case 1:
			return informtest.JSON(`{"_type":"cmd","cmd":"set-locate"}`)
		case 2:
			return informtest.JSON(`{"_type":"cmd","cmd":"reboot"}`)
		case 3:
			return informtest.JSON(`{"_type":"upgrade","version":"9.9.9"}`)
		}
		return informtest.JSON(`{"_type":"noop","interval":3600}`)
	})
	rec := &recorder{}
	// Interval 1h: only kicks (adoption, effects) can drive the informs in time.
	r := startRunner(t, rec.opts(Options{Descriptor: testIdentity(t).Descriptor, InformURL: c.URL(), Interval: time.Hour}))
	waitFor(t, "all command events", func() bool {
		return rec.has(EventCmdLocate) && rec.has(EventCmdReboot) && rec.has(EventUpgradeFaked)
	})
	waitFor(t, "locating reported", func() bool {
		l, _ := c.LastInform()
		return l.Fields["locating"] == true && l.Fields["version"] == "9.9.9"
	})
	_ = r
}

func TestForgetReturnsToDefault(t *testing.T) {
	c := adoptingController(t)
	rec := &recorder{}
	r := startRunner(t, rec.opts(Options{Descriptor: testIdentity(t).Descriptor, InformURL: c.URL()}))
	waitFor(t, "connected", func() bool { return r.State() == StateConnected })
	// A forgotten device waits for adoption again. Without this the kicked
	// default-key inform gets set-adopt and re-adopts before the check below.
	c.Fallback(informtest.JSON(`{"_type":"noop","interval":10}`))
	c.Forget(informtest.ForgetNetwork11())
	r.Kick()
	waitFor(t, "forgotten", func() bool { return rec.has(EventForgotten) })
	if got := rec.reasons(); got[0] != ForgetSetDefault {
		t.Fatalf("reason %v", got)
	}
	if r.Adopted() || r.SessionState().Key != inform.DefaultKey {
		t.Fatalf("session must be reset: %+v", r.SessionState())
	}
}

// missedForget is a Forget whose only setdefault reply did not reach the device: each inform with
// the forgotten key gets an HTTP 400 without a body.
var missedForget = informtest.Forget{Version: "missed", RejectForgottenKey: true}

// adoptedRunner returns a connected runner that informs only when the test calls InformOnce.
func adoptedRunner(t *testing.T, c *informtest.Controller, rec *recorder, o Options) *Runner {
	t.Helper()
	o.Descriptor, o.InformURL = testIdentity(t).Descriptor, c.URL()
	r := NewRunner(rec.opts(o))
	r.InformOnce(t.Context())
	r.InformOnce(t.Context())
	if r.State() != StateConnected {
		t.Fatalf("state %v, want connected", r.State())
	}
	return r
}

func informTimes(t *testing.T, r *Runner, n int) {
	t.Helper()
	for range n {
		r.InformOnce(t.Context())
	}
}

func TestMissedForgetReturnsToDefault(t *testing.T) {
	for _, tc := range []struct{ set, want int }{{0, DefaultForgetAfter}, {1, DefaultForgetAfter}, {3, 3}} {
		t.Run(fmt.Sprintf("ForgetAfter=%d", tc.set), func(t *testing.T) {
			c := adoptingController(t)
			rec := &recorder{}
			var saved atomic.Value
			r := adoptedRunner(t, c, rec, Options{
				ForgetAfter: tc.set,
				OnChange:    func(st SavedState) error { saved.Store(st.SessionState); return nil },
			})
			c.Fallback(informtest.NotFound) // wait for adoption
			c.Forget(missedForget)

			informTimes(t, r, tc.want-1)
			if !r.Adopted() || rec.has(EventForgotten) {
				t.Fatalf("reset after %d replies, want %d", tc.want-1, tc.want)
			}
			select { // drop the kick of the adoption
			case <-r.kick:
			default:
			}
			informTimes(t, r, 1)
			if r.State() != StateDefault || r.Adopted() || r.SessionState().Key != inform.DefaultKey {
				t.Fatalf("session must be reset: %v %+v", r.State(), r.SessionState())
			}
			if st, ok := saved.Load().(inform.SessionState); !ok || st.Adopted || st.Key != inform.DefaultKey {
				t.Fatalf("the reset was not saved: %+v", st)
			}
			select {
			case <-r.kick:
			default:
				t.Fatal("the runner must inform again at once")
			}

			informTimes(t, r, 1)
			if l, _ := c.LastInform(); l.Key != inform.DefaultKey || l.Fields["default"] != true {
				t.Fatalf("want a pending inform, got %+v", l.Fields)
			}
			if got := rec.reasons(); len(got) != 1 || got[0] != ForgetHTTP400 {
				t.Fatalf("forgotten events %v, want one %s", got, ForgetHTTP400)
			}
		})
	}
}

// A resumed session is not connected yet when the first 400 arrives.
func TestMissedForgetAfterRestart(t *testing.T) {
	c := adoptingController(t)
	st := adoptedRunner(t, c, &recorder{}, Options{}).SessionState()
	c.Fallback(informtest.NotFound)
	c.Forget(missedForget)
	rec := &recorder{}
	r := startRunner(t, rec.opts(Options{Descriptor: testIdentity(t).Descriptor, InformURL: c.URL(), Resume: &SavedState{SessionState: st}}))
	waitFor(t, "forgotten", func() bool { return rec.has(EventForgotten) })
	waitFor(t, "pending inform", func() bool {
		l, _ := c.LastInform()
		return l.Key == inform.DefaultKey
	})
	if r.State() != StateDefault || r.Adopted() {
		t.Fatalf("session must be reset: %v %+v", r.State(), r.SessionState())
	}
}

// scripted is an HTTP transport that answers from a list of steps, then through the real transport.
type scripted struct{ steps []step }

type step struct {
	status int // 0 is a transport error, -1 passes the inform to the controller
	body   string
}

func (s *scripted) RoundTrip(req *http.Request) (*http.Response, error) {
	st := step{status: -1}
	if len(s.steps) > 0 {
		st, s.steps = s.steps[0], s.steps[1:]
	}
	switch st.status {
	case -1:
		return http.DefaultTransport.RoundTrip(req)
	case 0:
		return nil, io.ErrUnexpectedEOF
	}
	return &http.Response{
		Status: fmt.Sprintf("%d %s", st.status, http.StatusText(st.status)), StatusCode: st.status,
		Body: io.NopCloser(strings.NewReader(st.body)), Request: req,
	}, nil
}

func TestHTTP400IsNotAlwaysAForget(t *testing.T) {
	bad := step{status: http.StatusBadRequest}
	named := step{status: http.StatusBadRequest, body: "invalid inform_ip"}
	four := repeat(bad, DefaultForgetAfter-1)
	broken := func(s step) []step { return append(append(append([]step{}, four...), s), four...) }
	for name, steps := range map[string][]step{
		"too few":                       four,
		"interrupted by a 200":          broken(step{status: -1}),
		"interrupted by a 404":          broken(step{status: http.StatusNotFound}),
		"interrupted by a 503":          broken(step{status: http.StatusServiceUnavailable}),
		"interrupted by a bad reply":    broken(step{status: http.StatusOK, body: "not a packet"}),
		"interrupted by a lost request": broken(step{}),
		"interrupted by a named error":  broken(named),
		"named error":                   repeat(named, 3*DefaultForgetAfter),
		"named error after spaces": repeat(step{
			status: http.StatusBadRequest, body: strings.Repeat(" ", maxErrorBody) + named.body,
		}, 3*DefaultForgetAfter),
	} {
		t.Run(name, func(t *testing.T) {
			tr := &scripted{}
			rec := &recorder{}
			r := adoptedRunner(t, adoptingController(t), rec, Options{HTTPClient: &http.Client{Transport: tr}})
			tr.steps = steps
			informTimes(t, r, len(steps))
			if !r.Adopted() || r.SessionState().Key != testKey || rec.has(EventForgotten) {
				t.Fatalf("the adoption must stay: %+v", r.SessionState())
			}
			informTimes(t, r, 1) // the controller answers 200 again
			if r.State() != StateConnected || r.LastError() != "" {
				t.Fatalf("state %v, error %q", r.State(), r.LastError())
			}
		})
	}
}

// The controller refuses an adopted device with a hostname in its inform URL with the same 400
// without a body as a forgotten one (seen on 11.1.61 and 10.6.109). set-adopt can set such a URL.
func TestHTTP400WithHostnameURLIsNotAForget(t *testing.T) {
	tr := &scripted{}
	rec := &recorder{}
	r := NewRunner(rec.opts(Options{
		Descriptor: testIdentity(t).Descriptor, InformURL: "http://unifi.example:8080/inform",
		Resume:     &SavedState{SessionState: inform.SessionState{Key: testKey, CfgVersion: "c0", Adopted: true, UseAESGCM: true}},
		HTTPClient: &http.Client{Transport: tr},
	}))
	tr.steps = repeat(step{status: http.StatusBadRequest}, 3*DefaultForgetAfter)
	informTimes(t, r, 3*DefaultForgetAfter)
	if !r.Adopted() || rec.has(EventForgotten) {
		t.Fatalf("the adoption must stay: %+v", r.SessionState())
	}
}

func TestHTTP400AfterRedirectIsNotAForget(t *testing.T) {
	var hits atomic.Int32
	mux := http.NewServeMux()
	mux.Handle("/inform", http.RedirectHandler("/other", http.StatusFound))
	mux.HandleFunc("/other", func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	rec := &recorder{}
	r := NewRunner(rec.opts(Options{
		Descriptor: testIdentity(t).Descriptor, InformURL: srv.URL + "/inform",
		Resume: &SavedState{SessionState: inform.SessionState{Key: testKey, CfgVersion: "c0", Adopted: true, UseAESGCM: true}},
	}))
	informTimes(t, r, 2*DefaultForgetAfter)
	if hits.Load() != 2*DefaultForgetAfter {
		t.Fatalf("%d redirected informs", hits.Load())
	}
	if !r.Adopted() || rec.has(EventForgotten) {
		t.Fatalf("the adoption must stay: %+v", r.SessionState())
	}
}

// informtest reports that Network 10.6.106 answers 400 for about a minute to a forgotten device
// that informs with the default key. 10.6.109 and 11.1.61 answered 404 at once.
func TestHTTP400WhilePendingIsNotAForget(t *testing.T) {
	rec := &recorder{}
	r := NewRunner(rec.opts(Options{
		Descriptor: testIdentity(t).Descriptor, InformURL: "http://192.0.2.1/inform",
		HTTPClient: &http.Client{Transport: &scripted{steps: repeat(step{status: http.StatusBadRequest}, 3*DefaultForgetAfter)}},
	}))
	informTimes(t, r, 3*DefaultForgetAfter)
	if rec.has(EventForgotten) {
		t.Fatal("a pending device cannot be forgotten")
	}
}

func repeat(s step, n int) []step {
	out := make([]step, n)
	for i := range out {
		out[i] = s
	}
	return out
}

func TestErrorReplyBodyIsReported(t *testing.T) {
	rec := &recorder{}
	long := strings.Repeat(" ", 2*maxErrorBody) + "invalid inform_ip\n\x00\xff" + strings.Repeat("x", 10*maxErrorBody)
	r := NewRunner(rec.opts(Options{
		Descriptor: testIdentity(t).Descriptor, InformURL: "http://192.0.2.1/inform",
		HTTPClient: &http.Client{Transport: &scripted{steps: []step{{status: http.StatusBadRequest, body: long}}}},
	}))
	informTimes(t, r, 1)
	for what, s := range map[string]string{"error": r.LastError(), "event": strings.Join(rec.msgs, "")} {
		if !strings.Contains(s, "400 Bad Request") || !strings.Contains(s, "invalid inform_ip") {
			t.Errorf("%s without the reply: %q", what, s)
		}
		if len(s) > 2*maxErrorBody || strings.ContainsAny(s, "\n\x00") {
			t.Errorf("%s is not cleaned: %q", what, s)
		}
	}
}

func TestErrorReplyAfterAnotherFailureIsReported(t *testing.T) {
	rec := &recorder{}
	named := step{status: http.StatusBadRequest, body: "invalid inform_ip"}
	r := NewRunner(rec.opts(Options{
		Descriptor: testIdentity(t).Descriptor, InformURL: "http://192.0.2.1/inform",
		HTTPClient: &http.Client{Transport: &scripted{steps: []step{
			{}, {}, {status: http.StatusBadRequest}, {status: http.StatusBadRequest}, named, named, {}, named,
		}}},
	}))
	informTimes(t, r, 8)
	if len(rec.msgs) != 3 || !strings.HasSuffix(rec.msgs[1], "400 Bad Request") || !strings.Contains(rec.msgs[2], named.body) {
		t.Fatalf("want one event each for the lost request, the empty 400 and the named 400, got %q", rec.msgs)
	}
}

func TestResumeKeepsAdoption(t *testing.T) {
	c := informtest.New(t)
	// The controller already holds the key; the resumed session must inform with it.
	c.Reply(informtest.JSON(adoptReply("c0")))
	st := inform.SessionState{Key: testKey, CfgVersion: "c0", Adopted: true, UseAESGCM: true}
	c.FallbackFunc(func(informtest.Inform) informtest.Reply { return informtest.JSON(`{"_type":"noop"}`) })
	// Put the controller on the key first through a throwaway default-key inform.
	first := NewRunner(Options{Descriptor: testIdentity(t).Descriptor, InformURL: c.URL()})
	first.InformOnce(t.Context())
	if c.Key() != testKey {
		t.Fatalf("controller key %q", c.Key())
	}
	r := startRunner(t, Options{Descriptor: testIdentity(t).Descriptor, InformURL: c.URL(), Resume: &SavedState{SessionState: st}})
	waitFor(t, "connected without re-adoption", func() bool { return r.State() == StateConnected })
	l, _ := c.LastInform()
	if l.Key != testKey || !l.GCM || l.Fields["cfgversion"] != "c0" {
		t.Fatalf("bad resumed inform %+v", l.Fields)
	}
}

// Network 10.6.109 takes over an unknown version that comes soon after a push, and then sends nothing while the device
// reports it. It sends the config with that version when the device reports another one.
func TestResumeWithoutConfigAsksUntilItComes(t *testing.T) {
	c := informtest.New(t)
	known, sends := "v1", false
	c.FallbackFunc(func(in informtest.Inform) informtest.Reply {
		if in.Key == inform.DefaultKey {
			return informtest.JSON(adoptReply("v1"))
		}
		ver, _ := in.Fields["cfgversion"].(string)
		switch {
		case ver == known:
		case !sends:
			known, sends = ver, true
		default:
			return informtest.JSON(fmt.Sprintf(`{"_type":"setparam","cfgversion":%q,"system_cfg":"a=1\n"}`, known))
		}
		return informtest.JSON(`{"_type":"noop"}`)
	})
	first := adoptedRunner(t, c, &recorder{}, Options{})
	saved := SavedState{SessionState: first.SessionState()}.WithoutConfig()
	r := NewRunner(Options{Descriptor: testIdentity(t).Descriptor, InformURL: c.URL(), Resume: &saved})
	var got []string
	inform := func() {
		r.InformOnce(t.Context())
		l, _ := c.LastInform()
		got = append(got, fmt.Sprint(l.Fields["cfgversion"]))
	}
	inform()
	inform()
	ver, cfg, ok := r.Pending()
	if !ok || ver != noVersion || cfg != "a=1\n" {
		t.Fatalf("pending %q %q %v after %q", ver, cfg, ok, got)
	}
	inform() // the version stays while the push waits
	if err := r.MarkApplied(ver, cfg); err != nil {
		t.Fatal(err)
	}
	inform()
	inform()
	if want := []string{"?", "0", "0", "?", "?"}; !slices.Equal(got, want) {
		t.Fatalf("reported %q, want %q", got, want)
	}
}

// The controller can send a config with the version that a device with a part of a push reports.
func TestPartOfAPushNeverReportsTheWantedVersion(t *testing.T) {
	for _, wanted := range []string{"v1", partVersion, noVersion} {
		st := inform.SessionState{Key: testKey, Adopted: true, CfgVersion: wanted, SystemCfg: "a=1\n"}
		r := NewRunner(Options{
			Descriptor: testIdentity(t).Descriptor, InformURL: "http://192.0.2.1:8080/inform",
			Resume: &SavedState{SessionState: st, Written: &Written{Push: Push{"v2", "a=2\n"}}},
		})
		if ver, _, ok := r.Pending(); !ok || ver != wanted || r.SessionState().CfgVersion == wanted {
			t.Errorf("wanted %q: pending %q %v, reported %q", wanted, ver, ok, r.SessionState().CfgVersion)
		}
	}
}

func TestPendAgain(t *testing.T) {
	st := inform.SessionState{Key: testKey, Adopted: true, CfgVersion: "v1", SystemCfg: "a=1\n"}
	saved := SavedState{SessionState: st}
	r := NewRunner(Options{Descriptor: testIdentity(t).Descriptor, InformURL: "http://192.0.2.1:8080/inform", Resume: &saved})
	for range 2 { // the second call does nothing
		if err := r.PendAgain(); err != nil {
			t.Fatal(err)
		}
		if ver, cfg, ok := r.Pending(); !ok || ver != "v1" || cfg != "a=1\n" || r.SessionState().CfgVersion != partVersion {
			t.Fatalf("pending %q %q %v, reported %q", ver, cfg, ok, r.SessionState().CfgVersion)
		}
	}
	// The controller took over the version of the unit, and sends the same content with it. The device still needs it.
	if _, back := r.apply([]byte(`{"_type":"setparam","cfgversion":"0","system_cfg":"a=1\n"}`)); !back {
		t.Fatal("not back")
	}
	if ver, cfg, ok := r.Pending(); !ok || ver != partVersion || cfg != "a=1\n" || r.SessionState().CfgVersion != noVersion {
		t.Fatalf("pending %q %q %v, reported %q", ver, cfg, ok, r.SessionState().CfgVersion)
	}
	r.apply([]byte(`{"_type":"setparam","cfgversion":"v1","system_cfg":"a=1\n"}`))
	if err := r.MarkApplied("v1", "a=1\n"); err != nil || r.SessionState().CfgVersion != "v1" {
		t.Fatalf("reported %q, %v", r.SessionState().CfgVersion, err)
	}
}

func TestTransportErrorIsReportedAndRecovers(t *testing.T) {
	rec := &recorder{}
	r := NewRunner(rec.opts(Options{Descriptor: testIdentity(t).Descriptor, InformURL: "http://127.0.0.1:1/inform", HTTPClient: nil}))
	r.InformOnce(t.Context())
	if r.LastError() == "" || !rec.has(EventError) {
		t.Fatal("want an error")
	}
	n := len(rec.events)
	r.InformOnce(t.Context())
	if len(rec.events) != n {
		t.Fatal("repeated failure must not repeat the event")
	}
}

func TestRecordGetsEachInform(t *testing.T) {
	var got []record.RoundTrip
	c := adoptingController(t)
	c.Reply(informtest.NotFound)
	r := NewRunner(Options{
		Descriptor: testIdentity(t).Descriptor, InformURL: c.URL(),
		Record: func(rt record.RoundTrip) { got = append(got, rt) },
	})
	informTimes(t, r, 3)
	c.Reply(informtest.Reply{Payload: ""}, informtest.Reply{Status: http.StatusBadRequest})
	informTimes(t, r, 2)
	want := []struct {
		status int
		reply  string
	}{{404, ""}, {200, "authkey=" + testKey}, {200, "noop"}, {200, ""}, {400, ""}}
	if len(got) != len(want) {
		t.Fatalf("%d round trips, want %d", len(got), len(want))
	}
	for i, w := range want {
		g := got[i]
		if g.Status != w.status || !strings.Contains(string(g.Reply), w.reply) || (g.Reply == nil) != (w.reply == "") || (g.BodyBytes == 0) != (w.reply == "") {
			t.Errorf("round trip %d: %d %q (%d bytes), want %+v", i, g.Status, g.Reply, g.BodyBytes, w)
		}
		if in := c.Informs()[i]; string(g.Sent) != string(in.Payload) {
			t.Errorf("round trip %d: the recorded payload is not the sent one", i)
		}
		if g.Redirected {
			t.Errorf("round trip %d: redirected", i)
		}
	}
}

func TestRecordGetsFailuresAndRedirects(t *testing.T) {
	var got []record.RoundTrip
	mux := http.NewServeMux()
	mux.HandleFunc("/broken", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "10") // the body never comes
		w.WriteHeader(http.StatusOK)
	})
	mux.Handle("/moved", http.RedirectHandler("/end", http.StatusTemporaryRedirect))
	mux.HandleFunc("/end", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadRequest) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	for _, url := range []string{"http://127.0.0.1:1/inform", srv.URL + "/broken", srv.URL + "/moved"} {
		NewRunner(Options{
			Descriptor: testIdentity(t).Descriptor, InformURL: url,
			Record: func(rt record.RoundTrip) { got = append(got, rt) },
		}).InformOnce(t.Context())
	}
	if len(got) != 3 || got[0].Status != 0 || got[1].Status != 0 || got[2].Status != 400 || !got[2].Redirected || len(got[0].Sent) == 0 {
		t.Fatalf("got %+v", got)
	}
}
