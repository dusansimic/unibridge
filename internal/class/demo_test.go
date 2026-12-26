// SPDX-License-Identifier: BSD-2-Clause

package class

import (
	"slices"
	"testing"

	devctldata "github.com/dusansimic/unibridge/testdata/devctl"
)

// The demo push of the fake controller for an access point: unibridge takes all of it.
func TestDemoAccessPointConfig(t *testing.T) {
	cfg, err := devctldata.FS.ReadFile("demo.ap")
	if err != nil {
		t.Fatal(err)
	}
	p := parseAP(t, apUC(), string(cfg))
	if len(p.Rejected) != 0 || len(p.Unhandled) != 0 {
		t.Fatalf("rejected %v, unhandled %v", p.Rejected, p.Unhandled)
	}
	// Sorted by radio and id: Demo-Home, then Demo-IoT or Demo-Guest.
	want := []string{
		"radio=1 WPA2_PSK vlan=0 hidden=false isolated=false",
		"radio=1 OPEN vlan=0 hidden=false isolated=true",
		"radio=2 WPA2_PSK vlan=0 hidden=false isolated=false",
		"radio=2 WPA3_SAE vlan=20 hidden=false isolated=false",
	}
	if got := wlanSummary(p); !slices.Equal(got, want) {
		t.Fatalf("WLANs %q, want %q", got, want)
	}
}
