// SPDX-License-Identifier: BSD-2-Clause

// Package mikrotiktest is a fake RouterOS v7 switch for tests. It serves the part of the REST API that the driver
// "mikrotik" and its tests use, with the behavior that was measured on a CHR: validation errors, status codes,
// dynamic VLAN rows and properties that are absent without VLAN filtering.
//
// A new Device is like a new CHR: the interfaces ether1 to etherN and "lo", and no bridge. A test builds its layout
// with Do, Must and Patch, which take the same requests as a real device, or with DefaultLayout.
//
//	d := mikrotiktest.Start(t)
//	d.DefaultLayout()
//	cfg := driver.TargetConfig{Address: d.URL(), Username: d.Username, Password: d.Password}
//
// All methods are safe for concurrent use.
package mikrotiktest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Request is one request that the device got.
type Request struct {
	Method string
	Path   string // without "/rest/", for example "interface/bridge/port/*3"
	Body   string // JSON, empty for a request without a body
}

// Fault changes the answer to a request. See Device.OnRequest.
type Fault struct {
	Status int    // answer with this status and do nothing
	Detail string // "detail" of the error answer
	Drop   bool   // close the connection without an answer
	Ignore bool   // answer with success and change nothing
}

// Device is the fake switch.
type Device struct {
	Username, Password string

	t   testing.TB
	srv *httptest.Server

	mu      sync.Mutex
	tables  map[string][]record
	nextID  int
	version string
	writes  []string
	hook    func(Request) *Fault
}

// Option changes how Start makes a device.
type Option func(*options)

type options struct {
	ports int
	tls   bool
}

// WithPorts sets the number of ether interfaces. The default is 8.
func WithPorts(n int) Option { return func(o *options) { o.ports = n } }

// WithTLS serves HTTPS with a self-signed certificate. The certificate is valid for 127.0.0.1 and ::1, not for
// "localhost".
func WithTLS() Option { return func(o *options) { o.tls = true } }

// Start starts a device and stops it at the end of the test.
func Start(t testing.TB, opts ...Option) *Device {
	t.Helper()
	o := options{ports: 8}
	for _, f := range opts {
		f(&o)
	}
	d := &Device{
		Username: "admin", Password: "fake-Passw0rd-for-tests",
		t: t, tables: map[string][]record{}, version: "7.25.3 (stable)",
	}
	for i := 1; i <= o.ports; i++ {
		name := "ether" + strconv.Itoa(i)
		mac := fmt.Sprintf("00:00:5E:00:53:%02X", i)
		d.insert(menuEthernet, record{
			"name": name, "default-name": name, "disabled": "false", "mac-address": mac, "orig-mac-address": mac,
		})
	}
	d.insert(menuLoopback, record{"name": "lo", "disabled": "false", "mac-address": "00:00:00:00:00:00"})

	d.srv = httptest.NewUnstartedServer(d)
	d.srv.Config.ErrorLog = log.New(io.Discard, "", 0) // refused TLS handshakes are part of the tests
	if o.tls {
		d.srv.StartTLS()
	} else {
		d.srv.Start()
	}
	t.Cleanup(d.srv.Close)
	return d
}

// URL is the address of the device: http://127.0.0.1:port, or https:// with WithTLS.
func (d *Device) URL() string { return d.srv.URL }

// CertPEM is the certificate of a device with TLS.
func (d *Device) CertPEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: d.srv.Certificate().Raw})
}

// CertSHA256 is the fingerprint of the certificate of a device with TLS, as lower case hex.
func (d *Device) CertSHA256() string {
	sum := sha256.Sum256(d.srv.Certificate().Raw)
	return hex.EncodeToString(sum[:])
}

// OnRequest sets a function that sees each request with a correct login before the device does it. A nil result
// means a normal answer. The function can call methods of the Device.
func (d *Device) OnRequest(f func(Request) *Fault) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.hook = f
}

// Writes lists the write requests (PUT, PATCH, DELETE) that arrived since the last ResetWrites, as
// "METHOD path body". It includes the requests that failed. Do, Must and Patch are not in the list.
func (d *Device) Writes() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.writes)
}

// ResetWrites empties the list of Writes.
func (d *Device) ResetWrites() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.writes = nil
}

// Do runs one request on the device, without HTTP. path has no "/rest/", for example "interface/bridge/port". It
// returns the new or changed record.
func (d *Device) Do(method, path string, body map[string]string) (map[string]string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	status, reply := d.serve(method, path, nil, body)
	if status >= 300 {
		e, _ := reply.(errorReply)
		return nil, fmt.Errorf("%s %s: %d %s", method, path, status, e.Detail)
	}
	r, _ := reply.(record)
	return maps.Clone(r), nil
}

// Must runs Do, stops the test when it fails and returns the .id of the record.
func (d *Device) Must(method, path string, body map[string]string) string {
	d.t.Helper()
	r, err := d.Do(method, path, body)
	if err != nil {
		d.t.Fatal(err)
	}
	return r[".id"]
}

// ID returns the .id of the first record of menu that has this value. It stops the test when there is none.
func (d *Device) ID(menu, key, value string) string {
	d.t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, r := range d.list(menu) {
		if r[key] == value {
			return r[".id"]
		}
	}
	d.t.Fatalf("mikrotiktest: %s has no record with %s=%s", menu, key, value)
	return ""
}

// Patch changes the first record of menu that has this value.
func (d *Device) Patch(menu, key, value string, body map[string]string) {
	d.t.Helper()
	d.Must("PATCH", menu+"/"+d.ID(menu, key, value), body)
}

// Force sets a property that REST cannot set on a real device, for example "dynamic" or "invalid".
func (d *Device) Force(menu, key, value, property, to string) {
	d.t.Helper()
	id := d.ID(menu, key, value)
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, r := d.find(menu, id); r != nil {
		r[property] = to
	}
}

// DefaultLayout makes the usual layout: the bridge "bridge" with all ether ports and VLAN filtering (VLAN 1
// untagged), the VLAN interface "mgmt" with VLAN 99 and the address 127.0.0.1/8 on the bridge, and the VLAN table
// entry 99 with tagged = bridge, ether1.
func (d *Device) DefaultLayout() {
	d.t.Helper()
	d.Must("PUT", menuBridge, map[string]string{"name": "bridge"})
	d.mu.Lock()
	ethers := d.list(menuEthernet)
	d.mu.Unlock()
	for _, e := range ethers {
		d.Must("PUT", menuPort, map[string]string{"bridge": "bridge", "interface": e["name"]})
	}
	d.Must("PUT", menuVLANIf, map[string]string{"name": "mgmt", "interface": "bridge", "vlan-id": "99"})
	d.Must("PUT", menuAddress, map[string]string{"address": "127.0.0.1/8", "interface": "mgmt"})
	d.Must("PUT", menuRow, map[string]string{"bridge": "bridge", "vlan-ids": "99", "tagged": "bridge,ether1"})
	d.Patch(menuBridge, "name", "bridge", map[string]string{"vlan-filtering": "true"})
}

// Row is one static entry of the bridge VLAN table.
type Row struct {
	ID, Bridge, VLANIDs, Comment string
	Tagged, Untagged             []string
	Disabled                     bool
}

// Rows lists the static VLAN entries in the order of creation.
func (d *Device) Rows() []Row {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []Row
	for _, r := range d.tables[menuRow] {
		out = append(out, Row{
			ID: r[".id"], Bridge: r["bridge"], VLANIDs: r["vlan-ids"], Comment: r["comment"],
			Tagged: split(r["tagged"]), Untagged: split(r["untagged"]), Disabled: r["disabled"] == "true",
		})
	}
	return out
}

// Row returns the static entry that has this VLAN.
func (d *Device) Row(vlan int) (Row, bool) {
	for _, r := range d.Rows() {
		if ids, err := parseIDs(r.VLANIDs); err == nil && slices.Contains(ids, vlan) {
			return r, true
		}
	}
	return Row{}, false
}

// Port is the state of one interface.
type Port struct {
	Bridge           string // empty when the interface is not a bridge port
	PVID             int
	FrameTypes       string
	IngressFiltering bool
	Disabled         bool // the interface is disabled
}

// Port returns the state of the interface with this name.
func (d *Device) Port(name string) (Port, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	i := d.iface(name)
	if i == nil {
		return Port{}, false
	}
	p := Port{Disabled: i["disabled"] == "true"}
	for _, r := range d.tables[menuPort] {
		if r["interface"] == name {
			p.Bridge, p.FrameTypes = r["bridge"], r["frame-types"]
			p.PVID, _ = strconv.Atoi(r["pvid"])
			p.IngressFiltering = r["ingress-filtering"] == "true"
		}
	}
	return p, true
}

// SetLink sets the link of an ether interface. It is up at the start.
func (d *Device) SetLink(name string, up bool) {
	d.set(name, map[string]string{"_down": strconv.FormatBool(!up)})
}

// SetRate sets the link rate that monitor reports, for example "2.5Gbps". The rate is empty at the start, as on CHR.
func (d *Device) SetRate(name, rate string, fullDuplex bool) {
	d.set(name, map[string]string{"_rate": rate, "_full-duplex": strconv.FormatBool(fullDuplex)})
}

// SetSupported sets the link modes that monitor reports, for example "100M-baseT-full,1G-baseT-full". The list is
// empty at the start, as on CHR.
func (d *Device) SetSupported(name, modes string) {
	d.set(name, map[string]string{"_supported": modes})
}

// Counters are the traffic counters of an interface.
type Counters struct {
	RxBytes, TxBytes, RxPackets, TxPackets, RxErrors, TxErrors uint64
}

// SetCounters sets the counters of an ether interface.
func (d *Device) SetCounters(name string, c Counters) {
	u := func(v uint64) string { return strconv.FormatUint(v, 10) }
	d.set(name, map[string]string{
		"rx-byte": u(c.RxBytes), "tx-byte": u(c.TxBytes), "rx-packet": u(c.RxPackets), "tx-packet": u(c.TxPackets),
		"rx-error": u(c.RxErrors), "tx-error": u(c.TxErrors),
	})
}

// SetVersion sets the RouterOS version of system/resource.
func (d *Device) SetVersion(v string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.version = v
}

// AddEthernet adds an ether interface, as a new module does.
func (d *Device) AddEthernet(name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	mac := fmt.Sprintf("00:00:5E:00:53:%02X", 0x80+d.nextID%0x70)
	d.insert(menuEthernet, record{
		"name": name, "default-name": name, "disabled": "false", "mac-address": mac, "orig-mac-address": mac,
	})
}

func (d *Device) set(name string, values map[string]string) {
	d.t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, r := range d.tables[menuEthernet] {
		if r["name"] == name {
			for k, v := range values {
				r[k] = v
			}
			return
		}
	}
	d.t.Errorf("mikrotiktest: no ether interface %q", name)
}

func split(list string) []string {
	if list == "" {
		return nil
	}
	return strings.Split(list, ",")
}
