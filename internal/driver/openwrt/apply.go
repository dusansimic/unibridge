// SPDX-License-Identifier: BSD-2-Clause

package openwrt

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"time"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
)

const stagingDir = "/tmp/unibridge-uci"

var (
	errNotTaken = errors.New("uci did not take all settings, so nothing is saved")
	errNotSame  = errors.New("the saved Wi-Fi config is not the one that was written")
	errChanged  = errors.New("the Wi-Fi config changed after the plan was made; nothing is written")
)

// save writes the config to, starting from from. It stages the changes in a private directory and commits them only
// when the result is exactly to. With force it commits them in each case: that is only for the stop of an open WLAN.
func (t *Target) save(ctx context.Context, from, to uciConfig, force bool) (committed bool, err error) {
	lines, err := batch("wireless", from, to)
	if err != nil {
		return false, err
	}
	if lines == "" {
		return true, nil
	}
	dir := t.path(stagingDir)
	if err := os.RemoveAll(dir); err != nil {
		return false, err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return false, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	// The keys go only into stdin. uci batch goes on after a line that fails, so the result is read back.
	if _, err := t.run(ctx, lines, "uci", "-q", "-t", dir, "batch"); err != nil {
		return false, err
	}
	got, _, err := t.show(ctx, "wireless", dir)
	if err != nil {
		return false, err
	}
	if !got.equal(to) && !force {
		return false, errNotTaken
	}
	if _, err := t.run(ctx, "", "uci", "-q", "-t", dir, "commit", "wireless"); err != nil {
		return false, err
	}
	got, _, err = t.show(ctx, "wireless", "")
	if err != nil {
		return true, err
	}
	if !got.equal(to) {
		return true, errNotSame
	}
	return true, nil
}

func (t *Target) reload(ctx context.Context) error {
	if _, err := t.run(ctx, "", "ubus", "call", "network", "reload"); err != nil {
		return fmt.Errorf("cannot reload the network: %w", err)
	}
	return nil
}

// ApplyWireless writes the changes of a plan and checks that the radios run them. A second call writes nothing.
func (t *Target) ApplyWireless(ctx context.Context, unit int32, plan *modelv1.WirelessPlan) (*modelv1.ApplyResult, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	changes := plan.GetChanges()
	if len(changes) == 0 {
		return &modelv1.ApplyResult{}, nil
	}
	hash, desired, err := decodePlan(plan.GetOpaque())
	if err != nil {
		return nil, fmt.Errorf("openwrt apply: %w", err)
	}
	unlock, err := t.lock(ctx)
	if err != nil {
		return nil, fmt.Errorf("openwrt apply: %w", err)
	}
	defer unlock()
	errs, err := t.apply(ctx, hash, desired, changes)
	if err != nil {
		return nil, fmt.Errorf("openwrt apply: %w", err)
	}
	res := &modelv1.ApplyResult{}
	for i := range changes {
		r := &modelv1.ChangeResult{ChangeIndex: int32(i), Ok: errs[i] == nil}
		if errs[i] != nil {
			r.Error = t.mask(errs[i].Error())
		}
		res.Results = append(res.Results, r)
	}
	return res, nil
}

// apply returns the error of each change that failed, by its index.
func (t *Target) apply(ctx context.Context, hash [sha256.Size]byte, desired *modelv1.WirelessConfig, changes []*modelv1.Change) (map[int]error, error) {
	for _, w := range desired.GetWlans() {
		t.addSecret(w.GetPassphrase())
	}
	all := func(err error) map[int]error {
		out := map[int]error{}
		for i := range changes {
			out[i] = err
		}
		return out
	}
	if err := t.staged(); err != nil {
		return all(err), nil
	}
	old, raw, err := t.show(ctx, "wireless", "")
	if err != nil {
		return nil, err
	}
	info, err := t.info(ctx, old)
	if err != nil {
		return nil, err
	}
	// Again here: the plan comes from outside, and a WLAN must never be open by mistake.
	if err := diff.ValidateWireless(info, desired); err != nil {
		return nil, err
	}
	want, errs := t.expected(old, desired, changes)
	touched, others := t.touched(old, changes)
	atStart, err := t.running(ctx, old, slices.Concat(touched, others))
	if err != nil {
		return nil, err
	}
	for _, name := range others {
		if atStart.up[name] { // else it was down before
			touched = append(touched, name)
		}
	}
	write := !want.equal(old)
	if write && sha256.Sum256([]byte(raw)) != hash {
		return all(errChanged), nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// The reload can cut the connection to unibridge. The work must still finish.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), t.total)
	defer cancel()
	var general error
	if write {
		committed, err := t.save(ctx, old, want, false)
		if !committed {
			return all(err), nil
		}
		general = errors.Join(err, t.reload(ctx))
	}
	out := outcome{rolledBack: map[string]bool{}, stopped: map[string]bool{}, removed: map[string]bool{}}
	before := atStart
	// wait looks at the radios, and stops WLANs that run open before it waits for the other radios.
	wait := func(cfg uciConfig) {
		end := time.Now().Add(t.waitLimit)
		var seen map[string]verdict // set while an open WLAN did not stop
		look := func(expect map[string]radioWant, first bool) []string {
			// After the end a short look is still necessary: it shows whether a WLAN stopped.
			ctx, cancel := context.WithTimeout(ctx, max(time.Until(end), t.stopLimit))
			defer cancel()
			out.radios = t.wait(ctx, expect, first)
			for name, v := range out.radios {
				// Nothing shows that an open WLAN is gone. And before another try of the stop, nothing was written.
				if last, ok := seen[name]; ok && v.radio == radioPending && (last.open() || !first) {
					out.radios[name] = last
				}
			}
			return openSections(out.radios)
		}
		for range 4 {
			// UCI names a section without a name by its position, so a write can give it another name.
			if now, _, err := t.show(ctx, "wireless", ""); err == nil {
				before = atStart.renamed(old, now)
			}
			expect := t.expect(cfg, slices.Concat(old, want), touched, before.foreign)
			open := look(expect, true)
			if len(open) == 0 {
				return
			}
			ran := open
			fix := t.stop(ctx, open, out)
			for fix == nil { // the other radios still get their time, and then the stop gets another try
				seen = out.radios
				if ctx.Err() != nil {
					return
				}
				if open = look(expect, false); len(open) == 0 {
					if now, _, err := t.show(ctx, "wireless", ""); err == nil && out.markStopped(now, ran) {
						fix = now
					}
					break
				}
				ran = append(ran, open...)
				fix = t.stop(ctx, open, out)
			}
			out.markStopped(fix, ran)
			if fix == nil || ctx.Err() != nil {
				return
			}
			cfg, seen = fix, nil
		}
	}
	wait(want)

	rollback, countryBack := t.rollbacks(write, changes, out.radios)
	var remove []string
	if write && !countryBack {
		remove = t.harmful(changes, out.radios, before, rollback)
	}
	// The second round is for a new WLAN that stops the others also with the old radio settings.
	for round := 0; round < 2 && (len(rollback) > 0 || countryBack || len(remove) > 0); round++ {
		now, _, err := t.show(ctx, "wireless", "")
		if err != nil {
			general = errors.Join(general, fmt.Errorf("cannot put the old settings back: %w", err))
			break
		}
		fix := now.clone()
		for _, name := range rollback {
			if s, o := fix.find(name), old.find(name); s != nil && o != nil {
				s.opts = maps.Clone(o.opts)
				out.rolledBack[name] = true
			}
		}
		fix = without(fix, remove, out.removed)
		if countryBack {
			restoreCountry(fix, old)
			out.countryBack = true
		}
		if _, err := t.save(ctx, now, fix, false); err != nil {
			general = errors.Join(general, fmt.Errorf("cannot put the old settings back: %w", err))
		}
		if err := t.reload(ctx); err != nil {
			general = errors.Join(general, err)
		}
		wait(fix)
		rollback, countryBack = nil, false
		remove = slices.DeleteFunc(t.harmful(changes, out.radios, before, nil), func(name string) bool { return out.removed[name] })
	}

	for i, c := range changes {
		if errs[i] != nil {
			continue
		}
		if err := t.ranOpen(c, out); err != nil {
			if general != nil {
				err = fmt.Errorf("%w; %w", err, general)
			}
			errs[i] = err
		} else if general != nil {
			errs[i] = general
		} else if err := t.result(c, out); err != nil {
			errs[i] = err
		}
	}
	return errs, nil
}

// harmful returns the new WLANs on the radios where a WLAN that ran before does not run any more, for example because
// the hardware cannot run so many WLANs. The radios of skip get their old settings back first.
func (t *Target) harmful(changes []*modelv1.Change, radios map[string]verdict, before running, skip []string) []string {
	var out []string
	for _, c := range changes {
		i := int(c.GetRadio())
		if c.GetKind() != modelv1.ChangeKind_CHANGE_KIND_WLAN_CREATE || i < 1 || i > len(t.radios) {
			continue
		}
		name := t.radios[i-1]
		v, ok := radios[name]
		if !ok || slices.Contains(skip, name) {
			continue
		}
		cut := func(section string) bool {
			return v.radio != "" || v.wlans[section] == problemMissing && !v.excused(problemMissing)
		}
		if slices.ContainsFunc(before.all[name], cut) {
			out = append(out, wlanSection(name, c.GetWlan()))
		}
	}
	return out
}

// without returns the config without the sections, and marks those that it had.
func without(cfg uciConfig, sections []string, removed map[string]bool) uciConfig {
	return slices.DeleteFunc(cfg, func(s *section) bool {
		if !slices.Contains(sections, s.name) {
			return false
		}
		removed[s.name] = true
		return true
	})
}

// stop turns WLANs off that run without a key. It tries again after an error, because nothing else stops such a WLAN:
// its config is correct. It returns the new config, or nil when it did not work.
func (t *Target) stop(ctx context.Context, open []string, out outcome) uciConfig {
	// The time of the apply can be over, and an open WLAN must not stay.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), t.stopLimit)
	defer cancel()
	for {
		fix, err := t.disable(ctx, open)
		if err == nil {
			for _, name := range open {
				out.stopped[name] = true
			}
			t.log.Warn("a WLAN ran without a key, so it is disabled", "sections", open)
			return fix
		}
		t.log.Error("cannot stop a WLAN that runs without a key", "error", err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(t.poll):
		}
	}
}

func (t *Target) disable(ctx context.Context, sections []string) (uciConfig, error) {
	now, _, err := t.show(ctx, "wireless", "")
	if err != nil {
		return nil, err
	}
	fix := now.clone()
	for _, name := range sections {
		if s := fix.find(name); s != nil {
			s.set("disabled", "1")
		}
	}
	committed, err := t.save(ctx, now, fix, true)
	if committed {
		err = errors.Join(err, t.reload(ctx))
	}
	return fix, err
}

// touched are the managed wifi-device sections that the changes are about, sorted. others are the ones that the driver
// does not manage, when the country changes: it is written to all radios.
func (t *Target) touched(cfg uciConfig, changes []*modelv1.Change) (touched, others []string) {
	set := map[string]bool{}
	for _, c := range changes {
		if c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_WIFI_COUNTRY {
			for _, s := range cfg {
				if s.typ == "wifi-device" && t.radioIndex(s.name) != 0 {
					set[s.name] = true
				} else if s.typ == "wifi-device" {
					others = append(others, s.name)
				}
			}
		} else if i := int(c.GetRadio()); i >= 1 && i <= len(t.radios) {
			set[t.radios[i-1]] = true
		}
	}
	return slices.Sorted(maps.Keys(set)), others
}

// rollbacks returns the radios that did not come up after a change of their own settings, and whether the old
// country must come back. Then each radio with changed settings goes back: they were for the new country, and can be
// wrong for the old one. A changed WLAN is never rolled back: the old one can be open when UniFi says otherwise.
func (t *Target) rollbacks(wrote bool, changes []*modelv1.Change, radios map[string]verdict) (names []string, country bool) {
	if !wrote {
		return nil, false
	}
	down := func(name string) bool { v, ok := radios[name]; return ok && !v.comesUp() }
	country = slices.ContainsFunc(slices.Collect(maps.Keys(radios)), down) && slices.ContainsFunc(changes, func(c *modelv1.Change) bool {
		return c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_WIFI_COUNTRY
	})
	for _, c := range changes {
		switch c.GetKind() {
		case modelv1.ChangeKind_CHANGE_KIND_RADIO_ENABLE, modelv1.ChangeKind_CHANGE_KIND_RADIO_CHANNEL,
			modelv1.ChangeKind_CHANGE_KIND_RADIO_WIDTH, modelv1.ChangeKind_CHANGE_KIND_RADIO_TX_POWER:
			if i := int(c.GetRadio()); i >= 1 && i <= len(t.radios) && (country || down(t.radios[i-1])) && !slices.Contains(names, t.radios[i-1]) {
				names = append(names, t.radios[i-1])
			}
		}
	}
	return names, country
}

// restoreCountry writes the old country back to all radio sections.
func restoreCountry(cfg, old uciConfig) {
	devices := func(c uciConfig) []*section {
		return slices.DeleteFunc(slices.Clone(c), func(s *section) bool { return s.typ != "wifi-device" })
	}
	to, from := devices(cfg), devices(old)
	for i := range min(len(to), len(from)) {
		to[i].opts = maps.Clone(to[i].opts)
		to[i].set("country", from[i].get("country"))
	}
}

// outcome is what happened to the radios in an apply.
type outcome struct {
	radios      map[string]verdict
	rolledBack  map[string]bool // radios with their old settings
	countryBack bool
	stopped     map[string]bool // WLAN sections that ran without a key
	removed     map[string]bool // new WLAN sections that stopped other WLANs
}

// markStopped marks the sections that are disabled in the config, and reports whether there is one. A stop can work
// although it had an error, for example because the answer to the reload came too late.
func (o outcome) markStopped(cfg uciConfig, sections []string) bool {
	found := false
	for _, name := range sections {
		if s := cfg.find(name); s != nil && uciBool(s.get("disabled")) {
			o.stopped[name], found = true, true
		}
	}
	return found
}

// ranOpen is the error of a change to a WLAN that ran without a key. No other error may hide it.
func (t *Target) ranOpen(c *modelv1.Change, out outcome) error {
	i := int(c.GetRadio())
	if c.GetWlan() == "" || i < 1 || i > len(t.radios) {
		return nil
	}
	section, v := wlanSection(t.radios[i-1], c.GetWlan()), out.radios[t.radios[i-1]]
	switch problem := v.wlans[section]; {
	case !out.stopped[section] && problem == problemOpen:
		return errors.New(problemOpen)
	case !out.stopped[section]:
		return nil
	case problem == problemPresent:
		return errors.New("the WLAN runs without a key, and it did not stop")
	case problem == problemOpen || v.radio == radioPending:
		return errors.New("the WLAN ran without a key. It is disabled now, but nothing shows yet that it stopped")
	}
	return errors.New("the WLAN ran without a key, so it was stopped")
}

// result is the error of one change that was written.
func (t *Target) result(c *modelv1.Change, out outcome) error {
	const back = "did not start with the new settings, so the old settings are back " +
		"(check the channel and the width for the country)"
	radio := ""
	if i := int(c.GetRadio()); i >= 1 && i <= len(t.radios) {
		radio = t.radios[i-1]
	}
	switch c.GetKind() {
	case modelv1.ChangeKind_CHANGE_KIND_WIFI_COUNTRY:
		if out.countryBack {
			return errors.New("a radio " + back)
		}
		for _, name := range slices.Sorted(maps.Keys(out.radios)) {
			if err := out.radios[name].problem(name); err != nil {
				return err
			}
		}
		return nil
	case modelv1.ChangeKind_CHANGE_KIND_RADIO_ENABLE, modelv1.ChangeKind_CHANGE_KIND_RADIO_CHANNEL,
		modelv1.ChangeKind_CHANGE_KIND_RADIO_WIDTH, modelv1.ChangeKind_CHANGE_KIND_RADIO_TX_POWER:
		if out.rolledBack[radio] && out.countryBack {
			return errors.New("a radio " + back)
		}
		if out.rolledBack[radio] {
			return errors.New(radio + " " + back)
		}
		return out.radios[radio].problem(radio)
	}
	section, v := wlanSection(radio, c.GetWlan()), out.radios[radio]
	switch {
	case out.removed[section] && (v.radio == radioPending || v.wlans[section] == problemPresent):
		return errors.New("the other WLANs of the radio did not run with this new WLAN. It is removed from the config, " +
			"but nothing shows yet that it stopped")
	case out.removed[section]:
		return errors.New("the other WLANs of the radio did not run with this new WLAN, so it was removed")
	case c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_WLAN_DELETE:
		if v.radio == radioPending { // it is not known what runs
			return v.problem(radio)
		}
		if v.wlans[section] == problemPresent {
			return errors.New("the WLAN still runs")
		}
		return nil
	case v.radio != "":
		return v.problem(radio)
	case v.wlans[section] != "" && !v.excused(v.wlans[section]):
		return errors.New(v.wlans[section])
	}
	return nil
}
