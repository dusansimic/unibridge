// SPDX-License-Identifier: BSD-2-Clause

package main

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/remote"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// startServe runs `driver serve` in the background and returns a stop function.
func startServe(t *testing.T, args ...string) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- cmdDriverServe(ctx, args) }()
	return func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("driver serve: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("driver serve did not stop")
		}
	}
}

func waitRemote(t *testing.T, cfg driver.TargetConfig) *remote.Target {
	t.Helper()
	tg, err := remote.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tg.Close() })
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := tg.Health(t.Context())
		if err == nil {
			return tg
		}
		if time.Now().After(deadline) {
			t.Fatalf("server not ready: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestDriverServeUnixSocketWithRemoteDriver(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "d.sock")
	stop := startServe(t, "--driver", "sim", "--listen", "unix://"+sock, "--option", "ports=8", "--option", "seed=1", "--protected", "1")
	tg := waitRemote(t, driver.TargetConfig{Name: "r", Driver: "remote", Address: "unix://" + sock})

	ctx := t.Context()
	info, err := tg.Describe(ctx)
	if err != nil || info.GetDriver() != "sim" || !slices.Contains(info.GetFacets(), modelv1.Facet_FACET_SWITCH) {
		t.Fatalf("describe: %v %v", info, err)
	}
	si, err := tg.SwitchInfo(ctx, 1)
	if err != nil || si.GetPortCount() != 8 {
		t.Fatalf("switch info: %v %v", si, err)
	}
	snap, err := tg.CollectPorts(ctx, 1)
	if err != nil || len(snap.GetPorts()) != 8 {
		t.Fatalf("collect: %v %v", snap, err)
	}
	// The protected port (--protected 1) must be refused by the served driver.
	en := false
	plan, err := tg.PlanPorts(ctx, 1, &modelv1.SwitchConfig{Ports: []*modelv1.PortConfig{{Index: 1, Enabled: &en}}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := tg.ApplyPorts(ctx, 1, plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res.GetResults() {
		if r.GetOk() {
			t.Fatalf("a change to the protected port must fail: %v", res)
		}
	}
	// An unprotected port works.
	plan, _ = tg.PlanPorts(ctx, 1, &modelv1.SwitchConfig{Ports: []*modelv1.PortConfig{{Index: 3, Enabled: &en}}})
	if len(plan.GetChanges()) == 0 {
		t.Fatal("expected a change for port 3")
	}
	res, err = tg.ApplyPorts(ctx, 1, plan)
	if err != nil || len(res.GetResults()) == 0 || !res.GetResults()[0].GetOk() {
		t.Fatalf("apply: %v %v", res, err)
	}
	stop()
	if _, err := os.Stat(sock); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the socket must be removed on shutdown: %v", err)
	}
}

func TestDriverServeTCPNeedsToken(t *testing.T) {
	t.Setenv("UB_TEST_TOKEN", "s3cret")
	t.Setenv("UB_TEST_EMPTY", "")
	for name, args := range map[string][]string{
		"no token flag":    {"--driver", "sim", "--listen", "127.0.0.1:0"},
		"empty token":      {"--driver", "sim", "--listen", "127.0.0.1:0", "--token-env", "UB_TEST_EMPTY"},
		"unset token env":  {"--driver", "sim", "--listen", "127.0.0.1:0", "--token-env", "UB_TEST_NOPE"},
		"missing driver":   {"--listen", "127.0.0.1:0", "--token-env", "UB_TEST_TOKEN"},
		"missing listen":   {"--driver", "sim"},
		"unknown driver":   {"--driver", "nope", "--listen", "unix://" + filepath.Join(t.TempDir(), "x.sock")},
		"bad option":       {"--driver", "sim", "--listen", "unix:///x", "--option", "novalue"},
		"bad protected":    {"--driver", "sim", "--listen", "unix:///x", "--protected", "a"},
		"tls cert no key":  {"--driver", "sim", "--listen", "127.0.0.1:0", "--token-env", "UB_TEST_TOKEN", "--tls-cert", "c.pem"},
		"unset username":   {"--driver", "sim", "--listen", "unix:///x", "--username-env", "UB_TEST_NOPE"},
		"tls on unix sock": {"--driver", "sim", "--listen", "unix:///x", "--tls-cert", "c", "--tls-key", "k"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := cmdDriverServe(t.Context(), args); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}

func TestDriverServeTCPWithToken(t *testing.T) {
	t.Setenv("UB_TEST_TOKEN", "s3cret")
	// Pick a free port first; the server binds it again right after.
	addr := freeTCPAddr(t)
	stop := startServe(t, "--driver", "sim", "--listen", addr, "--token-env", "UB_TEST_TOKEN", "--option", "ports=8")
	defer stop()
	good := waitRemote(t, driver.TargetConfig{Name: "r", Driver: "remote", Address: "http://" + addr, Options: map[string]string{"token": "s3cret"}})
	if _, err := good.Describe(t.Context()); err != nil {
		t.Fatal(err)
	}
	bad, err := remote.New(driver.TargetConfig{Name: "r", Driver: "remote", Address: "http://" + addr, Options: map[string]string{"token": "wrong"}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bad.Close() }()
	if _, err := bad.Describe(t.Context()); err == nil || !strings.Contains(strings.ToLower(err.Error()), "auth") {
		t.Fatalf("a wrong token must be refused, got %v", err)
	}
}

func TestParsePorts(t *testing.T) {
	got, err := parsePorts("1, 2,3")
	if err != nil || !slices.Equal(got, []int32{1, 2, 3}) {
		t.Fatalf("%v %v", got, err)
	}
	if got, err := parsePorts(""); err != nil || got != nil {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := parsePorts("0"); err == nil {
		t.Fatal("port 0 must fail")
	}
}

func freeTCPAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().String()
}
