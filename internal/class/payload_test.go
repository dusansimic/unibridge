// SPDX-License-Identifier: BSD-2-Clause

package class

import (
	"encoding/json"
	"strings"
	"testing"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

func infoFor(n int32) *modelv1.SwitchInfo {
	info := &modelv1.SwitchInfo{PortCount: n, Caps: tplinkCaps()}
	for i := int32(1); i <= n; i++ {
		info.Ports = append(info.Ports, &modelv1.PortInfo{Index: i, Media: "GE", SpeedCapsMbps: []int32{10, 100, 1000}})
	}
	return info
}

func snapFor(n int32) *modelv1.SwitchSnapshot {
	s := &modelv1.SwitchSnapshot{Config: &modelv1.SwitchConfig{}}
	for i := int32(1); i <= n; i++ {
		s.Ports = append(s.Ports, &modelv1.PortState{
			Index: i, LinkUp: i%2 == 1, Enabled: i != 4, SpeedMbps: 1000, FullDuplex: true,
			RxPackets: uint64(100 * i), TxPackets: uint64(200 * i), RxBytes: uint64(1000 * i), TxBytes: uint64(2000 * i),
			RxErrors: uint64(i), TxErrors: 0,
		})
	}
	return s
}

// payloadJSON renders the switch fields of a payload map as stable JSON.
func payloadJSON(t *testing.T, m map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var back any
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	out, err := json.MarshalIndent(back, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(out, '\n')
}

func basePayload() map[string]any {
	return map[string]any{"mac": "02:11:22:33:44:55", "ip": "192.0.2.20"}
}

func TestFillSwitchGolden(t *testing.T) {
	withBytes := func() UnitContext {
		uc := ctx8()
		uc.Caps.ByteCounters = true
		return uc
	}
	fiveOnEight := func() UnitContext {
		uc := ctx8()
		uc.PortMap = PortMap{ProfilePorts: 8, ToDevice: map[int32]int32{1: 1, 2: 2, 3: 3, 4: 4, 5: 5}, Uplink: 1}
		return uc
	}
	lagSnap := func() *modelv1.SwitchSnapshot {
		s := snapFor(8)
		s.Config.Lags = []*modelv1.Lag{{Id: 1, Ports: []int32{2, 3}}}
		s.Config.Ports = []*modelv1.PortConfig{
			{Index: 2, Name: "Trunk A", SpeedMbps: ptr(int32(1000)), FullDuplex: ptr(true)},
			{Index: 5, Name: "Camera", SpeedMbps: ptr(int32(0))},
		}
		return s
	}
	fdbSnap := func() *modelv1.SwitchSnapshot {
		s := snapFor(8)
		s.Fdb = []*modelv1.FdbEntry{
			{Mac: "aa:bb:cc:00:00:02", Vlan: 1, Port: 3},
			{Mac: "aa:bb:cc:00:00:01", Vlan: 10, Port: 3},
			{Mac: "aa:bb:cc:00:00:03", Vlan: 1, Port: 99},
		}
		return s
	}
	fdbCtx := func() UnitContext {
		uc := ctx8()
		uc.Caps.Fdb = true
		return uc
	}
	cases := []struct {
		name string
		ctx  func() UnitContext
		info *modelv1.SwitchInfo
		snap *modelv1.SwitchSnapshot
	}{
		{"all ports no byte counters", ctx8, infoFor(8), snapFor(8)},
		{"all ports with byte counters", withBytes, infoFor(8), snapFor(8)},
		{"five port device on eight port profile", fiveOnEight, infoFor(5), snapFor(5)},
		{"nil snapshot", ctx8, infoFor(8), nil},
		{"LAG names and forced speed", ctx8, infoFor(8), lagSnap()},
		{"FDB", fdbCtx, infoFor(8), fdbSnap()},
		{"nil info", ctx8, nil, snapFor(8)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := basePayload()
			FillSwitch(m, tc.ctx(), tc.info, tc.snap)
			slug := strings.ReplaceAll(strings.ToLower(tc.name), " ", "-")
			checkGolden(t, "payload/"+slug+".json", payloadJSON(t, m))
		})
	}
}

func rowsOf(t *testing.T, m map[string]any) []map[string]any {
	t.Helper()
	rows, ok := m["port_table"].([]map[string]any)
	if !ok {
		t.Fatalf("port_table has type %T", m["port_table"])
	}
	return rows
}

func TestFillSwitchRules(t *testing.T) {
	m := basePayload()
	FillSwitch(m, ctx8(), infoFor(8), snapFor(8))
	rows := rowsOf(t, m)
	if len(rows) != 8 {
		t.Fatalf("rows = %d", len(rows))
	}
	for i, r := range rows {
		if r["port_idx"] != i+1 {
			t.Fatalf("row %d has port_idx %v", i, r["port_idx"])
		}
		// No byte counters: bytes are 0 though the snapshot has them.
		if r["rx_bytes"] != uint64(0) || r["tx_bytes"] != uint64(0) {
			t.Fatalf("port %d reports bytes %v/%v", i+1, r["rx_bytes"], r["tx_bytes"])
		}
	}
	// Port 1 up, 2 down, 4 disabled, 8 the uplink.
	if rows[0]["up"] != true || rows[0]["stp_state"] != "forwarding" || rows[0]["speed"] != 1000 {
		t.Fatalf("port 1: %v", rows[0])
	}
	if rows[1]["up"] != false || rows[1]["speed"] != 0 || rows[1]["stp_state"] != "disabled" {
		t.Fatalf("port 2: %v", rows[1])
	}
	if rows[3]["enable"] != false {
		t.Fatalf("port 4: %v", rows[3])
	}
	if rows[7]["is_uplink"] != true || rows[0]["is_uplink"] != false {
		t.Fatal("uplink flag wrong")
	}
	if m["uplink"] != "eth0" {
		t.Fatalf("uplink = %v", m["uplink"])
	}
	// udapi pair: neither is invented when m has none.
	if _, ok := m["udapi_version"]; ok {
		t.Fatal("udapi_version must not be invented")
	}
	if _, ok := m["udapi_caps"]; ok {
		t.Fatal("udapi_caps must not be invented")
	}
	caps := m["switch_caps"].(map[string]any)
	if caps["max_mirror_sessions"] != 1 || caps["vlan_caps"] != 6 || caps["feature_caps"] != 0 {
		t.Fatalf("switch_caps = %v", caps)
	}
}

func TestFillSwitchUnmappedPortsAreDown(t *testing.T) {
	uc := ctx8()
	uc.PortMap = PortMap{ProfilePorts: 8, ToDevice: map[int32]int32{1: 1, 2: 2, 3: 3, 4: 4, 5: 5}, Uplink: 1}
	m := basePayload()
	FillSwitch(m, uc, infoFor(5), snapFor(5))
	rows := rowsOf(t, m)
	for _, r := range rows[5:] {
		if r["up"] != false || r["enable"] != false || r["speed"] != 0 || r["stp_state"] != "disabled" {
			t.Fatalf("unmapped port must be down and disabled: %v", r)
		}
	}
	if r := rows[0]; r["up"] != true {
		t.Fatalf("port 1: %v", r)
	}
	if et := m["ethernet_table"].([]map[string]any); et[0]["num_port"] != 8 {
		t.Fatalf("ethernet_table = %v", et)
	}
}

func TestFillSwitchRemapsDeviceIndices(t *testing.T) {
	uc := ctx8()
	uc.PortMap = PortMap{ProfilePorts: 8, ToDevice: map[int32]int32{1: 5, 2: 6}, Uplink: 1}
	snap := &modelv1.SwitchSnapshot{Ports: []*modelv1.PortState{
		{Index: 5, LinkUp: true, Enabled: true, SpeedMbps: 100, RxPackets: 7},
		{Index: 6, LinkUp: false, Enabled: true},
		{Index: 1, LinkUp: true, Enabled: true, SpeedMbps: 1000, RxPackets: 999}, // not mapped
	}}
	m := basePayload()
	FillSwitch(m, uc, nil, snap)
	rows := rowsOf(t, m)
	if rows[0]["speed"] != 100 || rows[0]["rx_packets"] != uint64(7) || rows[1]["up"] != false {
		t.Fatalf("rows = %v %v", rows[0], rows[1])
	}
	if rows[2]["rx_packets"] != uint64(0) {
		t.Fatal("device port 1 is not mapped and must not show")
	}
	ifRows := m["if_table"].([]map[string]any)
	if ifRows[0]["speed"] != 100 || ifRows[0]["up"] != true || ifRows[0]["name"] != "eth0" {
		t.Fatalf("if_table = %v", ifRows[0])
	}
}

func TestFillSwitchKeepsDescriptorBase(t *testing.T) {
	m := basePayload()
	m["port_table"] = []map[string]any{
		{"port_idx": 1, "ifname": "eth1", "name": "Port 1", "media": "GE", "custom": "keep"},
		{"port_idx": float64(2), "ifname": "ge2", "name": "Wan", "media": "SFP+"},
	}
	m["if_table"] = []map[string]any{{"name": "eth0", "netmask": "255.255.255.0", "ip": "192.0.2.99"}}
	m["udapi_version"] = map[string]any{"version": "2.0.0"}
	FillSwitch(m, ctx8(), nil, nil)
	rows := rowsOf(t, m)
	if rows[0]["custom"] != "keep" || rows[0]["ifname"] != "eth1" {
		t.Fatalf("base lost: %v", rows[0])
	}
	if rows[1]["ifname"] != "ge2" || rows[1]["name"] != "Wan" || rows[1]["media"] != "SFP+" {
		t.Fatalf("base lost: %v", rows[1])
	}
	if rows[2]["ifname"] != "eth3" || rows[2]["name"] != "Port 3" || rows[2]["media"] != "GE" {
		t.Fatalf("defaults wrong: %v", rows[2])
	}
	ifRows := m["if_table"].([]map[string]any)
	if ifRows[0]["netmask"] != "255.255.255.0" || ifRows[0]["ip"] != "192.0.2.99" || ifRows[0]["up"] != false {
		t.Fatalf("if_table = %v", ifRows[0])
	}
	if m["udapi_caps"] != 0 {
		t.Fatalf("udapi_caps must pair with udapi_version: %v", m["udapi_caps"])
	}
	// []any input is accepted too.
	m2 := basePayload()
	m2["port_table"] = []any{map[string]any{"port_idx": int64(1), "ifname": "x1"}, "junk"}
	FillSwitch(m2, ctx8(), nil, nil)
	if rowsOf(t, m2)[0]["ifname"] != "x1" {
		t.Fatal("[]any base ignored")
	}
}

func TestFillSwitchUdapiPairing(t *testing.T) {
	m := basePayload()
	m["udapi_caps"] = 5
	FillSwitch(m, ctx8(), nil, nil)
	if _, ok := m["udapi_caps"]; ok {
		t.Fatal("a bare udapi_caps must be removed")
	}
	m = basePayload()
	m["udapi_version"] = map[string]any{"version": "2.0.0"}
	m["udapi_caps"] = 5
	FillSwitch(m, ctx8(), nil, nil)
	if m["udapi_caps"] != 5 {
		t.Fatal("a pair must stay")
	}
	FillSwitch(nil, ctx8(), nil, nil) // must not panic
}

func TestFillSwitchPortNamesAndAutoneg(t *testing.T) {
	snap := snapFor(8)
	snap.Config.Ports = []*modelv1.PortConfig{{Index: 2, Name: "Named", SpeedMbps: ptr(int32(100))}}
	m := basePayload()
	FillSwitch(m, ctx8(), infoFor(8), snap)
	r := rowsOf(t, m)[1]
	if r["name"] != "Named" || r["autoneg"] != false {
		t.Fatalf("port 2: %v", r)
	}
	uc := ctx8()
	uc.Caps.PortNames = false
	m = basePayload()
	FillSwitch(m, uc, infoFor(8), snap)
	if rowsOf(t, m)[1]["name"] != "Port 2" {
		t.Fatal("names are used only when the device supports them")
	}
}

func TestSpeedCaps(t *testing.T) {
	if speedCaps(nil) != 0 || speedCaps([]int32{7}) != 0 {
		t.Fatal("no known speed, no caps")
	}
	got := speedCaps([]int32{10, 100, 1000, 2500, 5000, 10000})
	want := 2 | 8 | 32 | 64 | 128 | 256 | 1048576
	if got != want {
		t.Fatalf("speedCaps = %d, want %d", got, want)
	}
}

func TestSwitchCaps(t *testing.T) {
	c := switchCaps(&modelv1.Capabilities{Lacp: true, IgmpGlobal: true, Vlan_8021Q: true, Mirror: true, LagStatic: true})
	if c["feature_caps"] != swCapLACP|swCapIGMPSnooping || c["vlan_caps"] != 6 || c["max_aggregate_sessions"] != 2 {
		t.Fatalf("caps = %v", c)
	}
	c = switchCaps(nil)
	if c["feature_caps"] != 0 || c["vlan_caps"] != 0 || c["max_mirror_sessions"] != 0 || c["max_aggregate_sessions"] != 0 {
		t.Fatalf("caps = %v", c)
	}
}

func TestCommitErrorsValue(t *testing.T) {
	if CommitErrorsValue(nil) != nil || CommitErrorsValue([]CommitError{}) != nil {
		t.Fatal("no errors, nil value")
	}
	v := CommitErrorsValue([]CommitError{{Key: "switch.stp.status", Message: "not supported"}, {Key: "b", Message: "m"}})
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"key":"switch.stp.status","message":"not supported"},{"key":"b","message":"m"}]`
	if string(b) != want {
		t.Fatalf("got %s", b)
	}
}
