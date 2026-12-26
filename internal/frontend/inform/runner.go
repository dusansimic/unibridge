// SPDX-License-Identifier: BSD-2-Clause

package inform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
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

// SavedState is the state of a session that must survive a restart.
type SavedState struct {
	inform.SessionState
	// Written is a push that was written to the device, but that the session does not report.
	Written *Written `json:"written,omitempty"`
}

// HasConfig reports whether has is true for one of the configs in s.
func (s SavedState) HasConfig(has func(systemCfg string) bool) bool {
	return has(s.SystemCfg) || has(s.PendingSystemCfg) || s.Written != nil && has(s.Written.SystemCfg)
}

// noVersion is what a device without a config reports first. Network 11.1.61 then sends the config again. Network 10.6.109
// can take over the version of the device instead, so askAgain changes it until the config comes.
const noVersion = "?"

// WithoutConfig returns s without the content of the pushes. A session that resumes with it asks the controller for its
// config: without the content nothing tells whether the device has all of it.
func (s SavedState) WithoutConfig() SavedState {
	if s.Adopted {
		s.CfgVersion = noVersion
	}
	s.SystemCfg, s.PendingSystemCfg, s.PendingCfgVersion, s.Provisioned, s.Written = "", "", "", nil, nil
	return s
}

// Written is a push on the device.
type Written struct {
	Push
	Complete bool `json:"complete"` // false: the write was interrupted, or it has not ended yet
}

// partVersion is what the unit reports when the device has only a part of a push. A device has this version before its
// first push, so the controller sends its config again.
const partVersion = "0"

// otherVersion returns a version that is no config of the controller and that differs from ver. The controller can send a
// config with the version partVersion or noVersion, after it took it over from the device.
func otherVersion(ver string) string {
	if ver == partVersion {
		return noVersion
	}
	return partVersion
}

// reported returns the push that the session can report for w.
func (w Written) reported() Push {
	if !w.Complete {
		return Push{partVersion, w.SystemCfg}
	}
	return w.Push
}

// Push is a config push.
type Push struct {
	CfgVersion string `json:"cfgversion"`
	SystemCfg  string `json:"system_cfg"`
}

// Options configures a Runner.
type Options struct {
	Descriptor inform.Descriptor
	InformURL  string
	// Fill adds the device's fields to each inform payload. It runs with the session
	// lock held: it must read cached data only and must not do I/O.
	Fill func(m map[string]any, now time.Time)
	// Resume is the saved session state, or nil.
	Resume *SavedState
	// OnChange saves a changed session state.
	OnChange func(SavedState) error

	// Hooks. All are optional and run on the runner goroutine (or the caller of
	// MarkApplied, StartWrite and MarkWritten), so they must not block for long.
	OnEvent      func(kind, message string, data map[string]any)
	OnCfgPending func(cfgversion string)
	// OnCfgBack is called when the controller has gone back from the pending push to the applied one. Then nothing is
	// pending, or the applied push is pending again because the device has a newer config (see MarkWritten).
	OnCfgBack func()
	OnState   func(State)
	OnInform  func(at time.Time)     // a round trip finished with an HTTP 200 reply
	Record    func(record.RoundTrip) // gets each sent inform and its answer, with the secrets, before the reply is applied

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

	pushMu  sync.Mutex // held while the session or written changes, so that the pending push stays the same
	written *Written   // see SavedState
	writing bool       // between StartWrite and MarkWritten
	part    bool       // the device has only a part of the applied push
	// rebasing is true during rebase: its steps are not saved, because a restart cannot go on in the middle of it.
	rebasing bool

	// asking is true while a session that resumed without its config waits for the controller to send it again.
	asking bool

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
	so := inform.SessionOptions{DeferCfgVersion: true}
	if o.OnChange != nil {
		// The session changes only with pushMu held, so written can be read here.
		so.OnChange = func(st inform.SessionState) error {
			if r.rebasing {
				return nil
			}
			return o.OnChange(SavedState{st, r.written})
		}
	}
	if o.Resume != nil {
		so.Resume, r.written = &o.Resume.SessionState, o.Resume.Written
	}
	if o.Fill != nil {
		so.Payload = inform.PayloadFunc(func(m map[string]any, now time.Time, _ inform.SessionState) { o.Fill(m, now) })
	}
	r.sess = inform.NewSessionWith(o.Descriptor, o.InformURL, o.Now(), so)
	st := r.sess.State()
	r.asking = o.Resume != nil && st.Adopted && st.CfgVersion == noVersion && st.SystemCfg == "" && st.PendingSystemCfg == ""
	if r.sess.Adopted() {
		r.state = StateAdopting // a resumed session is connected after the first answered inform
	}
	// The controller went back to the applied push during a write, and the process ended before MarkWritten.
	if _, _, ok := r.sess.Pending(); r.written != nil && !ok && r.applied().SystemCfg != "" {
		if err := r.rebase(*r.written, r.applied()); err != nil {
			r.log.Warn("saving session state failed", "error", err)
		}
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
func (r *Runner) Pending() (cfgversion, systemCfg string, ok bool) {
	r.pushMu.Lock() // not in the middle of rebase
	defer r.pushMu.Unlock()
	return r.sess.Pending()
}

// apply gives a reply to the session. back is true when the controller has gone back from the pending push to the
// applied one: the session drops the pending push then, and has no effect for it.
func (r *Runner) apply(reply []byte) (effects []inform.Effect, back bool) {
	r.pushMu.Lock()
	defer r.pushMu.Unlock()
	_, _, before := r.sess.Pending()
	effects = r.sess.Apply(r.o.Now(), reply)
	if slices.ContainsFunc(effects, func(e inform.Effect) bool { return e.Kind == inform.EffectFactoryReset }) {
		return effects, false
	}
	if _, _, after := r.sess.Pending(); !before || after {
		return effects, false
	}
	written := r.written
	if written == nil && r.part { // the same push, with the version that the unit reported
		written = &Written{Push: r.applied()}
	}
	if written != nil && !r.writing { // MarkWritten does it after a write
		if err := r.rebase(*written, r.applied()); err != nil {
			effects = append(effects, inform.Effect{Kind: inform.EffectStateSaveFailed, Text: err.Error()})
		}
	}
	return effects, true
}

// applied returns the push that the session reports as live.
func (r *Runner) applied() Push {
	st := r.sess.State()
	return Push{st.CfgVersion, st.SystemCfg}
}

// save saves the state after a change of written. The session itself saves only its own changes.
func (r *Runner) save() error {
	if r.o.OnChange == nil {
		return nil
	}
	return r.o.OnChange(SavedState{r.sess.State(), r.written})
}

// rebase makes the session report what is on the device, with the push that the controller wants pending.
// Call it with pushMu held.
func (r *Runner) rebase(written Written, wanted Push) error {
	p := written.reported()
	if p.CfgVersion == wanted.CfgVersion {
		p.CfgVersion = otherVersion(wanted.CfgVersion) // else the controller would take the wanted push as applied
	}
	r.rebasing = true
	err := errors.Join(r.setPending(p), r.sess.MarkApplied(p.CfgVersion), r.setPending(wanted))
	r.rebasing, r.written, r.part = false, nil, !written.Complete
	return errors.Join(err, r.save())
}

// setPending gives a push to the session as if the controller had sent it.
func (r *Runner) setPending(p Push) error {
	reply, err := json.Marshal(map[string]string{"_type": "setparam", "cfgversion": p.CfgVersion, "system_cfg": p.SystemCfg})
	if err != nil {
		return err
	}
	for _, e := range r.sess.Apply(r.o.Now(), reply) {
		if e.Kind == inform.EffectStateSaveFailed {
			err = errors.New(e.Text)
		}
	}
	return err
}

// wentBack reports that the controller has gone back to the applied push.
func (r *Runner) wentBack() {
	if ver, _, ok := r.Pending(); ok {
		r.event(EventCfgPending, "the controller went back to cfgversion "+ver+", but the device has a newer config: planning it again",
			map[string]any{"cfgversion": ver})
	}
	if r.o.OnCfgBack != nil {
		r.o.OnCfgBack()
	}
}

// MarkApplied reports the push with this cfgversion and content as live; the next inform carries its cfgversion.
// It does nothing when another push has replaced it. The session compares only the cfgversion, but the
// controller can send other content with the same one.
func (r *Runner) MarkApplied(cfgversion, systemCfg string) error {
	r.pushMu.Lock()
	defer r.pushMu.Unlock()
	if ver, cfg, ok := r.sess.Pending(); !ok || ver != cfgversion || cfg != systemCfg {
		return nil
	}
	return r.markPending(cfgversion)
}

func (r *Runner) markPending(cfgversion string) error {
	r.written, r.part = nil, false
	if err := r.sess.MarkApplied(cfgversion); err != nil {
		return fmt.Errorf("inform: save session state: %w", err)
	}
	return nil
}

// ErrNotPending is returned by StartWrite when the controller does not want the push any more.
var ErrNotPending = errors.New("inform: the push is not pending any more")

// StartWrite saves that the device gets the content of this push now. After an error nothing may be written: when the
// controller goes back to the applied push, only this mark tells that the device needs that push again. The mark stays
// until a push is marked as applied, also after a restart. Call MarkWritten at the end of the write.
func (r *Runner) StartWrite(cfgversion, systemCfg string) error {
	r.pushMu.Lock()
	defer r.pushMu.Unlock()
	if ver, cfg, ok := r.sess.Pending(); !ok || ver != cfgversion || cfg != systemCfg {
		return ErrNotPending
	}
	before := r.written
	r.written = &Written{Push: Push{cfgversion, systemCfg}}
	if err := r.save(); err != nil {
		r.written = before
		return fmt.Errorf("inform: save session state: %w", err)
	}
	r.writing = true
	return nil
}

// MarkWritten is MarkApplied for a push that was written to the device after StartWrite. When another push has replaced
// it in the meantime, the device still has this one. So the unit reports this push, and the one that the controller wants
// is pending.
//
// done is false when the push must not count as applied, for example because the write was interrupted. The push then
// stays pending if it still is, and the unit never reports its version.
func (r *Runner) MarkWritten(cfgversion, systemCfg string, done bool) error {
	r.pushMu.Lock()
	r.writing = false
	back, err := r.markWritten(Push{cfgversion, systemCfg}, done)
	r.pushMu.Unlock()
	if back {
		r.wentBack()
	}
	if err != nil {
		return fmt.Errorf("inform: save session state: %w", err)
	}
	return nil
}

// PendAgain makes the applied push pending again, because the device does not have all of it. The unit does not report its
// version until the next MarkApplied. It does nothing when a push is pending.
func (r *Runner) PendAgain() error {
	r.pushMu.Lock()
	defer r.pushMu.Unlock()
	p := r.applied()
	if _, _, ok := r.sess.Pending(); ok || r.writing || p.SystemCfg == "" {
		return nil
	}
	if err := r.rebase(Written{Push: p}, p); err != nil {
		return fmt.Errorf("inform: save session state: %w", err)
	}
	return nil
}

func (r *Runner) markWritten(p Push, done bool) (back bool, err error) {
	ver, cfg, ok := r.sess.Pending()
	applied, written := r.applied(), Written{Push: p, Complete: done}
	switch {
	case ok && p == Push{ver, cfg}:
		if !done {
			return false, nil
		}
		return false, r.markPending(ver)
	case applied.SystemCfg == "":
		// Nothing was applied since the adoption, so the controller has no push to go back to. It can also have
		// forgotten the unit during the work: then this push does not count any more.
		return false, nil
	case ok && ver == written.reported().CfgVersion:
		// With this version the controller would take the pending push as applied. So only the mark tells it.
		r.written = &written
		return false, r.save()
	case ok:
		return false, r.rebase(written, Push{ver, cfg})
	default:
		return true, r.rebase(written, applied)
	}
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
	effects, back := r.apply(pkt.Payload)
	r.handle(effects, ForgetSetDefault)
	if back {
		r.wentBack()
	}
	r.askAgain()
}

// askAgain changes the version that a session without its config reports, after a reply that did not bring the config.
// Network 10.6.109 takes over an unknown version that comes soon after a push, and sends nothing while the unit reports
// that same version. Only a later change makes it send the config.
func (r *Runner) askAgain() {
	r.pushMu.Lock()
	defer r.pushMu.Unlock()
	if !r.asking {
		return
	}
	st := r.sess.State()
	if !st.Adopted || st.SystemCfg != "" || st.PendingSystemCfg != "" {
		r.asking = false
		return
	}
	// The controller sets the version without a config in the same way.
	reply, err := json.Marshal(map[string]string{"_type": "setparam", "mgmt_cfg": "cfgversion=" + otherVersion(st.CfgVersion)})
	if err == nil {
		r.sess.Apply(r.o.Now(), reply)
	}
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
	effects, _ := r.apply([]byte(`{"_type":"setdefault"}`))
	r.handle(effects, ForgetHTTP400)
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
