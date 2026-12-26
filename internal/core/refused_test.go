// SPDX-License-Identifier: BSD-2-Clause

package core_test

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dusansimic/unibridge/internal/core"
	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/remote"
	"github.com/dusansimic/unibridge/internal/driver/serve"
	"github.com/dusansimic/unibridge/internal/driver/sim"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/redact"
	"github.com/dusansimic/unibridge/internal/store"
)

// planPassword is the password of the target with the planDevice.
const planPassword = "pass-word-value"

// planDevice is a sim switch with errors from its Plan methods.
type planDevice struct {
	*sim.Sim
	mu         sync.Mutex
	portsErr   error
	portsDelay time.Duration
	sysErr     func(*modelv1.SystemConfig) error
	calls      []time.Time // failed Plan calls
}

func (d *planDevice) set(portsErr error, sysErr func(*modelv1.SystemConfig) error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.portsErr, d.sysErr, d.calls = portsErr, sysErr, nil
}

func (d *planDevice) failed() []time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.calls)
}

func (d *planDevice) PlanPorts(ctx context.Context, unit int32, desired *modelv1.SwitchConfig) (*modelv1.SwitchPlan, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	time.Sleep(d.portsDelay)
	if d.portsErr != nil {
		d.calls = append(d.calls, time.Now())
		return nil, d.portsErr
	}
	return d.Sim.PlanPorts(ctx, unit, desired)
}

func (d *planDevice) PlanSystem(ctx context.Context, unit int32, desired *modelv1.SystemConfig) (*modelv1.SystemPlan, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.sysErr != nil {
		if err := d.sysErr(desired); err != nil {
			d.calls = append(d.calls, time.Now())
			return nil, err
		}
	}
	return d.Sim.PlanSystem(ctx, unit, desired)
}

var planDev atomic.Pointer[planDevice]

func init() {
	driver.Register("simplan", "sim driver with errors from its Plan methods", func(context.Context, driver.TargetConfig) (driver.Target, error) {
		return planDev.Load(), nil
	})
}

// withPlanDevice runs a test with a planDevice in the engine process and behind the remote driver.
func withPlanDevice(t *testing.T, test func(*testing.T, *harness, *planDevice), opts ...core.Option) {
	t.Helper()
	for _, mode := range []string{"in process", "remote"} {
		t.Run(mode, func(t *testing.T) {
			s, err := sim.New(driver.TargetConfig{
				Name: "lab", ProtectedPorts: []int32{1}, Options: map[string]string{"seed": "1", "link_flap": "0"},
			})
			if err != nil {
				t.Fatal(err)
			}
			d := &planDevice{Sim: s}
			h := newHarness(t)
			h.opts = append(h.opts, opts...)
			tc := &h.cfg.Targets[0]
			tc.Driver, tc.Options, tc.Credentials.Password = "simplan", nil, planPassword
			planDev.Store(d)
			if mode == "remote" {
				srv := httptest.NewServer(serve.NewHandler(d, ""))
				t.Cleanup(srv.Close)
				tc.Driver, tc.Address = remote.Name, srv.URL
			}
			h.launch()
			h.waitConnected()
			test(t, h, d)
		})
	}
}

// systemCfg is the demo config with NTP, timezone and syslog keys.
func systemCfg(t *testing.T, mgmtVLAN string, oldnew ...string) string {
	t.Helper()
	return systemKeys + mgmtCfg(t, mgmtVLAN, oldnew...)
}

func (h *harness) held(ver string) store.Plan {
	h.t.Helper()
	waitFor(h.t, ver+" held", func() bool {
		p := h.plans(store.PlanHeld)
		return len(p) == 1 && p[0].CfgVersion == ver && h.unit().HeldPlanID == p[0].ID
	})
	return h.plans(store.PlanHeld)[0]
}

func (h *harness) approve(p store.Plan) {
	h.t.Helper()
	if err := h.e.ApprovePlan(h.t.Context(), p.ID, "alice"); err != nil {
		h.t.Fatal(err)
	}
	waitFor(h.t, p.CfgVersion+" reported", func() bool { return h.ctl.reported() == p.CfgVersion })
}

func refusedKeys(p store.Plan) []string {
	var out []string
	for _, e := range p.CommitErrors {
		if !strings.HasPrefix(e.Key, "switch.port.1") && !strings.Contains(e.Key, ".port.1.") { // the protected uplink
			out = append(out, e.Key+": "+e.Message)
		}
	}
	return out
}

func fieldsOf(p store.Plan) map[string]bool {
	out := map[string]bool{}
	for _, c := range p.Changes {
		out[c.GetField()] = true
	}
	return out
}

func TestRefusedSystemSettingKeepsTheRestOfThePush(t *testing.T) {
	refuseTwo := func(c *modelv1.SystemConfig) error {
		if len(c.GetNtpServers()) > 0 {
			return fmt.Errorf("plan: %w", &driver.RefusedError{Setting: "ntp_servers", Reason: "no NTP client"})
		}
		if c.GetTimezone() != "" {
			return &driver.RefusedError{Setting: "timezone", Reason: "UTC only"}
		}
		return nil
	}
	all := func(err error) func(*modelv1.SystemConfig) error {
		return func(*modelv1.SystemConfig) error { return err }
	}
	for name, tc := range map[string]struct {
		sysErr  func(*modelv1.SystemConfig) error
		refused []string
		syslog  bool // the plan has the syslog change
	}{
		"two settings": {refuseTwo, []string{"ntpclient: no NTP client", "system.timezone: UTC only"}, true},
		"all settings": {
			all(&driver.RefusedError{Reason: "read-only"}),
			[]string{"ntpclient: read-only", "syslog.remote: read-only", "system.timezone: read-only"},
			false,
		},
		"a setting that is not in the push": {
			all(&driver.RefusedError{Setting: "nonsense", Reason: "bug"}),
			[]string{"ntpclient: bug", "syslog.remote: bug", "system.timezone: bug"},
			false,
		},
		"a reason with the password": {
			all(&driver.RefusedError{Reason: "login with " + planPassword}),
			[]string{"ntpclient: login with " + redact.Mask, "syslog.remote: login with " + redact.Mask, "system.timezone: login with " + redact.Mask},
			false,
		},
		"unsupported": {all(errors.ErrUnsupported), []string{"ntpclient: ", "syslog.remote: ", "system.timezone: "}, false},
	} {
		t.Run(name, func(t *testing.T) {
			withPlanDevice(t, func(t *testing.T, h *harness, d *planDevice) {
				d.set(nil, tc.sysErr)
				h.ctl.push("v1", systemCfg(t, "1"))
				p := h.held("v1")
				got := refusedKeys(p)
				slices.Sort(got)
				if !slices.EqualFunc(got, tc.refused, strings.HasPrefix) {
					t.Fatalf("refused settings %q, want %q", got, tc.refused)
				}
				f := fieldsOf(p)
				if !f["pvid"] || f["syslog_hosts"] != tc.syslog || f["ntp_servers"] || f["timezone"] {
					t.Fatalf("changes %v", f)
				}
				h.approve(p)
				if d.Config().Ports[2].GetPvid() != 10 {
					t.Fatalf("the port changes are not on the device: %v", d.Config())
				}
				waitFor(t, "commit_errors", func() bool {
					e := commitErrors(h)
					return strings.Contains(e, "ntpclient") && strings.Contains(e, "system.timezone")
				})
				// The controller sends the refused keys again with each push. They do not hold a small change.
				h.ctl.push("v2", systemCfg(t, "1", disable5...))
				h.wantApplied("v2")
				if d.Config().Ports[4].GetEnabled() {
					t.Fatal("port 5 must be disabled")
				}
				if n := h.count(core.EventError); n != 0 {
					t.Fatalf("%d error events: %v", n, h.kinds())
				}
			})
		})
	}
}

// Refused port settings must not cut the management path, and must not use up the approval of the first push.
func TestRefusedPortSettings(t *testing.T) {
	withPlanDevice(t, func(t *testing.T, h *harness, d *planDevice) {
		d.set(fmt.Errorf("plan: %w", &driver.RefusedError{Reason: "the VLAN table is full: " + planPassword}), nil)
		before := d.Config().String()

		// Only port settings: there is nothing to plan, and the refusal is reported.
		h.ctl.push("v1", demoCfg(t))
		waitFor(t, "v1 reported", func() bool { return h.ctl.reported() == "v1" })
		waitFor(t, "commit_errors", func() bool { return strings.Contains(commitErrors(h), "the VLAN table is full") })
		h.waitCount(core.EventPlanApplied, 1)

		h.ctl.push("v2", systemCfg(t, "20"))
		p := h.held("v2")
		if !slices.Equal(p.GateReasons, []string{"first-push"}) {
			t.Fatalf("gate reasons %v", p.GateReasons)
		}
		if f := fieldsOf(p); len(f) != 3 || !f["ntp_servers"] || !f["timezone"] || !f["syslog_hosts"] {
			t.Fatalf("want only the system changes without the management VLAN, got %v", f)
		}
		if got := strings.Join(refusedKeys(p), "\n"); !strings.Contains(got, "switch: the VLAN table is full: "+redact.Mask) ||
			!strings.Contains(got, "switch.managementvlan: not changed") {
			t.Fatalf("refused settings %q", got)
		}
		h.approve(p)
		if v := d.SystemConfig(); v.GetMgmtVlan() != 1 || v.GetTimezone() != "Europe/Berlin" {
			t.Fatalf("system settings %v", v)
		}
		if after := d.Config().String(); after != before {
			t.Fatalf("the ports changed: %s", after)
		}

		// The first port changes still need an approval.
		d.set(nil, nil)
		h.ctl.push("v3", systemCfg(t, "1", disable5...))
		if p := h.held("v3"); !slices.Contains(p.GateReasons, "first-push") {
			t.Fatalf("gate reasons %v", p.GateReasons)
		}
	})
}

// A refused management VLAN is not planned, and the gate still protects the current one.
func TestRefusedMgmtVLAN(t *testing.T) {
	withPlanDevice(t, func(t *testing.T, h *harness, d *planDevice) {
		h.ctl.push("v1", systemCfg(t, "1"))
		h.approve(h.held("v1"))
		d.set(nil, func(c *modelv1.SystemConfig) error {
			if c.GetMgmtVlan() != 0 {
				return &driver.RefusedError{Setting: "mgmt_vlan", Reason: "fixed"}
			}
			return nil
		})
		h.ctl.push("v2", systemCfg(t, "20", disable5...))
		h.wantApplied("v2")
		waitFor(t, "commit_errors", func() bool { return strings.Contains(commitErrors(h), "switch.managementvlan") })
		// The current value is not a request. Port 4 leaves VLAN 1, which still is the management VLAN.
		h.ctl.push("v3", systemCfg(t, "1", append(slices.Clone(disable5),
			"switch.port.4.pvid=1", "switch.port.4.pvid=10",
			"switch.vlan.1.port.4.mode=untagged", "switch.vlan.1.port.4.mode=exclude",
			"switch.vlan.2.port.4.mode=exclude", "switch.vlan.2.port.4.mode=untagged")...))
		p := h.held("v3")
		if !slices.Equal(p.GateReasons, []string{"mgmt-path"}) || len(refusedKeys(p)) != 0 {
			t.Fatalf("gate reasons %v, refused %v", p.GateReasons, refusedKeys(p))
		}
	})
}

func TestTemporaryPlanErrorBacksOff(t *testing.T) {
	const delay, limit = 20 * time.Millisecond, 80 * time.Millisecond
	down := errors.New("the switch does not answer")
	for name, fail := range map[string]func(*planDevice){
		"ports":   func(d *planDevice) { d.set(down, nil) },
		"system":  func(d *planDevice) { d.set(nil, func(*modelv1.SystemConfig) error { return down }) },
		"timeout": func(d *planDevice) { d.set(context.DeadlineExceeded, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			withPlanDevice(t, func(t *testing.T, h *harness, d *planDevice) {
				fail(d)
				h.ctl.push("v1", systemCfg(t, "1"))
				waitFor(t, "9 tries", func() bool { return len(d.failed()) >= 9 })
				at := d.failed()
				for i := range 8 {
					// Without the limit the last delay is 2.5 s.
					if gap, least := at[i+1].Sub(at[i]), min(delay<<i, limit); gap < least || gap > 2*time.Second {
						t.Fatalf("delay %d is %v, want %v or a little more", i+1, gap, least)
					}
				}
				h.waitCount(core.EventError, 1)
				if h.ctl.reported() != "c0" || h.unit().HeldPlanID != 0 || commitErrors(h) != "<nil>" || d.Applies() != 0 {
					t.Fatalf("the push must wait: reported %v, commit errors %s", h.ctl.reported(), commitErrors(h))
				}

				h.ctl.push("v2", systemCfg(t, "1", disable5...)) // a new push starts again
				h.waitCount(core.EventError, 2)
				d.set(nil, nil)
				h.approve(h.held("v2"))
				h.waitCount(core.EventError, 2)
			}, core.WithRetryDelay(delay), core.WithMaxRetryDelay(limit))
		})
	}
}

// The plan of the ports must not use up the time for the refusals of a slow driver.
func TestSlowRefusalsAreNotATimeout(t *testing.T) {
	withPlanDevice(t, func(t *testing.T, h *harness, d *planDevice) {
		d.set(nil, func(c *modelv1.SystemConfig) error {
			time.Sleep(100 * time.Millisecond)
			for setting, set := range map[string]bool{
				"ntp_servers": len(c.GetNtpServers()) > 0, "timezone": c.GetTimezone() != "", "syslog_hosts": len(c.GetSyslogHosts()) > 0,
			} {
				if set {
					return &driver.RefusedError{Setting: setting, Reason: "read-only"}
				}
			}
			return nil
		})
		d.mu.Lock()
		d.portsDelay = 700 * time.Millisecond
		d.mu.Unlock()
		h.ctl.push("v1", systemCfg(t, "1"))
		if got := refusedKeys(h.held("v1")); len(got) != 3 {
			t.Fatalf("refused settings %q", got)
		}
		if n := h.count(core.EventError); n != 0 {
			t.Fatalf("%d error events: %v", n, h.kinds())
		}
	}, core.WithTimeouts(time.Second, time.Second))
}

// The delay can be long when the device comes back.
func TestRecoveredDeviceEndsTheRetryDelay(t *testing.T) {
	withPlanDevice(t, func(t *testing.T, h *harness, d *planDevice) {
		d.set(errors.New("the switch does not answer"), nil)
		h.ctl.push("v1", demoCfg(t))
		h.waitCount(core.EventError, 1)
		d.SetFail(true)
		waitFor(t, "unhealthy", func() bool { return h.unit().Health == core.HealthUnhealthy })
		d.set(nil, nil)
		d.SetFail(false)
		h.held("v1")
	}, core.WithRetryDelay(time.Hour), core.WithMaxRetryDelay(time.Hour))
}

// After a restart the driver refuses with another reason. The changes are the same, so the plan stays, with the new reason.
func TestKeptPlanShowsTheNewRefusals(t *testing.T) {
	withPlanDevice(t, func(t *testing.T, h *harness, d *planDevice) {
		refuse := func(reason string) {
			d.set(nil, func(c *modelv1.SystemConfig) error {
				if c.GetTimezone() != "" {
					return &driver.RefusedError{Setting: "timezone", Reason: reason}
				}
				return nil
			})
		}
		refuse("old reason")
		h.ctl.push("v1", systemCfg(t, "1"))
		id := h.held("v1").ID
		refuse("new reason")
		h = h.restart()
		waitFor(t, "the new reason", func() bool {
			return slices.Equal(refusedKeys(h.held("v1")), []string{"system.timezone: new reason"})
		})
		if p := h.held("v1"); p.ID != id {
			t.Fatalf("plan %d replaced plan %d", p.ID, id)
		}
	})
}

// planStore is a store that cannot read the held plans.
type planStore struct {
	store.Store
	broken atomic.Bool
	reads  atomic.Int64
}

func (s *planStore) ListPlans(ctx context.Context, f store.PlanFilter) ([]store.Plan, error) {
	if s.broken.Load() {
		s.reads.Add(1)
		return nil, errors.New("disk I/O error")
	}
	return s.Store.ListPlans(ctx, f)
}

// A held plan that cannot be read is a temporary error like the others: no busy loop, and no new event for each try.
func TestUnreadableHeldPlanBacksOff(t *testing.T) {
	const delay = 50 * time.Millisecond
	h := newHarness(t)
	h.opts = append(h.opts, core.WithRetryDelay(delay), core.WithMaxRetryDelay(delay))
	off := false
	h.cfg.Targets[0].Units[0].Gate.Enabled = &off
	st := &planStore{Store: h.st}
	h.wrap = st
	h.launch()
	h.waitConnected()

	st.broken.Store(true)
	from := time.Now()
	h.ctl.push("v1", demoCfg(t))
	waitFor(t, "5 tries", func() bool { return st.reads.Load() >= 5 })
	if took := time.Since(from); took < 4*delay {
		t.Fatalf("5 tries in %v", took)
	}
	h.waitCount(core.EventError, 1)
	if h.ctl.reported() != "c0" {
		t.Fatalf("the push must wait: reported %v", h.ctl.reported())
	}
	st.broken.Store(false)
	waitFor(t, "v1 reported", func() bool { return h.ctl.reported() == "v1" })
	h.waitCount(core.EventError, 1)
}
