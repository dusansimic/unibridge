// SPDX-License-Identifier: BSD-2-Clause

package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"oddparts.dev/unifi-emu/informtest"

	"github.com/dusansimic/unibridge/internal/config"
	"github.com/dusansimic/unibridge/internal/core"
	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/sim"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
	"github.com/dusansimic/unibridge/internal/redact"
	"github.com/dusansimic/unibridge/internal/store"
)

// apKey is a passphrase with characters that have other forms in quoted, JSON and URL texts.
const apKey = `Fake "Wi-Fi" key/1&2`

const apWlanID = "0123456789abcdef01234567"

// apCfg is a push with one WPA2 WLAN on both radios, untagged.
func apCfg(country, key string) string {
	lines := []string{
		"wireless.status=enabled", "aaa.status=enabled", "radio.status=enabled", "radio.countrycode=" + country,
		"bridge.status=enabled", "bridge.1.devname=br0", "bridge.1.port.1.devname=eth0",
		"bridge.1.port.2.devname=ra0", "bridge.1.port.3.devname=rai0",
	}
	for i, radio := range []string{"ra0", "rai0"} {
		n := i + 1
		add := func(prefix string, kv ...string) {
			for _, l := range kv {
				lines = append(lines, fmt.Sprintf("%s.%d.%s", prefix, n, l))
			}
		}
		add("radio", "phyname="+radio, "countrycode="+country, "status=enabled", "channel=auto",
			[]string{"ieee_mode=11nght20", "ieee_mode=11acvht80"}[i], "txpower_mode=auto", "txpower=auto")
		add("wireless", "status=enabled", "devname="+radio, "parent="+radio, "ssid=home", "id="+apWlanID,
			"authmode=1", "security=none")
		add("aaa", "status=enabled", "devname="+radio, "ssid=home", "id="+apWlanID, "br.devname=br0", "wpa=2",
			"wpa.key.1.mgmt=WPA-PSK", "wpa.psk="+key, "wpa.1.pairwise=CCMP")
	}
	return strings.Join(lines, "\n") + "\n"
}

// apHarness is a harness with one access point unit. Its log handler masks nothing, so it shows what core logs.
type apHarness struct {
	*harness
	logs    *lockedBuffer
	mu      sync.Mutex
	secrets []string // given to the log by core
}

func newAPHarness(t *testing.T) *apHarness {
	t.Helper()
	h := &apHarness{harness: newHarness(t), logs: &lockedBuffer{}}
	h.log = slog.NewTextHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug})
	h.opts = append(h.opts, core.WithAddSecrets(func(v ...string) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.secrets = append(h.secrets, v...)
	}))
	tc := &h.cfg.Targets[0]
	tc.Options = map[string]string{"radios": "2g,5g", "seed": "1"}
	tc.Units[0].Model, tc.Units[0].Ports = "UAL6", config.Ports{}
	return h
}

func (h *apHarness) waitAP() {
	h.t.Helper()
	waitFor(h.t, "access point connected", func() bool {
		u := h.unit()
		return u.Health == core.HealthHealthy && u.Inform == core.InformConnected && u.Wireless != nil
	})
}

// noKey fails when a form of the passphrase is in what an admin or the database can see.
func (h *apHarness) noKey(when string) {
	h.t.Helper()
	plans, err := h.st.ListPlans(h.t.Context(), store.PlanFilter{})
	if err != nil {
		h.t.Fatal(err)
	}
	events, err := h.st.ListEvents(h.t.Context(), "", 500, 0)
	if err != nil {
		h.t.Fatal(err)
	}
	texts := map[string]string{"log": h.logs.String()}
	for name, v := range map[string]any{"plans": plans, "events": events, "status": h.e.Units()} {
		b, err := json.Marshal(v)
		if err != nil {
			h.t.Fatal(err)
		}
		texts[name] = string(b)
	}
	// Each file: the database with its -wal and -shm, and the recordings.
	err = filepath.WalkDir(h.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) { // the database removes its -wal and -shm files
			return nil
		}
		texts[path] = string(b)
		return err
	})
	if err != nil {
		h.t.Fatal(err)
	}
	for name, text := range texts {
		for _, form := range redact.Forms(apKey) {
			if strings.Contains(text, form) {
				h.t.Fatalf("%s: the passphrase is in %s", when, name)
			}
		}
	}
}

// vaps returns the essid and state of each row of vap_table in the last inform.
func (h *apHarness) vaps() []string {
	l, ok := h.ctl.LastInform()
	if !ok {
		return nil
	}
	rows, _ := l.Fields["vap_table"].([]any)
	var out []string
	for _, r := range rows {
		m, _ := r.(map[string]any)
		out = append(out, fmt.Sprint(m["essid"], " ", m["id"], " ", m["name"], " ", m["state"]))
	}
	return out
}

func TestAccessPointPush(t *testing.T) {
	h := newAPHarness(t)
	h.cfg.Debug.RecordDir = filepath.Join(h.dir, "record")
	h.launch()
	h.waitAP()
	u := h.unit()
	if u.Kind != core.KindWireless || len(u.WirelessInfo.GetRadios()) != 2 || u.SwitchInfo != nil || u.Snapshot != nil {
		t.Fatalf("bad status %+v", u)
	}

	h.ctl.push("v1", apCfg("840", apKey))
	p := h.held("v1")
	if !slices.Contains(p.GateReasons, "first-push") || len(p.Changes) != 2 {
		t.Fatalf("held plan %v: %v", p.GateReasons, p.Changes)
	}
	h.mu.Lock()
	given := slices.Contains(h.secrets, apKey)
	h.mu.Unlock()
	if !given {
		t.Fatal("core did not give the passphrase to the log")
	}
	h.noKey("held")

	// After a restart the push is not stored: the plan is stale until the controller sends it again.
	h.shutdown()
	h.ctl.push("", "")
	h.launch()
	h.waitAP()
	if err := h.e.ApprovePlan(t.Context(), p.ID, "alice"); !errors.Is(err, core.ErrStalePlan) {
		t.Fatalf("approve after a restart: %v", err)
	}
	h.ctl.push("v1", apCfg("840", apKey))
	waitFor(t, "the same plan again", func() bool { return h.unit().HeldPlanID == p.ID && h.ctl.reported() != "v1" })
	waitFor(t, "the push is pending", func() bool {
		err := h.e.ApprovePlan(t.Context(), p.ID, "alice")
		if err != nil && !errors.Is(err, core.ErrStalePlan) {
			t.Fatal(err)
		}
		return err == nil
	})
	waitFor(t, "v1 reported", func() bool { return h.ctl.reported() == "v1" })
	if got := h.sim().(*sim.Sim).Wireless().GetWlans(); len(got) != 2 || got[0].GetPassphrase() != apKey {
		t.Fatalf("the device has %d WLANs", len(got))
	}
	want := []string{"home " + apWlanID + " ra0 RUN", "home " + apWlanID + " rai0 RUN"}
	waitFor(t, "the WLANs in the payload", func() bool { return slices.Equal(h.vaps(), want) })
	h.noKey("applied")

	// Another country always needs an approval.
	h.ctl.push("v2", apCfg("276", apKey))
	q := h.held("v2")
	if !slices.Equal(q.GateReasons, []string{"country"}) {
		t.Fatalf("reasons %v", q.GateReasons)
	}
	h.approve(q)
	waitFor(t, "the new country", func() bool { return h.unit().Wireless.GetConfig().GetCountry() == "DE" })

	h.shutdown()
	h.noKey("after the shutdown")
	recorded, err := filepath.Glob(filepath.Join(h.dir, "record", "lab-1", "*.json"))
	var vapRows int
	for _, f := range recorded {
		b, err := os.ReadFile(f)
		if err != nil || bytes.Contains(b, []byte("home")) {
			t.Fatalf("%s has the SSID, %v", f, err)
		}
		vapRows += bytes.Count(b, []byte(`"essid"`))
	}
	if err != nil || vapRows == 0 {
		t.Fatalf("%d recordings with %d WLAN rows, %v", len(recorded), vapRows, err)
	}
	row, err := h.st.GetUnit(t.Context(), "lab/1")
	if err != nil || !strings.Contains(row.SessionState, `"cfgversion":"?"`) || strings.Contains(row.SessionState, "aaa.") {
		t.Fatalf("session state %q, %v", row.SessionState, err)
	}
	// The check reads the right files: the SSID is in them.
	b, err := os.ReadFile(filepath.Join(h.dir, "u.db"))
	wal, _ := os.ReadFile(filepath.Join(h.dir, "u.db-wal"))
	if err != nil || !bytes.Contains(append(b, wal...), []byte("home")) {
		t.Fatalf("the database has no SSID: %v", err)
	}
}

// apDevice is a sim access point that puts the passphrase into its errors and changes, as a bad driver can.
type apDevice struct {
	*sim.Sim
	mu          sync.Mutex
	planErr     error
	applyErr    error
	collectErr  error
	leakChanges bool
	oldKey      string // is in each change of a passphrase
	plans       int
	refuseOpen  bool                       // refuses a config with an open WLAN
	failKinds   map[modelv1.ChangeKind]int // how many applies with such a change fail
	failOne     bool                       // only the changes of the kind fail, not the whole plan
	afterFail   func()
	applies     int
	refuseSSID  string                      // refuses a config with this WLAN
	tag         bool                        // each change can cut the management path
	noResults   int                         // so many applies do nothing and give no results
	silent      bool                        // an apply works, but gives no results
	info        func(*modelv1.WirelessInfo) // changes the answer of WirelessInfo
	onPlan      func(*modelv1.WirelessConfig)
	needNew     bool // the config of the device changed: only a plan from after that works
	newPlan     *modelv1.WirelessPlan
}

func (d *apDevice) WirelessInfo(ctx context.Context, unit int32) (*modelv1.WirelessInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	info, err := d.Sim.WirelessInfo(ctx, unit)
	if err == nil && d.info != nil {
		info = proto.CloneOf(info)
		d.info(info)
	}
	return info, err
}

func (d *apDevice) set(f func(*apDevice)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f(d)
}

func (d *apDevice) PlanWireless(ctx context.Context, unit int32, desired *modelv1.WirelessConfig) (*modelv1.WirelessPlan, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.plans++
	if d.onPlan != nil {
		d.onPlan(desired)
	}
	if d.refuseSSID != "" && slices.ContainsFunc(desired.GetWlans(), func(w *modelv1.WlanConfig) bool { return w.GetSsid() == d.refuseSSID }) {
		return nil, &driver.RefusedError{Reason: "not this WLAN"}
	}
	if d.planErr != nil {
		return nil, d.planErr
	}
	if d.refuseOpen && slices.ContainsFunc(desired.GetWlans(), func(w *modelv1.WlanConfig) bool {
		return w.GetSecurity() == modelv1.WlanSecurity_WLAN_SECURITY_OPEN
	}) {
		return nil, &driver.RefusedError{Reason: "no open WLAN here"}
	}
	p, err := d.Sim.PlanWireless(ctx, unit, desired)
	if err == nil && d.tag {
		for _, c := range p.Changes {
			c.Tags = append(c.Tags, diff.TagMgmtPath)
		}
	}
	if err == nil && d.leakChanges {
		for _, c := range p.Changes {
			c.OldValue = "was " + apKey
		}
	}
	for _, c := range p.GetChanges() {
		if d.oldKey != "" && c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_WLAN_PASSPHRASE {
			c.OldValue = d.oldKey
		}
	}
	d.newPlan = p
	return p, err
}

func (d *apDevice) ApplyWireless(ctx context.Context, unit int32, plan *modelv1.WirelessPlan) (*modelv1.ApplyResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.applyErr != nil {
		return nil, d.applyErr
	}
	d.applies++
	if d.needNew && plan != d.newPlan {
		return nil, errors.New("the config changed after the plan was made")
	}
	if d.noResults > 0 {
		d.noResults--
		return &modelv1.ApplyResult{}, nil
	}
	if d.silent {
		_, err := d.Sim.ApplyWireless(ctx, unit, plan)
		return &modelv1.ApplyResult{}, err
	}
	for _, c := range plan.GetChanges() {
		if d.failKinds[c.GetKind()] > 0 {
			d.failKinds[c.GetKind()]--
			if d.afterFail != nil {
				d.afterFail()
			}
			res := &modelv1.ApplyResult{}
			for i := range plan.GetChanges() {
				res.Results = append(res.Results, &modelv1.ChangeResult{ChangeIndex: int32(i), Error: "write failed"})
			}
			if d.failOne {
				d.deleteOnly(ctx, unit, plan)
			}
			return res, nil
		}
	}
	return d.Sim.ApplyWireless(ctx, unit, plan)
}

// deleteOnly does the removals of a plan whose other changes fail.
func (d *apDevice) deleteOnly(ctx context.Context, unit int32, plan *modelv1.WirelessPlan) {
	left := proto.CloneOf(d.Wireless())
	left.Country, left.Radios = "", nil
	n := len(left.GetWlans())
	left.Wlans = slices.DeleteFunc(left.GetWlans(), func(w *modelv1.WlanConfig) bool {
		return slices.ContainsFunc(plan.GetChanges(), func(c *modelv1.Change) bool {
			return c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_WLAN_DELETE && c.GetRadio() == w.GetRadio() && c.GetWlan() == w.GetId()
		})
	})
	if len(left.GetWlans()) == n {
		return
	}
	if p, err := d.Sim.PlanWireless(ctx, unit, left); err == nil {
		_, _ = d.Sim.ApplyWireless(ctx, unit, p)
	}
}

func (d *apDevice) CollectWireless(ctx context.Context, unit int32) (*modelv1.WirelessSnapshot, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.collectErr != nil {
		return nil, d.collectErr
	}
	return d.Sim.CollectWireless(ctx, unit)
}

var apDev atomic.Pointer[apDevice]

func init() {
	driver.Register("simap", "sim access point with errors", func(context.Context, driver.TargetConfig) (driver.Target, error) {
		return apDev.Load(), nil
	})
}

// commitErrors returns the commit_errors of the last inform as text.
func (h *apHarness) commitErrors() string {
	l, ok := h.ctl.LastInform()
	if !ok {
		return ""
	}
	b, _ := json.Marshal(l.Fields["commit_errors"]) //nolint:errchkjson // decoded JSON
	return string(b)
}

func TestAccessPointDriverTexts(t *testing.T) {
	s, err := sim.New(driver.TargetConfig{Name: "lab", Options: map[string]string{"seed": "1", "radios": "2g,5g"}})
	if err != nil {
		t.Fatal(err)
	}
	d := &apDevice{Sim: s}
	apDev.Store(d)
	h := newAPHarness(t)
	h.cfg.Targets[0].Driver, h.cfg.Targets[0].Options = "simap", nil
	h.launch()
	h.waitAP()

	// A temporary error: core tries again.
	d.set(func(d *apDevice) { d.planErr = fmt.Errorf("cannot set %q", apKey) })
	h.ctl.push("v1", apCfg("840", apKey))
	waitFor(t, "a second try", func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.plans >= 2
	})
	waitFor(t, "the error event", func() bool { return h.count(core.EventError) == 1 })
	h.noKey("temporary plan error")

	// A refusal, also of an empty config: a commit error, no later try, and the push is not the first push.
	d.set(func(d *apDevice) { d.planErr, d.plans = &driver.RefusedError{Reason: "no room for " + apKey}, 0 })
	h.ctl.push("v2", apCfg("840", apKey))
	waitFor(t, "v2 reported", func() bool { return h.ctl.reported() == "v2" })
	waitFor(t, "the commit error", func() bool { return strings.Contains(h.commitErrors(), "no room for "+redact.Mask) })
	d.mu.Lock()
	plans := d.plans
	d.mu.Unlock()
	if plans != 2 || len(h.plans("")) != 0 {
		t.Fatalf("%d plan calls, plans %v", plans, h.plans(""))
	}
	h.noKey("refusal")

	d.set(func(d *apDevice) {
		d.planErr, d.leakChanges, d.applyErr = nil, true, errors.New("write failed: "+apKey)
	})
	h.ctl.push("v3", apCfg("840", apKey))
	p := h.held("v3")
	if !slices.Contains(p.GateReasons, "first-push") || p.Changes[0].GetOldValue() != "was "+redact.Mask {
		t.Fatalf("held plan %v: %v", p.GateReasons, p.Changes)
	}
	h.approve(p)
	failed := h.plans(store.PlanFailed)
	if len(failed) != 1 || len(failed[0].CommitErrors) != 2 ||
		failed[0].CommitErrors[0].Key != "wireless."+apWlanID+".wlan" || failed[0].CommitErrors[0].Message != "write failed: "+redact.Mask {
		t.Fatalf("failed plans %+v", failed)
	}
	h.noKey("apply error")

	d.set(func(d *apDevice) { d.collectErr = errors.New("lost the key " + apKey) })
	waitFor(t, "the collect error", func() bool { return strings.Contains(h.unit().LastError, redact.Mask) })
	h.noKey("collect error")
}

// A target with a switch and an access point: both units work. An access point model on a unit without the facet
// stays off and says why.
func TestSwitchAndAccessPointUnits(t *testing.T) {
	h := newHarness(t)
	h.cfg.Targets[0].Options["radios"] = "2g,5g"
	ap := h.cfg.Targets[0].Units[0]
	ap.Index, ap.Model, ap.Ports = 2, "UAL6", config.Ports{}
	h.cfg.Targets[0].Units = append(h.cfg.Targets[0].Units, ap)
	// The fake controller adopts one device only, so none here.
	h.ctl.FallbackFunc(func(informtest.Inform) informtest.Reply { return informtest.JSON(`{"_type":"noop"}`) })
	h.launch()
	waitFor(t, "both units healthy", func() bool {
		a, _ := h.e.Unit("lab/2")
		return h.unit().Health == core.HealthHealthy && a.Health == core.HealthHealthy && a.Wireless != nil && a.LastError == ""
	})

	h = newHarness(t)
	h.cfg.Targets[0].Units[0].Model, h.cfg.Targets[0].Units[0].Ports = "UAL6", config.Ports{}
	h.launch()
	waitFor(t, "the unit error", func() bool { return strings.Contains(h.unit().LastError, "no wireless access point") })
}

// without removes the lines of a push that start with one of the prefixes.
func without(cfg string, prefixes ...string) string {
	return strings.Join(slices.DeleteFunc(strings.Split(cfg, "\n"), func(l string) bool {
		return slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(l, p) })
	}), "\n")
}

// A push with Wi-Fi off removes the WLANs: an open one must not stay on the air.
func TestAccessPointWifiOff(t *testing.T) {
	h := newAPHarness(t)
	h.launch()
	h.waitAP()
	open := strings.ReplaceAll(without(apCfg("840", apKey), "aaa.1.wpa", "aaa.2.wpa"), "authmode=1", "authmode=0")
	h.ctl.push("v1", open)
	h.approve(h.held("v1"))
	wlans := func() []*modelv1.WlanConfig { return h.sim().(*sim.Sim).Wireless().GetWlans() }
	waitFor(t, "v1 reported", func() bool { return h.ctl.reported() == "v1" })
	if got := wlans(); len(got) != 2 || got[0].GetSecurity() != modelv1.WlanSecurity_WLAN_SECURITY_OPEN {
		t.Fatalf("WLANs %v", got)
	}
	off := strings.ReplaceAll(without(open, "aaa.1", "aaa.2", "wireless.1", "wireless.2"), "wireless.status=enabled", "wireless.status=disabled")
	h.ctl.push("v2", off)
	waitFor(t, "v2 reported", func() bool { return h.ctl.reported() == "v2" })
	if got := wlans(); len(got) != 0 {
		t.Fatalf("WLANs %v", got)
	}
}

// The first push often has no WLAN and changes nothing. The first change is still held.
func TestAccessPointFirstChangeIsHeld(t *testing.T) {
	h := newAPHarness(t)
	h.launch()
	h.waitAP()
	h.ctl.push("v1", "wireless.status=enabled\naaa.status=enabled\nradio.status=enabled\n")
	waitFor(t, "v1 reported", func() bool { return h.ctl.reported() == "v1" })
	if got := h.plans(""); len(got) != 0 {
		t.Fatalf("plans %+v", got)
	}
	h.ctl.push("v2", apCfg("840", apKey))
	if p := h.held("v2"); !slices.Contains(p.GateReasons, "first-push") {
		t.Fatalf("reasons %v", p.GateReasons)
	}
}

// When the model changes from an access point to a switch, the controller sees a new device. The adoption is reset, and
// a push with Wi-Fi keys never gets into the database, also when it comes to a switch unit.
func TestAccessPointBecomesSwitch(t *testing.T) {
	for _, applied := range []bool{false, true} {
		t.Run(fmt.Sprint("applied=", applied), func(t *testing.T) {
			h := newAPHarness(t)
			h.launch()
			h.waitAP()
			h.ctl.push("v1", apCfg("840", apKey))
			p := h.held("v1")
			if applied {
				h.approve(p)
				waitFor(t, "v1 reported", func() bool { return h.ctl.reported() == "v1" })
			}
			next := h.cfg.Targets[0]
			next.Options = map[string]string{"radios": "2g,5g", "seed": "1", "ports": "8"}
			u := next.Units[0]
			u.Model, u.Ports = "US8", config.Ports{Uplink: 1, Protected: []int32{1}}
			next.Units = []config.Unit{u}
			h.replace(next, nil)
			waitFor(t, "forgotten", func() bool { return h.count(core.EventForgotten) > 0 })
			if held := h.plans(store.PlanHeld); len(held) != 0 {
				t.Fatalf("held %+v", held)
			}
			h.waitConnected() // the fake controller adopts it again
			h.ctl.push("v2", apCfg("840", apKey))
			waitFor(t, "v2 reported", func() bool { return h.ctl.reported() == "v2" })
			h.noKey("after the push to a switch unit")
			h.shutdown()
			h.noKey("after the shutdown")
			if row := h.row(); row.Model != "US8" || strings.Contains(row.SessionState, "aaa.") {
				t.Fatalf("row %+v", row)
			}
		})
	}
}

// An access point model without a radio that the device has stops only its own unit.
func TestAccessPointModelWithoutRadio(t *testing.T) {
	h := newHarness(t)
	h.cfg.Targets[0].Options["radios"] = "2g,5g"
	h.launch()
	h.waitConnected()
	h.firstPush()
	next := h.cfg.Targets[0]
	next.Options = map[string]string{"radios": "5g", "ports": next.Options["ports"]}
	ap := next.Units[0]
	ap.Index, ap.Model, ap.Ports = 2, "U2O", config.Ports{} // a 2.4 GHz model
	next.Units = []config.Unit{next.Units[0], ap}
	if err := core.CheckTarget(&next); err != nil {
		t.Fatal(err)
	}
	h.replace(next, nil)
	h.waitConnected()
	waitFor(t, "the unit error", func() bool {
		u, _ := h.e.Unit("lab/2")
		return strings.Contains(u.LastError, "no 2.4 GHz or 5 GHz radio in common")
	})

	next.Units[1].Model = "UP1" // a smart plug with the type of an access point
	if err := core.CheckTarget(&next); err == nil || !strings.Contains(err.Error(), "units[1].model") {
		t.Fatalf("UP1: %v", err)
	}
}

// openToWPA2 is a harness with an open WLAN "home" on both radios of the device, and the push that makes it WPA2.
func openToWPA2(t *testing.T, options map[string]string) (h *apHarness, d *apDevice, push string) {
	t.Helper()
	opts := map[string]string{"seed": "1", "radios": "2g,5g"}
	maps.Copy(opts, options)
	s, err := sim.New(driver.TargetConfig{Name: "lab", Options: opts})
	if err != nil {
		t.Fatal(err)
	}
	d = &apDevice{Sim: s}
	apDev.Store(d)
	h = newAPHarness(t)
	h.cfg.Targets[0].Driver, h.cfg.Targets[0].Options = "simap", nil
	h.launch()
	h.waitAP()
	push = apCfg("840", apKey)
	h.ctl.push("v1", strings.ReplaceAll(without(push, "aaa.1.wpa", "aaa.2.wpa"), "authmode=1", "authmode=0"))
	h.approve(h.held("v1"))
	if got := d.wlans(); got != "home open, home open" {
		t.Fatalf("WLANs %s", got)
	}
	return h, d, push
}

func (d *apDevice) wlans() string {
	var out []string
	for _, w := range d.Wireless().GetWlans() {
		sec := "WPA2"
		if w.GetSecurity() == modelv1.WlanSecurity_WLAN_SECURITY_OPEN {
			sec = "open"
		}
		out = append(out, w.GetSsid()+" "+sec)
	}
	return strings.Join(out, ", ")
}

// A WLAN with a failed change must not stay on the air with its old settings, here without a password.
func TestAccessPointFailedChange(t *testing.T) {
	security, del := modelv1.ChangeKind_CHANGE_KIND_WLAN_SECURITY, modelv1.ChangeKind_CHANGE_KIND_WLAN_DELETE
	for _, tt := range []struct {
		name  string
		fail  map[modelv1.ChangeKind]int
		wlans string
		event string
		errs  bool
	}{
		{"works the second time", map[modelv1.ChangeKind]int{security: 1}, "home WPA2, home WPA2", "work now", false},
		{"is removed", map[modelv1.ChangeKind]int{security: 100}, "", `removed from the device: "home"`, true},
		{"is removed later", map[modelv1.ChangeKind]int{security: 100, del: 4}, "", `removed from the device: "home"`, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h, d, push := openToWPA2(t, nil)
			d.set(func(d *apDevice) { d.failKinds = tt.fail })
			h.ctl.push("v2", push)
			waitFor(t, "the event", func() bool { return h.hasEvent(tt.event) })
			if got := d.wlans(); got != tt.wlans {
				t.Fatalf("WLANs %q", got)
			}
			waitFor(t, "v2 reported", func() bool { return h.ctl.reported() == "v2" })
			waitFor(t, "the commit errors", func() bool {
				errs := h.commitErrors()
				return strings.Contains(errs, "write failed") == tt.errs && strings.Contains(errs, "the WLAN is removed") == tt.errs
			})
			h.noKey("failed change")

			// The next push works as before.
			d.set(func(d *apDevice) { d.failKinds = nil })
			h.ctl.push("v3", strings.ReplaceAll(push, "ssid=home", "ssid=house"))
			waitFor(t, "the new WLANs", func() bool { return d.wlans() == "house WPA2, house WPA2" })
		})
	}
}

// A device that does not answer for some time after the failure.
func TestAccessPointFailedChangeDeviceAway(t *testing.T) {
	h, d, push := openToWPA2(t, nil)
	away := errors.New("no route to the device")
	d.set(func(d *apDevice) { d.applyErr = away })
	h.ctl.push("v2", push)
	waitFor(t, "the failed plan", func() bool { return len(h.plans(store.PlanFailed)) == 1 })
	d.set(func(d *apDevice) { d.planErr, d.plans = away, 0 })
	waitFor(t, "more tries", func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.plans > 2
	})
	d.set(func(d *apDevice) { d.planErr, d.applyErr = nil, nil })
	waitFor(t, "no open WLAN", func() bool { return !strings.Contains(d.wlans(), "open") })
}

// When a WLAN can be the way to the device, unibridge does not remove it without an approval. It tries the approved change
// again, and the other WLANs do not wait for it.
func TestAccessPointFailedChangeMgmtPath(t *testing.T) {
	for _, fails := range []int{1, 100} {
		t.Run(fmt.Sprint("fails=", fails), func(t *testing.T) {
			h, d, push := openToWPA2(t, map[string]string{"mgmt_wlan": "home"})
			// Radio 2 has another WLAN, which is not the way to the device.
			cafe := strings.NewReplacer("2.ssid=home", "2.ssid=cafe", "2.id="+apWlanID, "2.id=cafe").Replace
			h.ctl.push("v2", cafe(strings.ReplaceAll(without(push, "aaa.1.wpa", "aaa.2.wpa"), "authmode=1", "authmode=0")))
			h.approve(h.held("v2"))
			if got := d.wlans(); got != "home open, cafe open" {
				t.Fatalf("WLANs %q", got)
			}
			d.set(func(d *apDevice) {
				d.failKinds = map[modelv1.ChangeKind]int{modelv1.ChangeKind_CHANGE_KIND_WLAN_SECURITY: fails}
				d.failOne = true
			})
			h.ctl.push("v3", cafe(push))
			h.approve(h.held("v3"))
			if fails == 1 {
				waitFor(t, "both WLANs with a password", func() bool { return d.wlans() == "home WPA2, cafe WPA2" })
				return
			}
			waitFor(t, "the event", func() bool { return h.hasEvent(`can cut the management path: "home"`) })
			waitFor(t, "cafe removed", func() bool { return d.wlans() == "home open" })
			d.set(func(d *apDevice) { d.failKinds = nil })
			waitFor(t, "the approved change of home", func() bool { return d.wlans() == "home WPA2" })
			waitFor(t, "the commit errors", func() bool {
				errs := h.commitErrors()
				return strings.Contains(errs, "wireless.cafe") && !strings.Contains(errs, "wireless."+apWlanID)
			})
		})
	}
}

// While a newer push waits for an approval, the WLANs of an older push must not be written when the newer one has others.
func TestAccessPointFailedChangeNewerPush(t *testing.T) {
	h, d, push := openToWPA2(t, nil)
	open := strings.ReplaceAll(without(push, "aaa.1.wpa", "aaa.2.wpa"), "authmode=1", "authmode=0")
	h.ctl.push("v2", push)
	waitFor(t, "WPA2", func() bool { return d.wlans() == "home WPA2, home WPA2" })
	away := errors.New("no route to the device")
	d.set(func(d *apDevice) { d.applyErr = away })
	h.ctl.push("v3", open)
	waitFor(t, "the failed plan", func() bool { return len(h.plans(store.PlanFailed)) == 1 })
	d.set(func(d *apDevice) { d.planErr = away })
	h.ctl.push("v4", strings.ReplaceAll(push, "countrycode=840", "countrycode=276"))
	d.set(func(d *apDevice) { d.planErr, d.applyErr = nil, nil })
	h.approve(h.held("v4"))
	if got := d.wlans(); got != "home WPA2, home WPA2" {
		t.Fatalf("WLANs %q", got)
	}

	// The newer push wants the same WLANs: a WLAN does not stay open until somebody approves the country.
	h.ctl.push("v5", strings.ReplaceAll(open, "countrycode=840", "countrycode=276"))
	waitFor(t, "open", func() bool { return d.wlans() == "home open, home open" })
	d.set(func(d *apDevice) { d.applyErr, d.applies = away, 0 })
	h.ctl.push("v6", strings.ReplaceAll(push, "countrycode=840", "countrycode=276"))
	waitFor(t, "the second failed plan", func() bool { return len(h.plans(store.PlanFailed)) == 2 })
	h.ctl.push("v7", push)
	h.held("v7")
	d.set(func(d *apDevice) { d.applyErr = nil })
	waitFor(t, "no open WLAN before the approval", func() bool { return d.wlans() == "" })
	// The held plan is from before the removal: an approval must not apply it.
	var p store.Plan
	waitFor(t, "a plan that makes the WLANs again", func() bool {
		p = h.held("v7")
		return slices.ContainsFunc(p.Changes, func(c *modelv1.Change) bool { return c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_WLAN_CREATE })
	})
	h.approve(p)
	if got := d.wlans(); got != "home WPA2, home WPA2" {
		t.Fatalf("WLANs %q", got)
	}
}

// The next try can need a change that the gate holds and that nobody approved. Then the push gets a new plan, which waits
// for an approval, and the WLANs do not change before that.
func TestAccessPointFailedChangeNeedsApproval(t *testing.T) {
	cafe := strings.NewReplacer("2.ssid=home", "2.ssid=cafe", "2.id="+apWlanID, "2.id=cafe").Replace
	security := func() map[modelv1.ChangeKind]int {
		return map[modelv1.ChangeKind]int{modelv1.ChangeKind_CHANGE_KIND_WLAN_SECURITY: 1}
	}

	t.Run("the driver refuses the management WLAN", func(t *testing.T) {
		h, d, push := openToWPA2(t, map[string]string{"mgmt_wlan": "home"})
		h.ctl.push("v2", cafe(strings.ReplaceAll(without(push, "aaa.1.wpa", "aaa.2.wpa"), "authmode=1", "authmode=0")))
		h.approve(h.held("v2"))
		d.set(func(d *apDevice) {
			d.failKinds = security()
			d.afterFail = func() { d.refuseSSID = "home" }
		})
		h.ctl.push("v3", cafe(push))
		if err := h.e.ApprovePlan(t.Context(), h.held("v3").ID, "alice"); err != nil { // the unit can go on before it reports v3
			t.Fatal(err)
		}
		waitFor(t, "the failed plan", func() bool { return len(h.plans(store.PlanFailed)) == 1 })
		p := h.held("v3")
		if !slices.Equal(p.GateReasons, []string{"mgmt-path"}) || d.wlans() != "home open, cafe open" {
			t.Fatalf("reasons %v, WLANs %q", p.GateReasons, d.wlans())
		}
		waitFor(t, "a version that is not v3", func() bool { return h.ctl.reported() != "v3" })
		h.approve(p)
		if got := d.wlans(); got != "cafe WPA2" {
			t.Fatalf("WLANs %q", got)
		}
		waitFor(t, "v3 reported", func() bool { return h.ctl.reported() == "v3" })
	})

	t.Run("the WLAN became the management path", func(t *testing.T) {
		h, d, push := openToWPA2(t, nil)
		d.set(func(d *apDevice) {
			d.failKinds = security()
			d.afterFail = func() { d.tag = true }
		})
		h.ctl.push("v2", push)
		p := h.held("v2")
		if !slices.Equal(p.GateReasons, []string{"mgmt-path"}) || d.wlans() != "home open, home open" {
			t.Fatalf("reasons %v, WLANs %q", p.GateReasons, d.wlans())
		}
		h.approve(p)
		if got := d.wlans(); got != "home WPA2, home WPA2" {
			t.Fatalf("WLANs %q", got)
		}
	})
}

// Another push can come while a newer plan is made. The plan in the memory is then not the one of the pending push, and it
// must not let the older push through.
func TestAccessPointFailedChangeTwoNewerPushes(t *testing.T) {
	h, d, push := openToWPA2(t, nil)
	open := strings.ReplaceAll(without(push, "aaa.1.wpa", "aaa.2.wpa"), "authmode=1", "authmode=0")
	country := func(s string) string { return strings.ReplaceAll(s, "countrycode=840", "countrycode=276") }
	h.ctl.push("v2", push)
	waitFor(t, "WPA2", func() bool { return d.wlans() == "home WPA2, home WPA2" })
	d.set(func(d *apDevice) {
		d.failKinds = map[modelv1.ChangeKind]int{modelv1.ChangeKind_CHANGE_KIND_WLAN_SECURITY: 1}
		d.afterFail = func() { d.planErr = errors.New("no route to the device") }
	})
	h.ctl.push("v3", open)
	waitFor(t, "the failed plan", func() bool { return len(h.plans(store.PlanFailed)) == 1 })
	d.set(func(d *apDevice) {
		d.onPlan = func(c *modelv1.WirelessConfig) {
			if c.GetCountry() != "DE" {
				return
			}
			d.onPlan, d.planErr, d.afterFail = nil, nil, nil // the device answers again
			h.ctl.push("v5", country(push))
			waitFor(t, "v5 pending", func() bool { return h.hasEvent("cfgversion v5") })
		}
	})
	h.ctl.push("v4", country(open))
	h.held("v5")
	time.Sleep(500 * time.Millisecond) // some retry delays
	if got := d.wlans(); got != "home WPA2, home WPA2" {
		t.Fatalf("WLANs %q", got)
	}
}

// Another version of the driver can ignore a setting that it does not know. So the fix does not go on with it.
func TestAccessPointFailedChangeOtherDriver(t *testing.T) {
	h, d, push := openToWPA2(t, nil)
	h.ctl.push("v2", push)
	waitFor(t, "WPA2", func() bool { return d.wlans() == "home WPA2, home WPA2" })
	vlan := strings.NewReplacer("bridge.1.port.2.devname=ra0\n", "", "bridge.1.port.3.devname=rai0\n", "", "br.devname=br0", "br.devname=br0.20").Replace(push) +
		"bridge.2.devname=br0.20\nbridge.2.port.1.devname=eth0.20\nbridge.2.port.2.devname=ra0\nbridge.2.port.3.devname=rai0\n" +
		"vlan.status=enabled\nvlan.1.devname=eth0\nvlan.1.id=20\n"
	d.set(func(d *apDevice) {
		d.failKinds = map[modelv1.ChangeKind]int{modelv1.ChangeKind_CHANGE_KIND_WLAN_VLAN: 1}
		d.afterFail = func() {
			d.info = func(i *modelv1.WirelessInfo) { i.Caps.Vlan = false }
			d.onPlan = func(c *modelv1.WirelessConfig) {
				for _, w := range c.GetWlans() {
					w.Vlan = 0
				}
			}
		}
	})
	h.ctl.push("v3", vlan)
	waitFor(t, "no WLAN", func() bool { return d.wlans() == "" })
	waitFor(t, "a commit error", func() bool { return strings.Contains(h.commitErrors(), "VLAN") })
	if h.hasEvent("work now") {
		t.Fatal("an event says that the WLANs work")
	}
}

// A device can answer without its radios for a moment, for example while its Wi-Fi restarts.
func TestAccessPointRadiosAwayForAMoment(t *testing.T) {
	h, d, push := openToWPA2(t, nil)
	d.set(func(d *apDevice) { d.info = func(i *modelv1.WirelessInfo) { i.Radios = nil } })
	h.ctl.push("v2", push)
	waitFor(t, "the event", func() bool { return h.hasEvent("does not report radio 1 now") })
	if got := d.wlans(); got != "home open, home open" {
		t.Fatalf("WLANs %q", got)
	}
	d.set(func(d *apDevice) { d.info = nil })
	waitFor(t, "WPA2", func() bool { return d.wlans() == "home WPA2, home WPA2" })
}

// Somebody changes another part of the device config while a plan waits. The changes of the plan are still the same, so
// the approval must write them, and not an old plan that the driver refuses.
func TestAccessPointApproveAfterChangeOnDevice(t *testing.T) {
	h, d, push := openToWPA2(t, nil)
	h.ctl.push("v2", strings.ReplaceAll(push, "countrycode=840", "countrycode=276"))
	id := h.held("v2")
	d.set(func(d *apDevice) { d.needNew, d.newPlan = true, nil })
	h.approve(id)
	if got := d.Wireless().GetCountry(); got != "DE" || d.wlans() != "home WPA2, home WPA2" || len(h.plans(store.PlanFailed)) != 0 {
		t.Fatalf("country %s, WLANs %s, commit errors %s", got, d.wlans(), h.commitErrors())
	}
}

// A bad driver puts the old key of the device into the plan. The mask does not know that key.
func TestAccessPointPassphraseChangeHasNoValues(t *testing.T) {
	h, d, push := openToWPA2(t, nil)
	h.ctl.push("v2", push)
	waitFor(t, "WPA2", func() bool { return d.wlans() == "home WPA2, home WPA2" })
	d.set(func(d *apDevice) { d.oldKey = "key-from-before" })
	h.ctl.push("v3", strings.ReplaceAll(push, apKey, "another-pass-02"))
	waitFor(t, "v3 reported", func() bool { return h.ctl.reported() == "v3" })
	n := 0
	for _, p := range h.plans("") {
		for _, c := range p.Changes {
			if c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_WLAN_PASSPHRASE && p.CfgVersion == "v3" {
				n++
			}
			if strings.Contains(c.String(), "key-from-before") {
				t.Errorf("%v", c)
			}
		}
	}
	if n != 2 {
		t.Fatalf("%d changes of a passphrase", n)
	}
}

// Without a result nothing tells that the change was made.
func TestAccessPointMissingResults(t *testing.T) {
	h, d, push := openToWPA2(t, nil)
	d.set(func(d *apDevice) { d.noResults = 1 })
	h.ctl.push("v2", push)
	waitFor(t, "the failed plan", func() bool { return len(h.plans(store.PlanFailed)) == 1 })
	waitFor(t, "WPA2", func() bool { return d.wlans() == "home WPA2, home WPA2" })

	// The config is correct now, but the driver never said that the WLAN runs with it: the commit error stays.
	works := func() int { return h.events("work now") }
	waitFor(t, "the event", func() bool { return works() == 1 })
	for _, tc := range []struct {
		ver, ssid, want string
		set             func(d *apDevice)
	}{
		{"v3", "cafe", "no result", func(d *apDevice) { d.silent = true }},
		{"v4", "bar", "write failed", func(d *apDevice) { // also after a second try without a result
			d.silent = false
			d.failKinds = map[modelv1.ChangeKind]int{modelv1.ChangeKind_CHANGE_KIND_WLAN_SSID: 1}
			d.afterFail = func() { d.silent = true }
		}},
	} {
		d.set(tc.set)
		h.ctl.push(tc.ver, strings.ReplaceAll(push, "ssid=home", "ssid="+tc.ssid))
		waitFor(t, "the new SSID", func() bool { return d.wlans() == tc.ssid+" WPA2, "+tc.ssid+" WPA2" })
		waitFor(t, "the commit error", func() bool { return strings.Contains(h.commitErrors(), tc.want) })
		time.Sleep(200 * time.Millisecond) // the time for the look at the result
		if errs := h.commitErrors(); !strings.Contains(errs, tc.want) || works() != 1 {
			t.Fatalf("%s: commit errors %q, %d events", tc.ver, errs, works())
		}
	}
}

// The mask must know the key of a WLAN that the parser refuses: the device can still have the WLAN.
func TestAccessPointRefusedWLANIsMasked(t *testing.T) {
	h, d, push := openToWPA2(t, nil)
	h.ctl.push("v2", push)
	waitFor(t, "WPA2", func() bool { return d.wlans() == "home WPA2, home WPA2" })
	h.shutdown() // the next engine does not know the key
	d.set(func(d *apDevice) { d.leakChanges = true })
	h.launch()
	h.ctl.push("v3", push+"aaa.1.ft.status=enabled\naaa.2.ft.status=enabled\n")
	waitFor(t, "no WLAN", func() bool { return d.wlans() == "" })
	waitFor(t, "v3 reported", func() bool { return h.ctl.reported() == "v3" })
	h.noKey("after the refusal")
}

// A radio can come up after unibridge. The unit does not present it, so a plan would remove its WLANs.
func TestAccessPointRadioComesLater(t *testing.T) {
	h, d, push := openToWPA2(t, nil)
	h.shutdown()
	d.set(func(d *apDevice) { d.info = func(i *modelv1.WirelessInfo) { i.Radios = i.Radios[:1] } })
	h.ctl.push("", "")
	h.launch()
	h.waitAP()
	d.set(func(d *apDevice) { d.info = nil })
	h.ctl.push("v2", push)
	waitFor(t, "the event", func() bool { return h.hasEvent("did not report radio 2 when unibridge started") })
	if got := d.wlans(); got != "home open, home open" {
		t.Fatalf("WLANs %q", got)
	}
}

// The order of the VLANs in the capabilities has no meaning, so it is not another driver.
func TestAccessPointFailedChangeVLANOrder(t *testing.T) {
	h, d, push := openToWPA2(t, nil)
	flip := false
	d.set(func(d *apDevice) {
		d.info = func(i *modelv1.WirelessInfo) {
			if i.Caps.VlanIds = []int32{0, 20}; flip {
				i.Caps.VlanIds = []int32{20, 0}
			}
			flip = !flip
		}
		d.failKinds = map[modelv1.ChangeKind]int{modelv1.ChangeKind_CHANGE_KIND_WLAN_SECURITY: 1}
	})
	h.ctl.push("v2", push)
	waitFor(t, "WPA2", func() bool { return d.wlans() == "home WPA2, home WPA2" })
	if h.hasEvent("the capabilities of the driver changed") {
		t.Fatal("the order of the VLANs counts as a change")
	}
}

// The driver refuses the WLAN in the second try: it is removed, and the controller gets the reason.
func TestAccessPointFailedChangeRefused(t *testing.T) {
	h, d, push := openToWPA2(t, nil)
	d.set(func(d *apDevice) {
		d.failKinds = map[modelv1.ChangeKind]int{modelv1.ChangeKind_CHANGE_KIND_WLAN_SSID: 1}
		d.afterFail = func() { d.refuseOpen = true }
	})
	h.ctl.push("v2", strings.ReplaceAll(strings.ReplaceAll(without(push, "aaa.1.wpa", "aaa.2.wpa"), "authmode=1", "authmode=0"), "ssid=home", "ssid=cafe"))
	waitFor(t, "no WLAN", func() bool { return d.wlans() == "" })
	waitFor(t, "the commit errors", func() bool {
		errs := h.commitErrors()
		return strings.Contains(errs, "no open WLAN here") && strings.Contains(errs, "the WLAN is removed")
	})
	if h.hasEvent("work now") {
		t.Fatal("an event says that the WLAN works")
	}
}

// The driver refuses one WLAN: the others are made, and the refused one does not stay with its old settings.
func TestAccessPointDriverRefusesOneWLAN(t *testing.T) {
	h, d, push := openToWPA2(t, nil)
	d.set(func(d *apDevice) { d.refuseOpen = true })
	// Radio 1 gets WPA2, radio 2 stays open with another name.
	lines := without(push, "aaa.2.wpa")
	lines = strings.NewReplacer("wireless.2.authmode=1", "wireless.2.authmode=0", "2.ssid=home", "2.ssid=cafe").Replace(lines)
	h.ctl.push("v2", lines)
	waitFor(t, "v2 reported", func() bool { return h.ctl.reported() == "v2" })
	if got := d.wlans(); got != "home WPA2" {
		t.Fatalf("WLANs %q", got)
	}
	waitFor(t, "the commit error", func() bool { return strings.Contains(h.commitErrors(), "no open WLAN here") })
}

func (h *apHarness) hasEvent(text string) bool {
	h.t.Helper()
	return h.events(text) > 0
}

func (h *apHarness) events(text string) (n int) {
	h.t.Helper()
	events, err := h.st.ListEvents(h.t.Context(), "", 500, 0)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, e := range events {
		if strings.Contains(e.Message, text) {
			n++
		}
	}
	return n
}

// The database never has the push of an access point. So after a restart the unit asks for it again, also when it was
// applied: the restart can come between a failed change and the removal of the WLAN, or in the middle of a write.
func TestAccessPointRestart(t *testing.T) {
	h, d, push := openToWPA2(t, nil)
	h.opts = append(h.opts, core.WithPushWait(200*time.Millisecond))
	away := errors.New("no route to the device")
	d.set(func(d *apDevice) { d.applyErr = away })
	h.ctl.push("v2", push)
	waitFor(t, "the failed plan", func() bool { return len(h.plans(store.PlanFailed)) == 1 })
	waitFor(t, "v2 reported", func() bool { return h.ctl.reported() == "v2" })
	h.shutdown()
	h.noKey("after the shutdown")
	if got := d.wlans(); got != "home open, home open" {
		t.Fatalf("WLANs %s", got)
	}

	d.set(func(d *apDevice) { d.applyErr = nil })
	h.ctl.push("", "")
	h.launch()
	waitFor(t, "no version of the controller", func() bool { return slices.Contains([]any{"?", "0"}, h.ctl.reported()) })
	waitFor(t, "the event that no push came", func() bool { return h.hasEvent("has not sent the config after the start") })
	h.ctl.push("v2", push) // the controller sends it, because the unit does not report v2
	waitFor(t, "v2 reported", func() bool { return h.ctl.reported() == "v2" })
	if got := d.wlans(); got != "home WPA2, home WPA2" {
		t.Fatalf("WLANs %s", got)
	}
}

// A seed copies ports, and an access point has none.
func TestAPHasNoSeed(t *testing.T) {
	h := newAPHarness(t)
	h.launch()
	h.waitAP()
	err := h.e.BeforeFirstPush(t.Context(), h.unit().ID, func(context.Context, core.SeedUnit) error {
		t.Error("the seed runs")
		return nil
	})
	var not *core.NotSeedableError
	if !errors.As(err, &not) || !strings.Contains(not.Reason, "no switch ports") {
		t.Fatalf("%v", err)
	}
}
