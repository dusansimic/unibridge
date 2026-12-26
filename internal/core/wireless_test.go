// SPDX-License-Identifier: BSD-2-Clause

package core_test

import (
	"strings"
	"testing"
)

// A target with a switch and an access point: the switch unit works. An access point that the config lists as a unit
// stays off and says why.
func TestSwitchAndWirelessUnits(t *testing.T) {
	h := newHarness(t)
	h.cfg.Targets[0].Options["radios"] = "2g,5g"
	ap := h.cfg.Targets[0].Units[0]
	ap.Index = 2
	h.cfg.Targets[0].Units = append(h.cfg.Targets[0].Units, ap)
	h.launch()
	h.waitConnected()

	u, ok := h.e.Unit("lab/2")
	if !ok || !strings.Contains(u.LastError, "wireless access point") || u.SwitchInfo != nil || u.Snapshot != nil {
		t.Fatalf("bad access point unit %v %+v", ok, u)
	}
}
