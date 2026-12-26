// SPDX-License-Identifier: BSD-2-Clause

package admin

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/dusansimic/unibridge/internal/class"
	"github.com/dusansimic/unibridge/internal/core"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// rawUnitJSON calls a UnitService method with plain HTTP and returns the whole answer, as a browser gets it.
func rawUnitJSON(t *testing.T, e *env, c *clients, method, body string) string {
	t.Helper()
	req, err := http.NewRequestWithContext(e.ctx, http.MethodPost,
		e.ts.URL+"/unibridge.admin.v1.UnitService/"+method, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("%s: %d %s %v", method, res.StatusCode, b, err)
	}
	return string(b)
}

func TestWirelessUnit(t *testing.T) {
	const leaked = "Leaked-Dev-Key-0001"
	e := newEnv(t, nil)
	// A driver with a bug puts passphrases into the snapshot.
	snap := &modelv1.WirelessSnapshot{
		Radios: []*modelv1.RadioState{{Index: 1, Up: true, Channel: 6}},
		Config: &modelv1.WirelessConfig{Country: "DE", Wlans: []*modelv1.WlanConfig{
			{Radio: 1, Id: "a", Ssid: "Home", Security: modelv1.WlanSecurity_WLAN_SECURITY_WPA2_PSK, Passphrase: leaked},
			{Radio: 2, Id: "a", Ssid: "Home", Security: modelv1.WlanSecurity_WLAN_SECURITY_WPA2_PSK, Passphrase: leaked},
		}},
	}
	e.rt.units = []core.UnitStatus{{
		ID: "ap/1", Name: "ap", Model: "UAL6", Kind: core.KindWireless,
		WirelessInfo: &modelv1.WirelessInfo{Radios: []*modelv1.RadioInfo{{Index: 1, Name: "radio0"}}},
		Wireless:     snap,
		// A wireless unit has none of the switch fields. These stay out even if set.
		SwitchInfo: &modelv1.SwitchInfo{PortCount: 8}, Snapshot: &modelv1.SwitchSnapshot{},
	}, {
		ID: "sw/1", Name: "sw", Model: "US8", Kind: core.KindSwitch,
		SwitchInfo: &modelv1.SwitchInfo{PortCount: 8}, PortMap: class.PortMap{Uplink: 1},
		WirelessInfo: &modelv1.WirelessInfo{}, Wireless: &modelv1.WirelessSnapshot{},
	}}
	c := e.login("admin")

	l, err := c.units.ListUnits(e.ctx, connect.NewRequest(&adminv1.ListUnitsRequest{}))
	if err != nil || len(l.Msg.Units) != 2 {
		t.Fatalf("%v %v", l, err)
	}
	ap, sw := l.Msg.Units[0], l.Msg.Units[1]
	if ap.Kind != adminv1.UnitKind_UNIT_KIND_ACCESS_POINT || ap.SwitchInfo != nil || ap.Snapshot != nil || ap.PortMap != nil ||
		len(ap.WirelessInfo.GetRadios()) != 1 || ap.Wireless.GetConfig().GetCountry() != "DE" || len(ap.Wireless.GetConfig().GetWlans()) != 2 {
		t.Fatalf("bad access point: %v", ap)
	}
	if sw.Kind != adminv1.UnitKind_UNIT_KIND_SWITCH || sw.WirelessInfo != nil || sw.Wireless != nil || sw.SwitchInfo == nil || sw.PortMap == nil {
		t.Fatalf("bad switch: %v", sw)
	}
	for method, body := range map[string]string{"ListUnits": `{}`, "GetUnit": `{"id":"ap/1"}`} {
		out := rawUnitJSON(t, e, c, method, body)
		if !strings.Contains(out, "Home") {
			t.Fatalf("%s: no WLAN in %s", method, out)
		}
		if strings.Contains(out, leaked) || strings.Contains(out, "passphrase") {
			t.Errorf("%s shows a passphrase: %s", method, out)
		}
	}
	// The snapshot of the core is shared: it does not change.
	for _, w := range snap.GetConfig().GetWlans() {
		if w.GetPassphrase() != leaked {
			t.Error("the snapshot of the core changed")
		}
	}
}
