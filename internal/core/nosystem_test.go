// SPDX-License-Identifier: BSD-2-Clause

package core_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dusansimic/unibridge/internal/core"
	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/sim"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/store"
)

// noSystem hides the system facet of the sim driver, as tplink-ess has none.
type noSystem struct {
	driver.Target
	driver.SwitchFacet
}

func (n noSystem) Describe(ctx context.Context) (*modelv1.TargetInfo, error) {
	info, err := n.Target.Describe(ctx)
	if err != nil {
		return nil, err
	}
	info.Facets = []modelv1.Facet{modelv1.Facet_FACET_SWITCH}
	for _, u := range info.Units {
		u.Facets = info.Facets
	}
	return info, nil
}

func init() {
	driver.Register("simnosys", "sim driver without a system facet", func(_ context.Context, cfg driver.TargetConfig) (driver.Target, error) {
		s, err := sim.New(cfg)
		if err != nil {
			return nil, err
		}
		return noSystem{Target: s, SwitchFacet: s}, nil
	})
}

const systemKeys = `system.timezone=Europe/Berlin
ntpclient.1.status=enabled
ntpclient.1.server=pool.ntp.org
syslog.remote.status=enabled
syslog.remote.ip=10.0.0.5
syslog.remote.port=514
`

func commitErrors(h *harness) string {
	l, _ := h.ctl.LastInform()
	return fmt.Sprint(l.Fields["commit_errors"])
}

// The controller always pushes NTP, timezone and syslog keys. A target without a system facet must
// take them as no-ops: the same push twice gives no second plan, no commit error and no new event.
func TestNoSystemFacetPushIsIdempotent(t *testing.T) {
	h := &harness{t: t, ctl: newPushController(t), dir: t.TempDir()}
	h.cfg = testConfig(t, h.ctl.URL(), h.dir+"/fail")
	h.cfg.Targets[0].Driver = "simnosys"
	st, err := store.OpenSQLite(t.Context(), h.dir+"/u.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h.st = st
	h.opts = []core.Option{core.WithInformInterval(15 * time.Millisecond), core.WithRetryDelay(100 * time.Millisecond)}
	h.launch()
	h.waitConnected()

	cfg := strings.Replace(demoCfg(t), "switch.managementvlan=1\n", "switch.managementvlan=1\n"+systemKeys, 1)
	h.ctl.push("v1", cfg)
	waitFor(t, "held", func() bool { return h.unit().HeldPlanID != 0 })
	held := h.plans(store.PlanHeld)
	if len(held) != 1 {
		t.Fatalf("held plans %+v", held)
	}
	for _, c := range held[0].Changes {
		if c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_SYSTEM_OTHER || c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_SYSTEM_MGMT_VLAN {
			t.Fatalf("system change in the plan: %v", c)
		}
	}
	if err := h.e.ApprovePlan(t.Context(), held[0].ID, "alice"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "v1 reported", func() bool { return h.ctl.reported() == "v1" })
	waitFor(t, "commit_errors", func() bool { return commitErrors(h) != "<nil>" })
	for _, k := range []string{"ntp", "timezone", "syslog", "system", "managementvlan"} {
		if strings.Contains(commitErrors(h), k) {
			t.Fatalf("commit_errors mention %q: %s", k, commitErrors(h))
		}
	}

	h.waitCount(core.EventPlanHeld, 1) // the event of the first push must not count as a new one
	plansBefore := len(h.plans(""))    // all statuses
	eventsBefore := h.count(core.EventPlanHeld) + h.count(core.EventError) + h.count(core.EventPlanFailed)
	h.ctl.push("v2", cfg+"# the same push again\n")
	waitFor(t, "v2 reported", func() bool { return h.ctl.reported() == "v2" })
	if h.unit().HeldPlanID != 0 {
		t.Fatal("the second push must not be held")
	}
	if n := len(h.plans("")); n != plansBefore {
		t.Fatalf("the second push made %d new plans", n-plansBefore)
	}
	if n := h.count(core.EventPlanHeld) + h.count(core.EventError) + h.count(core.EventPlanFailed); n != eventsBefore {
		t.Fatalf("new events for the second push: %v", h.kinds())
	}
}

// Only a management VLAN that differs from the current one is a real request on such a target.
func TestNoSystemFacetRejectsMgmtVLANChange(t *testing.T) {
	h := &harness{t: t, ctl: newPushController(t), dir: t.TempDir()}
	h.cfg = testConfig(t, h.ctl.URL(), h.dir+"/fail")
	h.cfg.Targets[0].Driver = "simnosys"
	st, err := store.OpenSQLite(t.Context(), h.dir+"/u.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h.st = st
	h.opts = []core.Option{core.WithInformInterval(15 * time.Millisecond)}
	h.launch()
	h.waitConnected()

	h.ctl.push("v1", systemKeys+"switch.managementvlan=20\n")
	waitFor(t, "v1 reported", func() bool { return h.ctl.reported() == "v1" })
	waitFor(t, "mgmt vlan rejected", func() bool { return strings.Contains(commitErrors(h), "managementvlan") })
	if got := h.plans(""); len(got) != 0 {
		t.Fatalf("a rejected key must not make a plan: %+v", got)
	}
	if slices.Contains(h.kinds(), core.EventPlanHeld) {
		t.Fatal("no held plan expected")
	}
}
