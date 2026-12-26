// SPDX-License-Identifier: BSD-2-Clause

package core_test

import (
	"strconv"
	"testing"

	"github.com/davidlukac/escp-go/escptest"
	"github.com/davidlukac/escp-go/model"

	"github.com/dusansimic/unibridge/internal/config"
	"github.com/dusansimic/unibridge/internal/driver/tplinkess"
)

// TestTPLinkESSUnitConnects runs the engine with the tplink-ess driver and a fake switch. The unit number of the
// config (index 1) must be the unit number of the driver.
func TestTPLinkESSUnitConnects(t *testing.T) {
	sw := escptest.Start(t)
	h := newTPLinkHarness(t, sw)
	h.launch()
	waitFor(t, "tplink-ess unit open", func() bool {
		u := h.unit()
		if u.LastError != "" {
			t.Fatalf("the unit does not open: %s", u.LastError)
		}
		return u.Snapshot != nil
	})
	h.waitConnected()
	if n := h.unit().SwitchInfo.GetPortCount(); n != 8 {
		t.Fatalf("%d ports, want 8", n)
	}
}

// newTPLinkHarness is newHarness with the driver "tplink-ess" and a fake switch.
func newTPLinkHarness(t *testing.T, sw *escptest.Switch) *harness {
	t.Helper()
	sw.EnableModel(map[model.PortID]escptest.LinkSpeed{1: escptest.Link1000Full})
	var stats [][]byte
	for p := byte(1); p <= 8; p++ {
		stats = append(stats, append([]byte{p, 1}, make([]byte, 17)...))
	}
	sw.EnableRows(escptest.TLVType(16384), stats...) // port statistics
	t.Setenv("UB_TEST_SW_USER", escptest.Username)
	t.Setenv("UB_TEST_SW_PASS", escptest.Password)

	h := newHarness(t)
	tc := &h.cfg.Targets[0]
	tc.Driver, tc.Address = tplinkess.Name, "127.0.0.1"
	tc.Credentials = config.Credentials{UsernameEnv: "UB_TEST_SW_USER", PasswordEnv: "UB_TEST_SW_PASS"}
	tc.Options = map[string]string{
		"switch_port":    strconv.Itoa(sw.UDPPort()),
		"host_port":      strconv.Itoa(escptest.FreeUDPPort(t)),
		"broadcast_addr": escptest.Loopback().String(),
		"timeout":        "2s",
		"retries":        "0",
	}
	return h
}
