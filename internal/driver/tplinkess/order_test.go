// SPDX-License-Identifier: BSD-2-Clause

package tplinkess_test

import (
	"context"
	"encoding/binary"
	"fmt"
	"maps"
	"math/rand/v2"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/davidlukac/escp-go/escptest"
	"github.com/davidlukac/escp-go/model"

	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/tplinkess"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
)

// The types of the 802.1Q settings, see PROTOCOL.md of escp-go.
const (
	tlvVLAN = escptest.TLVType(8705)
	tlvPVID = escptest.TLVType(8706)
	tlvMax  = escptest.TLVType(8707)
	tlvLAG  = escptest.TLVType(4608)
)

// fault is what goes wrong with one write.
type fault int

const (
	none        fault = iota
	refused           // the switch refuses this write
	refusedOn         // the switch refuses this write and all later ones
	requestLost       // the write does not arrive, so there is no answer
	answerLost        // the switch does the write, but its answer does not arrive
	notKept           // the switch accepts the write, but does not keep it
	interrupted       // the apply is interrupted directly before the write
)

var faultNames = map[fault]string{
	refused: "refused", refusedOn: "refused from here", requestLost: "request lost", answerLost: "answer lost",
	notKept: "not kept", interrupted: "interrupted",
}

// orderRetries is how many times the driver sends a request again.
const orderRetries = 1

// orderRig is a driver target and a fake switch, with a relay between them that can lose packets.
type orderRig struct {
	t    *testing.T
	tg   *tplinkess.Target
	sw   *escptest.Switch
	prot model.PortSet
	max  int

	// For the running apply.
	from   model.Dot1Q
	closed model.PortSet // the ports that are disabled before it
	lags   []model.LAG   // the LAGs before the write that is not kept
	to     *modelv1.SwitchConfig
	fault  fault
	at     int // the write that goes wrong, from 1
	writes int
	log    []string
	cancel context.CancelFunc

	onWrite func(model.Operation) // called before each write, or nil
	lose    int                   // how many packets after the running write do not arrive; onWrite sets it, and it ends with the next write

	mu       sync.Mutex
	armed    fault // for the relay: act on the second request from now and its retries (the first one checks the session)
	requests int
	replies  int
}

func newOrderRig(t *testing.T, protected []int32, timeout string) *orderRig {
	t.Helper()
	r := &orderRig{t: t, sw: escptest.Start(t), max: 32}
	for _, p := range protected {
		r.prot = r.prot.Union(model.PortID(p).AsSet())
	}
	r.sw.EnableModel(nil)
	r.sw.SetMAC(model.MAC{0x02, 0, 0, 0, byte(r.sw.UDPPort() >> 8), byte(r.sw.UDPPort())}) // escp-go takes one client for each MAC
	var stats [][]byte
	for p := byte(1); p <= 8; p++ {
		stats = append(stats, append([]byte{p, 1}, make([]byte, 17)...))
	}
	r.sw.EnableRows(escptest.TLVType(16384), stats...)
	tg, err := tplinkess.NewWithGateForTest(driver.TargetConfig{
		Name: "fake", Driver: tplinkess.Name, Address: "127.0.0.1",
		Username: escptest.Username, Password: escptest.Password, ProtectedPorts: protected,
		Options: map[string]string{
			"switch_port": strconv.Itoa(r.relay()), "host_port": strconv.Itoa(escptest.FreeUDPPort(t)),
			"broadcast_addr": escptest.Loopback().String(), "timeout": timeout, "retries": strconv.Itoa(orderRetries),
		},
	}, r.beforeWrite)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tg.Close() })
	r.tg = tg
	apply(t, tg, &modelv1.SwitchConfig{}) // switches to 802.1Q mode
	return r
}

// relay passes the packets between the driver and the switch, and returns its port.
func (r *orderRig) relay() int {
	listen := func() *net.UDPConn {
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			r.t.Fatal(err)
		}
		r.t.Cleanup(func() { _ = c.Close() })
		return c
	}
	front, back := listen(), listen()
	var client *net.UDPAddr
	var mu sync.Mutex
	go func() {
		buf := make([]byte, 4096)
		for {
			n, from, err := front.ReadFromUDP(buf)
			if err != nil {
				return
			}
			mu.Lock()
			client = from
			mu.Unlock()
			if r.request() {
				_, _ = back.WriteToUDP(buf[:n], &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: r.sw.UDPPort()})
			}
		}
	}()
	go func() {
		buf := make([]byte, 65536)
		for {
			n, _, err := back.ReadFromUDP(buf)
			if err != nil {
				return
			}
			mu.Lock()
			to := client
			mu.Unlock()
			if r.reply() {
				_, _ = front.WriteToUDP(buf[:n], to)
			}
		}
	}()
	return front.LocalAddr().(*net.UDPAddr).Port
}

func (r *orderRig) request() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests++
	if r.requests > 2 && r.requests <= 2+r.lose { // the second request is the write
		return false
	}
	return r.armed != requestLost || r.requests < 2 || r.requests > 2+orderRetries
}

func (r *orderRig) reply() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.replies++
	if r.armed == notKept && r.replies == 2 {
		r.seedLocked(r.from)
		var rows [][]byte
		for _, l := range r.lags {
			rows = append(rows, append([]byte{byte(l.ID)}, l.Ports.Mask()...))
		}
		if len(rows) > 0 {
			r.sw.EnableRows(tlvLAG, rows...)
		}
	}
	return r.armed != answerLost || r.replies < 2 || r.replies > 2+orderRetries
}

func (r *orderRig) arm(f fault) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.armed, r.requests, r.replies = f, 0, 0
}

// seed puts a table into the switch.
func (r *orderRig) seed(q model.Dot1Q) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seedLocked(q)
}

func (r *orderRig) seedLocked(q model.Dot1Q) {
	var vlans, pvids [][]byte
	for _, v := range q.VLANs {
		b := binary.BigEndian.AppendUint16(nil, uint16(v.ID))
		b = append(b, v.Tagged.Union(v.Untagged).Mask()...)
		b = append(b, v.Tagged.Mask()...)
		vlans = append(vlans, append(append(b, v.Name...), 0))
	}
	for _, p := range q.PVIDs {
		pvids = append(pvids, binary.BigEndian.AppendUint16([]byte{byte(p.Port)}, uint16(p.PVID)))
	}
	r.sw.EnableRows(tlvVLAN, vlans...)
	r.sw.EnableRows(tlvPVID, pvids...)
	r.sw.EnableRows(tlvMax, []byte{byte(r.max)})
}

// beforeWrite is the last write gate: it checks the state that the earlier writes left, and starts the fault.
func (r *orderRig) beforeWrite(ctx context.Context, sw model.Reader, op model.Operation) error {
	if r.to == nil {
		return nil
	}
	q, err := sw.Dot1Q(ctx)
	if err != nil {
		return err
	}
	r.check(q)
	lags, err := r.checkLAGs(ctx, sw, q)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.lags = lags
	r.mu.Unlock()
	r.writes++
	if r.onWrite != nil {
		r.mu.Lock()
		r.lose = 0
		r.mu.Unlock()
		r.onWrite(op)
	}
	name := fmt.Sprintf("%s vlan=%d ports=%s", op.Name, op.Replaces.Dot1QVLAN, op.Ports)
	r.log = append(r.log, name)
	if op.Name == model.MethodSetDot1QVLAN && q.CheckRoom(op.Replaces.Dot1QVLAN) != nil {
		r.t.Errorf("%s: the table is full", name) // the real switch refuses it, the fake does not
	}
	f := r.fault
	if r.writes != r.at && (f != refusedOn || r.writes < r.at) {
		f = none
	}
	r.sw.Configure(func(c *escptest.Faults) {
		c.RejectSetsFrom = 0
		if f == refused || f == refusedOn {
			c.RejectSetsFrom = 1
		}
	})
	r.arm(none)
	switch f {
	case requestLost, answerLost:
		r.arm(f)
	case notKept:
		r.from = q // for the relay; check does not need the old value any more: it is the same or nearer to the target
		r.arm(f)
	case interrupted:
		r.cancel()
	}
	return nil
}

type portVLANs struct {
	vlans map[model.VLANID]string // "t" or "u"
	pvid  model.VLANID
}

func byPort(q model.Dot1Q) map[model.PortID]portVLANs {
	out := map[model.PortID]portVLANs{}
	for _, p := range q.PVIDs {
		out[p.Port] = portVLANs{vlans: map[model.VLANID]string{}, pvid: p.PVID}
	}
	for _, v := range q.VLANs {
		for _, p := range v.Tagged.Ports() {
			out[p].vlans[v.ID] = "t"
		}
		for _, p := range v.Untagged.Ports() {
			out[p].vlans[v.ID] = "u"
		}
	}
	return out
}

// check verifies the rules that must be true after each write.
func (r *orderRig) check(q model.Dot1Q) {
	r.t.Helper()
	from, now := byPort(r.from), byPort(q)
	bad := func(format string, args ...any) {
		r.t.Helper()
		r.t.Errorf("after %q: %s", r.log, fmt.Sprintf(format, args...))
	}
	want := map[model.PortID]*modelv1.PortConfig{}
	for _, pc := range r.to.GetPorts() {
		want[model.PortID(pc.GetIndex())] = pc
	}
	exists := map[model.VLANID]bool{}
	for _, v := range q.VLANs {
		exists[v.ID] = true
	}
	for p, s := range now {
		pc := want[p]
		if len(s.vlans) == 0 {
			bad("port %d is in no VLAN", p)
		}
		for v, mode := range s.vlans {
			inNew := mode == "u" && slices.Contains(pc.GetUntagged(), int32(v)) || mode == "t" && slices.Contains(pc.GetTagged(), int32(v))
			if from[p].vlans[v] != mode && (r.prot.Has(p) || !inNew) {
				bad("port %d has VLAN %d (%s), which is not in its old or new config", p, v, mode)
			}
		}
		if s.pvid != from[p].pvid && (r.prot.Has(p) || int32(s.pvid) != pc.GetPvid()) {
			bad("port %d has PVID %d", p, s.pvid)
		}
		if _, member := s.vlans[s.pvid]; !member {
			bad("port %d has PVID %d and is not in this VLAN", p, s.pvid)
		}
		if r.prot.Has(p) {
			for v := range from[p].vlans {
				if s.vlans[v] == "" {
					bad("protected port %d lost VLAN %d", p, v)
				}
			}
		}
	}
}

// checkLAGs verifies after each write that a port without its LAG has its old VLANs and its old PVID, and that a port that
// was disabled is open only with VLANs of its new config.
func (r *orderRig) checkLAGs(ctx context.Context, sw model.Reader, q model.Dot1Q) ([]model.LAG, error) {
	r.t.Helper()
	lags, err := sw.LAGs(ctx)
	if err != nil {
		return nil, err
	}
	ports, err := sw.Ports(ctx)
	if err != nil {
		return nil, err
	}
	from, now := byPort(r.from), byPort(q)
	for _, l := range r.to.GetLags() {
		if slices.ContainsFunc(lags, func(have model.LAG) bool {
			return have.Ports == setOf(l.GetPorts()) // the ID in the config is the one of UniFi
		}) {
			continue
		}
		for _, n := range l.GetPorts() {
			p := model.PortID(n)
			want := from[p]
			want.vlans = maps.Clone(want.vlans)
			for v := range want.vlans { // a VLAN that the plan deletes leaves all ports
				if now[p].vlans[v] == "" && !slices.ContainsFunc(r.to.GetVlans(), func(d *modelv1.Vlan) bool { return d.GetId() == int32(v) }) {
					delete(want.vlans, v)
				}
			}
			if fmt.Sprint(now[p]) != fmt.Sprint(want) {
				r.t.Errorf("after %q: LAG %d is not in effect, and port %d changed from %v to %v", r.log, l.GetId(), p, from[p], now[p])
			}
		}
	}
	for _, p := range ports {
		if !p.Enabled || !r.closed.Has(p.ID) {
			continue
		}
		pc := r.to.GetPorts()[p.ID-1]
		for v := range now[p.ID].vlans {
			if !slices.Contains(slices.Concat(pc.GetUntagged(), pc.GetTagged()), int32(v)) {
				r.t.Errorf("after %q: port %d is open with VLAN %d, which is not in its new config", r.log, p.ID, v)
			}
		}
	}
	return lags, nil
}

func setOf(ports []int32) (out model.PortSet) {
	for _, p := range ports {
		out = out.Union(model.PortID(p).AsSet())
	}
	return out
}

// run applies the way from one table to a config, with a fault at write number at.
func (r *orderRig) run(from model.Dot1Q, to *modelv1.SwitchConfig, f fault, at int) (*modelv1.SwitchPlan, *modelv1.ApplyResult) {
	r.t.Helper()
	r.to = nil
	r.sw.Configure(func(c *escptest.Faults) { c.RejectSetsFrom = 0 })
	r.arm(none)
	r.seed(from)
	return r.apply(from, to, f, at)
}

func (r *orderRig) apply(from model.Dot1Q, to *modelv1.SwitchConfig, f fault, at int) (*modelv1.SwitchPlan, *modelv1.ApplyResult) {
	r.t.Helper()
	plan, err := r.tg.PlanPorts(ctx(r.t), 1, to)
	if err != nil {
		if _, ok := driver.Refused(err); ok {
			return nil, nil
		}
		r.t.Fatal(err)
	}
	c, cancel := context.WithCancel(ctx(r.t))
	defer cancel()
	r.closed = 0
	for _, pc := range r.config().GetPorts() {
		if !pc.GetEnabled() {
			r.closed = r.closed.Union(model.PortID(pc.GetIndex()).AsSet())
		}
	}
	r.from, r.to, r.fault, r.at, r.writes, r.log, r.cancel = from, to, f, at, 0, nil, cancel
	res, err := r.tg.ApplyPorts(c, 1, plan)
	if err != nil {
		r.t.Fatal(err)
	}
	r.to = nil
	r.sw.Configure(func(c *escptest.Faults) { c.RejectSetsFrom = 0 })
	r.arm(none)
	r.to = to
	r.check(r.table())
	r.to = nil
	return plan, res
}

// config reads the config of the switch.
func (r *orderRig) config() *modelv1.SwitchConfig {
	r.t.Helper()
	snap, err := r.tg.CollectPorts(ctx(r.t), 1)
	if err != nil {
		r.t.Fatal(err)
	}
	return snap.GetConfig()
}

// table reads the table of the switch.
func (r *orderRig) table() model.Dot1Q { return tableFor(r.config()) }

// tableFor converts a config with all ports to the table of the switch.
func tableFor(cfg *modelv1.SwitchConfig) model.Dot1Q {
	q := model.Dot1Q{Enabled: true}
	for _, v := range cfg.GetVlans() {
		row := model.Dot1QVLAN{ID: model.VLANID(v.GetId()), Name: model.VLANName(v.GetName())}
		for _, pc := range cfg.GetPorts() {
			p := model.PortID(pc.GetIndex()).AsSet()
			if slices.Contains(pc.GetUntagged(), v.GetId()) {
				row.Untagged = row.Untagged.Union(p)
			}
			if slices.Contains(pc.GetTagged(), v.GetId()) {
				row.Tagged = row.Tagged.Union(p)
			}
		}
		if !row.Tagged.Union(row.Untagged).IsEmpty() {
			q.VLANs = append(q.VLANs, row)
		}
	}
	for _, pc := range cfg.GetPorts() {
		q.PVIDs = append(q.PVIDs, model.PortPVID{Port: model.PortID(pc.GetIndex()), PVID: model.VLANID(pc.GetPvid())})
	}
	return q
}

func changeName(c *modelv1.Change) string {
	if id := diff.LAGID(c); id > model.LAGGroupCount { // refused; it can have the same lowest port as the LAG of a group
		return fmt.Sprintf("CHANGE_KIND_LAG refused %d", id)
	}
	return fmt.Sprintf("%s port=%d vlan=%d", c.GetKind(), c.GetPort(), c.GetVlan())
}

// failedChanges returns the changes with an error.
func failedChanges(plan *modelv1.SwitchPlan, res *modelv1.ApplyResult) map[string]string {
	out := map[string]string{}
	for i, r := range res.GetResults() {
		if !r.GetOk() {
			out[changeName(plan.GetChanges()[i])] = r.GetError()
		}
	}
	return out
}

// eachFault runs the way with each fault at each write. After each run, the errors must name exactly the
// changes that are not in effect, and a new plan must reach the target.
func (r *orderRig) eachFault(from model.Dot1Q, to *modelv1.SwitchConfig, faults ...fault) (writes int) {
	r.t.Helper()
	plan, res := r.run(from, to, none, 0)
	if plan == nil {
		return -1
	}
	clean := failedChanges(plan, res) // the changes that this switch cannot do at all
	writes = r.writes
	order := r.log
	target := r.table()
	silent := map[string]bool{} // a VLAN that only a protected port wants is not created: this is no error
	rest, err := r.tg.PlanPorts(ctx(r.t), 1, to)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, c := range rest.GetChanges() {
		silent[changeName(c)] = clean[changeName(c)] == ""
	}
	for name := range silent {
		if silent[name] && !strings.HasPrefix(name, "CHANGE_KIND_VLAN_CREATE") {
			r.t.Fatalf("without a fault, %s is not in effect and has no error\nfrom %v\nto %v", name, from, to)
		}
	}
	for at := 1; at <= writes; at++ {
		for _, f := range faults {
			plan, res := r.run(from, to, f, at)
			failed := failedChanges(plan, res)
			where := fmt.Sprintf("%s at write %d of %q", faultNames[f], at, order)
			if f == answerLost && len(failed) != len(clean) {
				r.t.Errorf("%s: the driver did not see that the write is done: %v", where, failed)
			}
			again, err := r.tg.PlanPorts(ctx(r.t), 1, to)
			if err != nil {
				r.t.Fatalf("%s: plan again: %v", where, err)
			}
			left := map[string]bool{}
			for _, c := range again.GetChanges() {
				left[changeName(c)] = true
				if failed[changeName(c)] == "" && !silent[changeName(c)] {
					r.t.Errorf("%s: %s is not in effect and has no error", where, changeName(c))
				}
			}
			for name, err := range failed {
				if !left[name] {
					r.t.Errorf("%s: %s is in effect and has the error %q", where, name, err)
				}
				if strings.Contains(err, "verification failed") && f != notKept {
					r.t.Errorf("%s: %s has no reason: %q", where, name, err)
				}
			}
			r.apply(r.table(), to, none, 0)
			if got := r.table(); fmt.Sprint(got) != fmt.Sprint(target) {
				r.t.Errorf("%s: a new plan gives\n %v\nwant\n %v", where, got, target)
			}
			if r.t.Failed() {
				r.t.Fatalf("from %v\nto %v", from, to)
			}
		}
	}
	return writes
}

func vlanList(ids ...int32) []*modelv1.Vlan {
	var out []*modelv1.Vlan
	for _, id := range ids {
		out = append(out, &modelv1.Vlan{Id: id, Name: fmt.Sprintf("v%d", id)})
	}
	return out
}

// access is a port with one untagged VLAN, which is also its PVID.
func access(port, vlan int32, tagged ...int32) *modelv1.PortConfig {
	return &modelv1.PortConfig{Index: port, Pvid: i32(vlan), Untagged: []int32{vlan}, Tagged: tagged}
}

// config has the given ports, and all other ports in VLAN 1.
func config(vlans []*modelv1.Vlan, ports ...*modelv1.PortConfig) *modelv1.SwitchConfig {
	for p := int32(1); p <= 8; p++ {
		if !slices.ContainsFunc(ports, func(pc *modelv1.PortConfig) bool { return pc.GetIndex() == p }) {
			ports = append(ports, access(p, 1))
		}
	}
	slices.SortFunc(ports, func(a, b *modelv1.PortConfig) int { return int(a.GetIndex() - b.GetIndex()) })
	return &modelv1.SwitchConfig{Vlans: vlans, Ports: ports}
}

var allFaults = []fault{refused, refusedOn, notKept, interrupted}

// A write that fails, or an apply that is interrupted, must not leave a port in no VLAN (#65).
func TestFailedWriteKeepsEachPortInAVLAN(t *testing.T) {
	for _, tc := range []struct {
		name     string
		from, to *modelv1.SwitchConfig
	}{
		{"new VLAN, old one deleted", config(vlanList(1, 20), access(3, 20)), config(vlanList(1, 30), access(3, 30))},
		{"move to a higher VLAN", config(vlanList(1, 20, 30), access(3, 20), access(4, 30), access(5, 20)), config(vlanList(1, 20, 30), access(3, 30), access(4, 30), access(5, 20))},
		{"move to a lower VLAN", config(vlanList(1, 20, 30), access(3, 30), access(4, 30), access(5, 20)), config(vlanList(1, 20, 30), access(3, 20), access(4, 30), access(5, 20))},
		{"two ports change places", config(vlanList(1, 20, 30), access(3, 30), access(4, 20)), config(vlanList(1, 20, 30), access(3, 20), access(4, 30))},
		{
			"all members of VLAN 1 change", config(vlanList(1, 20), access(1, 1), access(2, 20), access(3, 20), access(4, 20), access(5, 20), access(6, 20), access(7, 20), access(8, 20)),
			config(vlanList(1, 20), access(1, 20), access(2, 1), access(3, 20), access(4, 20), access(5, 20), access(6, 20), access(7, 20), access(8, 20)),
		},
		{"native and tagged change places", config(vlanList(1, 20), access(3, 1, 20)), config(vlanList(1, 20), access(3, 20, 1))},
		{"trunk", config(vlanList(1, 20, 30), access(3, 1, 20, 30), access(4, 20)), config(vlanList(1, 30, 40, 50), access(3, 40, 1, 30, 50), access(4, 50))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newOrderRig(t, nil, "2s")
			if n := r.eachFault(tableFor(tc.from), tc.to, allFaults...); n < 1 {
				t.Fatalf("%d writes", n)
			}
		})
	}
}

// A write without an answer can be done or not, so the driver must look before the next write.
func TestWriteWithoutAnswer(t *testing.T) {
	r := newOrderRig(t, nil, "200ms")
	from := config(vlanList(1, 20, 30), access(3, 20, 30), access(4, 20))
	to := config(vlanList(1, 30, 40), access(3, 40, 1), access(4, 30))
	r.eachFault(tableFor(from), to, requestLost, answerLost)
	// Here only the reading after the lost answer shows that the driver can go on with the PVID.
	r.eachFault(tableFor(config(vlanList(1), access(3, 1))), config(vlanList(1, 30), access(3, 30)), answerLost)
}

// The error of a skipped change names the write that failed.
func TestSkippedChangeHasTheReason(t *testing.T) {
	r := newOrderRig(t, nil, "2s")
	from := config(vlanList(1, 20), access(3, 20))
	plan, res := r.run(tableFor(from), config(vlanList(1, 30), access(3, 30)), refused, 1)
	failed := failedChanges(plan, res)
	if len(failed) != 4 { // create, PVID, membership, delete
		t.Fatalf("errors: %v", failed)
	}
	for name, err := range failed {
		if !strings.Contains(err, "create VLAN 30: ") {
			t.Errorf("%s: %s", name, err)
		}
	}
	if !strings.Contains(failed["CHANGE_KIND_VLAN_DELETE port=0 vlan=20"], "port 3 still needs VLAN 20") {
		t.Errorf("delete: %v", failed)
	}
	if got := byPort(r.table())[3]; r.writes != 1 || got.pvid != 20 || got.vlans[20] != "u" {
		t.Errorf("%d writes, port 3: %v", r.writes, got)
	}
}

// With a full table, the switch must delete a VLAN before it can take a new one.
func TestFullTable(t *testing.T) {
	r := newOrderRig(t, nil, "2s")
	r.max = 4
	from := config(vlanList(1, 20, 30, 40), access(2, 40), access(3, 20, 30), access(4, 1, 20))
	to := config(vlanList(1, 40, 50, 60), access(2, 40), access(3, 50, 60), access(4, 1, 50))
	if n := r.eachFault(tableFor(from), to, allFaults...); n < 1 {
		t.Fatalf("%d writes", n)
	}
	// Port 2 has only VLAN 40, so there is no way without a moment in no VLAN. The port keeps its VLAN.
	from = config(vlanList(1, 20, 30, 40), access(2, 40), access(3, 20), access(4, 30))
	plan, res := r.run(tableFor(from), config(vlanList(1, 20, 30, 50), access(2, 50), access(3, 20), access(4, 30)), none, 0)
	failed := failedChanges(plan, res)
	if len(failed) != 4 || r.writes != 0 {
		t.Fatalf("%d writes, errors: %v", r.writes, failed)
	}
	for name, err := range failed {
		if !strings.Contains(err, "VLAN 50 cannot be created: the table is full") {
			t.Errorf("%s: %s", name, err)
		}
	}
}

// The switch accepts the change to 802.1Q mode, but stays in its mode. Then it does not keep VLAN writes.
func TestVLANModeThatIsNotKept(t *testing.T) {
	r := newOrderRig(t, nil, "2s")
	const tlvMode = escptest.TLVType(8704)
	r.sw.EnableRows(tlvMode, []byte{1}, []byte{0}) // a write changes the first row, and the last one counts
	before := r.sw.WriteCount()
	plan, res := apply(t, r.tg, config(vlanList(1, 20), access(3, 20)))
	if n := r.sw.WriteCount() - before; n != 1 || len(failedChanges(plan, res)) != len(plan.GetChanges()) {
		t.Errorf("%d writes, results: %v", n, res)
	}
}

// A port that still has VLANs that it must lose is not enabled.
func TestPortWithFailedVLANsStaysDisabled(t *testing.T) {
	r := newOrderRig(t, nil, "2s")
	from := config(vlanList(1, 20), access(3, 20), access(4, 20))
	off := config(vlanList(1, 20), access(3, 20), access(4, 20))
	off.Ports[2].Enabled, off.Ports[3].Enabled = b(false), b(false)
	if _, res := r.run(tableFor(from), off, none, 0); slices.ContainsFunc(res.GetResults(), func(c *modelv1.ChangeResult) bool { return !c.GetOk() }) {
		t.Fatalf("setup: %v", res)
	}
	to := config(vlanList(1, 20), access(3, 1), access(4, 20))
	to.Ports[2].Enabled, to.Ports[3].Enabled = b(true), b(true)
	plan, res := r.run(tableFor(from), to, refused, 1)
	failed := failedChanges(plan, res)
	if e := failed["CHANGE_KIND_PORT_ENABLE port=3 vlan=0"]; !strings.Contains(e, "stays disabled") {
		t.Errorf("port 3: %v", failed)
	}
	snap, err := r.tg.CollectPorts(ctx(t), 1)
	if err != nil {
		t.Fatal(err)
	}
	if p := snap.GetConfig().GetPorts(); p[2].GetEnabled() || !p[3].GetEnabled() {
		t.Errorf("port 3: %v, port 4: %v", p[2], p[3])
	}
	r.apply(r.table(), to, none, 0)
	if snap, err = r.tg.CollectPorts(ctx(t), 1); err != nil || !snap.GetConfig().GetPorts()[2].GetEnabled() {
		t.Errorf("the next apply must enable port 3: %v %v", snap.GetConfig().GetPorts()[2], err)
	}
}

// randomConfig gives each port one to three VLANs of the pool.
func randomConfig(rnd *rand.Rand, pool []int32, sparse bool) *modelv1.SwitchConfig {
	var ports []*modelv1.PortConfig
	used := map[int32]bool{1: true}
	for p := int32(1); p <= 8; p++ {
		ids := slices.Clone(pool)
		rnd.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
		n := 1
		if rnd.IntN(3) == 0 {
			n += rnd.IntN(min(3, len(ids)))
		}
		if sparse && rnd.IntN(4) == 0 {
			ports = append(ports, &modelv1.PortConfig{Index: p}) // not managed
			continue
		}
		for _, id := range ids[:n] {
			used[id] = true
		}
		pc := access(p, ids[0], ids[1:n]...)
		if n > 1 && rnd.IntN(4) == 0 { // two untagged VLANs
			pc.Untagged, pc.Tagged = ids[:2], ids[2:n]
		}
		ports = append(ports, pc)
	}
	var vlans []*modelv1.Vlan
	for _, id := range pool {
		if used[id] {
			vlans = append(vlans, vlanList(id)...)
		}
	}
	return &modelv1.SwitchConfig{Vlans: vlans, Ports: ports}
}

// Random ways between two configs, with a failure at each write. UB_ORDER_SEEDS sets how many.
func TestFailedWriteRandom(t *testing.T) {
	const parts = 6
	seeds := 24
	if n, err := strconv.Atoi(os.Getenv("UB_ORDER_SEEDS")); err == nil {
		seeds = n
	}
	for part := range parts {
		t.Run(strconv.Itoa(part), func(t *testing.T) {
			t.Parallel()
			r := newOrderRig(t, []int32{1}, "2s")
			ways, writes := 0, 0
			for seed := part; seed < seeds; seed += parts {
				rnd := rand.New(rand.NewPCG(uint64(seed), 65))
				from, to := randomConfig(rnd, []int32{1, 10, 20, 30, 40}, false), randomConfig(rnd, []int32{1, 20, 30, 40, 50, 60}, true)
				n := r.eachFault(tableFor(from), to, allFaults[rnd.IntN(len(allFaults))])
				if n >= 0 {
					ways, writes = ways+1, writes+n
				}
				if t.Failed() {
					t.Fatalf("seed %d", seed)
				}
			}
			t.Logf("%d ways, %d writes", ways, writes)
			if ways < seeds/parts/2 {
				t.Fatalf("only %d ways are possible", ways)
			}
		})
	}
}
