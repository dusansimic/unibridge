// SPDX-License-Identifier: BSD-2-Clause

// The scenarios in this file use only the RouterOS REST API (as admin) and driver.Target. TestScenarios runs them on
// the fake device of mikrotiktest. TestCHR (build tag chr) runs the same functions on a real RouterOS, which shows that
// the fake acts as RouterOS does.
package mikrotik_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/drivertest"
	"github.com/dusansimic/unibridge/internal/driver/mikrotik"
	"github.com/dusansimic/unibridge/internal/driver/mikrotik/mikrotiktest"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
)

// devicePorts are the ports of the target in each scenario, in the order of the option "ports". ether1 is not one of
// them: on the CHR it carries the test connection.
var devicePorts = []string{"ether2", "ether3", "ether4", "ether5", "ether6"}

// env is one device that the scenarios run on.
type env struct {
	api        *restClient // admin, direct to the device
	url        string      // plain HTTP URL of the device
	user, pass string      // login of the driver
	ports      []string    // device ports in order
	protected  string      // interface name of the protected port
	// bridge has more properties for the bridge of the layout: on the CHR, protocol-mode=none, so that a port
	// forwards at once and not after the RSTP wait. The fake has no spanning tree.
	bridge map[string]string
}

func newEnv(api *restClient, url, user, pass string) *env {
	return &env{api: api, url: url, user: user, pass: pass, ports: devicePorts, protected: "ether2"}
}

var scenarios = []struct {
	name string
	run  func(*testing.T, *env)
}{
	{"open refuses a layout", scenarioOpenRefuses},
	{"describe and info", scenarioDescribe},
	{"collect", scenarioCollect},
	{"apply", scenarioApply},
	{"no VLAN", scenarioNoVLAN},
	{"enable after a failed VLAN change", scenarioEnableAfterFailure},
	{"layout made by hand", scenarioHandMade},
	{"protected port and bridge", scenarioProtected},
	{"VLAN of the device", scenarioOwnVLAN},
	{"failure in the middle", scenarioFailure},
	{"management VLAN", scenarioMgmtVLAN},
	{"make before break", scenarioMakeBeforeBreak},
	{"change by hand during an apply", scenarioHandChange},
	{"blocked VLAN in a change", scenarioBlockedVLAN},
	{"odd interface names", scenarioOddNames},
	{"unsafe interface names", scenarioUnsafeNames},
}

func runScenarios(t *testing.T, e *env) {
	for _, s := range scenarios {
		t.Run(s.name, func(t *testing.T) { s.run(t, e) })
	}
}

func TestScenarios(t *testing.T) {
	d := mikrotiktest.Start(t, mikrotiktest.WithPorts(6))
	for i, name := range devicePorts {
		// Each counter has its own value, so that a swap of two counters shows.
		n := uint64(1000 * (i + 1))
		d.SetCounters(name, mikrotiktest.Counters{
			RxBytes: n + 1, TxBytes: n + 2, RxPackets: n + 3, TxPackets: n + 4, RxErrors: n + 5, TxErrors: n + 6,
		})
	}
	api := newRESTClient(d.URL(), d.Username, d.Password)
	runScenarios(t, newEnv(api, d.URL(), d.Username, d.Password))
}

// ---- REST client ----

type restClient struct {
	base, user, pass string
	hc               *http.Client
}

func newRESTClient(base, user, pass string) *restClient {
	return &restClient{base: base, user: user, pass: pass, hc: &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{}}}
}

func (c *restClient) do(method, path string, body any) (int, []byte, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+"/rest/"+path, r)
	if err != nil {
		return 0, nil, err
	}
	req.SetBasicAuth(c.user, c.pass)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.hc.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(res.Body)
	return res.StatusCode, data, err
}

func (c *restClient) call(t *testing.T, method, path string, body any) []byte {
	t.Helper()
	status, data, err := c.do(method, path, body)
	if err != nil || status >= 300 {
		t.Fatalf("%s %s %v: status %d, error %v: %s", method, path, body, status, err, data)
	}
	return data
}

func (c *restClient) decode(t *testing.T, path string, v any) {
	t.Helper()
	if data := c.call(t, http.MethodGet, path, nil); json.Unmarshal(data, v) != nil {
		t.Fatalf("GET %s: not the expected JSON: %s", path, data)
	}
}

func (c *restClient) list(t *testing.T, menu string) []map[string]string {
	t.Helper()
	var out []map[string]string
	c.decode(t, menu, &out)
	return out
}

func (c *restClient) object(t *testing.T, menu string) map[string]string {
	t.Helper()
	var out map[string]string
	c.decode(t, menu, &out)
	return out
}

// lookup returns the first record of menu with this value, or nil.
func (c *restClient) lookup(t *testing.T, menu, key, value string) map[string]string {
	t.Helper()
	for _, r := range c.list(t, menu) {
		if r[key] == value {
			return r
		}
	}
	return nil
}

func (c *restClient) find(t *testing.T, menu, key, value string) map[string]string {
	t.Helper()
	r := c.lookup(t, menu, key, value)
	if r == nil {
		t.Fatalf("no record in %s with %s=%s", menu, key, value)
	}
	return r
}

// add creates a record and returns its ID.
func (c *restClient) add(t *testing.T, menu string, props map[string]string) string {
	t.Helper()
	var out map[string]any
	data := c.call(t, http.MethodPut, menu, props)
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("PUT %s: %v: %s", menu, err, data)
	}
	id, _ := out[".id"].(string)
	return id
}

func (c *restClient) set(t *testing.T, menu, id string, props map[string]string) {
	t.Helper()
	c.call(t, http.MethodPatch, menu+"/"+id, props)
}

func (c *restClient) remove(t *testing.T, menu, id string) {
	t.Helper()
	c.call(t, http.MethodDelete, menu+"/"+id, nil)
}

// ---- device layout ----

// removeAll deletes the records of menu that a test or a user added.
func (e *env) removeAll(t *testing.T, menu string) {
	t.Helper()
	for _, r := range e.api.list(t, menu) {
		if r["dynamic"] == "true" || r["builtin"] == "true" {
			continue
		}
		e.api.remove(t, menu, r[".id"])
	}
}

// clear removes the bridge and each thing that depends on it, and enables the Ethernet ports.
func (e *env) clear(t *testing.T) {
	t.Helper()
	for _, menu := range []string{
		"ip/address", "interface/vlan", "interface/bridge/vlan", "interface/bridge/port", "interface/bridge", "interface/list",
	} {
		e.removeAll(t, menu)
	}
	for _, r := range e.api.list(t, "interface/ethernet") {
		if r["disabled"] == "true" {
			e.api.set(t, "interface/ethernet", r[".id"], map[string]string{"disabled": "false"})
		}
	}
}

// reset builds the layout of the scenarios:
//
//   - bridge "bridge" with ether2 to ether6 and vlan-filtering=yes;
//   - ether2, the protected uplink, has VLAN 1 untagged and VLANs 10 and 99 tagged;
//   - the other ports have VLAN 1 untagged;
//   - VLAN 99 is the VLAN of the device itself (VLAN interface "mgmt").
func (e *env) reset(t *testing.T) {
	t.Helper()
	e.clear(t)
	p := map[string]string{"name": "bridge"}
	maps.Copy(p, e.bridge)
	bridge := e.api.add(t, "interface/bridge", p)
	for _, p := range devicePorts {
		e.api.add(t, "interface/bridge/port", map[string]string{"bridge": "bridge", "interface": p})
	}
	e.api.add(t, "interface/vlan", map[string]string{"name": "mgmt", "interface": "bridge", "vlan-id": "99"})
	e.vlanRow(t, map[string]string{"vlan-ids": "99", "tagged": "bridge,ether2"})
	e.vlanRow(t, map[string]string{"vlan-ids": "10", "tagged": "ether2", "comment": "office"})
	e.api.set(t, "interface/bridge", bridge, map[string]string{"vlan-filtering": "true"})
	e.waitListed(t, "1", "bridge", "untagged")
	e.waitListed(t, "1", e.protected, "untagged")
}

// waitListed waits for an entry. RouterOS adds its dynamic entries a moment after the request that causes them.
func (e *env) waitListed(t *testing.T, vlan, name, how string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); e.listed(t, vlan, name) != how; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("VLAN %s does not list %s as %q", vlan, name, how)
		}
	}
}

// vlanRow adds a static entry to the VLAN table of the bridge.
func (e *env) vlanRow(t *testing.T, props map[string]string) string {
	t.Helper()
	p := map[string]string{"bridge": "bridge"}
	maps.Copy(p, props)
	return e.api.add(t, "interface/bridge/vlan", p)
}

func (e *env) portID(t *testing.T, name string) string {
	t.Helper()
	return e.api.find(t, "interface/bridge/port", "interface", name)[".id"]
}

func (e *env) setEthernet(t *testing.T, name string, props map[string]string) {
	t.Helper()
	e.api.set(t, "interface/ethernet", e.api.find(t, "interface/ethernet", "name", name)[".id"], props)
}

// staticRow returns the static entry of a VLAN, or nil.
func (e *env) staticRow(t *testing.T, vlan string) map[string]string {
	t.Helper()
	for _, r := range e.api.list(t, "interface/bridge/vlan") {
		if r["dynamic"] != "true" && r["vlan-ids"] == vlan {
			return r
		}
	}
	return nil
}

// listed reports how the entries of a VLAN (static and dynamic) list a name: "tagged", "untagged" or "".
func (e *env) listed(t *testing.T, vlan, name string) string {
	t.Helper()
	out := ""
	for _, r := range e.api.list(t, "interface/bridge/vlan") {
		if r["vlan-ids"] != vlan {
			continue
		}
		if slices.Contains(strings.Split(r["tagged"], ","), name) {
			return "tagged"
		}
		if slices.Contains(strings.Split(r["untagged"], ","), name) {
			out = "untagged"
		}
	}
	return out
}

func props(r map[string]string, keys ...string) string {
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+r[k])
	}
	return strings.Join(out, " ")
}

// protectedState holds the raw settings of the protected port and of the bridge. No apply may change them.
func (e *env) protectedState(t *testing.T) string {
	t.Helper()
	var lines []string
	for _, r := range e.api.list(t, "interface/bridge/vlan") {
		for _, name := range []string{"bridge", e.protected} {
			for _, list := range []string{"tagged", "untagged"} {
				if slices.Contains(strings.Split(r[list], ","), name) {
					lines = append(lines, fmt.Sprintf("vlan %s dynamic=%s: %s %s", r["vlan-ids"], r["dynamic"], name, list))
				}
			}
		}
	}
	lines = append(lines,
		"port: "+props(e.api.find(t, "interface/bridge/port", "interface", e.protected),
			"bridge", "pvid", "frame-types", "ingress-filtering", "tag-stacking", "disabled"),
		"bridge: "+props(e.api.find(t, "interface/bridge", "name", "bridge"),
			"vlan-filtering", "pvid", "frame-types", "ingress-filtering", "ether-type", "disabled", "protocol-mode"),
		"ethernet: "+props(e.api.find(t, "interface/ethernet", "name", e.protected), "disabled"))
	for _, r := range e.api.list(t, "interface/vlan") {
		lines = append(lines, "vlan interface: "+props(r, "name", "interface", "vlan-id", "disabled"))
	}
	for _, r := range e.api.list(t, "ip/address") {
		if r["dynamic"] != "true" {
			lines = append(lines, "address: "+props(r, "address", "interface", "disabled"))
		}
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// ---- fault proxy ----

type faultMode int

const (
	faultNone faultMode = iota
	faultFail           // answer with an error, do not forward
	faultDrop           // close the connection, do not forward
)

func (m faultMode) String() string { return [...]string{"none", "fail", "drop"}[m] }

// faultProxy is between the driver and the device. It records each write, and it can stop one of them.
type faultProxy struct {
	srv *httptest.Server

	mu     sync.Mutex
	writes []string
	failAt int // 1-based number of the write after the last arm; 0 stops none
	mode   faultMode
	failed string

	path string // run hook once, before the first request with this URL path
	hook func()
}

func newFaultProxy(t *testing.T, target string) *faultProxy {
	t.Helper()
	p := &faultProxy{}
	hc := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{}}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			panic(http.ErrAbortHandler)
		}
		if hook := p.take(r.URL.Path); hook != nil {
			hook()
		}
		switch p.record(r, body) {
		case faultDrop:
			panic(http.ErrAbortHandler)
		case faultFail:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"detail":"injected fault","error":500,"message":"Internal Server Error"}`)
			return
		}
		// RequestURI keeps the "*" of an ID as it came.
		req, err := http.NewRequestWithContext(r.Context(), r.Method, target+r.RequestURI, bytes.NewReader(body))
		if err != nil {
			panic(http.ErrAbortHandler)
		}
		req.Header = r.Header.Clone()
		res, err := hc.Do(req)
		if err != nil {
			panic(http.ErrAbortHandler)
		}
		defer func() { _ = res.Body.Close() }()
		maps.Copy(w.Header(), res.Header)
		w.WriteHeader(res.StatusCode)
		_, _ = io.Copy(w, res.Body)
	}))
	t.Cleanup(p.srv.Close)
	t.Cleanup(hc.CloseIdleConnections)
	return p
}

// before runs hook once, before the proxy forwards the next request with this URL path.
func (p *faultProxy) before(path string, hook func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.path, p.hook = path, hook
}

// take returns the hook for this path and removes it.
func (p *faultProxy) take(path string) func() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if path != p.path {
		return nil
	}
	hook := p.hook
	p.path, p.hook = "", nil
	return hook
}

// record notes a write and returns what to do with it. A GET and the monitor command are reads.
func (p *faultProxy) record(r *http.Request, body []byte) faultMode {
	if r.Method == http.MethodGet || (r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/interface/ethernet/monitor")) {
		return faultNone
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	line := r.Method + " " + r.URL.Path + " " + string(body)
	p.writes = append(p.writes, line)
	if p.failAt != len(p.writes) {
		return faultNone
	}
	p.failed = line
	return p.mode
}

// arm forgets the recorded writes and stops write number n.
func (p *faultProxy) arm(n int, mode faultMode) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.writes, p.failAt, p.mode, p.failed = nil, n, mode, ""
}

func (p *faultProxy) log() (writes []string, failed string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.writes), p.failed
}

// ---- driver session ----

func timeoutContext(t *testing.T) context.Context {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	return c
}

// number is the device port number of an interface.
func (e *env) number(name string) int32 { return int32(slices.Index(e.ports, name) + 1) }

func (e *env) open(t *testing.T, url string, protected []int32, options map[string]string) (driver.Target, error) {
	t.Helper()
	o := map[string]string{"ports": strings.Join(e.ports, ",")}
	maps.Copy(o, options)
	factory, err := driver.Lookup(mikrotik.Name)
	if err != nil {
		t.Fatal(err)
	}
	tg, err := factory(timeoutContext(t), driver.TargetConfig{
		Name: "test", Driver: mikrotik.Name, Address: url, Username: e.user, Password: e.pass,
		Options: o, ProtectedPorts: protected,
	})
	if err == nil {
		t.Cleanup(func() { _ = tg.Close() })
	}
	return tg, err
}

type session struct {
	e     *env
	tg    driver.Target
	sw    driver.SwitchFacet
	sys   driver.SystemFacet
	proxy *faultProxy
}

func (e *env) newSession(t *testing.T, tg driver.Target, proxy *faultProxy) *session {
	t.Helper()
	sw, ok1 := tg.(driver.SwitchFacet)
	sys, ok2 := tg.(driver.SystemFacet)
	if !ok1 || !ok2 {
		t.Fatalf("%T has not the switch and system facets", tg)
	}
	return &session{e: e, tg: tg, sw: sw, sys: sys, proxy: proxy}
}

// session opens the driver through a fault proxy.
func (e *env) session(t *testing.T) *session {
	t.Helper()
	proxy := newFaultProxy(t, e.url)
	tg, err := e.open(t, proxy.srv.URL, []int32{e.number(e.protected)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return e.newSession(t, tg, proxy)
}

func (s *session) collect(t *testing.T) *modelv1.SwitchSnapshot {
	t.Helper()
	snap, err := s.sw.CollectPorts(timeoutContext(t), 1)
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

// writeCount is the number of writes through the proxy since the last arm.
func (s *session) writeCount() int {
	if s.proxy == nil {
		return 0
	}
	w, _ := s.proxy.log()
	return len(w)
}

func (s *session) plan(t *testing.T, want *modelv1.SwitchConfig) *modelv1.SwitchPlan {
	t.Helper()
	n := s.writeCount()
	p, err := s.sw.PlanPorts(timeoutContext(t), 1, want)
	if err != nil {
		t.Fatal(err)
	}
	if s.writeCount() != n {
		w, _ := s.proxy.log()
		t.Fatalf("PlanPorts wrote to the device: %v", w[n:])
	}
	return p
}

// apply runs ApplyPorts. It also checks that the protected port and the bridge did not change and that the device
// still answers.
func (s *session) apply(t *testing.T, plan *modelv1.SwitchPlan) *modelv1.ApplyResult {
	t.Helper()
	before := s.e.protectedState(t)
	res, err := s.sw.ApplyPorts(timeoutContext(t), 1, plan)
	if err != nil {
		t.Fatal(err)
	}
	// The dynamic entries can be late. A real change stays.
	after := s.e.protectedState(t)
	for deadline := time.Now().Add(2 * time.Second); after != before && time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		after = s.e.protectedState(t)
	}
	if after != before {
		t.Errorf("apply changed the protected port or the bridge:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if len(res.GetResults()) != len(plan.GetChanges()) {
		t.Fatalf("%d results for %d changes", len(res.GetResults()), len(plan.GetChanges()))
	}
	if err := s.tg.Health(timeoutContext(t)); err != nil {
		t.Fatalf("the device does not answer after apply: %v", err)
	}
	return res
}

// applyOK plans and applies want, expects each change to pass and a new plan to have no changes.
func (s *session) applyOK(t *testing.T, want *modelv1.SwitchConfig) *modelv1.SwitchPlan {
	t.Helper()
	plan := s.plan(t, want)
	res := s.apply(t, plan)
	for i, r := range res.GetResults() {
		if !r.GetOk() {
			t.Fatalf("change %v failed: %s", plan.GetChanges()[i], r.GetError())
		}
	}
	if again := s.plan(t, want); len(again.GetChanges()) != 0 {
		t.Fatalf("plan after apply still has changes: %v", again.GetChanges())
	}
	return plan
}

func countErrors(res *modelv1.ApplyResult) int {
	n := 0
	for _, r := range res.GetResults() {
		if !r.GetOk() {
			n++
		}
	}
	return n
}

// ---- desired configs ----

func desired(vlans []*modelv1.Vlan, ports ...*modelv1.PortConfig) *modelv1.SwitchConfig {
	return &modelv1.SwitchConfig{Vlans: vlans, Ports: ports}
}

func vlanIDs(ids ...int32) []*modelv1.Vlan {
	out := make([]*modelv1.Vlan, 0, len(ids))
	for _, id := range ids {
		out = append(out, &modelv1.Vlan{Id: id})
	}
	return out
}

func trunk(index, native int32, ids ...int32) *modelv1.PortConfig {
	return &modelv1.PortConfig{Index: index, Enabled: proto.Bool(true), Pvid: proto.Int32(native), Untagged: []int32{native}, Tagged: ids}
}

func access(index, vlan int32) *modelv1.PortConfig { return trunk(index, vlan) }

func tagged(index int32, ids ...int32) *modelv1.PortConfig {
	return &modelv1.PortConfig{Index: index, Enabled: proto.Bool(true), Tagged: ids}
}

func noVLAN(index int32) *modelv1.PortConfig {
	return &modelv1.PortConfig{Index: index, Enabled: proto.Bool(true), NoVlan: true}
}

func disabled(index int32) *modelv1.PortConfig {
	return &modelv1.PortConfig{Index: index, Enabled: proto.Bool(false)}
}

func portState(t *testing.T, snap *modelv1.SwitchSnapshot, index int32) *modelv1.PortState {
	t.Helper()
	for _, p := range snap.GetPorts() {
		if p.GetIndex() == index {
			return p
		}
	}
	t.Fatalf("no state of port %d", index)
	return nil
}

func portConfig(t *testing.T, cfg *modelv1.SwitchConfig, index int32) *modelv1.PortConfig {
	t.Helper()
	for _, p := range cfg.GetPorts() {
		if p.GetIndex() == index {
			return p
		}
	}
	t.Fatalf("no config of port %d", index)
	return nil
}

// wantPort checks PVID and membership of one port in a collected config.
func wantPort(t *testing.T, cfg *modelv1.SwitchConfig, index, pvid int32, untagged, taggedIDs []int32) {
	t.Helper()
	p := portConfig(t, cfg, index)
	sorted := func(ids []int32) []int32 {
		out := slices.Clone(ids)
		slices.Sort(out)
		return out
	}
	if (pvid != 0 && p.GetPvid() != pvid) || !slices.Equal(sorted(p.GetUntagged()), untagged) || !slices.Equal(sorted(p.GetTagged()), taggedIDs) {
		t.Errorf("port %d: pvid %d untagged %v tagged %v, want pvid %d untagged %v tagged %v",
			index, p.GetPvid(), p.GetUntagged(), p.GetTagged(), pvid, untagged, taggedIDs)
	}
}

func vlanList(cfg *modelv1.SwitchConfig) string {
	var out []string
	for _, v := range cfg.GetVlans() {
		s := strconv.Itoa(int(v.GetId()))
		if v.GetName() != "" {
			s += ":" + v.GetName()
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

func findChanges(plan *modelv1.SwitchPlan, kind modelv1.ChangeKind, port, vlan int32) []int {
	var out []int
	for i, c := range plan.GetChanges() {
		if c.GetKind() == kind && c.GetPort() == port && c.GetVlan() == vlan {
			out = append(out, i)
		}
	}
	return out
}

// ---- scenarios ----

func scenarioOpenRefuses(t *testing.T, e *env) {
	refuse := func(t *testing.T, contains string, options map[string]string) {
		t.Helper()
		_, err := e.open(t, e.url, []int32{e.number(e.protected)}, options)
		if err == nil {
			t.Fatal("open passed")
		}
		t.Log(err)
		if !strings.HasPrefix(err.Error(), "mikrotik: ") || !strings.Contains(err.Error(), contains) {
			t.Errorf("error %q, want the prefix %q and the text %q", err, "mikrotik: ", contains)
		}
	}
	passes := func(t *testing.T, protected []int32, options map[string]string) {
		t.Helper()
		if _, err := e.open(t, e.url, protected, options); err != nil {
			t.Fatalf("open: %v", err)
		}
	}

	t.Run("the layout of the scenarios passes", func(t *testing.T) {
		e.reset(t)
		passes(t, []int32{1}, nil)
	})
	t.Run("no bridge", func(t *testing.T) {
		e.clear(t)
		refuse(t, "bridge", nil)
	})
	t.Run("two bridges and no option bridge", func(t *testing.T) {
		e.reset(t)
		e.api.add(t, "interface/bridge", map[string]string{"name": "other"})
		refuse(t, "other", nil)
		passes(t, []int32{1}, map[string]string{"bridge": "bridge"})
	})
	t.Run("vlan-filtering=no", func(t *testing.T) {
		e.reset(t)
		id := e.api.find(t, "interface/bridge", "name", "bridge")[".id"]
		e.api.set(t, "interface/bridge", id, map[string]string{"vlan-filtering": "false"})
		refuse(t, "vlan-filtering", nil)
		if v := e.api.find(t, "interface/bridge", "name", "bridge")["vlan-filtering"]; v != "false" {
			t.Errorf("vlan-filtering = %s after open: the driver must not turn it on", v)
		}
	})
	t.Run("a port outside the bridge", func(t *testing.T) {
		e.reset(t)
		e.api.remove(t, "interface/bridge/port", e.portID(t, "ether5"))
		refuse(t, "ether5", nil)
		// Protected, or left out with the option "ports", it is fine.
		passes(t, []int32{1, 4}, nil)
		passes(t, []int32{1}, map[string]string{"ports": "ether2,ether3,ether4,ether6"})
	})
	t.Run("an entry with several VLAN IDs", func(t *testing.T) {
		e.reset(t)
		e.vlanRow(t, map[string]string{"vlan-ids": "30,31", "tagged": "ether3"})
		refuse(t, "30", nil)
	})
	t.Run("a disabled entry", func(t *testing.T) {
		e.reset(t)
		e.vlanRow(t, map[string]string{"vlan-ids": "41", "disabled": "true"})
		refuse(t, "41", nil)
	})
	t.Run("an interface list in an entry", func(t *testing.T) {
		e.reset(t)
		e.api.add(t, "interface/list", map[string]string{"name": "lan"})
		e.vlanRow(t, map[string]string{"vlan-ids": "40", "untagged": "lan"})
		refuse(t, "lan", nil)
	})
	t.Run("an interface list as a bridge port", func(t *testing.T) {
		e.reset(t)
		e.api.add(t, "interface/list", map[string]string{"name": "lan"})
		e.api.add(t, "interface/bridge/port", map[string]string{"bridge": "bridge", "interface": "lan"})
		refuse(t, "lan", nil)
	})
}

func scenarioDescribe(t *testing.T, e *env) {
	e.reset(t)
	s := e.session(t)
	info, err := s.tg.Describe(timeoutContext(t))
	if err != nil {
		t.Fatal(err)
	}
	res := e.api.object(t, "system/resource")
	// The MAC is that of ether1, also when ether1 is not a device port.
	mac := strings.ToLower(e.api.find(t, "interface/ethernet", "name", "ether1")["orig-mac-address"])
	if info.GetVendor() != "MikroTik" || info.GetModel() != res["board-name"] || info.GetFirmware() != res["version"] || info.GetMac() != mac {
		t.Errorf("describe: %v; want board %q, version %q, MAC %q", info, res["board-name"], res["version"], mac)
	}
	if len(info.GetUnits()) != 1 || info.GetUnits()[0].GetIndex() != 1 {
		t.Errorf("units: %v", info.GetUnits())
	}

	sw, err := s.sw.SwitchInfo(timeoutContext(t), 1)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for i, p := range sw.GetPorts() {
		if p.GetIndex() != int32(i+1) || p.GetMedia() != "GE" {
			t.Errorf("port info %v", p)
		}
		names = append(names, p.GetName())
	}
	if sw.GetPortCount() != int32(len(e.ports)) || !slices.Equal(names, e.ports) {
		t.Errorf("ports %d %v, want %v", sw.GetPortCount(), names, e.ports)
	}
	caps := &modelv1.Capabilities{Vlan_8021Q: true, VlanMax: 4094, VlanIdMax: 4094, Pvid: true, PortEnable: true, ByteCounters: true, PortNoVlan: true, PortTaggedOnly: true}
	if !proto.Equal(sw.GetCaps(), caps) {
		t.Errorf("capabilities %v, want %v", sw.GetCaps(), caps)
	}
	drivertest.Run(t, s.tg)
	if n := s.writeCount(); n != 0 {
		w, _ := s.proxy.log()
		t.Errorf("describe, info and the conformance test wrote to the device: %v", w)
	}
}

func scenarioCollect(t *testing.T, e *env) {
	e.reset(t)
	e.api.set(t, "interface/bridge/port", e.portID(t, "ether3"),
		map[string]string{"pvid": "10", "frame-types": "admit-only-untagged-and-priority-tagged"})
	e.vlanRow(t, map[string]string{"vlan-ids": "20", "tagged": "ether4", "comment": "voice"})
	e.api.set(t, "interface/bridge/vlan", e.staticRow(t, "10")[".id"], map[string]string{"tagged": "ether2,ether4"})
	e.setEthernet(t, "ether6", map[string]string{"disabled": "true"})
	s := e.session(t)

	before := e.api.list(t, "interface")
	snap := s.collect(t)
	after := e.api.list(t, "interface")
	cfg := snap.GetConfig()

	if got, want := vlanList(cfg), "1 10:office 20:voice 99"; got != want {
		t.Errorf("VLANs %q, want %q", got, want)
	}
	wantPort(t, cfg, 1, 1, []int32{1}, []int32{10, 99})
	wantPort(t, cfg, 2, 10, []int32{10}, nil)
	wantPort(t, cfg, 3, 1, []int32{1}, []int32{10, 20})
	wantPort(t, cfg, 4, 1, []int32{1}, nil)
	wantPort(t, cfg, 5, 1, []int32{1}, nil)

	if len(snap.GetPorts()) != len(e.ports) {
		t.Fatalf("%d port states", len(snap.GetPorts()))
	}
	for i, name := range e.ports {
		index := int32(i + 1)
		up := name != "ether6"
		st := portState(t, snap, index)
		if st.GetEnabled() != up || st.GetLinkUp() != up || portConfig(t, cfg, index).GetEnabled() != up {
			t.Errorf("%s: enabled %v, link %v, want %v", name, st.GetEnabled(), st.GetLinkUp(), up)
		}
		find := func(rows []map[string]string, key string) uint64 {
			for _, r := range rows {
				if r["name"] == name {
					n, _ := strconv.ParseUint(r[key], 10, 64)
					return n
				}
			}
			return 0
		}
		for key, got := range map[string]uint64{
			"rx-byte": st.GetRxBytes(), "tx-byte": st.GetTxBytes(), "rx-packet": st.GetRxPackets(),
			"tx-packet": st.GetTxPackets(), "rx-error": st.GetRxErrors(), "tx-error": st.GetTxErrors(),
		} {
			// The counters of a real device rise between the reads.
			if lo, hi := find(before, key), find(after, key); got < lo || got > hi {
				t.Errorf("%s %s: %d, the device had %d before and %d after", name, key, got, lo, hi)
			}
		}
	}
	if n := s.writeCount(); n != 0 {
		t.Errorf("collect wrote to the device")
	}
}

func scenarioApply(t *testing.T, e *env) {
	e.reset(t)
	s := e.session(t)
	original := s.collect(t).GetConfig()

	first := desired(vlanIDs(1, 10, 20, 30, 99),
		access(2, 20), tagged(3, 10, 20), trunk(4, 10, 20, 30), disabled(5))
	plan := s.plan(t, first)
	for _, c := range plan.GetChanges() {
		if len(c.GetTags()) != 0 {
			t.Errorf("unexpected tags: %v", c)
		}
	}
	for _, id := range []int32{20, 30} {
		if len(findChanges(plan, modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE, 0, id)) != 1 {
			t.Errorf("no VLAN_CREATE %d in %v", id, plan.GetChanges())
		}
	}
	s.proxy.arm(0, faultNone)
	for i, r := range s.apply(t, plan).GetResults() {
		if !r.GetOk() {
			t.Fatalf("%v: %s", plan.GetChanges()[i], r.GetError())
		}
	}
	writes, _ := s.proxy.log()
	t.Logf("%d writes:\n%s", len(writes), strings.Join(writes, "\n"))

	cfg := s.collect(t).GetConfig()
	wantPort(t, cfg, 2, 20, []int32{20}, nil)
	wantPort(t, cfg, 3, 0, nil, []int32{10, 20})
	wantPort(t, cfg, 4, 10, []int32{10}, []int32{20, 30})
	if portConfig(t, cfg, 5).GetEnabled() {
		t.Error("port 5 is still enabled")
	}
	// The raw settings of the device.
	if p := e.api.find(t, "interface/bridge/port", "interface", "ether3"); p["pvid"] != "20" || p["ingress-filtering"] != "true" {
		t.Errorf("ether3: %s", props(p, "pvid", "frame-types", "ingress-filtering"))
	}
	if p := e.api.find(t, "interface/bridge/port", "interface", "ether4"); p["frame-types"] != "admit-only-vlan-tagged" {
		t.Errorf("tagged-only port ether4: frame-types=%s", p["frame-types"])
	}
	if p := e.api.find(t, "interface/bridge/port", "interface", "ether5"); p["pvid"] != "10" || p["frame-types"] != "admit-all" {
		t.Errorf("trunk port ether5: %s", props(p, "pvid", "frame-types"))
	}
	for vlan, want := range map[string]map[string]string{
		"10": {"ether3": "", "ether4": "tagged", "ether5": "untagged"},
		"20": {"ether3": "untagged", "ether4": "tagged", "ether5": "tagged", "ether2": ""},
		"30": {"ether5": "tagged", "ether2": ""},
		"1":  {"ether3": "", "ether4": "", "ether5": "", "ether2": "untagged"},
	} {
		for name, how := range want {
			if got := e.listed(t, vlan, name); got != how {
				t.Errorf("VLAN %s lists %s as %q, want %q", vlan, name, got, how)
			}
		}
	}
	if v := e.api.find(t, "interface/ethernet", "name", "ether6")["disabled"]; v != "true" {
		t.Errorf("ether6 disabled=%s", v)
	}

	t.Run("a second apply writes nothing", func(t *testing.T) {
		s.proxy.arm(0, faultNone)
		for i, r := range s.apply(t, plan).GetResults() {
			if !r.GetOk() {
				t.Errorf("%v: %s", plan.GetChanges()[i], r.GetError())
			}
		}
		if w, _ := s.proxy.log(); len(w) != 0 {
			t.Errorf("the second apply wrote: %v", w)
		}
		if again := s.plan(t, first); len(again.GetChanges()) != 0 {
			t.Errorf("plan after apply: %v", again.GetChanges())
		}
		s.proxy.arm(0, faultNone)
		empty := s.apply(t, s.plan(t, first))
		if w, _ := s.proxy.log(); len(w) != 0 || len(empty.GetResults()) != 0 {
			t.Errorf("a plan without changes: writes %v, results %v", w, empty.GetResults())
		}
	})

	t.Run("delete a VLAN", func(t *testing.T) {
		want := desired(vlanIDs(1, 10, 20, 99), trunk(4, 10, 20))
		want.Ports = append(want.Ports, &modelv1.PortConfig{Index: 5, Enabled: proto.Bool(true)})
		plan := s.applyOK(t, want)
		if len(findChanges(plan, modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE, 0, 30)) != 1 {
			t.Errorf("no VLAN_DELETE 30 in %v", plan.GetChanges())
		}
		if r := e.staticRow(t, "30"); r != nil {
			t.Errorf("VLAN 30 is still there: %v", r)
		}
		if v := e.api.find(t, "interface/ethernet", "name", "ether6")["disabled"]; v != "false" {
			t.Errorf("ether6 disabled=%s", v)
		}
	})

	t.Run("restore", func(t *testing.T) {
		want := proto.Clone(original).(*modelv1.SwitchConfig)
		want.Ports = want.Ports[1:] // core does not send the protected port
		s.applyOK(t, want)
		got := s.collect(t).GetConfig()
		if !proto.Equal(got, original) {
			t.Errorf("after the restore:\n%v\nwant:\n%v", got, original)
		}
	})
}

// scenarioNoVLAN takes ports out of every VLAN and puts them back.
func scenarioNoVLAN(t *testing.T, e *env) {
	e.reset(t)
	s := e.session(t)
	// Port 4 is not managed in the next pushes. It had all VLANs before.
	all := trunk(4, 1)
	all.TagAll = true
	s.applyOK(t, desired(vlanIDs(1, 10, 20, 99), access(2, 20), trunk(3, 1, 10, 20), all))
	unmanaged := &modelv1.PortConfig{Index: 4, Enabled: proto.Bool(true)}

	wantNone := func(name string) {
		t.Helper()
		pc := portConfig(t, s.collect(t).GetConfig(), e.number(name))
		if !pc.GetNoVlan() || pc.Pvid != nil || len(pc.GetUntagged())+len(pc.GetTagged()) != 0 {
			t.Errorf("%s: %v, want no VLAN", name, pc)
		}
		for _, r := range e.api.list(t, "interface/bridge/vlan") {
			if slices.Contains(strings.Split(r["tagged"]+","+r["untagged"], ","), name) {
				t.Errorf("%s is in the entry %v", name, r)
			}
		}
		if p := e.api.find(t, "interface/bridge/port", "interface", name); p["frame-types"] != "admit-only-vlan-tagged" || p["ingress-filtering"] != "true" {
			t.Errorf("%s: %s", name, props(p, "frame-types", "ingress-filtering"))
		}
	}

	// UniFi sends "disabled" and "no VLAN" together. VLAN 40 is new.
	off := noVLAN(3)
	off.Enabled = proto.Bool(false)
	plan := s.applyOK(t, desired(vlanIDs(1, 10, 20, 40, 99), noVLAN(2), off, unmanaged))
	for _, port := range []int32{2, 3} {
		c := findChanges(plan, modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP, port, 0)
		if len(c) != 1 || strings.Fields(plan.GetChanges()[c[0]].GetNewValue())[0] != "none" {
			t.Errorf("port %d: changes %v", port, plan.GetChanges())
		}
	}
	wantNone("ether3")
	wantNone("ether4")
	if v := e.api.find(t, "interface/ethernet", "name", "ether4")["disabled"]; v != "true" {
		t.Errorf("ether4 disabled=%s", v)
	}
	wantPort(t, s.collect(t).GetConfig(), 4, 1, []int32{1}, []int32{10, 20, 99})

	// A port that is not managed keeps VLAN 20, so the VLAN stays.
	without20 := desired(vlanIDs(1, 10, 40, 99), noVLAN(2), off, unmanaged)
	plan = s.plan(t, without20)
	res := s.apply(t, plan)
	if countErrors(res) != 1 || !strings.Contains(res.GetResults()[0].GetError(), "still has members: ether5") {
		t.Errorf("delete of VLAN 20: %v", res.GetResults())
	}
	wantPort(t, s.collect(t).GetConfig(), 4, 1, []int32{1}, []int32{10, 20, 99})

	// ether3 still has the PVID 20. That must not keep VLAN 20.
	if p := e.api.find(t, "interface/bridge/port", "interface", "ether3"); p["pvid"] != "20" {
		t.Errorf("ether3 pvid=%s", p["pvid"])
	}
	without20.Ports[2] = trunk(4, 1, 10)
	s.applyOK(t, without20)
	if vlans := vlanList(s.collect(t).GetConfig()); vlans != "1 10:office 40 99" {
		t.Errorf("VLANs %q", vlans)
	}
	wantNone("ether3")

	// And back. The first one needs no other PVID.
	s.applyOK(t, desired(vlanIDs(1, 10, 20, 40, 99), access(2, 20), trunk(3, 1, 10), noVLAN(4)))
	cfg := s.collect(t).GetConfig()
	wantPort(t, cfg, 2, 20, []int32{20}, nil)
	wantPort(t, cfg, 3, 1, []int32{1}, []int32{10})
	wantNone("ether5")
}

// scenarioEnableAfterFailure enables ports whose VLAN change fails. They must stay disabled, or they would come up in
// their old VLANs. A disable does not depend on the VLANs.
func scenarioEnableAfterFailure(t *testing.T, e *env) {
	e.reset(t)
	s := e.session(t)
	s.applyOK(t, desired(vlanIDs(1, 10, 99), disabled(2), disabled(3)))
	isDisabled := func(name, want string) {
		t.Helper()
		if v := e.api.find(t, "interface/ethernet", "name", name)["disabled"]; v != want {
			t.Errorf("%s disabled=%s, want %s", name, v, want)
		}
	}

	// push applies want with a fault in the first write, which is the one to a bridge port. It returns the errors.
	push := func(want *modelv1.SwitchConfig) map[string]string {
		t.Helper()
		plan := s.plan(t, want)
		s.proxy.arm(1, faultFail)
		res := s.apply(t, plan)
		_, failed := s.proxy.log()
		s.proxy.arm(0, faultNone)
		if !strings.Contains(failed, "/interface/bridge/port/") {
			t.Fatalf("the fault hit %q", failed)
		}
		out := map[string]string{}
		for i, r := range res.GetResults() {
			if c := plan.GetChanges()[i]; !r.GetOk() {
				out[fmt.Sprintf("%s %d", c.GetField(), c.GetPort())] = r.GetError()
			}
		}
		return out
	}

	want := desired(vlanIDs(1, 10, 99), noVLAN(2), trunk(3, 1))
	errs := push(want)
	if len(errs) != 2 || errs["membership 2"] == "" || !strings.Contains(errs["enabled 2"], "skipped, an earlier step failed") {
		t.Errorf("errors %v", errs)
	}
	isDisabled("ether3", "true")
	isDisabled("ether4", "false") // the other port does not wait
	s.applyOK(t, want)
	isDisabled("ether3", "false")

	off := noVLAN(4)
	off.Enabled = proto.Bool(false)
	if errs := push(desired(vlanIDs(1, 10, 99), off)); len(errs) != 1 || errs["membership 4"] == "" {
		t.Errorf("errors %v", errs)
	}
	isDisabled("ether5", "true")
}

// scenarioHandMade starts with a layout as the MikroTik manual shows it (untagged ports listed in the entries) and
// with settings that do not fit their VLANs.
func scenarioHandMade(t *testing.T, e *env) {
	e.reset(t)
	port := func(name string, props map[string]string) {
		t.Helper()
		e.api.set(t, "interface/bridge/port", e.portID(t, name), props)
	}
	// ether3: access port of VLAN 20 with a static untagged entry, and a second untagged entry of VLAN 30.
	e.vlanRow(t, map[string]string{"vlan-ids": "20", "tagged": "ether2", "untagged": "ether3"})
	e.vlanRow(t, map[string]string{"vlan-ids": "30", "untagged": "ether3"})
	port("ether3", map[string]string{"pvid": "20"})
	// ether4: tagged in VLAN 10, but it drops tagged frames. ether5: no ingress filtering.
	e.api.set(t, "interface/bridge/vlan", e.staticRow(t, "10")[".id"], map[string]string{"tagged": "ether2,ether4"})
	port("ether4", map[string]string{"frame-types": "admit-only-untagged-and-priority-tagged"})
	port("ether5", map[string]string{"ingress-filtering": "false"})
	// ether6: VLAN 40 exists only because this port has it as PVID.
	port("ether6", map[string]string{"pvid": "40"})
	s := e.session(t)

	cfg := s.collect(t).GetConfig()
	if got, want := vlanList(cfg), "1 10:office 20 30 40 99"; got != want {
		t.Errorf("VLANs %q, want %q", got, want)
	}
	wantPort(t, cfg, 2, 20, []int32{20, 30}, nil)
	wantPort(t, cfg, 5, 40, []int32{40}, nil)

	// The same VLANs as the device reports, so only the settings differ.
	same := desired(vlanIDs(1, 10, 20, 30, 40, 99), trunk(3, 1, 10), access(4, 1), access(5, 40))
	plan := s.plan(t, same)
	for _, n := range []int32{3, 4} {
		found := findChanges(plan, modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP, n, 0)
		if len(found) != 1 {
			t.Errorf("port %d: no membership change in %v", n, plan.GetChanges())
			continue
		}
		c := plan.GetChanges()[found[0]]
		// The safety gate reads these texts to know if a change touches the management VLAN.
		if n == 3 && (diff.ParseMembership(c.GetOldValue(), 10) != diff.NotMember ||
			diff.ParseMembership(c.GetNewValue(), 10) != diff.Tagged || diff.ParseMembership(c.GetNewValue(), 1) != diff.Untagged) {
			t.Errorf("port %d: %q to %q", n, c.GetOldValue(), c.GetNewValue())
		}
	}
	if len(findChanges(plan, modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE, 0, 40)) != 1 {
		t.Errorf("VLAN 40 exists only by a PVID, want VLAN_CREATE 40 in %v", plan.GetChanges())
	}
	s.applyOK(t, same)
	if p := e.api.find(t, "interface/bridge/port", "interface", "ether4"); p["frame-types"] != "admit-all" {
		t.Errorf("ether4: frame-types=%s", p["frame-types"])
	}
	if p := e.api.find(t, "interface/bridge/port", "interface", "ether5"); p["ingress-filtering"] != "true" {
		t.Errorf("ether5: ingress-filtering=%s", p["ingress-filtering"])
	}
	if e.staticRow(t, "40") == nil {
		t.Error("no static entry of VLAN 40")
	}

	// ether3 moves to VLAN 10. VLAN 30 goes away.
	s.applyOK(t, desired(vlanIDs(1, 10, 20, 40, 99), access(2, 10)))
	wantPort(t, s.collect(t).GetConfig(), 2, 10, []int32{10}, nil)
	for _, vlan := range []string{"20", "30"} {
		if got := e.listed(t, vlan, "ether3"); got != "" {
			t.Errorf("VLAN %s still lists ether3 as %q", vlan, got)
		}
	}
	if e.staticRow(t, "30") != nil {
		t.Error("VLAN 30 is still there")
	}
	if e.listed(t, "20", "ether2") != "tagged" {
		t.Error("VLAN 20 lost the uplink")
	}

	// "Allow All": each VLAN of the table is tagged, except the untagged one.
	all := trunk(3, 1)
	all.TagAll = true
	s.applyOK(t, desired(vlanIDs(1, 10, 20, 40, 99), all))
	wantPort(t, s.collect(t).GetConfig(), 3, 1, []int32{1}, []int32{10, 20, 40, 99})
}

func scenarioProtected(t *testing.T, e *env) {
	e.reset(t)
	s := e.session(t)
	want := desired(vlanIDs(1, 20, 99), // VLAN 10 goes away, and the uplink is in it
		&modelv1.PortConfig{Index: 1, Enabled: proto.Bool(false), Pvid: proto.Int32(20), Untagged: []int32{20}, Tagged: []int32{10}},
		access(2, 20))

	for _, removeTags := range []bool{false, true} {
		t.Run(fmt.Sprintf("tags removed by hand=%v", removeTags), func(t *testing.T) {
			plan := s.plan(t, want)
			var refused []int
			for i, c := range plan.GetChanges() {
				if c.GetPort() == 1 || (c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE && c.GetVlan() == 10) {
					refused = append(refused, i)
					if !slices.Contains(c.GetTags(), "protected-port") {
						t.Errorf("no tag protected-port: %v", c)
					}
					if removeTags {
						c.Tags = nil
					}
				}
			}
			if len(refused) < 4 {
				t.Fatalf("want PVID, membership and enable of port 1 and the delete of VLAN 10, got %v", plan.GetChanges())
			}
			res := s.apply(t, plan)
			for i, r := range res.GetResults() {
				if slices.Contains(refused, i) {
					if r.GetOk() || !strings.Contains(r.GetError(), "refused") {
						t.Errorf("%v: ok=%v error=%q, want refused", plan.GetChanges()[i], r.GetOk(), r.GetError())
					}
				} else if !r.GetOk() {
					t.Errorf("%v: %s", plan.GetChanges()[i], r.GetError())
				}
			}
			if e.staticRow(t, "10") == nil || e.listed(t, "10", "ether2") != "tagged" {
				t.Error("VLAN 10 of the protected port changed")
			}
			if e.listed(t, "20", "ether3") != "untagged" || e.listed(t, "20", "ether2") != "" {
				t.Error("VLAN 20 is not as planned")
			}
		})
	}
}

func scenarioOwnVLAN(t *testing.T, e *env) {
	e.reset(t)
	// VLAN 50 is a VLAN of the device without a static entry.
	e.api.add(t, "interface/vlan", map[string]string{"name": "own", "interface": "bridge", "vlan-id": "50"})
	e.waitListed(t, "50", "bridge", "tagged")
	s := e.session(t)
	if got := vlanList(s.collect(t).GetConfig()); got != "1 10:office 50 99" {
		t.Errorf("VLANs %q", got)
	}
	bridgeStays := func(t *testing.T) {
		t.Helper()
		for _, vlan := range []string{"50", "99"} {
			if got := e.listed(t, vlan, "bridge"); got != "tagged" {
				t.Errorf("VLAN %s lists the bridge as %q", vlan, got)
			}
		}
	}

	// UniFi does not know the VLANs of the device: they are not in the desired table.
	plan := s.applyOK(t, desired(vlanIDs(1, 10), access(2, 1)))
	if len(plan.GetChanges()) != 0 {
		t.Errorf("changes: %v", plan.GetChanges())
	}

	s.applyOK(t, desired(vlanIDs(1, 10, 50, 99), trunk(2, 1, 50, 99)))
	bridgeStays(t)
	for _, vlan := range []string{"50", "99"} {
		if got := e.listed(t, vlan, "ether3"); got != "tagged" {
			t.Errorf("VLAN %s lists ether3 as %q", vlan, got)
		}
	}
	wantPort(t, s.collect(t).GetConfig(), 2, 1, []int32{1}, []int32{50, 99})

	plan = s.applyOK(t, desired(vlanIDs(1, 10), access(2, 1)))
	for _, c := range plan.GetChanges() {
		if c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE {
			t.Errorf("delete of a VLAN of the device: %v", c)
		}
	}
	bridgeStays(t)
	for _, vlan := range []string{"50", "99"} {
		if got := e.listed(t, vlan, "ether3"); got != "" {
			t.Errorf("VLAN %s still lists ether3 as %q", vlan, got)
		}
	}

	// A delete that the plan did not have, added by hand.
	forged := s.plan(t, desired(vlanIDs(1, 10), access(2, 1)))
	forged.Changes = append(forged.Changes, &modelv1.Change{
		Kind: modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE, Vlan: 99, Field: "vlan", OldValue: "99",
	})
	res := s.apply(t, forged)
	if r := res.GetResults()[len(res.GetResults())-1]; r.GetOk() {
		t.Error("the delete of VLAN 99 passed")
	}
	if e.staticRow(t, "99") == nil {
		t.Error("the entry of VLAN 99 is gone")
	}
	bridgeStays(t)
}

func scenarioFailure(t *testing.T, e *env) {
	setup := func(t *testing.T) *session {
		t.Helper()
		e.reset(t)
		e.vlanRow(t, map[string]string{"vlan-ids": "30", "tagged": "ether5"})
		return e.session(t)
	}
	want := desired(vlanIDs(1, 10, 20, 99), // VLAN 30 goes away
		access(2, 20), tagged(3, 10, 20), access(4, 1), disabled(5))

	clean := setup(t)
	clean.applyOK(t, want)
	n := clean.writeCount()
	if n < 5 {
		t.Fatalf("only %d writes in the clean run", n)
	}
	key := func(c *modelv1.Change) string {
		return fmt.Sprintf("%s port=%d vlan=%d %s", c.GetKind(), c.GetPort(), c.GetVlan(), c.GetField())
	}

	for i := 1; i <= n; i++ {
		for _, mode := range []faultMode{faultFail, faultDrop} {
			t.Run(fmt.Sprintf("write %d %s", i, mode), func(t *testing.T) {
				s := setup(t)
				plan := s.plan(t, want)
				s.proxy.arm(i, mode)
				res := s.apply(t, plan)
				writes, failed := s.proxy.log()
				s.proxy.arm(0, faultNone)
				if failed == "" {
					t.Fatalf("only %d writes: %v", len(writes), writes)
				}
				if count := len(slices.DeleteFunc(writes, func(w string) bool { return w != failed })); count != 1 {
					t.Errorf("the failed write was sent %d times: %s", count, failed)
				}

				failedChanges := map[string]bool{}
				done := 0
				for j, r := range res.GetResults() {
					if r.GetOk() {
						done++
						continue
					}
					if r.GetError() == "" {
						t.Errorf("no error text for %v", plan.GetChanges()[j])
					}
					failedChanges[key(plan.GetChanges()[j])] = true
				}
				if len(failedChanges) == 0 {
					t.Fatalf("no change failed, the write was %s", failed)
				}
				if done == 0 {
					t.Errorf("no change passed, the write was %s", failed)
				}
				rest := s.plan(t, want)
				for _, c := range rest.GetChanges() {
					if !failedChanges[key(c)] {
						t.Errorf("after %s: change %v is not done, but no result named it", failed, c)
					}
				}
				// Without the fault the rest goes through.
				s.applyOK(t, want)
			})
		}
	}
}

func scenarioMgmtVLAN(t *testing.T, e *env) {
	e.reset(t)
	s := e.session(t)
	current := func(want int32, what string) {
		t.Helper()
		cfg, err := s.sys.CurrentSystem(timeoutContext(t), 1)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.GetMgmtVlan() != want {
			t.Errorf("%s: management VLAN %d, want %d", what, cfg.GetMgmtVlan(), want)
		}
	}
	current(0, "the device does not have the address that the driver uses")

	// The fault proxy connects to the device from 127.0.0.1, so this is the address of the device for the driver.
	id := e.api.add(t, "ip/address", map[string]string{"address": "127.0.0.1/32", "interface": "mgmt"})
	current(99, "address on the VLAN interface")

	plan, err := s.sys.PlanSystem(timeoutContext(t), 1, &modelv1.SystemConfig{MgmtVlan: 99, NtpServers: []string{"192.0.2.1"}, Timezone: "UTC"})
	if err != nil || len(plan.GetChanges()) != 0 {
		t.Errorf("plan with the current VLAN: %v, %v", plan.GetChanges(), err)
	}
	plan, err = s.sys.PlanSystem(timeoutContext(t), 1, &modelv1.SystemConfig{MgmtVlan: 10})
	if err != nil || len(plan.GetChanges()) != 1 || plan.GetChanges()[0].GetKind() != modelv1.ChangeKind_CHANGE_KIND_SYSTEM_MGMT_VLAN {
		t.Fatalf("plan for VLAN 10: %v, %v", plan.GetChanges(), err)
	}
	res, err := s.sys.ApplySystem(timeoutContext(t), 1, plan)
	if err != nil || countErrors(res) != 1 {
		t.Errorf("apply system: %v, %v", res.GetResults(), err)
	}
	current(99, "after ApplySystem")

	e.api.remove(t, "ip/address", id)
	e.api.add(t, "ip/address", map[string]string{"address": "127.0.0.1/32", "interface": "bridge"})
	current(1, "address on the bridge")

	// The bridge handles a frame with a service tag as untagged, so the VLAN is not the one of the interface.
	e.api.set(t, "interface/vlan", e.api.find(t, "interface/vlan", "name", "mgmt")[".id"], map[string]string{"use-service-tag": "true"})
	e.api.set(t, "ip/address", e.api.find(t, "ip/address", "address", "127.0.0.1/32")[".id"], map[string]string{"interface": "mgmt"})
	current(0, "address on a VLAN interface with a service tag")
	if n := s.writeCount(); n != 0 {
		t.Error("the system facet wrote to the device")
	}
}

// scenarioMakeBeforeBreak moves a port from tagged to untagged in VLAN 99 and stops each write once. After each
// failure the port still has the VLAN in one form.
func scenarioMakeBeforeBreak(t *testing.T, e *env) {
	setup := func(t *testing.T) *session {
		t.Helper()
		e.reset(t)
		e.api.set(t, "interface/bridge/port", e.portID(t, "ether3"), map[string]string{"frame-types": "admit-only-vlan-tagged"})
		e.api.set(t, "interface/bridge/vlan", e.staticRow(t, "99")[".id"], map[string]string{"tagged": "bridge,ether2,ether3"})
		return e.session(t)
	}
	want := desired(vlanIDs(1, 10, 99), trunk(2, 99, 10))

	// The writes: VLAN 10 gets ether3, the bridge port changes, VLAN 99 loses ether3.
	for write := 1; write <= 3; write++ {
		for _, mode := range []faultMode{faultFail, faultDrop} {
			t.Run(fmt.Sprintf("write %d %s", write, mode), func(t *testing.T) {
				s := setup(t)
				plan := s.plan(t, want)
				s.proxy.arm(write, mode)
				res := s.apply(t, plan)
				writes, failed := s.proxy.log()
				s.proxy.arm(0, faultNone)
				if failed == "" || countErrors(res) == 0 {
					t.Fatalf("writes %v, results %v", writes, res.GetResults())
				}
				if e.listed(t, "99", "ether3") == "" {
					t.Errorf("ether3 lost VLAN 99 after %s, writes %v", failed, writes)
				}
				s.applyOK(t, want)
				e.waitListed(t, "99", "ether3", "untagged")
			})
		}
	}
}

// scenarioHandChange adds the protected uplink to a VLAN table entry by hand while an apply runs.
func scenarioHandChange(t *testing.T, e *env) {
	e.reset(t)
	id := e.vlanRow(t, map[string]string{"vlan-ids": "20", "tagged": "ether5"})
	s := e.session(t)
	plan := s.plan(t, desired(vlanIDs(1, 10, 20, 99), trunk(2, 1, 20)))
	// The apply reads the VLAN interfaces after the VLAN table.
	s.proxy.before("/rest/interface/vlan", func() {
		status, data, err := e.api.do(http.MethodPatch, "interface/bridge/vlan/"+id, map[string]string{"tagged": "ether5,ether2"})
		if err != nil || status != http.StatusOK {
			t.Errorf("change by hand: status %d, error %v: %s", status, err, data)
		}
	})
	res, err := s.sw.ApplyPorts(timeoutContext(t), 1, plan) // s.apply expects that the uplink does not change
	if err != nil || countErrors(res) != 0 {
		t.Fatalf("apply: %v, %v", res.GetResults(), err)
	}
	for _, name := range []string{"ether2", "ether3", "ether5"} {
		if got := e.listed(t, "20", name); got != "tagged" {
			t.Errorf("VLAN 20 lists %s as %q", name, got)
		}
	}
}

// scenarioBlockedVLAN has a port that is tagged in the management VLAN but drops tagged frames. A push that lets
// them in must show that in the change, also when it changes another VLAN too.
func scenarioBlockedVLAN(t *testing.T, e *env) {
	e.reset(t)
	e.api.set(t, "interface/bridge/port", e.portID(t, "ether3"),
		map[string]string{"frame-types": "admit-only-untagged-and-priority-tagged"})
	e.api.set(t, "interface/bridge/vlan", e.staticRow(t, "99")[".id"], map[string]string{"tagged": "bridge,ether2,ether3"})
	s := e.session(t)

	want := desired(vlanIDs(1, 10, 99), trunk(2, 1, 10, 99))
	plan := s.plan(t, want)
	found := findChanges(plan, modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP, 2, 0)
	if len(found) != 1 {
		t.Fatalf("changes %v", plan.GetChanges())
	}
	c := plan.GetChanges()[found[0]]
	if diff.ParseMembership(c.GetOldValue(), 99) != diff.NotMember || diff.ParseMembership(c.GetNewValue(), 99) != diff.Tagged {
		t.Errorf("the gate does not see that VLAN 99 starts to work: %q to %q", c.GetOldValue(), c.GetNewValue())
	}
	s.applyOK(t, want)
}

// scenarioOddNames renames two interfaces. The monitor command does not take the name "1" as a name.
func scenarioOddNames(t *testing.T, e *env) {
	e.reset(t)
	ids := map[string]string{}
	for from, to := range map[string]string{"ether3": "a b", "ether4": "1"} {
		id := e.api.find(t, "interface/ethernet", "name", from)[".id"]
		e.api.set(t, "interface/ethernet", id, map[string]string{"name": to})
		t.Cleanup(func() { e.api.set(t, "interface/ethernet", id, map[string]string{"name": from}) })
		ids[to] = id
	}
	named := *e
	named.ports = []string{"ether2", "a b", "1", "ether5", "ether6"}
	snap := named.session(t).collect(t)
	for name, id := range ids {
		var mon []map[string]string
		data := e.api.call(t, http.MethodPost, "interface/ethernet/monitor",
			map[string]string{"numbers": id, "once": "", ".proplist": "name,full-duplex"})
		if err := json.Unmarshal(data, &mon); err != nil || len(mon) != 1 || mon[0]["name"] != name {
			t.Fatalf("monitor of %s: %v: %s", id, err, data)
		}
		st := portState(t, snap, named.number(name))
		if !st.GetLinkUp() || st.GetFullDuplex() != (mon[0]["full-duplex"] == "true") {
			t.Errorf("%s: %v, the device has %v", name, st, mon[0])
		}
	}
}

// scenarioUnsafeNames gives ether3 names that RouterOS reads as ether2 in a list of names. The driver must refuse them.
func scenarioUnsafeNames(t *testing.T, e *env) {
	e.reset(t)
	id := e.api.find(t, "interface/ethernet", "name", "ether3")[".id"]
	uplink := e.api.find(t, "interface/ethernet", "name", "ether2")[".id"]
	t.Cleanup(func() { e.api.set(t, "interface/ethernet", id, map[string]string{"name": "ether3"}) })
	for _, name := range []string{uplink, " ether2", `"ether2"`, `x"ether2`, "{ether2}", "-{ether2"} {
		e.api.set(t, "interface/ethernet", id, map[string]string{"name": name})
		// ether3 is not in the list of ports here, but it is a port of the bridge.
		_, err := e.open(t, e.url, []int32{1}, map[string]string{"ports": "ether2,ether4"})
		if err == nil || !strings.Contains(err.Error(), strconv.Quote(name)+" is not safe") {
			t.Errorf("name %q: error %v", name, err)
		}
	}
}
