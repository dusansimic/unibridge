// SPDX-License-Identifier: BSD-2-Clause

package remote_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/drivertest"
	"github.com/dusansimic/unibridge/internal/driver/remote"
	"github.com/dusansimic/unibridge/internal/driver/serve"
	"github.com/dusansimic/unibridge/internal/driver/sim"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// fakeTarget is a small switch target with a switch facet only.
type fakeTarget struct {
	healthErr error
	applied   []*modelv1.SwitchPlan
}

func (f *fakeTarget) Describe(context.Context) (*modelv1.TargetInfo, error) {
	return &modelv1.TargetInfo{
		Name: "fake", Driver: "fake", Vendor: "Acme", Model: "X1", Firmware: "1.0",
		Mac:    "aa:bb:cc:dd:ee:ff",
		Facets: []modelv1.Facet{modelv1.Facet_FACET_SWITCH},
		Units:  []*modelv1.UnitInfo{{Index: 1, Mac: "aa:bb:cc:dd:ee:ff", Facets: []modelv1.Facet{modelv1.Facet_FACET_SWITCH}}},
	}, nil
}
func (f *fakeTarget) Health(context.Context) error { return f.healthErr }
func (f *fakeTarget) Close() error                 { return nil }

func (f *fakeTarget) checkUnit(unit int32) error {
	if unit != 1 {
		return fmt.Errorf("no unit %d", unit)
	}
	return nil
}

func (f *fakeTarget) SwitchInfo(_ context.Context, unit int32) (*modelv1.SwitchInfo, error) {
	if err := f.checkUnit(unit); err != nil {
		return nil, err
	}
	return &modelv1.SwitchInfo{
		PortCount: 2, Ports: []*modelv1.PortInfo{{Index: 1, Media: "GE"}, {Index: 2, Media: "GE"}},
		Caps: &modelv1.Capabilities{Pvid: true, VlanMax: 8},
	}, nil
}

func (f *fakeTarget) CollectPorts(ctx context.Context, unit int32) (*modelv1.SwitchSnapshot, error) {
	if err := f.checkUnit(unit); err != nil {
		return nil, err
	}
	if d, ok := ctx.Deadline(); ok && time.Until(d) < 0 {
		return nil, context.DeadlineExceeded
	}
	return &modelv1.SwitchSnapshot{Ports: []*modelv1.PortState{{Index: 1, LinkUp: true, SpeedMbps: 1000, RxPackets: 1 << 40}}}, nil
}

func (f *fakeTarget) PlanPorts(_ context.Context, unit int32, d *modelv1.SwitchConfig) (*modelv1.SwitchPlan, error) {
	if err := f.checkUnit(unit); err != nil {
		return nil, err
	}
	plan := &modelv1.SwitchPlan{Opaque: []byte{1, 2, 3}}
	for _, v := range d.GetVlans() {
		plan.Changes = append(plan.Changes, &modelv1.Change{Kind: modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE, Vlan: v.GetId(), Tags: []string{"x"}})
	}
	return plan, nil
}

func (f *fakeTarget) ApplyPorts(_ context.Context, unit int32, p *modelv1.SwitchPlan) (*modelv1.ApplyResult, error) {
	if err := f.checkUnit(unit); err != nil {
		return nil, err
	}
	f.applied = append(f.applied, p)
	return &modelv1.ApplyResult{Results: []*modelv1.ChangeResult{{ChangeIndex: 0, Ok: true}}}, nil
}

func open(t *testing.T, addr string, opts map[string]string) *remote.Target {
	t.Helper()
	tg, err := remote.New(driver.TargetConfig{Name: "r", Driver: "remote", Address: addr, Options: opts})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tg.Close() })
	return tg
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a := l.Addr().String()
	_ = l.Close()
	return a
}

// startRun serves the target with serve.Run and waits until it answers.
func startRun(t *testing.T, o serve.Options, probe *remote.Target) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- serve.Run(ctx, o) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("Run did not stop")
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		hctx, hc := context.WithTimeout(ctx, time.Second)
		err := probe.Health(hctx)
		hc()
		if err == nil || connect.CodeOf(err) == connect.CodeUnauthenticated {
			return
		}
		select {
		case err := <-done:
			t.Fatalf("Run ended early: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("server not ready: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func exercise(t *testing.T, tg *remote.Target) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	info, err := tg.Describe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.GetModel() != "X1" || len(info.GetFacets()) != 1 || info.GetFacets()[0] != modelv1.Facet_FACET_SWITCH {
		t.Fatalf("describe: %v", info)
	}
	if err := tg.Health(ctx); err != nil {
		t.Fatal(err)
	}
	si, err := tg.SwitchInfo(ctx, 1)
	if err != nil || si.GetPortCount() != 2 || si.GetCaps().GetVlanMax() != 8 {
		t.Fatalf("switch info: %v %v", si, err)
	}
	snap, err := tg.CollectPorts(ctx, 1)
	if err != nil || snap.GetPorts()[0].GetRxPackets() != 1<<40 {
		t.Fatalf("collect: %v %v", snap, err)
	}
	desired := &modelv1.SwitchConfig{Vlans: []*modelv1.Vlan{{Id: 20, Name: "iot"}}}
	plan, err := tg.PlanPorts(ctx, 1, desired)
	if err != nil {
		t.Fatal(err)
	}
	if plan.GetChanges()[0].GetVlan() != 20 || !proto.Equal(&modelv1.SwitchPlan{Opaque: plan.GetOpaque()}, &modelv1.SwitchPlan{Opaque: []byte{1, 2, 3}}) {
		t.Fatalf("plan: %v", plan)
	}
	res, err := tg.ApplyPorts(ctx, 1, plan)
	if err != nil || !res.GetResults()[0].GetOk() {
		t.Fatalf("apply: %v %v", res, err)
	}
	// A driver error arrives as an error with the message.
	if _, err := tg.SwitchInfo(ctx, 5); err == nil {
		t.Fatal("want error for unit 5")
	}
	// Missing facet.
	_, err = tg.CurrentSystem(ctx, 1)
	if connect.CodeOf(err) != connect.CodeUnimplemented || !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("CurrentSystem: want unimplemented, got %v", err)
	}
	_, err = tg.PlanSystem(ctx, 1, &modelv1.SystemConfig{})
	if connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Fatalf("PlanSystem: want unimplemented, got %v", err)
	}
	_, err = tg.ApplySystem(ctx, 1, &modelv1.SystemPlan{})
	if connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Fatalf("ApplySystem: want unimplemented, got %v", err)
	}
}

func TestRoundTripUnixSocket(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "d.sock")
	ft := &fakeTarget{}
	tg := open(t, "unix://"+sock, map[string]string{"token": "s3cret"})
	startRun(t, serve.Options{Listen: "unix://" + sock, Token: "s3cret", Target: ft}, tg)
	exercise(t, tg)
	if len(ft.applied) != 1 {
		t.Fatalf("applied %d plans", len(ft.applied))
	}
	fi, err := os.Stat(sock)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("socket mode %v", fi.Mode().Perm())
	}
}

func TestRoundTripUnixSocketWithoutToken(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "d.sock")
	tg := open(t, "unix://"+sock, nil)
	startRun(t, serve.Options{Listen: "unix://" + sock, Target: &fakeTarget{}}, tg)
	exercise(t, tg)
}

// TestConformance runs the shared driver test through the server and the client. Both forward the unit and the error.
func TestConformance(t *testing.T) {
	device, err := sim.New(driver.TargetConfig{Name: "lab"})
	if err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]driver.Target{"sim": device, "switch facet only": &fakeTarget{}} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir()) // the length of a socket path has a limit
			tg := open(t, "unix://d.sock", nil)
			startRun(t, serve.Options{Listen: "unix://d.sock", Target: target}, tg)
			drivertest.Run(t, tg)
		})
	}
}

func TestWireless(t *testing.T) {
	const key = "correct-horse-battery"
	for name, opts := range map[string]map[string]string{
		"access point":            {"radios": "2g,5g"},
		"switch and access point": {"radios": "2g,5g", "ports": "8"},
	} {
		t.Run(name, func(t *testing.T) {
			device, err := sim.New(driver.TargetConfig{Name: "lab", Options: opts})
			if err != nil {
				t.Fatal(err)
			}
			addr := "unix://" + filepath.Join(t.TempDir(), "d.sock")
			tg := open(t, addr, nil)
			startRun(t, serve.Options{Listen: addr, Target: device}, tg)
			drivertest.Run(t, tg)

			info, err := tg.Describe(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			unit := info.Units[len(info.Units)-1].Index
			desired := &modelv1.WirelessConfig{Wlans: []*modelv1.WlanConfig{
				{Radio: 1, Id: "w1", Ssid: "home", Security: modelv1.WlanSecurity_WLAN_SECURITY_WPA2_PSK, Passphrase: key},
			}}
			p, err := tg.PlanWireless(t.Context(), unit, desired)
			if err != nil || len(p.Changes) != 1 {
				t.Fatalf("plan: %v %v", p, err)
			}
			res, err := tg.ApplyWireless(t.Context(), unit, p)
			if err != nil || len(res.Results) != 1 || !res.Results[0].Ok {
				t.Fatalf("apply: %v %v", res, err)
			}
			// A request without a config must not become an empty config, which removes all WLANs.
			if none, err := tg.PlanWireless(t.Context(), unit, nil); err != nil || len(none.GetChanges()) != 0 {
				t.Errorf("plan without a config: %v %v", none, err)
			}
			snap, err := tg.CollectWireless(t.Context(), unit)
			if err != nil || len(snap.Wlans) != 2 || len(snap.Clients) == 0 || strings.Contains(snap.String(), key) {
				t.Errorf("collect: %v %v", snap, err)
			}
			if wi, err := tg.WirelessInfo(t.Context(), unit); err != nil || len(wi.Radios) != 2 {
				t.Errorf("info: %v %v", wi, err)
			}
			desired.Wlans[0].Security = modelv1.WlanSecurity_WLAN_SECURITY_UNSPECIFIED
			_, err = tg.PlanWireless(t.Context(), unit, desired)
			if err == nil || !strings.Contains(err.Error(), `WLAN "w1" on radio 1: unknown security`) || strings.Contains(err.Error(), key) {
				t.Errorf("the error text goes through: %v", err)
			}
			if _, ok := driver.Refused(err); !ok {
				t.Errorf("a config that cannot work is a refusal, got %v", err)
			}
		})
	}
}

func TestWirelessUnimplemented(t *testing.T) {
	addr := "unix://" + filepath.Join(t.TempDir(), "d.sock")
	tg := open(t, addr, nil)
	startRun(t, serve.Options{Listen: addr, Target: &fakeTarget{}}, tg)
	_, err := tg.CollectWireless(t.Context(), 1)
	if !errors.Is(err, errors.ErrUnsupported) || connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("collect: want unimplemented, got %v", err)
	}
	_, err = tg.PlanWireless(t.Context(), 1, &modelv1.WirelessConfig{})
	if _, refused := driver.Refused(err); refused || connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("plan: want a temporary unimplemented error, got %v", err) // a proxy can cause this code too
	}
}

func TestStaleSocketIsReplaced(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = l.Close() // leaves the socket file
	if _, err := os.Stat(sock); err != nil {
		t.Fatal(err)
	}
	tg := open(t, "unix://"+sock, nil)
	startRun(t, serve.Options{Listen: "unix://" + sock, Target: &fakeTarget{}}, tg)
	exercise(t, tg)
}

func TestRegularFileIsNotRemoved(t *testing.T) {
	p := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := serve.Run(t.Context(), serve.Options{Listen: "unix://" + p, Target: &fakeTarget{}})
	if err == nil {
		t.Fatal("want error")
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal("file was removed")
	}
}

func TestRoundTripTCP(t *testing.T) {
	addr := freeAddr(t)
	tg := open(t, "http://"+addr, map[string]string{"token": "tok"})
	startRun(t, serve.Options{Listen: addr, Token: "tok", Target: &fakeTarget{}}, tg)
	exercise(t, tg)
}

func TestTCPNeedsToken(t *testing.T) {
	err := serve.Run(t.Context(), serve.Options{Listen: "127.0.0.1:0", Target: &fakeTarget{}})
	if err == nil {
		t.Fatal("want error without token")
	}
}

func TestPasswordIsTheTokenFallback(t *testing.T) {
	srv := httptest.NewServer(serve.NewHandler(&fakeTarget{}, "pw"))
	defer srv.Close()
	tg, err := remote.New(driver.TargetConfig{Address: srv.URL, Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	if err := tg.Health(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestTokenRejection(t *testing.T) {
	srv := httptest.NewServer(serve.NewHandler(&fakeTarget{}, "right"))
	defer srv.Close()
	for name, token := range map[string]string{"wrong": "wrong", "empty": "", "prefix": "righ", "longer": "rightt"} {
		t.Run(name, func(t *testing.T) {
			tg := open(t, srv.URL, map[string]string{"token": token})
			for _, call := range []func() error{
				func() error { _, err := tg.Describe(t.Context()); return err },
				func() error { return tg.Health(t.Context()) },
				func() error { _, err := tg.CollectPorts(t.Context(), 1); return err },
				func() error { _, err := tg.PlanSystem(t.Context(), 1, nil); return err },
			} {
				if err := call(); connect.CodeOf(err) != connect.CodeUnauthenticated {
					t.Fatalf("want unauthenticated, got %v", err)
				}
			}
		})
	}
	good := open(t, srv.URL, map[string]string{"token": "right"})
	if err := good.Health(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestHealthErrorAndDeadlineMapping(t *testing.T) {
	ft := &fakeTarget{healthErr: errors.New("switch down")}
	srv := httptest.NewServer(serve.NewHandler(ft, "t"))
	defer srv.Close()
	tg := open(t, srv.URL, map[string]string{"token": "t"})
	err := tg.Health(t.Context())
	if err == nil || connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("got %v", err)
	}
	ft.healthErr = context.DeadlineExceeded
	err = tg.Health(t.Context())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want deadline error, got %v", err)
	}
}

// systemTarget adds a system facet to fakeTarget.
type systemTarget struct {
	fakeTarget
	readErr, planErr error
}

func (s *systemTarget) CurrentSystem(_ context.Context, unit int32) (*modelv1.SystemConfig, error) {
	return &modelv1.SystemConfig{MgmtVlan: 20 + unit}, s.readErr
}

func (s *systemTarget) PlanSystem(context.Context, int32, *modelv1.SystemConfig) (*modelv1.SystemPlan, error) {
	return &modelv1.SystemPlan{}, s.planErr
}

func (s *systemTarget) ApplySystem(context.Context, int32, *modelv1.SystemPlan) (*modelv1.ApplyResult, error) {
	return &modelv1.ApplyResult{}, nil
}

func TestCurrentSystem(t *testing.T) {
	st := &systemTarget{}
	h := serve.NewHandler(st, "")
	old := false // an old server does not have the RPC
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if old && strings.HasSuffix(r.URL.Path, "/CurrentSystem") {
			http.NotFound(w, r)
			return
		}
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	tg := open(t, srv.URL, nil)

	sc, err := tg.CurrentSystem(t.Context(), 1)
	if err != nil || sc.GetMgmtVlan() != 21 {
		t.Fatalf("got %v %v", sc, err)
	}
	st.readErr = errors.New("switch down")
	if _, err := tg.CurrentSystem(t.Context(), 1); err == nil || errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("a failed read is not an unsupported read: %v", err)
	}
	st.readErr = errors.ErrUnsupported
	if _, err := tg.CurrentSystem(t.Context(), 1); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("want unsupported, got %v", err)
	}
	st.readErr, old = nil, true
	if _, err := tg.CurrentSystem(t.Context(), 1); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("old server: want unsupported, got %v", err)
	}
}

func TestCAFileMustBeRegular(t *testing.T) {
	pipe := filepath.Join(t.TempDir(), "ca.pem")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{pipe, "/dev/zero"} { // a read of them never ends
		_, err := remote.New(driver.TargetConfig{Address: "https://192.0.2.5", Options: map[string]string{"ca_file": path}})
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("%s: %v", path, err)
		}
	}
}

// Core reports a refusal and does not try again, so the client must not make one from another error.
func TestPlanRefusal(t *testing.T) {
	st := &systemTarget{}
	h := serve.NewHandler(st, "")
	var proxy http.HandlerFunc // answers instead of the driver server
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if proxy != nil {
			proxy(w, r)
			return
		}
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	tg := open(t, srv.URL, nil)
	refused := func() (*driver.RefusedError, bool) {
		_, err := tg.PlanSystem(t.Context(), 1, &modelv1.SystemConfig{Timezone: "UTC"})
		if err == nil {
			t.Fatal("want an error")
		}
		return driver.Refused(err)
	}

	want := driver.RefusedError{Setting: "timezone", Reason: "read-only"}
	st.planErr = fmt.Errorf("plan: %w", &want)
	if r, ok := refused(); !ok || *r != want {
		t.Fatalf("want %+v, got %+v", want, r)
	}
	// The same through two servers.
	chain := httptest.NewServer(serve.NewHandler(tg, ""))
	defer chain.Close()
	_, err := open(t, chain.URL, nil).PlanSystem(t.Context(), 1, &modelv1.SystemConfig{Timezone: "UTC"})
	if r, ok := driver.Refused(err); !ok || *r != want {
		t.Fatalf("two servers: want %+v, got %v", want, err)
	}
	st.planErr = errors.ErrUnsupported
	if r, ok := refused(); !ok || r.Setting != "" || r.Reason != "unsupported operation" {
		t.Fatalf("unsupported: got %+v %v", r, ok)
	}
	for _, err := range []error{errors.New("switch down"), context.DeadlineExceeded, context.Canceled} {
		st.planErr = err
		if r, ok := refused(); ok {
			t.Fatalf("%v is temporary, got %+v", err, r)
		}
	}
	// Without the detail an answer can come from a proxy, also when it looks like one of connect.
	for _, status := range []int{http.StatusBadRequest, http.StatusNotFound, http.StatusNotImplemented, http.StatusBadGateway} {
		for _, body := range []string{"no such page", `{"message":"no Route matched with those values"}`, `{"detail":"Not Found"}`, `{"code":"unimplemented"}`} {
			proxy = func(w http.ResponseWriter, _ *http.Request) {
				if strings.HasPrefix(body, "{") {
					w.Header().Set("Content-Type", "application/json")
				}
				w.WriteHeader(status)
				_, _ = io.WriteString(w, body)
			}
			if r, ok := refused(); ok {
				t.Fatalf("HTTP %d %s of a proxy is temporary, got %+v", status, body, r)
			}
			_, err := open(t, chain.URL, nil).PlanSystem(t.Context(), 1, &modelv1.SystemConfig{Timezone: "UTC"})
			if r, ok := driver.Refused(err); ok || err == nil {
				t.Fatalf("two servers: HTTP %d %s of a proxy is temporary, got %+v", status, body, r)
			}
		}
	}
}

func TestAddressValidation(t *testing.T) {
	for _, tc := range []struct {
		addr string
		opts map[string]string
		ok   bool
	}{
		{"unix:///run/x.sock", nil, true},
		{"unix://", nil, false},
		{"http://localhost:9000", nil, true},
		{"http://127.0.0.1:9000", nil, true},
		{"http://[::1]:9000", nil, true},
		{"http://10.0.0.5:9000", nil, false},
		{"https://10.0.0.5:9000", nil, true},
		{"https://10.0.0.5:9000", map[string]string{"insecure_skip_verify": "true"}, true},
		{"https://10.0.0.5:9000", map[string]string{"insecure_skip_verify": "maybe"}, false},
		{"https://10.0.0.5:9000", map[string]string{"ca_file": "/nonexistent.pem"}, false},
		{"ftp://x", nil, false},
		{"admin:S3cret", nil, false},
		{"https://admin:S3cret", nil, false},
		{"https://S3token%2540192.0.2.5", nil, false},
		{"https://admin%253AS3cret%252540192.0.2.5", nil, false},
		{"http://S3token%2540192.0.2.5", nil, false},
		{"http://S3token/x%40192.0.2.5", nil, false},
		{"https://[fe80::1%25eth0]:9443", nil, true},
		{"", nil, false},
	} {
		_, err := remote.New(driver.TargetConfig{Address: tc.addr, Options: tc.opts})
		if (err == nil) != tc.ok {
			t.Errorf("%q %v: err=%v, want ok=%v", tc.addr, tc.opts, err, tc.ok)
		}
		if err != nil && strings.Contains(err.Error(), "S3") {
			t.Errorf("%q: the password is in the error: %v", tc.addr, err)
		}
	}
}

// A failed call does not show the address: a wrong one can have a password in its path.
func TestCallErrorHidesTheAddress(t *testing.T) {
	paths := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths <- r.URL.EscapedPath()
		c, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = c.(*net.TCPConn).SetLinger(0) // a reset: net/http puts the URL into this error
		_ = c.Close()
	}))
	defer srv.Close()
	tg := open(t, srv.URL+"/S3%25cret%40192.0.2.5/a%2Fb", nil)
	err := tg.Health(t.Context())
	if err == nil || strings.Contains(err.Error(), "S3") || !strings.Contains(err.Error(), `"driver server"`) {
		t.Errorf("health: %v", err)
	}
	select {
	case got := <-paths:
		if !strings.HasPrefix(got, "/S3%25cret%40192.0.2.5/a%2Fb/") {
			t.Errorf("path: %q", got)
		}
	default:
		t.Error("no request")
	}
}

func TestRegistered(t *testing.T) {
	f, err := driver.Lookup(remote.Name)
	if err != nil {
		t.Fatal(err)
	}
	tg, err := f(t.Context(), driver.TargetConfig{Address: "unix:///nonexistent.sock"})
	if err != nil {
		t.Fatal(err)
	}
	// Connecting fails, and Close works.
	if err := tg.Health(t.Context()); err == nil {
		t.Error("want connection error")
	}
	_ = tg.Close()
}

// leakyTarget breaks the rule that a snapshot has no passphrase.
type leakyTarget struct{ *sim.Sim }

func (l leakyTarget) CollectWireless(ctx context.Context, unit int32) (*modelv1.WirelessSnapshot, error) {
	snap, err := l.Sim.CollectWireless(ctx, unit)
	if err == nil {
		snap.Config.Wlans = append(snap.Config.Wlans, &modelv1.WlanConfig{Radio: 1, Id: "w1", Ssid: "home", Passphrase: "correct-horse"})
	}
	return snap, err
}

func TestSnapshotPassphraseIsDropped(t *testing.T) {
	device, err := sim.New(driver.TargetConfig{Name: "lab", Options: map[string]string{"radios": "2g"}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(serve.NewHandler(leakyTarget{device}, ""))
	defer srv.Close()
	snap, err := open(t, srv.URL, nil).CollectWireless(t.Context(), 1)
	if err != nil || len(snap.GetConfig().GetWlans()) != 1 || strings.Contains(snap.String(), "correct-horse") {
		t.Fatalf("got %v %v", snap, err)
	}
}
