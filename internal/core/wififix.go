// SPDX-License-Identifier: BSD-2-Clause

package core

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/class"
	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/gate"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
)

// A WLAN must not stay on the air with old settings that UniFi changed: it can be open, or in a wrong VLAN. So a WLAN
// that the driver refuses is removed (planWireless), and also one whose change failed twice (fixWifi).

// planWireless asks the driver for a plan of desired. When the driver refuses it, planWireless adds the country, each
// radio and each WLAN one by one, and leaves out the ones that the driver refuses. It returns what the plan makes, nil
// when the driver refuses even an empty config. Making a plan does not write.
func (u *unitRT) planWireless(ctx context.Context, desired *modelv1.WirelessConfig) (*modelv1.WirelessPlan, *modelv1.WirelessConfig, []class.CommitError, error) {
	ctx, cancel := context.WithTimeout(ctx, u.e.tun.applyTimeout) // one limit for all calls
	defer cancel()
	ask := func(c *modelv1.WirelessConfig) (*modelv1.WirelessPlan, *driver.RefusedError, error) {
		p, err := u.wifi.PlanWireless(ctx, u.index, c)
		if refused, ok := driver.Refused(err); ok {
			return nil, refused, nil
		}
		return p, nil, err
	}
	plan, whole, err := ask(desired)
	if err != nil || whole == nil {
		return plan, desired, nil, err
	}
	accepted := &modelv1.WirelessConfig{}
	plan, refused, err := ask(accepted)
	if err != nil {
		return nil, nil, nil, err
	}
	if refused != nil {
		return nil, nil, []class.CommitError{{Key: "wireless", Message: u.t.mask(whole.Reason)}}, nil
	}

	var rejected []class.CommitError
	try := func(key string, add func(*modelv1.WirelessConfig)) {
		if err != nil {
			return
		}
		next := proto.CloneOf(accepted)
		add(next)
		var p *modelv1.WirelessPlan
		switch p, refused, err = ask(next); {
		case err != nil:
		case refused != nil: // one commit error for a WLAN on two radios
			if ce := (class.CommitError{Key: key, Message: u.t.mask(refused.Reason)}); !slices.Contains(rejected, ce) {
				rejected = append(rejected, ce)
			}
		default:
			accepted, plan = next, p
		}
	}
	if desired.GetCountry() != "" {
		try("radio.countrycode", func(c *modelv1.WirelessConfig) { c.Country = desired.GetCountry() })
	}
	for _, r := range desired.GetRadios() {
		try("radio."+u.radioName(r.GetRadio()), func(c *modelv1.WirelessConfig) { c.Radios = append(c.Radios, r) })
	}
	for _, w := range desired.GetWlans() {
		try("wireless."+w.GetId(), func(c *modelv1.WirelessConfig) { c.Wlans = append(c.Wlans, w) })
	}
	if err != nil {
		return nil, nil, nil, err
	}
	return plan, accepted, rejected, nil
}

// wifiFix is the work after an apply with failed WLAN changes.
type wifiFix struct {
	asked   []*modelv1.WlanConfig   // the WLANs of the push; they have passphrases: never store or log them
	want    *modelv1.WirelessConfig // asked, without the WLANs that are given up; no country and no radios
	decided []*modelv1.Change       // the changes of the plan, which the gate or an admin let through
	caps    proto.Message           // the capabilities that the plan was made with
	first   map[string]bool         // the ids of the WLANs that failed in the apply of the push
	failed  map[diff.WlanKey]bool   // WLANs whose last change failed: the driver did not say yet that they run as wanted
	removed map[string]string       // id -> SSID of the WLANs that are given up
	refused []class.CommitError     // the reasons of the driver for some of them
	kept    map[diff.WlanKey]bool   // WLANs that must not be removed: that can cut the management path
	tried   bool                    // the changes were tried again
	told    bool                    // an event says that WLANs keep their old settings
	delay   time.Duration           // before the next try
}

// newWifiFix returns the work for the failed WLAN changes of an apply, nil when none failed.
func newWifiFix(ps *planSet, res *modelv1.ApplyResult) *wifiFix {
	first, failed := map[string]bool{}, map[diff.WlanKey]bool{}
	for _, cr := range res.GetResults() {
		if i := int(cr.GetChangeIndex()); !cr.GetOk() && i >= 0 && i < len(ps.changes) && ps.changes[i].GetWlan() != "" {
			first[ps.changes[i].GetWlan()], failed[keyOfChange(ps.changes[i])] = true, true
		}
	}
	if len(failed) == 0 {
		return nil
	}
	return &wifiFix{
		asked: ps.wifi.GetWlans(), want: &modelv1.WirelessConfig{Wlans: ps.wifi.GetWlans()}, decided: ps.changes, caps: ps.caps,
		first: first, failed: failed, removed: map[string]string{}, kept: map[diff.WlanKey]bool{},
	}
}

func keyOfChange(c *modelv1.Change) diff.WlanKey {
	return diff.WlanKey{Radio: c.GetRadio(), ID: c.GetWlan()}
}

// again records the result of another try. A WLAN that is not in the plan keeps its failure: the plan compares only the
// config, and a WLAN with the correct config can still not run.
func (f *wifiFix) again(changes []*modelv1.Change, res *modelv1.ApplyResult, err error) {
	ok := map[int32]bool{}
	for _, cr := range res.GetResults() {
		ok[cr.GetChangeIndex()] = err == nil && cr.GetOk()
	}
	for _, c := range changes {
		delete(f.failed, keyOfChange(c))
	}
	for i, c := range changes {
		if c.GetWlan() != "" && !ok[int32(i)] {
			f.failed[keyOfChange(c)] = true
		}
	}
}

// giveUp takes WLANs out of the wanted ones, so that the next plan removes them.
func (f *wifiFix) giveUp(which func(*modelv1.WlanConfig) bool) {
	var left []*modelv1.WlanConfig
	for _, w := range f.want.GetWlans() {
		if which(w) {
			f.removed[w.GetId()] = w.GetSsid()
		} else {
			left = append(left, w)
		}
	}
	f.want = &modelv1.WirelessConfig{Wlans: left}
}

// oldOnAir returns the WLANs of a plan that the device has, but not as UniFi wants them. A WLAN that is missing is not
// one of them.
func oldOnAir(p *modelv1.WirelessPlan) map[diff.WlanKey]bool {
	out := map[diff.WlanKey]bool{}
	for _, c := range p.GetChanges() {
		if c.GetWlan() != "" && c.GetKind() != modelv1.ChangeKind_CHANGE_KIND_WLAN_CREATE {
			out[keyOfChange(c)] = true
		}
	}
	return out
}

// fixStep is what comes after a round of fixWifi.
type fixStep int

const (
	fixEnd   fixStep = iota // nothing to do now
	fixAgain                // the next round, at once
	fixLater                // the next round, after a delay
	fixPlan                 // the reconciler plans the push again, after a delay
)

// fixWifi tries the failed WLAN changes one more time. WLANs that then still have old settings are removed. It returns
// the delay before it should run again, 0 when nothing is left.
func (u *unitRT) fixWifi(ctx context.Context) time.Duration {
	step := fixAgain
	for i := 0; i < 4 && step == fixAgain; i++ { // try, give up, remove, look at the result
		step = u.fixRound(ctx)
	}
	switch step {
	case fixEnd:
		return 0
	case fixPlan: // with a delay: the apply of the new plan can fail in the same way
		return u.e.tun.retryDelay
	}
	u.applyMu.Lock()
	defer u.applyMu.Unlock()
	f := u.fix
	if f == nil || u.stopped {
		return 0
	}
	f.delay = min(max(2*f.delay, u.e.tun.retryDelay), u.e.tun.retryDelayMax)
	u.log.Warn("a WLAN still has old settings after a failed change, will try again", "retry_in", f.delay.String())
	return f.delay
}

// fixRound is one step of fixWifi: a plan, and an apply when it is needed. It takes applyMu only for the step, so that a
// stop of the target does not wait for all steps.
func (u *unitRT) fixRound(ctx context.Context) fixStep {
	u.applyMu.Lock()
	defer u.applyMu.Unlock()
	f := u.fix
	if f == nil || u.stopped || u.unsaved != nil || u.e.quit.Err() != nil {
		return fixEnd
	}
	// The controller wants a newer push. Its plan has the changes that are still missing, so the old settings must not be
	// written any more, except when both pushes want the same WLANs and the newer one only waits for an approval.
	if ver, raw, ok := u.runner.Pending(); ok {
		h := u.held // it can be the plan of a push before the pending one
		if h == nil || h.cfgver != ver || h.sha != cfgSHA(raw) || !sameWlans(h.ps.wifi.GetWlans(), f.asked) {
			return fixEnd
		}
	}
	if err := u.loadCaps(ctx); err != nil {
		return fixLater
	}
	if !proto.Equal(f.caps, u.caps()) {
		// Another version of the driver can ignore a setting of a WLAN. Only a plan of the whole push checks that.
		return u.planAgain("the capabilities of the driver changed after WLAN changes failed")
	}
	plan, accepted, refused, err := u.planWireless(ctx, f.want)
	if err != nil || accepted == nil {
		return fixLater
	}
	if len(refused) > 0 {
		f.refused = append(f.refused, refused...)
		f.giveUp(func(w *modelv1.WlanConfig) bool {
			return !slices.ContainsFunc(accepted.GetWlans(), func(a *modelv1.WlanConfig) bool { return diff.KeyOfWlan(a) == diff.KeyOfWlan(w) })
		})
	}
	old := oldOnAir(plan)
	if len(old) == 0 {
		u.fixDone(plan)
		return fixEnd
	}
	if f.tried && slices.ContainsFunc(f.want.GetWlans(), func(w *modelv1.WlanConfig) bool { return old[diff.KeyOfWlan(w)] }) {
		n := len(f.want.GetWlans())
		if err := u.giveUpOld(ctx, old); err != nil {
			return fixLater
		}
		if len(f.want.GetWlans()) < n {
			return fixAgain
		}
	}
	// The admin did not see this plan, so the gate decides again about the changes that were not in the first one. A plan
	// is all or nothing, so an admin decides about all changes that are left, also the ones that the gate does not hold.
	if slices.ContainsFunc(plan.GetChanges(), func(c *modelv1.Change) bool { return u.gateHolds(c) && !f.wasDecided(c) }) {
		return u.planAgain("changes of WLANs failed, and the next try can cut the management path")
	}
	if len(f.kept) > 0 && !f.told {
		f.told = true
		u.emit(EventError, "changes of WLANs failed, and these WLANs keep their old settings, because to change or remove them can cut "+
			"the management path: "+u.t.mask(f.keptNames())+". unibridge tries it again", map[string]any{"wlans": len(f.kept)})
	}
	f.tried = true
	actx, cancel := context.WithTimeout(u.e.applyCtx, u.e.tun.applyTimeout)
	defer cancel()
	res, err := u.wifi.ApplyWireless(actx, u.index, plan)
	if err != nil {
		u.log.Warn("trying the failed Wi-Fi changes again failed", "error", u.t.maskErr(err))
	}
	f.again(plan.GetChanges(), res, err)
	if u.held != nil { // its plan is from before this write: the next round and an approval make it again
		u.held = nil
		return fixLater
	}
	if len(f.kept) > 0 {
		return fixLater // not again and again on the way to the device
	}
	return fixAgain
}

// wasDecided reports whether the gate or an admin let this change through. A change that got the tag mgmt-path since then
// is another decision.
func (f *wifiFix) wasDecided(c *modelv1.Change) bool {
	tagged := func(c *modelv1.Change) bool { return slices.Contains(c.GetTags(), diff.TagMgmtPath) }
	return slices.ContainsFunc(f.decided, func(d *modelv1.Change) bool {
		return d.GetKind() == c.GetKind() && d.GetRadio() == c.GetRadio() && d.GetWlan() == c.GetWlan() && d.GetField() == c.GetField() &&
			(tagged(d) || !tagged(c))
	})
}

// planAgain ends the fix and gives the push to the reconciler again. It makes a new plan of what is missing on the device,
// with the whole gate, so the plan can wait for an approval.
func (u *unitRT) planAgain(why string) fixStep {
	if err := u.runner.PendAgain(); err != nil {
		u.log.Warn("planning the push again failed", "error", err)
		return fixLater
	}
	u.fix, u.held = nil, nil
	u.emit(EventError, why+": planning the config push again", nil)
	return fixPlan
}

// giveUpOld gives up the WLANs in old, except the ones that the gate does not let unibridge remove.
func (u *unitRT) giveUpOld(ctx context.Context, old map[diff.WlanKey]bool) error {
	f := u.fix
	without := &modelv1.WirelessConfig{Wlans: slices.DeleteFunc(slices.Clone(f.want.GetWlans()), func(w *modelv1.WlanConfig) bool {
		return old[diff.KeyOfWlan(w)]
	})}
	plan, _, _, err := u.planWireless(ctx, without)
	if err != nil {
		return err
	}
	for _, c := range plan.GetChanges() {
		if key := keyOfChange(c); old[key] && u.gateHolds(c) {
			f.kept[key] = true
		}
	}
	f.giveUp(func(w *modelv1.WlanConfig) bool { return old[diff.KeyOfWlan(w)] && !f.kept[diff.KeyOfWlan(w)] })
	return nil
}

// gateHolds reports whether the gate holds a plan with only this change. The first push is over at this point.
func (u *unitRT) gateHolds(c *modelv1.Change) bool {
	return gate.Evaluate(u.gateCfg, gate.Input{Wireless: &modelv1.WirelessPlan{Changes: []*modelv1.Change{c}}}).Hold
}

// keptNames returns the SSIDs of the kept WLANs, or the id of one that the push does not have.
func (f *wifiFix) keptNames() string {
	var names []string
	for k := range f.kept {
		name := k.ID
		if i := slices.IndexFunc(f.asked, func(w *modelv1.WlanConfig) bool { return diff.KeyOfWlan(w) == k }); i >= 0 {
			name = f.asked[i].GetSsid()
		}
		names = append(names, strconv.Quote(name))
	}
	slices.Sort(names)
	return strings.Join(slices.Compact(names), ", ")
}

// sameWlans reports whether two pushes want the same WLANs.
func sameWlans(a, b []*modelv1.WlanConfig) bool {
	return slices.EqualFunc(diff.SortedWlans(a), diff.SortedWlans(b), func(x, y *modelv1.WlanConfig) bool { return proto.Equal(x, y) })
}

// fixDone corrects the commit errors of the push: rest is the plan of what is still missing on the device.
func (u *unitRT) fixDone(rest *modelv1.WirelessPlan) {
	f := u.fix
	u.fix = nil
	for _, c := range rest.GetChanges() {
		f.failed[keyOfChange(c)] = true
	}
	work := maps.Clone(f.first) // failed first and work now: the commit errors of the others stay
	for k := range f.failed {
		delete(work, k.ID)
	}
	for id := range f.removed {
		delete(work, id)
	}
	if len(work) == 0 && len(f.removed) == 0 {
		return
	}
	var errs []class.CommitError
	if p := u.commit.Load(); p != nil {
		errs = slices.DeleteFunc(slices.Clone(*p), func(e class.CommitError) bool {
			rest, ok := strings.CutPrefix(e.Key, "wireless.") // wireless.<id>.<field>, see changeKey
			id, _, change := strings.Cut(rest, ".")
			return ok && change && work[id]
		})
	}
	names := make([]string, 0, len(f.removed))
	for id, ssid := range f.removed {
		names = append(names, strconv.Quote(ssid))
		errs = append(errs, class.CommitError{Key: "wireless." + id, Message: "the change failed, the WLAN is removed"})
	}
	errs = append(errs, f.refused...)
	u.setCommitErrors(errs)
	if len(names) > 0 {
		slices.Sort(names)
		u.emit(EventError, "changes of WLANs failed, so these WLANs are removed from the device: "+u.t.mask(strings.Join(names, ", ")),
			map[string]any{"wlans": len(names)})
	} else {
		u.emit(EventPlanApplied, "the WLAN changes that failed before work now", map[string]any{"wlans": len(work)})
	}
	u.collectSoon()
	u.runner.Kick()
}
