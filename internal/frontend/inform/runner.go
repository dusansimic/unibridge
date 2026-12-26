// SPDX-License-Identifier: BSD-2-Clause

package inform

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"oddparts.dev/unifi-emu/inform"

	"github.com/dusansimic/unibridge/internal/record"
	"github.com/dusansimic/unibridge/internal/redact"
)

// Event kinds the runner reports. They have the same values as the core event kinds.
const (
	EventInformState  = "inform.state"
	EventAdopted      = "adopted"
	EventForgotten    = "forgotten"
	EventCfgPending   = "cfg.pending"
	EventCmdLocate    = "cmd.locate"
	EventCmdReboot    = "cmd.reboot"
	EventUpgradeFaked = "upgrade.faked"
	EventError        = "error"
)

// DefaultInterval is the inform interval until the controller sets another one.
const DefaultInterval = 10 * time.Second

// DefaultTimeout bounds one inform round trip.
const DefaultTimeout = 30 * time.Second

// DefaultForgetAfter is the number of HTTP 400 replies in a row that count as a missed forget.
const DefaultForgetAfter = 5

// Values of the "reason" field in the data of an EventForgotten event.
const (
	ForgetSetDefault = "setdefault" // the controller sent setdefault
	ForgetHTTP400    = "http-400"   // the controller refuses the key, the setdefault reply was missed
)

// maxErrorBody bounds the part of an error reply that goes into errors and events.
const maxErrorBody = 256

// maxScanBody bounds the part of an error reply that is searched for secrets.
const maxScanBody = 64 << 10

// State is the adoption state of the inform session.
type State int

// State values.
const (
	StateDefault   State = iota // pending adoption
	StateAdopting               // key received, first adopted inform not answered yet
	StateConnected              // adopted and the controller answers
)

func (s State) String() string {
	switch s {
	case StateDefault:
		return "default"
	case StateAdopting:
		return "adopting"
	case StateConnected:
		return "connected"
	}
	return "unknown"
}

// Options configures a Runner.
type Options struct {
	Descriptor inform.Descriptor
	InformURL  string
	// Fill adds the device's fields to each inform payload. It runs with the session
	// lock held: it must read cached data only and must not do I/O.
	Fill func(m map[string]any, now time.Time)
	// Resume is the saved session state, or nil.
	Resume *inform.SessionState
	// OnChange saves a changed session state.
	OnChange func(inform.SessionState) error

	// Hooks. All are optional and run on the runner goroutine (or the caller of
	// MarkApplied for OnChange), so they must not block for long.
	OnEvent      func(kind, message string, data map[string]any)
	OnCfgPending func(cfgversion string)
	OnState      func(State)
	OnInform     func(at time.Time)     // a round trip finished with an HTTP 200 reply
	Record       func(record.RoundTrip) // gets each sent inform and its answer, with the secrets, before the reply is applied

	HTTPClient *http.Client // default: a client with DefaultTimeout
	Interval   time.Duration
	// ForgetAfter is the number of HTTP 400 replies in a row after which an adopted
	// session goes back to pending adoption. A value below 2 means DefaultForgetAfter.
	ForgetAfter int
	Now         func() time.Time
	Logger      *slog.Logger
}

// Runner drives one inform session: it sends informs and applies the replies.
type Runner struct {
	o    Options
	sess *inform.Session
	log  *slog.Logger

	paused atomic.Bool
	kick   chan struct{}
	done   chan struct{}

	mu         sync.Mutex
	state      State
	interval   time.Duration
	lastInform time.Time
	lastErr    string
	failStreak int
	lastReply  string // the last error reply that has an event in this fail streak

	pushMu sync.Mutex // held while a reply or MarkApplied changes the session, so that the pending push stays the same

	rejects int // HTTP 400 replies in a row that can mean a forget; only InformOnce uses it
}

// NewRunner creates the session and the runner. Call Run to start informing.
func NewRunner(o Options) *Runner {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.HTTPClient == nil {
		o.HTTPClient = &http.Client{Timeout: DefaultTimeout}
	}
	if o.Interval <= 0 {
		o.Interval = DefaultInterval
	}
	if o.ForgetAfter < 2 { // one 400 does not prove a forget
		o.ForgetAfter = DefaultForgetAfter
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	r := &Runner{
		o:        o,
		log:      o.Logger.With("mac", o.Descriptor.MAC),
		kick:     make(chan struct{}, 1),
		done:     make(chan struct{}),
		interval: o.Interval,
	}
	so := inform.SessionOptions{
		Resume:          o.Resume,
		OnChange:        o.OnChange,
		DeferCfgVersion: true,
	}
	if o.Fill != nil {
		so.Payload = inform.PayloadFunc(func(m map[string]any, now time.Time, _ inform.SessionState) { o.Fill(m, now) })
	}
	r.sess = inform.NewSessionWith(o.Descriptor, o.InformURL, o.Now(), so)
	if r.sess.Adopted() {
		r.state = StateAdopting // a resumed session is connected after the first answered inform
	}
	return r
}

// Run informs until ctx ends. It returns after the last in-flight request ended.
func (r *Runner) Run(ctx context.Context) {
	defer close(r.done)
	for {
		if r.paused.Load() {
			select {
			case <-ctx.Done():
				return
			case <-r.kick:
				continue
			}
		}
		r.InformOnce(ctx)
		r.mu.Lock()
		interval := r.interval
		r.mu.Unlock()
		t := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-r.kick:
			t.Stop()
		case <-t.C:
		}
	}
}

// Done is closed when Run has returned.
func (r *Runner) Done() <-chan struct{} { return r.done }

// Kick makes the runner send an inform now instead of waiting for the interval.
func (r *Runner) Kick() {
	select {
	case r.kick <- struct{}{}:
	default:
	}
}

// Pause stops informing until Resume. An inform in flight still completes.
func (r *Runner) Pause() { r.paused.Store(true) }

// Resume continues informing at once.
func (r *Runner) Resume() {
	r.paused.Store(false)
	r.Kick()
}

// Paused reports whether informing is paused.
func (r *Runner) Paused() bool { return r.paused.Load() }

// State returns the adoption state.
func (r *Runner) State() State {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state
}

// LastInform returns the time of the last inform that got an HTTP 200 reply.
func (r *Runner) LastInform() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastInform
}

// LastError returns the last transport or protocol error, "" after a good round trip.
func (r *Runner) LastError() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastErr
}

// Interval returns the current inform interval.
func (r *Runner) Interval() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.interval
}

// Adopted reports whether the session holds an adoption.
func (r *Runner) Adopted() bool { return r.sess.Adopted() }

// InformURL returns the URL the session informs now.
func (r *Runner) InformURL() string { return r.sess.InformURL() }

// SessionState returns a copy of the session state.
func (r *Runner) SessionState() inform.SessionState { return r.sess.State() }

// Pending returns the config push that waits for MarkApplied.
func (r *Runner) Pending() (cfgversion, systemCfg string, ok bool) { return r.sess.Pending() }

// apply gives a reply to the session.
func (r *Runner) apply(reply []byte) []inform.Effect {
	r.pushMu.Lock()
	defer r.pushMu.Unlock()
	return r.sess.Apply(r.o.Now(), reply)
}

// MarkApplied reports the push with this cfgversion and content as live; the next inform carries its cfgversion.
// It does nothing when another push has replaced it. The session compares only the cfgversion, but the
// controller can send other content with the same one.
func (r *Runner) MarkApplied(cfgversion, systemCfg string) error {
	r.pushMu.Lock()
	defer r.pushMu.Unlock()
	if _, cfg, ok := r.sess.Pending(); !ok || cfg != systemCfg {
		return nil
	}
	if err := r.sess.MarkApplied(cfgversion); err != nil {
		return fmt.Errorf("inform: save session state: %w", err)
	}
	return nil
}

func (r *Runner) setState(s State) {
	r.mu.Lock()
	changed := r.state != s
	r.state = s
	r.mu.Unlock()
	if !changed {
		return
	}
	if r.o.OnState != nil {
		r.o.OnState(s)
	}
	r.event(EventInformState, "inform state "+s.String(), map[string]any{"state": s.String()})
}

func (r *Runner) event(kind, msg string, data map[string]any) {
	if r.o.OnEvent != nil {
		r.o.OnEvent(kind, msg, data)
	}
}

// fail records a failed round trip. Only the first one of a streak writes an event.
func (r *Runner) fail(err error) { r.failed(err, false) }

// failReply is fail for an error reply of the controller. A reply that differs from the last
// one also writes an event, so an earlier failure does not hide its text.
func (r *Runner) failReply(err error) { r.failed(err, true) }

func (r *Runner) failed(err error, reply bool) {
	r.mu.Lock()
	r.failStreak++
	report := r.failStreak == 1
	r.lastErr = err.Error()
	if reply && r.lastReply != r.lastErr {
		r.lastReply, report = r.lastErr, true
	}
	r.mu.Unlock()
	r.log.Warn("inform failed", "error", err)
	if report {
		r.event(EventError, "inform failed: "+err.Error(), nil)
	}
}

// InformOnce does one round trip: it sends an inform and applies the reply. Run calls it in a loop.
// Do not call it while Run is active.
func (r *Runner) InformOnce(ctx context.Context) {
	if r.paused.Load() {
		return
	}
	// Only an unbroken row of 400 replies counts, so every other way out of here leaves 0.
	rejects := r.rejects
	r.rejects = 0
	now := r.o.Now()
	enc, err := r.sess.EncodeInform(now)
	informURL, key := r.sess.InformURL(), r.sess.AuthKey()
	wasAdopted := r.sess.Adopted()
	if err != nil {
		r.fail(fmt.Errorf("encode inform: %w", err))
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, informURL, bytes.NewReader(enc))
	if err != nil {
		r.fail(fmt.Errorf("build request: %w", err))
		return
	}
	req.Header.Set("Content-Type", "application/x-binary")
	req.Header.Set("User-Agent", "AirControl Agent v1.0")
	resp, err := r.o.HTTPClient.Do(req)
	if err != nil {
		if ctx.Err() == nil {
			r.record(nil, nil, nil)
			r.fail(fmt.Errorf("POST %s: %w", informURL, err))
		}
		return
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		r.record(nil, nil, nil)
		r.fail(fmt.Errorf("read reply: %w", err))
		return
	}
	if resp.StatusCode != http.StatusOK || len(body) == 0 {
		r.record(resp, body, nil)
	}
	switch {
	case resp.StatusCode == http.StatusNotFound:
		// Nothing queued: the normal answer to a device that is not adopted.
		r.good(now, false)
		return
	case resp.StatusCode != http.StatusOK:
		if text := errorBody(body); text == "" {
			r.failReply(fmt.Errorf("controller answered %s", resp.Status))
		} else {
			r.failReply(fmt.Errorf("controller answered %s: %q", resp.Status, text))
		}
		// The 400 after a forget has no body. A body names another cause, for example "invalid inform_ip".
		// A hostname in the inform URL also gives a 400 without a body, so it never counts as a forget.
		// After a redirect the 400 comes from another URL and says nothing about the key.
		if resp.StatusCode == http.StatusBadRequest && len(body) == 0 &&
			wasAdopted && key != inform.DefaultKey && ipHost(informURL) && resp.Request.Response == nil {
			r.rejects = rejects + 1
			if r.rejects >= r.o.ForgetAfter {
				r.rejects = 0
				r.forget()
			}
		}
		return
	}
	r.good(now, true)
	if wasAdopted && r.State() == StateAdopting {
		r.setState(StateConnected)
	}
	if len(body) == 0 {
		return
	}
	pkt, err := inform.Decode(body, key)
	if err != nil {
		r.record(resp, body, nil)
		r.fail(fmt.Errorf("decode reply: %w", err))
		return
	}
	r.record(resp, body, pkt.Payload)
	r.handle(r.apply(pkt.Payload), ForgetSetDefault)
}

// record passes a round trip to the recorder. resp is nil when there was no complete answer.
func (r *Runner) record(resp *http.Response, body, reply []byte) {
	if r.o.Record == nil {
		return
	}
	t := record.RoundTrip{Sent: r.sess.LastPayload(), BodyBytes: len(body), Reply: reply}
	_, _, t.CfgWaiting = r.Pending()
	if resp != nil {
		t.Status, t.Redirected = resp.StatusCode, resp.Request.Response != nil
	}
	r.o.Record(t)
}

// forget resets the session as if the controller had sent setdefault. The controller sends
// that only once, then it answers 400 to every inform with the forgotten key.
func (r *Runner) forget() {
	r.log.Warn("the controller refuses the inform key, going back to pending adoption", "replies", r.o.ForgetAfter)
	r.handle(r.apply([]byte(`{"_type":"setdefault"}`)), ForgetHTTP400)
}

// ipHost reports whether the host of an inform URL is an IP literal.
func ipHost(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	_, err = netip.ParseAddr(u.Hostname())
	return err == nil
}

// errorBody returns the start of an error reply as text, for messages only. It masks the secrets before the cut: nothing
// can find a part of a key later.
func errorBody(body []byte) string {
	text := redact.Text(strings.ToValidUTF8(string(body[:min(len(body), maxScanBody)]), "?"))
	text = strings.TrimSpace(text)
	return strings.TrimSpace(strings.ToValidUTF8(text[:min(len(text), maxErrorBody)], "?"))
}

// good records a finished round trip. ok is false for a 404.
func (r *Runner) good(at time.Time, ok bool) {
	r.mu.Lock()
	r.failStreak, r.lastErr, r.lastReply = 0, "", ""
	if ok {
		r.lastInform = at
	}
	r.mu.Unlock()
	if ok && r.o.OnInform != nil {
		r.o.OnInform(at)
	}
}

// handle acts on the effects of a reply. forgetReason says why a factory reset among them happened.
func (r *Runner) handle(effects []inform.Effect, forgetReason string) {
	kick := false
	for _, e := range effects {
		switch e.Kind {
		case inform.EffectAdoptingViaSetAdopt, inform.EffectAdoptingViaMgmtCfg:
			r.setState(StateAdopting)
			r.event(EventAdopted, "adoption accepted by the controller", nil)
			kick = true
		case inform.EffectFactoryReset:
			r.setState(StateDefault)
			r.event(EventForgotten, "forgotten by the controller, back to pending adoption", map[string]any{"reason": forgetReason})
			kick = true
		case inform.EffectRebooted:
			r.event(EventCmdReboot, "reboot requested by the controller (emulated, the device is not restarted)", nil)
			kick = true
		case inform.EffectUpgraded:
			r.event(EventUpgradeFaked, "firmware upgrade accepted without flashing: "+e.Text, map[string]any{"version": e.Text})
			kick = true
		case inform.EffectLocate:
			r.event(EventCmdLocate, "locate "+e.Text, map[string]any{"state": e.Text})
			kick = true
		case inform.EffectInterval:
			if e.Interval > 0 {
				r.mu.Lock()
				r.interval = e.Interval
				r.mu.Unlock()
			}
		case inform.EffectCfgPending:
			r.event(EventCfgPending, "config push received, cfgversion "+e.Text, map[string]any{"cfgversion": e.Text})
			if r.o.OnCfgPending != nil {
				r.o.OnCfgPending(e.Text)
			}
		case inform.EffectDecodeError:
			r.event(EventError, "undecodable reply: "+e.Text, nil)
		case inform.EffectStateSaveFailed:
			r.event(EventError, "saving session state failed: "+e.Text, nil)
		case inform.EffectUnknownCmd, inform.EffectUnknownType:
			r.log.Warn("ignored controller request", "effect", e.Kind, "text", redact.Text(e.Text))
		default:
			// The text can be the full mgmt_cfg, which has the inform key.
			r.log.Debug("ignored effect", "effect", e.Kind, "text", redact.Text(e.Text))
		}
	}
	if kick {
		r.Kick()
	}
}
