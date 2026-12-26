// SPDX-License-Identifier: BSD-2-Clause

package mikrotik

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/drivertest"
	"github.com/dusansimic/unibridge/internal/driver/mikrotik/mikrotiktest"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// layout starts a fake with the default layout.
func layout(t *testing.T, opts ...mikrotiktest.Option) *mikrotiktest.Device {
	t.Helper()
	d := mikrotiktest.Start(t, opts...)
	d.DefaultLayout()
	return d
}

// config is the target config of a fake. Port 1 is protected.
func config(d *mikrotiktest.Device) driver.TargetConfig {
	return driver.TargetConfig{
		Name: "lab", Driver: Name, Address: d.URL(), Username: d.Username, Password: d.Password,
		Options: map[string]string{}, ProtectedPorts: []int32{1},
	}
}

func open(t *testing.T, cfg driver.TargetConfig) *Target {
	t.Helper()
	tg, err := Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tg.Close() })
	return tg.(*Target)
}

// port is a desired port. A PVID of 0 leaves the PVID unmanaged.
func port(n, pvid int32, untagged, tagged []int32) *modelv1.PortConfig {
	pc := &modelv1.PortConfig{Index: n, Untagged: untagged, Tagged: tagged}
	if pvid != 0 {
		pc.Pvid = proto.Int32(pvid)
	}
	return pc
}

func ids(v ...int32) []int32 { return v }

func desired(vlans []int32, ports ...*modelv1.PortConfig) *modelv1.SwitchConfig {
	cfg := &modelv1.SwitchConfig{Ports: ports}
	for _, v := range vlans {
		cfg.Vlans = append(cfg.Vlans, &modelv1.Vlan{Id: v})
	}
	return cfg
}

func plan(t *testing.T, tg *Target, des *modelv1.SwitchConfig) *modelv1.SwitchPlan {
	t.Helper()
	p, err := tg.PlanPorts(t.Context(), 1, des)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func apply(t *testing.T, tg *Target, p *modelv1.SwitchPlan) *modelv1.ApplyResult {
	t.Helper()
	res, err := tg.ApplyPorts(t.Context(), 1, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.GetResults()) != len(p.GetChanges()) {
		t.Fatalf("%d results for %d changes", len(res.GetResults()), len(p.GetChanges()))
	}
	return res
}

// describeChange is a change as one line, for example "PORT_PVID 3".
func describeChange(c *modelv1.Change) string {
	s := strings.TrimPrefix(c.GetKind().String(), "CHANGE_KIND_")
	if c.GetPort() != 0 {
		return s + " port " + itoa(c.GetPort())
	}
	return s + " vlan " + itoa(c.GetVlan())
}

func itoa(v int32) string { return strconv.Itoa(int(v)) }

// errorsOf maps each failed change to its error.
func errorsOf(p *modelv1.SwitchPlan, res *modelv1.ApplyResult) map[string]string {
	out := map[string]string{}
	for i, r := range res.GetResults() {
		if !r.GetOk() {
			out[describeChange(p.GetChanges()[i])] = r.GetError()
		}
	}
	return out
}

func wantAllOK(t *testing.T, p *modelv1.SwitchPlan, res *modelv1.ApplyResult) {
	t.Helper()
	if failed := errorsOf(p, res); len(failed) != 0 {
		t.Fatalf("failed changes: %v", failed)
	}
}

func wantRow(t *testing.T, d *mikrotiktest.Device, vlan int, tagged, untagged string) {
	t.Helper()
	r, ok := d.Row(vlan)
	if !ok {
		t.Fatalf("no VLAN table entry %d", vlan)
	}
	if got, gotU := strings.Join(r.Tagged, ","), strings.Join(r.Untagged, ","); got != tagged || gotU != untagged {
		t.Fatalf("VLAN %d: tagged %q untagged %q, want %q and %q", vlan, got, gotU, tagged, untagged)
	}
}

func wantPort(t *testing.T, d *mikrotiktest.Device, name string, pvid int, frameTypes string) {
	t.Helper()
	p, ok := d.Port(name)
	if !ok || p.PVID != pvid || p.FrameTypes != frameTypes || !p.IngressFiltering {
		t.Fatalf("%s: %+v, want pvid %d, %s and ingress filtering", name, p, pvid, frameTypes)
	}
}

func TestConformance(t *testing.T) {
	drivertest.Run(t, open(t, config(layout(t))))
}

func TestDescribeAndCollect(t *testing.T) {
	d := mikrotiktest.Start(t, mikrotiktest.WithPorts(10))
	d.AddEthernet("sfp-sfpplus1")
	d.DefaultLayout()
	d.SetSupported("ether2", "100M-baseT-full,1G-baseT-half,1G-baseT-full,2.5G-baseT")
	d.SetRate("ether2", "2.5Gbps", true)
	d.SetRate("ether3", "100Mbps", false)
	d.SetLink("ether3", false)
	d.SetCounters("ether2", mikrotiktest.Counters{
		RxBytes: 1, TxBytes: 2, RxPackets: 3, TxPackets: 4, RxErrors: 5, TxErrors: 1 << 40,
	})
	d.Must("PUT", menuRow, map[string]string{"bridge": "bridge", "vlan-ids": "10", "tagged": "ether2", "comment": "iot"})
	d.Patch(menuPort, "interface", "ether4", map[string]string{"pvid": "20"})
	tg := open(t, config(d))

	info, err := tg.Describe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if info.GetVendor() != "MikroTik" || info.GetModel() != "CHR" || !strings.HasPrefix(info.GetFirmware(), "7.25.3") ||
		info.GetMac() != "00:00:5e:00:53:01" || len(info.GetUnits()) != 1 || info.GetUnits()[0].GetIndex() != 1 {
		t.Fatalf("info %v", info)
	}
	sw, err := tg.SwitchInfo(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if sw.GetPortCount() != 11 || sw.GetCaps().GetMgmtVlan() || !sw.GetCaps().GetByteCounters() || !sw.GetCaps().GetPortNoVlan() || !sw.GetCaps().GetPortTaggedOnly() || sw.GetCaps().GetVlanMax() != 4094 {
		t.Fatalf("switch info %v", sw)
	}
	p2, p11 := sw.GetPorts()[1], sw.GetPorts()[10]
	if sw.GetPorts()[9].GetName() != "ether10" || p2.GetMedia() != "GE" || p11.GetName() != "sfp-sfpplus1" || p11.GetMedia() != "SFP+" {
		t.Fatalf("ports %v", sw.GetPorts())
	}
	if !slices.Equal(p2.GetSpeedCapsMbps(), []int32{100, 1000, 2500}) || len(p11.GetSpeedCapsMbps()) != 0 {
		t.Fatalf("speed caps %v %v", p2.GetSpeedCapsMbps(), p11.GetSpeedCapsMbps())
	}

	snap, err := tg.CollectPorts(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	s2, s3 := snap.GetPorts()[1], snap.GetPorts()[2]
	if !s2.GetLinkUp() || s2.GetSpeedMbps() != 2500 || !s2.GetFullDuplex() || s2.GetRxBytes() != 1 || s2.GetTxBytes() != 2 ||
		s2.GetRxPackets() != 3 || s2.GetTxPackets() != 4 || s2.GetRxErrors() != 5 || s2.GetTxErrors() != 1<<40 {
		t.Fatalf("port 2 %v", s2)
	}
	if s3.GetLinkUp() || s3.GetSpeedMbps() != 0 || !s3.GetEnabled() {
		t.Fatalf("port 3 %v", s3)
	}
	var vlans []string
	for _, v := range snap.GetConfig().GetVlans() {
		vlans = append(vlans, itoa(v.GetId())+v.GetName())
	}
	if !slices.Equal(vlans, []string{"1", "10iot", "20", "99"}) {
		t.Fatalf("VLANs %v", vlans)
	}
	ports := snap.GetConfig().GetPorts()
	if !slices.Equal(ports[1].GetTagged(), ids(10)) || !slices.Equal(ports[1].GetUntagged(), ids(1)) || ports[1].GetPvid() != 1 {
		t.Fatalf("port 2 config %v", ports[1])
	}
	if !slices.Equal(ports[3].GetUntagged(), ids(20)) || ports[3].GetPvid() != 20 {
		t.Fatalf("port 4 config %v", ports[3])
	}
	if len(d.Writes()) != 0 {
		t.Fatalf("writes %v", d.Writes())
	}
}

// The monitor command takes IDs: RouterOS reads the name "1" as a position.
func TestOddInterfaceNames(t *testing.T) {
	d := layout(t)
	for name, tc := range map[string]struct{ to, rate string }{"ether2": {"1", "100Mbps"}, "ether3": {"a b", "2.5Gbps"}} {
		d.SetRate(name, tc.rate, true)
		d.SetSupported(name, strings.TrimSuffix(tc.rate, "bps")+"-baseT-full")
		d.Patch(menuEthernet, "name", name, map[string]string{"name": tc.to})
	}
	tg := open(t, config(d))
	sw, err := tg.SwitchInfo(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := tg.CollectPorts(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range map[int]int32{0: 0, 1: 100, 2: 2500} {
		caps := sw.GetPorts()[i].GetSpeedCapsMbps()
		if got := snap.GetPorts()[i].GetSpeedMbps(); got != want || (want != 0 && !slices.Equal(caps, ids(want))) {
			t.Errorf("port %d: speed %d and caps %v, want %d", i+1, got, caps, want)
		}
	}
}

// change is the usual push: VLANs 10 and 20, VLAN 30 is removed, port 5 is disabled.
func change() *modelv1.SwitchConfig {
	disabled := port(5, 0, nil, nil)
	disabled.Enabled = proto.Bool(false)
	return desired(ids(1, 10, 20),
		port(2, 10, ids(10), ids(20)),
		port(3, 1, ids(1), ids(10, 20)),
		port(4, 0, nil, ids(10)),
		disabled,
	)
}

// with30 adds the VLAN 30 that change removes.
func with30(t *testing.T) *mikrotiktest.Device {
	t.Helper()
	d := layout(t)
	d.Must("PUT", menuRow, map[string]string{"bridge": "bridge", "vlan-ids": "30", "tagged": "ether2"})
	return d
}

func TestApply(t *testing.T) {
	d := with30(t)
	tg := open(t, config(d))
	p := plan(t, tg, change())
	if len(d.Writes()) != 0 {
		t.Fatalf("plan wrote %v", d.Writes())
	}
	var got []string
	for _, c := range p.GetChanges() {
		got = append(got, describeChange(c))
	}
	want := []string{
		"VLAN_CREATE vlan 10", "VLAN_CREATE vlan 20", "PORT_PVID port 2", "PORT_MEMBERSHIP port 2",
		"PORT_MEMBERSHIP port 3", "PORT_MEMBERSHIP port 4", "PORT_ENABLE port 5", "VLAN_DELETE vlan 30",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("changes %v", got)
	}

	wantAllOK(t, p, apply(t, tg, p))
	wantRow(t, d, 10, "ether3,ether4", "") // ether2 has VLAN 10 from its PVID
	wantRow(t, d, 20, "ether2,ether3", "")
	wantRow(t, d, 99, "bridge,ether1", "")
	if _, ok := d.Row(30); ok {
		t.Fatal("VLAN 30 is not deleted")
	}
	wantPort(t, d, "ether2", 10, admitAll)
	wantPort(t, d, "ether3", 1, admitAll)
	wantPort(t, d, "ether4", 1, admitTagged)
	if p5, _ := d.Port("ether5"); !p5.Disabled {
		t.Fatal("port 5 is not disabled")
	}
	writes := d.Writes()
	if last := writes[len(writes)-1]; !strings.HasPrefix(last, "DELETE interface/bridge/vlan/*") {
		t.Fatalf("the delete must be last: %v", writes)
	}

	d.ResetWrites()
	wantAllOK(t, p, apply(t, tg, p))
	if len(d.Writes()) != 0 {
		t.Fatalf("the second apply wrote %v", d.Writes())
	}
	if again := plan(t, tg, change()); len(again.GetChanges()) != 0 {
		t.Fatalf("second plan %v", again.GetChanges())
	}
	empty := plan(t, tg, change())
	if res := apply(t, tg, empty); len(res.GetResults()) != 0 || len(d.Writes()) != 0 {
		t.Fatalf("empty plan: %v %v", res, d.Writes())
	}
}

func TestSeveralUntaggedAndPVID(t *testing.T) {
	d := layout(t)
	tg := open(t, config(d))
	p := plan(t, tg, desired(ids(1, 20), port(2, 1, ids(1, 20), nil)))
	wantAllOK(t, p, apply(t, tg, p))
	wantRow(t, d, 20, "", "ether2")

	// Only the PVID changes. VLAN 1 stays untagged, so it needs a static entry now.
	p = plan(t, tg, desired(ids(1, 20), port(2, 20, ids(1, 20), nil)))
	if len(p.GetChanges()) != 1 || p.GetChanges()[0].GetKind() != portPVID {
		t.Fatalf("changes %v", p.GetChanges())
	}
	wantAllOK(t, p, apply(t, tg, p))
	wantPort(t, d, "ether2", 20, admitAll)
	wantRow(t, d, 1, "", "ether2")
	wantRow(t, d, 20, "", "ether2")
}

func TestSettingsThatDoNotFit(t *testing.T) {
	d := layout(t)
	d.Must("PUT", menuRow, map[string]string{"bridge": "bridge", "vlan-ids": "10", "tagged": "ether2,ether3"})
	d.Patch(menuPort, "interface", "ether2", map[string]string{"ingress-filtering": "false"})
	d.Patch(menuPort, "interface", "ether3", map[string]string{"frame-types": admitUntagged})
	tg := open(t, config(d))
	des := desired(ids(1, 10), port(2, 1, ids(1), ids(10)), port(3, 1, ids(1), ids(10)))
	p := plan(t, tg, des)
	var got []string
	for _, c := range p.GetChanges() {
		got = append(got, describeChange(c)+": "+c.GetOldValue()+" -> "+c.GetNewValue())
	}
	want := []string{
		"PORT_MEMBERSHIP port 2: U:1 T:10 ingress-filtering=no -> U:1 T:10 ingress-filtering=yes",
		"PORT_MEMBERSHIP port 3: U:1 frame-types=" + admitUntagged + " -> U:1 T:10 frame-types=admit-all",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("changes %q", got)
	}
	wantAllOK(t, p, apply(t, tg, p))
	wantPort(t, d, "ether2", 1, admitAll)
	wantPort(t, d, "ether3", 1, admitAll)
	if again := plan(t, tg, des); len(again.GetChanges()) != 0 {
		t.Fatalf("second plan %v", again.GetChanges())
	}
}

// The PVID of a port without untagged VLANs does not matter, so a change of it is allowed.
func TestPVIDOfTaggedOnlyPort(t *testing.T) {
	d := layout(t)
	d.Must("PUT", menuRow, map[string]string{"bridge": "bridge", "vlan-ids": "10", "tagged": "ether2"})
	d.Patch(menuPort, "interface", "ether2", map[string]string{"frame-types": admitTagged})
	tg := open(t, config(d))
	p := plan(t, tg, desired(ids(1, 10), port(2, 10, nil, ids(10))))
	wantAllOK(t, p, apply(t, tg, p))
	wantPort(t, d, "ether2", 10, admitTagged)
}

// A push without VLANs says nothing about the native VLAN, so "Allow All" must not remove it.
func TestAllowAllWithoutTable(t *testing.T) {
	d := layout(t)
	tg := open(t, config(d))
	if p := plan(t, tg, desired(nil, &modelv1.PortConfig{Index: 2, TagAll: true})); len(p.GetChanges()) != 0 {
		t.Fatalf("changes %v", p.GetChanges())
	}
	all := port(2, 1, ids(1), nil)
	all.TagAll = true
	p := plan(t, tg, desired(nil, all))
	if len(p.GetChanges()) != 1 || p.GetChanges()[0].GetNewValue() != "U:1 T:99" {
		t.Fatalf("changes %v", p.GetChanges())
	}
}

// Without ingress filtering, a port in no VLAN still lets tagged frames in. So its VLANs are not known.
func TestCollectNoVLAN(t *testing.T) {
	d := layout(t)
	d.Patch(menuPort, "interface", "ether2", map[string]string{"frame-types": admitTagged})
	d.Patch(menuPort, "interface", "ether3", map[string]string{"frame-types": admitTagged, "ingress-filtering": "false"})
	snap, err := open(t, config(d)).CollectPorts(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	for i, noVLAN := range map[int]bool{0: false, 1: true, 2: false} {
		pc := snap.GetConfig().GetPorts()[i]
		if pc.GetNoVlan() != noVLAN || (pc.Pvid != nil) != (i == 0) {
			t.Errorf("port %d: %v", i+1, pc)
		}
	}
}

// A change of the frame-types can let a blocked VLAN work. The texts of each membership change must show that to the
// safety gate, also when other VLANs change in the same push.
func TestMembershipTexts(t *testing.T) {
	const untaggedOnly = " frame-types=" + admitUntagged
	for name, tc := range map[string]struct {
		frameTypes, ingress string
		rows                map[string]map[string]string // VLAN to the lists that have ether2
		want                *modelv1.PortConfig
		old, new            string
	}{
		"blocked tagged VLAN starts to work": {
			frameTypes: admitUntagged,
			rows:       map[string]map[string]string{"10": {"tagged": "ether2"}, "99": {"tagged": "bridge,ether1,ether2"}},
			want:       port(2, 1, ids(1), ids(20, 99)),
			old:        "U:1 T:10" + untaggedOnly, new: "U:1 T:20,99 frame-types=admit-all",
		},
		"blocked untagged VLAN starts to work": {
			frameTypes: admitTagged,
			rows:       map[string]map[string]string{"10": {"untagged": "ether2"}, "99": {"tagged": "bridge,ether1,ether2"}},
			want:       port(2, 1, ids(1, 10), ids(20, 99)),
			old:        "T:99 frame-types=" + admitTagged, new: "U:1,10 T:20,99 frame-types=admit-all",
		},
		"blocked VLAN moves to the other mode": {
			frameTypes: admitUntagged,
			rows:       map[string]map[string]string{"99": {"tagged": "bridge,ether1,ether2"}},
			want:       port(2, 99, ids(99), nil),
			old:        "U:1 T:99", new: "U:99",
		},
		"ingress filtering and a new VLAN": {
			ingress: "false", want: port(2, 1, ids(1), ids(20)),
			old: "U:1 ingress-filtering=no", new: "U:1 T:20 ingress-filtering=yes",
		},
		"no VLAN": {
			rows: map[string]map[string]string{"10": {"tagged": "ether2"}},
			want: &modelv1.PortConfig{Index: 2, NoVlan: true},
			old:  "U:1 T:10 frame-types=admit-all", new: "none frame-types=" + admitTagged,
		},
		"no VLAN, only the ingress filtering differs": {
			frameTypes: admitTagged, ingress: "false", want: &modelv1.PortConfig{Index: 2, NoVlan: true},
			old: "none ingress-filtering=no", new: "none ingress-filtering=yes",
		},
		"settings fit": {want: port(2, 1, ids(1), ids(20)), old: "U:1", new: "U:1 T:20"},
	} {
		t.Run(name, func(t *testing.T) {
			d := layout(t)
			for vlan, lists := range tc.rows {
				if r, ok := d.Row(atoi(vlan)); ok {
					d.Must("PATCH", menuRow+"/"+r.ID, lists)
					continue
				}
				body := map[string]string{"bridge": "bridge", "vlan-ids": vlan}
				maps.Copy(body, lists)
				d.Must("PUT", menuRow, body)
			}
			if tc.frameTypes != "" {
				d.Patch(menuPort, "interface", "ether2", map[string]string{"frame-types": tc.frameTypes})
			}
			if tc.ingress != "" {
				d.Patch(menuPort, "interface", "ether2", map[string]string{"ingress-filtering": tc.ingress})
			}
			tg := open(t, config(d))
			p := plan(t, tg, desired(ids(1, 10, 20, 99), tc.want))
			var got []string
			for _, c := range p.GetChanges() {
				if c.GetKind() == portVLANs {
					got = append(got, c.GetOldValue()+" -> "+c.GetNewValue())
				}
			}
			if want := []string{tc.old + " -> " + tc.new}; !slices.Equal(got, want) {
				t.Fatalf("membership changes %q, want %q", got, want)
			}
			wantAllOK(t, p, apply(t, tg, p))
		})
	}
}

// A plan with only a PVID change shows no other setting, so the apply must not let more frames in.
func TestPVIDChangeKeepsSettings(t *testing.T) {
	setup := func(t *testing.T, frameTypes string) (*mikrotiktest.Device, *Target, *modelv1.SwitchPlan) {
		t.Helper()
		d := layout(t)
		d.Must("PUT", menuRow, map[string]string{"bridge": "bridge", "vlan-ids": "10", "tagged": "ether2"})
		d.Must("PUT", menuRow, map[string]string{"bridge": "bridge", "vlan-ids": "20", "untagged": "ether2"})
		d.Patch(menuPort, "interface", "ether2", map[string]string{"frame-types": frameTypes, "ingress-filtering": "false"})
		tg := open(t, config(d))
		p := plan(t, tg, desired(ids(1, 10, 20), port(2, 20, nil, nil)))
		if len(p.GetChanges()) != 1 || p.GetChanges()[0].GetKind() != portPVID {
			t.Fatalf("changes %v", p.GetChanges())
		}
		return d, tg, p
	}
	t.Run("untagged only", func(t *testing.T) {
		d, tg, p := setup(t, admitUntagged)
		wantAllOK(t, p, apply(t, tg, p))
		if got, _ := d.Port("ether2"); got.PVID != 20 || got.FrameTypes != admitUntagged || got.IngressFiltering {
			t.Fatalf("ether2: %+v", got)
		}
	})
	t.Run("tagged only", func(t *testing.T) {
		d, tg, p := setup(t, admitTagged)
		d.ResetWrites()
		failed := errorsOf(p, apply(t, tg, p))
		if !strings.Contains(failed["PORT_PVID port 2"], "refused: ") || !strings.Contains(failed["PORT_PVID port 2"], "frame-types") {
			t.Fatalf("failed changes %v", failed)
		}
		if len(d.Writes()) != 0 {
			t.Fatalf("writes %v", d.Writes())
		}
	})
}

// meanwhile runs change once during the next apply, after the first reading of the VLAN table: at the read of the
// VLAN interfaces, which comes after it.
func meanwhile(t *testing.T, d *mikrotiktest.Device, method, path string, body map[string]string) {
	t.Helper()
	var once sync.Once
	d.OnRequest(func(r mikrotiktest.Request) *mikrotiktest.Fault {
		if r.Path == menuVLANIf {
			once.Do(func() {
				if _, err := d.Do(method, path, body); err != nil {
					t.Error(err)
				}
			})
		}
		return nil
	})
}

// A PATCH replaces the whole list of a VLAN table entry, so a change by hand during an apply must be seen.
func TestHandChangeDuringApply(t *testing.T) {
	row := func(vlan, tagged string) map[string]string {
		return map[string]string{"bridge": "bridge", "vlan-ids": vlan, "tagged": tagged}
	}
	// add puts port 2 into VLAN 20.
	add := desired(ids(1, 20), port(2, 1, ids(1), ids(20)))
	setup := func(t *testing.T, vlan, tagged string) (*mikrotiktest.Device, *Target, string) {
		t.Helper()
		d := layout(t)
		id := d.Must("PUT", menuRow, row(vlan, tagged))
		return d, open(t, config(d)), menuRow + "/" + id
	}

	t.Run("the uplink joins a row before the PATCH", func(t *testing.T) {
		d, tg, path := setup(t, "20", "ether5")
		p := plan(t, tg, add)
		meanwhile(t, d, "PATCH", path, map[string]string{"tagged": "ether5,ether1"})
		wantAllOK(t, p, apply(t, tg, p))
		wantRow(t, d, 20, "ether5,ether1,ether2", "")
	})
	t.Run("a row appears before the PUT", func(t *testing.T) {
		d := layout(t)
		tg := open(t, config(d))
		p := plan(t, tg, add)
		meanwhile(t, d, "PUT", menuRow, row("20", "ether1"))
		wantAllOK(t, p, apply(t, tg, p))
		wantRow(t, d, 20, "ether1,ether2", "")
	})
	t.Run("a row disappears before the PATCH", func(t *testing.T) {
		d, tg, path := setup(t, "20", "ether5")
		p := plan(t, tg, add)
		meanwhile(t, d, "DELETE", path, nil)
		wantAllOK(t, p, apply(t, tg, p))
		wantRow(t, d, 20, "ether2", "")
	})
	t.Run("the uplink joins a row before the DELETE", func(t *testing.T) {
		d, tg, path := setup(t, "30", "ether2")
		p := plan(t, tg, desired(ids(1), port(2, 1, ids(1), nil)))
		meanwhile(t, d, "PATCH", path, map[string]string{"tagged": "ether2,ether1"})
		failed := errorsOf(p, apply(t, tg, p))
		if want := "refused: VLAN 30 has protected ports as members: ether1"; len(failed) != 1 || failed["VLAN_DELETE vlan 30"] != want {
			t.Fatalf("failed changes %v", failed)
		}
		wantRow(t, d, 30, "ether1", "")
	})
	t.Run("the second read fails", func(t *testing.T) {
		d := layout(t)
		tg := open(t, config(d))
		p := plan(t, tg, add)
		var reads atomic.Int32
		d.OnRequest(func(r mikrotiktest.Request) *mikrotiktest.Fault {
			if r.Method == "GET" && r.Path == menuRow && reads.Add(1) == 2 {
				return &mikrotiktest.Fault{Status: 500, Detail: "busy"}
			}
			return nil
		})
		failed := errorsOf(p, apply(t, tg, p))
		if !strings.Contains(failed["PORT_MEMBERSHIP port 2"], "read the VLAN table again") {
			t.Fatalf("failed changes %v", failed)
		}
		if len(d.Writes()) != 0 {
			t.Fatalf("writes %v", d.Writes())
		}
	})
}

// A port that fails keeps its old VLANs. The other ports of the same row still leave it.
func TestRemovalAfterFailedPort(t *testing.T) {
	d := layout(t)
	d.Must("PUT", menuRow, map[string]string{"bridge": "bridge", "vlan-ids": "30", "tagged": "ether2,ether3"})
	tg := open(t, config(d))
	p := plan(t, tg, desired(ids(1, 20), port(2, 20, ids(20), nil), port(3, 20, ids(20), nil)))
	ether2 := menuPort + "/" + d.ID(menuPort, "interface", "ether2")
	d.OnRequest(func(r mikrotiktest.Request) *mikrotiktest.Fault {
		if r.Method == "PATCH" && r.Path == ether2 {
			return &mikrotiktest.Fault{Status: 500, Detail: "failure"}
		}
		return nil
	})
	failed := errorsOf(p, apply(t, tg, p))
	for name, want := range map[string]string{
		"PORT_PVID port 2":       "configure the bridge port 2",
		"PORT_MEMBERSHIP port 2": "configure the bridge port 2",
		"VLAN_DELETE vlan 30":    "skipped, an earlier step failed",
	} {
		if !strings.Contains(failed[name], want) {
			t.Errorf("%s: %q, want %q", name, failed[name], want)
		}
	}
	if len(failed) != 3 {
		t.Errorf("failed changes %v", failed)
	}
	wantRow(t, d, 30, "ether2", "")
}

// A VLAN that only a PVID keeps gets a static entry, else it goes away with the last port.
func TestPVIDOnlyVLAN(t *testing.T) {
	d := layout(t)
	d.Patch(menuPort, "interface", "ether8", map[string]string{"pvid": "40"})
	tg := open(t, config(d))
	des := desired(ids(1, 40), port(8, 1, ids(1), nil))
	p := plan(t, tg, des)
	if describeChange(p.GetChanges()[0]) != "VLAN_CREATE vlan 40" {
		t.Fatalf("changes %v", p.GetChanges())
	}
	wantAllOK(t, p, apply(t, tg, p))
	wantRow(t, d, 40, "", "")
	if again := plan(t, tg, des); len(again.GetChanges()) != 0 {
		t.Fatalf("second plan %v", again.GetChanges())
	}
}

// bonded is a layout with the protected port 1 and a bond in the bridge. VLAN 30 has the protected port, VLAN 40 the
// bond. The ports option leaves the bond members out.
func bonded(t *testing.T) (*mikrotiktest.Device, driver.TargetConfig) {
	t.Helper()
	d := layout(t)
	for _, name := range []string{"ether7", "ether8"} {
		d.Must("DELETE", menuPort+"/"+d.ID(menuPort, "interface", name), nil)
	}
	d.Must("PUT", "interface/bonding", map[string]string{"name": "bond1", "slaves": "ether7,ether8"})
	d.Must("PUT", menuPort, map[string]string{"bridge": "bridge", "interface": "bond1"})
	d.Must("PUT", menuRow, map[string]string{"bridge": "bridge", "vlan-ids": "30", "tagged": "ether1,ether2"})
	d.Must("PUT", menuRow, map[string]string{"bridge": "bridge", "vlan-ids": "40", "tagged": "bond1"})
	cfg := config(d)
	cfg.Options["ports"] = "ether1,ether2,ether3,ether4,ether5,ether6"
	return d, cfg
}

func TestProtectedAndForeignMembers(t *testing.T) {
	d, cfg := bonded(t)
	tg := open(t, cfg)
	uplink := port(1, 30, ids(30), nil)
	uplink.Enabled = proto.Bool(false)
	// UniFi knows neither VLAN 30 nor VLAN 40, and it wants to change the uplink.
	p := plan(t, tg, desired(ids(1, 10), uplink, port(2, 10, ids(10), nil)))
	for _, c := range p.GetChanges() {
		protected := c.GetPort() == 1 || (c.GetKind() == vlanDelete && c.GetVlan() == 30)
		if slices.Contains(c.GetTags(), tagProtected) != protected {
			t.Fatalf("tags of %s: %v", describeChange(c), c.GetTags())
		}
	}

	check := func(res *modelv1.ApplyResult) {
		t.Helper()
		failed := errorsOf(p, res)
		for _, name := range []string{
			"PORT_PVID port 1", "PORT_MEMBERSHIP port 1", "PORT_ENABLE port 1", "VLAN_DELETE vlan 30", "VLAN_DELETE vlan 40",
		} {
			if !strings.HasPrefix(failed[name], "refused: ") {
				t.Fatalf("%s: %q", name, failed[name])
			}
		}
		if len(failed) != 5 {
			t.Fatalf("failed changes %v", failed)
		}
		wantRow(t, d, 30, "ether1", "") // ether2 left, the protected port stays
		wantRow(t, d, 40, "bond1", "")
		wantRow(t, d, 99, "bridge,ether1", "")
		wantPort(t, d, "ether1", 1, admitAll)
		wantPort(t, d, "bond1", 1, admitAll)
		if up, _ := d.Port("ether1"); up.Disabled {
			t.Fatal("the protected port is disabled")
		}
	}
	check(apply(t, tg, p))

	// A plan without the tags, as a wrong caller can send it, has the same result.
	for _, c := range p.GetChanges() {
		c.Tags = nil
	}
	d.ResetWrites()
	check(apply(t, tg, p))
	if len(d.Writes()) != 0 {
		t.Fatalf("writes %v", d.Writes())
	}
}

func TestRefusals(t *testing.T) {
	d := layout(t)
	d.Must("DELETE", menuPort+"/"+d.ID(menuPort, "interface", "ether8"), nil)
	d.Must("PUT", menuRow, map[string]string{"bridge": "bridge", "vlan-ids": "30", "tagged": "ether2"})
	cfg := config(d)
	cfg.ProtectedPorts = ids(1, 8)
	tg := open(t, cfg)

	// PVID not untagged, a port outside the bridge (hand-made), a VLAN that keeps a port, speed.
	p := plan(t, tg, desired(ids(1, 10, 30), port(2, 20, ids(10), nil)))
	p.Changes = append(
		p.Changes,
		&modelv1.Change{Kind: portPVID, Port: 8},
		&modelv1.Change{Kind: vlanDelete, Vlan: 30},
		&modelv1.Change{Kind: vlanDelete, Vlan: 99},
		&modelv1.Change{Kind: vlanDelete, Vlan: 1},
		&modelv1.Change{Kind: modelv1.ChangeKind_CHANGE_KIND_PORT_SPEED, Port: 2},
		&modelv1.Change{Kind: portEnable, Port: 50},
	)
	d.ResetWrites()
	failed := errorsOf(p, apply(t, tg, p))
	for name, want := range map[string]string{
		"PORT_PVID port 2":       "not an untagged VLAN",
		"PORT_MEMBERSHIP port 2": "not an untagged VLAN",
		"PORT_PVID port 8":       "protected",
		"VLAN_DELETE vlan 30":    "still has members: ether2",
		"VLAN_DELETE vlan 99":    "the device itself uses",
		"VLAN_DELETE vlan 1":     "the device itself uses",
		"PORT_SPEED port 2":      "not supported by this driver",
		"PORT_ENABLE port 50":    "does not exist",
	} {
		if !strings.Contains(failed[name], want) {
			t.Errorf("%s: %q, want %q", name, failed[name], want)
		}
	}
	wantRow(t, d, 30, "ether2", "")

	for name, des := range map[string]*modelv1.SwitchConfig{
		"range":                 desired(ids(1, 4095)),
		"both":                  desired(ids(1), port(2, 1, ids(1), ids(1))),
		"tag vlan":              desired(ids(1), port(2, 1, ids(1), ids(0))),
		"no VLAN and a VLAN":    desired(ids(1), &modelv1.PortConfig{Index: 2, NoVlan: true, Tagged: ids(1)}),
		"no VLAN and a PVID":    desired(ids(1), &modelv1.PortConfig{Index: 2, NoVlan: true, Pvid: proto.Int32(1)}),
		"no VLAN and all VLANs": desired(ids(1), &modelv1.PortConfig{Index: 2, NoVlan: true, TagAll: true}),
	} {
		if _, err := tg.PlanPorts(t.Context(), 1, des); !refused(err) {
			t.Errorf("%s: want a refusal, got %v", name, err)
		}
	}

	// Core tries these again: the port number comes from the config of unibridge, and the owner can repair the layout.
	temporary := func(what string, n int32) {
		t.Helper()
		if _, err := tg.PlanPorts(t.Context(), 1, desired(ids(1), port(n, 1, ids(1), nil))); err == nil || refused(err) {
			t.Errorf("%s: want a temporary error, got %v", what, err)
		}
	}
	temporary("port that does not exist", 9)
	d.Patch(menuBridge, "name", "bridge", map[string]string{"vlan-filtering": "false"})
	temporary("layout", 2)
	d.OnRequest(func(mikrotiktest.Request) *mikrotiktest.Fault { return &mikrotiktest.Fault{Drop: true} })
	temporary("no answer", 2)
}

// refused reports whether core takes err as permanent.
func refused(err error) bool {
	_, ok := driver.Refused(err)
	return ok
}

// A port with refused VLAN changes is not enabled.
func TestNoEnableWithRefusedVLANs(t *testing.T) {
	d := layout(t)
	d.Patch(menuEthernet, "name", "ether2", map[string]string{"disabled": "true"})
	tg := open(t, config(d))
	pc := port(2, 20, ids(10), nil) // the PVID is not an untagged VLAN
	pc.Enabled = proto.Bool(true)
	p := plan(t, tg, desired(ids(1, 10, 20), pc))
	failed := errorsOf(p, apply(t, tg, p))
	if got := failed["PORT_ENABLE port 2"]; !strings.Contains(got, "port 2 is not enabled: PVID 20") {
		t.Fatalf("failed changes %v", failed)
	}
	if up, _ := d.Port("ether2"); !up.Disabled {
		t.Fatal("port 2 is enabled")
	}
}

// One request must not change several ports whose PVID is the VLAN of the entry: RouterOS then drops frames of some of
// them. testSeveralPorts shows it with frames on the VM.
func TestOneRequestForEachPVIDPort(t *testing.T) {
	d := layout(t)
	tg := open(t, config(d))
	members := func(vlan int) string { r, _ := d.Row(vlan); return strings.Join(r.Tagged, ",") }
	var steps []string
	last := map[int]string{}
	note := func() {
		for _, v := range []int{1, 20, 40} {
			if now := members(v); now != last[v] {
				steps = append(steps, strconv.Itoa(v)+":"+now)
				last[v] = now
			}
		}
	}
	note()
	steps = nil
	d.OnRequest(func(mikrotiktest.Request) *mikrotiktest.Fault { note(); return nil })
	push := func(ports ...*modelv1.PortConfig) {
		t.Helper()
		p := plan(t, tg, desired(ids(1, 10, 20, 40), ports...))
		steps = nil
		wantAllOK(t, p, apply(t, tg, p))
	}

	// The old PVID is 1.
	push(port(2, 10, ids(10), ids(1, 40)), port(3, 10, ids(10), ids(1, 40)), port(6, 10, ids(10), ids(1, 40)))
	if want := []string{"40:ether2,ether3,ether6", "1:ether2", "1:ether2,ether3", "1:ether2,ether3,ether6"}; !slices.Equal(steps, want) {
		t.Errorf("add: %v, want %v", steps, want)
	}
	// The new PVID is 1.
	push(port(2, 1, ids(1), nil), port(3, 1, ids(1), nil), port(6, 1, ids(1), nil))
	if want := []string{"1:ether3,ether6", "1:ether6", "1:", "40:"}; !slices.Equal(slices.Sorted(slices.Values(steps)), slices.Sorted(slices.Values(want))) {
		t.Errorf("remove: %v, want %v", steps, want)
	}
}

func TestFailedWrite(t *testing.T) {
	d := with30(t)
	tg := open(t, config(d))
	p := plan(t, tg, change())
	row30, _ := d.Row(30)
	d.OnRequest(func(r mikrotiktest.Request) *mikrotiktest.Fault {
		if r.Method == "PATCH" && r.Path == menuRow+"/"+row30.ID {
			return &mikrotiktest.Fault{Status: 500, Detail: "not enough permissions (9)"}
		}
		return nil
	})
	failed := errorsOf(p, apply(t, tg, p))
	if !strings.Contains(failed["PORT_MEMBERSHIP port 2"], "set members of VLAN 30") ||
		!strings.Contains(failed["PORT_MEMBERSHIP port 2"], "not enough permissions") {
		t.Fatalf("port 2: %v", failed)
	}
	if !strings.Contains(failed["VLAN_DELETE vlan 30"], "skipped, an earlier step failed") {
		t.Fatalf("delete: %v", failed)
	}
	for name := range failed {
		if !strings.HasSuffix(name, "port 2") && name != "VLAN_DELETE vlan 30" {
			t.Fatalf("an unrelated change failed: %v", failed)
		}
	}
	wantRow(t, d, 30, "ether2", "")
	wantRow(t, d, 10, "ether3,ether4", "")
	wantRow(t, d, 99, "bridge,ether1", "")
	wantPort(t, d, "ether4", 1, admitTagged)
	wantPort(t, d, "ether2", 10, admitAll) // the removal comes after the bridge port, so the port has moved

	// The create of VLAN 20 fails, before the bridge port changes: port 2 keeps its PVID.
	d = with30(t)
	tg = open(t, config(d))
	p = plan(t, tg, change())
	d.OnRequest(func(r mikrotiktest.Request) *mikrotiktest.Fault {
		if r.Method == "PUT" && strings.Contains(r.Body, `"vlan-ids":"20"`) {
			return &mikrotiktest.Fault{Status: 500, Detail: "failure"}
		}
		return nil
	})
	failed = errorsOf(p, apply(t, tg, p))
	if !strings.Contains(failed["PORT_PVID port 2"], "create VLAN 20") {
		t.Fatalf("port 2: %v", failed)
	}
	wantPort(t, d, "ether2", 1, admitAll)
	wantRow(t, d, 30, "ether2", "") // and its old VLANs
}

func TestDroppedConnection(t *testing.T) {
	d := with30(t)
	tg := open(t, config(d))
	p := plan(t, tg, change())
	ether3 := d.ID(menuPort, "interface", "ether4")
	d.OnRequest(func(r mikrotiktest.Request) *mikrotiktest.Fault {
		if r.Method == "PATCH" && r.Path == menuPort+"/"+ether3 {
			return &mikrotiktest.Fault{Drop: true}
		}
		return nil
	})
	failed := errorsOf(p, apply(t, tg, p))
	if len(failed) != 1 || !strings.Contains(failed["PORT_MEMBERSHIP port 4"], "configure the bridge port 4") {
		t.Fatalf("failed changes %v", failed)
	}
	wantPort(t, d, "ether2", 10, admitAll)
	if n := len(slices.DeleteFunc(d.Writes(), func(w string) bool { return !strings.Contains(w, ether3+" ") })); n != 1 {
		t.Fatalf("a write was sent %d times", n)
	}

	// The device goes away at the first write.
	d2 := with30(t)
	tg = open(t, config(d2))
	p = plan(t, tg, change())
	var gone atomic.Bool
	d2.OnRequest(func(r mikrotiktest.Request) *mikrotiktest.Fault {
		if r.Method == "PUT" {
			gone.Store(true)
		}
		if gone.Load() {
			return &mikrotiktest.Fault{Drop: true}
		}
		return nil
	})
	res := apply(t, tg, p)
	for _, r := range res.GetResults() {
		if r.GetOk() || r.GetError() == "" {
			t.Fatalf("result %v", r)
		}
	}
}

func TestVerifyFailure(t *testing.T) {
	d := layout(t)
	tg := open(t, config(d))
	p := plan(t, tg, desired(ids(1, 10), port(2, 10, ids(10), nil)))
	d.OnRequest(func(r mikrotiktest.Request) *mikrotiktest.Fault {
		if r.Method == "PATCH" && strings.HasPrefix(r.Path, menuPort+"/") {
			return &mikrotiktest.Fault{Ignore: true}
		}
		return nil
	})
	failed := errorsOf(p, apply(t, tg, p))
	for _, name := range []string{"PORT_PVID port 2", "PORT_MEMBERSHIP port 2"} {
		if !strings.Contains(failed[name], "not in effect") {
			t.Fatalf("%s: %v", name, failed)
		}
	}
	if len(failed) != 2 {
		t.Fatalf("failed changes %v", failed)
	}
}

func TestUnknownUnitWritesNothing(t *testing.T) {
	d := layout(t)
	tg := open(t, config(d))
	p := plan(t, tg, desired(ids(1, 10), port(2, 10, ids(10), nil)))
	if _, err := tg.ApplyPorts(t.Context(), 2, p); err == nil {
		t.Fatal("ApplyPorts accepts unit 2")
	}
	sys := &modelv1.SystemPlan{Changes: []*modelv1.Change{{Kind: modelv1.ChangeKind_CHANGE_KIND_SYSTEM_MGMT_VLAN}}}
	if _, err := tg.ApplySystem(t.Context(), 2, sys); err == nil {
		t.Fatal("ApplySystem accepts unit 2")
	}
	if len(d.Writes()) != 0 {
		t.Fatalf("writes %v", d.Writes())
	}
}

func TestSystemPlan(t *testing.T) {
	d := layout(t)
	tg := open(t, config(d))
	other := &modelv1.SystemConfig{NtpServers: []string{"pool.ntp.org"}, Timezone: "Europe/Belgrade", SyslogHosts: []string{"10.0.0.5"}}
	for _, mgmt := range []int32{0, 99} {
		other.MgmtVlan = mgmt
		p, err := tg.PlanSystem(t.Context(), 1, other)
		if err != nil || len(p.GetChanges()) != 0 {
			t.Fatalf("management VLAN %d: %v %v", mgmt, p, err)
		}
	}
	p, err := tg.PlanSystem(t.Context(), 1, &modelv1.SystemConfig{MgmtVlan: 20})
	if err != nil || len(p.GetChanges()) != 1 || p.GetChanges()[0].GetKind() != modelv1.ChangeKind_CHANGE_KIND_SYSTEM_MGMT_VLAN {
		t.Fatalf("%v %v", p, err)
	}
	res, err := tg.ApplySystem(t.Context(), 1, p)
	if err != nil || len(res.GetResults()) != 1 || res.GetResults()[0].GetOk() || res.GetResults()[0].GetError() != "not supported by this driver" {
		t.Fatalf("%v %v", res, err)
	}
	if len(d.Writes()) != 0 {
		t.Fatalf("writes %v", d.Writes())
	}
}

func TestPortNumbersAreStable(t *testing.T) {
	d := layout(t)
	tg := open(t, config(d))
	// A rename and a protected port that leaves the bridge do not move the numbers.
	d.Patch(menuEthernet, "name", "ether2", map[string]string{"name": "office"})
	d.Must("DELETE", menuPort+"/"+d.ID(menuPort, "interface", "ether1"), nil)
	sw, err := tg.SwitchInfo(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if sw.GetPorts()[0].GetName() != "ether1" || sw.GetPorts()[1].GetName() != "office" {
		t.Fatalf("ports %v", sw.GetPorts())
	}
	snap, err := tg.CollectPorts(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if p := snap.GetConfig().GetPorts()[0]; p.Pvid != nil || p.GetIndex() != 1 {
		t.Fatalf("a port outside the bridge has only the index and the state: %v", p)
	}
	d.AddEthernet("ether9")
	if _, err := tg.CollectPorts(t.Context(), 1); err == nil || !strings.Contains(err.Error(), "restart unibridge") {
		t.Fatalf("new interface: %v", err)
	}
}

func TestOpenRefuses(t *testing.T) {
	type dev = mikrotiktest.Device
	portID := func(d *dev, name string) string { return menuPort + "/" + d.ID(menuPort, "interface", name) }
	bridge := func(body map[string]string) func(*dev) {
		return func(d *dev) { d.Patch(menuBridge, "name", "bridge", body) }
	}
	row := func(body map[string]string) func(*dev) {
		return func(d *dev) {
			body["bridge"] = "bridge"
			d.Must("PUT", menuRow, body)
		}
	}
	for _, tc := range []struct {
		name  string
		setup func(*dev)
		cfg   func(*driver.TargetConfig)
		want  string
	}{
		{name: "two bridges", setup: func(d *dev) { d.Must("PUT", menuBridge, map[string]string{"name": "lan"}) }, want: "bridge, lan"},
		{name: "unknown bridge", cfg: func(c *driver.TargetConfig) { c.Options["bridge"] = "lan" }, want: `no bridge "lan"`},
		{name: "disabled bridge", setup: bridge(map[string]string{"disabled": "true"}), want: "is disabled"},
		{name: "dynamic bridge", setup: func(d *dev) { d.Force(menuBridge, "name", "bridge", "dynamic", "true") }, want: "dynamic or managed"},
		{name: "managed bridge", setup: func(d *dev) { d.Force(menuBridge, "name", "bridge", "managed", "true") }, want: "dynamic or managed"},
		{name: "no vlan filtering", setup: bridge(map[string]string{"vlan-filtering": "false"}), want: "The driver never does it"},
		{name: "ether type", setup: bridge(map[string]string{"ether-type": "0x88a8"}), want: "0x8100"},
		{name: "mvrp", setup: bridge(map[string]string{"mvrp": "true"}), want: "mvrp"},
		{name: "port outside", setup: func(d *dev) { d.Must("DELETE", portID(d, "ether2"), nil) }, want: "port 2 (ether2) is not an enabled static port"},
		{name: "disabled port", setup: func(d *dev) { d.Must("PATCH", portID(d, "ether2"), map[string]string{"disabled": "true"}) }, want: "port 2 (ether2)"},
		{name: "dynamic port", setup: func(d *dev) { d.Force(menuPort, "interface", "ether2", "dynamic", "true") }, want: "port 2 (ether2)"},
		{name: "other bridge", setup: func(d *dev) {
			d.Must("PUT", menuBridge, map[string]string{"name": "lan"})
			d.Must("PATCH", portID(d, "ether2"), map[string]string{"bridge": "lan"})
		}, cfg: func(c *driver.TargetConfig) { c.Options["bridge"] = "bridge" }, want: "port 2 (ether2)"},
		{name: "tag stacking", setup: func(d *dev) { d.Must("PATCH", portID(d, "ether2"), map[string]string{"tag-stacking": "true"}) }, want: "tag-stacking"},
		{name: "no frame types", setup: func(d *dev) { d.Force(menuPort, "interface", "ether2", "frame-types", "") }, want: "no valid pvid"},
		{name: "list as port", setup: func(d *dev) {
			d.Must("PUT", "interface/list", map[string]string{"name": "lan-ports"})
			d.Must("PUT", menuPort, map[string]string{"bridge": "bridge", "interface": "lan-ports"})
		}, want: `interface list "lan-ports"`},
		{name: "list in entry", setup: func(d *dev) {
			d.Must("PUT", "interface/list", map[string]string{"name": "lan-ports"})
			row(map[string]string{"vlan-ids": "10", "tagged": "lan-ports"})(d)
		}, want: `interface list "lan-ports"`},
		{name: "several IDs", setup: row(map[string]string{"vlan-ids": "10-12"}), want: "one entry for each VLAN"},
		{name: "disabled entry", setup: row(map[string]string{"vlan-ids": "10", "disabled": "true"}), want: "is disabled"},
		{name: "comma", setup: func(d *dev) { d.Patch(menuEthernet, "name", "ether2", map[string]string{"name": "a,b"}) }, want: "comma"},
		{name: "comma in another interface", setup: func(d *dev) {
			d.Patch(menuEthernet, "name", "ether8", map[string]string{"name": "ether1,ether3"})
		}, cfg: func(c *driver.TargetConfig) { c.Options["ports"] = "ether1,ether2" }, want: "comma"},
		{name: "bridge name", setup: bridge(map[string]string{"name": "*1"}), want: `interface name "*1"`},
		{name: "name of a foreign member", setup: func(d *dev) {
			d.Patch(menuEthernet, "name", "ether8", map[string]string{"name": "*2"})
			row(map[string]string{"vlan-ids": "10", "tagged": "*2"})(d)
		}, cfg: func(c *driver.TargetConfig) { c.Options["ports"] = "ether1,ether2" }, want: `interface name "*2"`},
		{name: "protected port", cfg: func(c *driver.TargetConfig) { c.ProtectedPorts = ids(9) }, want: "protected port 9 does not exist"},
		{name: "version", setup: func(d *dev) { d.SetVersion("6.49.1") }, want: "needs version 7"},
		{name: "unknown port", cfg: func(c *driver.TargetConfig) { c.Options["ports"] = "ether1,ether20" }, want: `no ethernet interface "ether20"`},
		{name: "duplicate port", cfg: func(c *driver.TargetConfig) { c.Options["ports"] = "ether1,ether1" }, want: "duplicate"},
		{name: "unknown option", cfg: func(c *driver.TargetConfig) { c.Options["verify"] = "false" }, want: `"verify"`},
		{name: "timeout", cfg: func(c *driver.TargetConfig) { c.Options["timeout"] = "2m" }, want: "timeout"},
		{name: "no password", cfg: func(c *driver.TargetConfig) { c.Password = "" }, want: "required"},
		{name: "wrong password", cfg: func(c *driver.TargetConfig) { c.Password = "wrong" }, want: "login refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := layout(t)
			if tc.setup != nil {
				tc.setup(d)
			}
			d.ResetWrites()
			cfg := config(d)
			if tc.cfg != nil {
				tc.cfg(&cfg)
			}
			_, err := Open(t.Context(), cfg)
			if err == nil || !strings.HasPrefix(err.Error(), "mikrotik: ") || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want %q", err, tc.want)
			}
			if len(d.Writes()) != 0 {
				t.Fatalf("writes %v", d.Writes())
			}
		})
	}
	t.Run("no bridge", func(t *testing.T) {
		if _, err := Open(t.Context(), config(mikrotiktest.Start(t))); err == nil || !strings.Contains(err.Error(), "no bridge") {
			t.Fatal(err)
		}
	})
}

// The device is not trusted: a short text must not become a large table in memory.
func TestParseVLANs(t *testing.T) {
	for text, want := range map[string][]int{
		"10": {10}, "10,5-7,6,10": {5, 6, 7, 10}, "": nil, "0": nil, "4095": nil, "7-5": nil, "1-4294967296": nil, "x": nil,
	} {
		got, err := parseVLANs(text)
		if !slices.Equal(got, want) || (err == nil) != (want != nil) {
			t.Errorf("%q: %v %v, want %v", text, got, err, want)
		}
	}
	full := strings.Repeat("1-4094,", maxVLAN-1) + "1-4094"
	if got, err := parseVLANs(full); err != nil || len(got) != maxVLAN {
		t.Errorf("%d VLANs, error %v", len(got), err)
	}
	if _, err := parseVLANs(full + ",1"); err == nil || len(err.Error()) > 200 {
		t.Errorf("too many parts: %v", err)
	}

	st := &state{bridge: "bridge", static: map[int]*vlanEntry{}}
	rows := slices.Repeat([]rowRecord{{Bridge: "bridge", VLANIDs: "1-4094", Dynamic: "true"}}, maxDynamicVLANs/maxVLAN)
	if err := st.addRows(rows); err != nil {
		t.Fatal(err)
	}
	st.dynamic = nil
	if err := st.addRows(append(rows, rows[0])); err == nil || !strings.Contains(err.Error(), "VLAN IDs") {
		t.Errorf("too many VLAN IDs in the table: %v", err)
	}
}

// A hostile table makes many VLANs, and each of them can get a delete. That must not take much time.
func TestDeletesOfHugeTable(t *testing.T) {
	st := &state{bridge: "bridge", static: map[int]*vlanEntry{}, bridged: map[string]*member{}}
	for _, name := range []string{"ether1", "ether2"} {
		st.bridged[name] = &member{pvid: 1, frameTypes: admitAll, ingress: true}
		st.ports = append(st.ports, devicePort{ifaceRecord: ifaceRecord{Name: name}, bridge: st.bridged[name]})
	}
	row := rowRecord{Bridge: "bridge", VLANIDs: "1-4094", Tagged: "ether1,ether2", Dynamic: "true"}
	if err := st.addRows(slices.Repeat([]rowRecord{row}, maxDynamicVLANs/maxVLAN)); err != nil {
		t.Fatal(err)
	}
	sc := scope{{portVLANs, 2}: true}
	for v := int32(2); v <= maxVLAN; v++ {
		sc[key{vlanDelete, v}] = true
	}
	start := time.Now()
	b := buildSteps(st, desired(ids(1), port(2, 1, ids(1), nil)), sc, map[int32]bool{1: true})
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("took %s", took)
	}
	if len(b.refused) != maxVLAN-1 {
		t.Errorf("%d refusals", len(b.refused))
	}
}
