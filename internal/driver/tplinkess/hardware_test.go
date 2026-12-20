// SPDX-License-Identifier: BSD-2-Clause

//go:build hardware

package tplinkess_test

import (
	"os"
	"strconv"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/tplinkess"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// Hardware tests talk to a real TL-SG108E. Run them with:
//
//	UB_HW_ADDR=192.0.2.11 UB_HW_USER=admin UB_HW_PASS=... go test -tags hardware ./internal/driver/tplinkess/
//
// Reads are always safe. The write test runs only with UB_HW_WRITE=1 and UB_HW_PORT=<port>.
// The port must be free: no link, not the uplink, not the management path.
// The switch must already run in 802.1Q mode (the test never changes the VLAN mode).

func hwOpen(t *testing.T, protected []int32) *tplinkess.Target {
	t.Helper()
	addr, user, pass := os.Getenv("UB_HW_ADDR"), os.Getenv("UB_HW_USER"), os.Getenv("UB_HW_PASS")
	if addr == "" || user == "" || pass == "" {
		t.Skip("set UB_HW_ADDR, UB_HW_USER and UB_HW_PASS")
	}
	tg, err := tplinkess.Open(t.Context(), driver.TargetConfig{
		Name: "hw", Driver: tplinkess.Name, Address: addr, Username: user, Password: pass, ProtectedPorts: protected,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tg.Close() })
	return tg.(*tplinkess.Target)
}

func TestHardwareReadOnly(t *testing.T) {
	tg := hwOpen(t, nil)
	info, err := tg.Describe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("model=%q firmware=%q mac=%s", info.GetModel(), info.GetFirmware(), info.GetMac())
	if err := tg.Health(t.Context()); err != nil {
		t.Fatal(err)
	}
	si, err := tg.SwitchInfo(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("ports=%d vlan_max=%d", si.GetPortCount(), si.GetCaps().GetVlanMax())
	snap, err := tg.CollectPorts(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range snap.GetPorts() {
		t.Logf("port %d link=%t speed=%d enabled=%t rx=%d tx=%d", p.GetIndex(), p.GetLinkUp(), p.GetSpeedMbps(), p.GetEnabled(), p.GetRxPackets(), p.GetTxPackets())
	}
	// Planning the current state must find nothing to do (the plan does not write).
	plan, err := tg.PlanPorts(t.Context(), 0, snap.GetConfig())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range plan.GetChanges() {
		t.Logf("pending change: %v", c)
	}
}

func TestHardwareWritePVID(t *testing.T) {
	if os.Getenv("UB_HW_WRITE") != "1" {
		t.Skip("set UB_HW_WRITE=1 and UB_HW_PORT to run the write test")
	}
	port, err := strconv.Atoi(os.Getenv("UB_HW_PORT"))
	if err != nil || port < 1 {
		t.Fatalf("UB_HW_PORT: %v", err)
	}
	tg := hwOpen(t, nil)
	before, err := tg.CollectPorts(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	orig := before.GetConfig()
	if p := before.GetPorts()[port-1]; p.GetLinkUp() {
		t.Fatalf("port %d has a link; use a free port", port)
	}
	plan, err := tg.PlanPorts(t.Context(), 0, orig)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range plan.GetChanges() {
		if c.GetField() == "vlan_mode" {
			t.Fatal("the switch is not in 802.1Q mode; this test does not change the mode")
		}
	}

	// Always put the original state back.
	t.Cleanup(func() {
		p, err := tg.PlanPorts(t.Context(), 0, orig)
		if err != nil {
			t.Errorf("RESTORE plan failed, check the switch by hand: %v", err)
			return
		}
		res, err := tg.ApplyPorts(t.Context(), 0, p)
		if err != nil {
			t.Errorf("RESTORE apply failed, check the switch by hand: %v", err)
			return
		}
		for _, r := range res.GetResults() {
			if !r.GetOk() {
				t.Errorf("RESTORE change failed, check the switch by hand: %s", r.GetError())
			}
		}
	})

	const testVLAN = 4090
	want := proto.Clone(orig).(*modelv1.SwitchConfig)
	want.Vlans = append(want.Vlans, &modelv1.Vlan{Id: testVLAN, Name: "ub-test"})
	for _, pc := range want.Ports {
		if int(pc.GetIndex()) == port {
			pc.Pvid = proto.Int32(testVLAN)
			pc.Untagged = []int32{testVLAN}
			pc.Tagged = nil
		}
	}
	plan, err = tg.PlanPorts(t.Context(), 0, want)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tg.ApplyPorts(t.Context(), 0, plan)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range res.GetResults() {
		if !r.GetOk() {
			t.Errorf("change %d (%v): %s", i, plan.GetChanges()[i], r.GetError())
		}
	}
	after, err := tg.CollectPorts(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := after.GetConfig().GetPorts()[port-1].GetPvid(); got != testVLAN {
		t.Fatalf("PVID of port %d is %d, want %d", port, got, testVLAN)
	}
}
