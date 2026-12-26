// SPDX-License-Identifier: BSD-2-Clause

package devctl_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dusansimic/unibridge/internal/devctl"
	finform "github.com/dusansimic/unibridge/internal/frontend/inform"
)

func start(t *testing.T, o devctl.Options) (*devctl.Server, *httptest.Server) {
	t.Helper()
	o.Interval = 10 * time.Millisecond // sub-second: no interval override reaches the device
	s, err := devctl.New(o)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return s, ts
}

func runner(t *testing.T, url, model, mac string, cfgs chan<- string, bands ...string) *finform.Runner {
	t.Helper()
	id, err := finform.ResolveIdentity(finform.IdentityInput{Target: "t", Index: 1, Hostname: "t-1", Model: model, MAC: mac, Serial: "auto", Bands: bands})
	if err != nil {
		t.Fatal(err)
	}
	r := finform.NewRunner(finform.Options{
		Descriptor:   id.Descriptor,
		InformURL:    url + "/inform",
		Interval:     10 * time.Millisecond,
		OnCfgPending: func(v string) { cfgs <- v },
	})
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

func TestDemoScenarioAdoptAndPush(t *testing.T) {
	srv, ts := start(t, devctl.Options{Scenario: "demo"})
	cfgs := make(chan string, 4)
	r := runner(t, ts.URL, "US8", "02:aa:bb:cc:dd:01", cfgs)

	var v string
	select {
	case v = <-cfgs:
	case <-time.After(5 * time.Second):
		t.Fatal("no config push")
	}
	_, cfg, ok := r.Pending()
	if !ok {
		t.Fatal("no pending push")
	}
	for _, want := range []string{
		"switch.vlan.2.id=10", "switch.vlan.3.id=20", "switch.port.3.pvid=10", "switch.port.5.pvid=20",
		"switch.port.7.status=disabled", "switch.vlan.2.port.1.mode=tagged", "switch.vlan.3.port.1.mode=tagged",
	} {
		if !strings.Contains(cfg, want) {
			t.Errorf("push lacks %q", want)
		}
	}
	if strings.Contains(cfg, "#") {
		t.Error("comments must be stripped")
	}
	st := srv.States()
	if len(st) != 1 || !st[0].Adopted || st[0].PushApplied || st[0].PushedVersion != v {
		t.Fatalf("bad state %+v", st)
	}
	// The push is re-sent while the device reports the old cfgversion; the runner dedups it.
	time.Sleep(100 * time.Millisecond)
	if len(cfgs) != 0 {
		t.Fatal("re-sent push must not trigger twice")
	}
	if err := r.MarkApplied(v, cfg); err != nil {
		t.Fatal(err)
	}
	r.Kick()
	waitFor(t, "push applied", func() bool { return srv.States()[0].PushApplied })
	st = srv.States()
	if st[0].LastCfgVersion != v || st[0].Model != "US8" || len(st[0].LastPayloadKeys) == 0 {
		t.Fatalf("bad state %+v", st[0])
	}
	if r.State() != finform.StateConnected {
		t.Fatalf("state %v", r.State())
	}
}

// An access point gets the Wi-Fi config of the scenario, a switch the switch config.
func TestDemoScenarioAccessPoint(t *testing.T) {
	_, ts := start(t, devctl.Options{Scenario: "demo"})
	cfgs := make(chan string, 1)
	r := runner(t, ts.URL, "UAL6", "02:aa:bb:cc:dd:06", cfgs, "ng", "na")
	select {
	case <-cfgs:
	case <-time.After(5 * time.Second):
		t.Fatal("no config push")
	}
	_, cfg, ok := r.Pending()
	if !ok || !strings.Contains(cfg, "aaa.1.ssid=Demo-Home") || strings.Contains(cfg, "switch.port.") || strings.Contains(cfg, "#") {
		t.Fatalf("bad access point push: %q", cfg)
	}
}

func TestNoneScenarioPushesNothing(t *testing.T) {
	srv, ts := start(t, devctl.Options{Scenario: "none"})
	cfgs := make(chan string, 1)
	r := runner(t, ts.URL, "US8", "02:aa:bb:cc:dd:02", cfgs)
	waitFor(t, "connected", func() bool { return r.State() == finform.StateConnected })
	time.Sleep(100 * time.Millisecond)
	if _, _, ok := r.Pending(); ok || len(cfgs) != 0 {
		t.Fatal("none must not push")
	}
	if st := srv.States(); st[0].PushedVersion != "" {
		t.Fatalf("bad state %+v", st[0])
	}
}

func TestFiveDeviceFilterAndMany(t *testing.T) {
	srv, ts := start(t, devctl.Options{Scenario: "demo"})
	cfgs := make(chan string, 4)
	r := runner(t, ts.URL, "USMINI", "02:aa:bb:cc:dd:03", cfgs)
	r2 := runner(t, ts.URL, "US8", "02:aa:bb:cc:dd:04", cfgs)
	<-cfgs
	<-cfgs
	_, cfg, _ := r.Pending()
	if strings.Contains(cfg, "switch.port.7.") || strings.Contains(cfg, "port.6.") {
		t.Fatal("ports above 5 must be removed for a 5-port model")
	}
	if !strings.Contains(cfg, "switch.port.5.pvid=20") {
		t.Fatal("port 5 must stay")
	}
	_, cfg2, _ := r2.Pending()
	if !strings.Contains(cfg2, "switch.port.7.status=disabled") {
		t.Fatal("8-port device keeps port 7")
	}
	if n := len(srv.States()); n != 2 {
		t.Fatalf("want 2 devices, got %d", n)
	}
}

func TestStateEndpointForgetAndPush(t *testing.T) {
	srv, ts := start(t, devctl.Options{Scenario: "none"})
	cfgs := make(chan string, 4)
	r := runner(t, ts.URL, "US8", "02:aa:bb:cc:dd:05", cfgs)
	waitFor(t, "connected", func() bool { return r.State() == finform.StateConnected })

	post := func(path, body string) int {
		resp, err := http.Post(ts.URL+path, "text/plain", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if c := post("/devctl/push?mac=02:aa:bb:cc:dd:05", "switch.port.2.status=disabled\n"); c != http.StatusAccepted {
		t.Fatalf("push status %d", c)
	}
	select {
	case <-cfgs:
	case <-time.After(5 * time.Second):
		t.Fatal("custom push not received")
	}
	if c := post("/devctl/push?mac=02:00:00:00:00:99", ""); c != http.StatusNotFound {
		t.Fatalf("unknown device status %d", c)
	}

	resp, err := http.Get(ts.URL + "/devctl/state")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var states []devctl.DeviceState
	if err := json.NewDecoder(resp.Body).Decode(&states); err != nil {
		t.Fatal(err)
	}
	if len(states) != 1 || states[0].MAC != "02:aa:bb:cc:dd:05" || !states[0].Adopted {
		t.Fatalf("bad states %+v", states)
	}

	if c := post("/devctl/forget?mac=02:aa:bb:cc:dd:05", ""); c != http.StatusAccepted {
		t.Fatalf("forget status %d", c)
	}
	r.Kick()
	waitFor(t, "forgotten then re-adopted", func() bool {
		return !srv.States()[0].Adopted || r.State() != finform.StateConnected
	})
	waitFor(t, "re-adopted", func() bool { return srv.States()[0].Adopted && r.State() == finform.StateConnected })
}

func TestUnknownScenario(t *testing.T) {
	if _, err := devctl.New(devctl.Options{Scenario: "nope"}); err == nil {
		t.Fatal("want error")
	}
	if len(devctl.Scenarios()) < 2 {
		t.Fatal("want built-in scenarios")
	}
}
