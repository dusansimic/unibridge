// SPDX-License-Identifier: BSD-2-Clause

package mikrotik

import (
	"bytes"
	"encoding/base64"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/mikrotik/mikrotiktest"
)

func TestParseAddress(t *testing.T) {
	for address, want := range map[string]string{
		"10.0.0.2":                     "https://10.0.0.2/rest/",
		"switch.lan:8443":              "https://switch.lan:8443/rest/",
		"https://switch.lan/":          "https://switch.lan/rest/",
		"HTTPS://switch.lan:443":       "https://switch.lan:443/rest/",
		"fd00::1":                      "https://[fd00::1]/rest/",
		"[fd00::1]:8443":               "https://[fd00::1]:8443/rest/",
		"https://[fd00::1]":            "https://[fd00::1]/rest/",
		"fe80::1%eth0":                 "https://[fe80::1%25eth0]/rest/",
		"https://[fe80::1%25eth0]:443": "https://[fe80::1%25eth0]:443/rest/",
		"http://127.0.0.1:80":          "http://127.0.0.1:80/rest/",
		"http://[::1]":                 "http://[::1]/rest/",
		"http://localhost:8080":        "http://localhost:8080/rest/",
	} {
		e, err := parseAddress(address)
		if err != nil || e.base() != want {
			t.Errorf("%q: %q %v, want %q", address, e.base(), err, want)
		} else if _, err := http.NewRequest(http.MethodGet, e.base(), nil); err != nil {
			t.Errorf("%q: %v", address, err)
		}
	}
	for _, address := range []string{
		"", "ftp://hidden", "http://10.0.0.2", "http://hidden.lan", "hidden.lan/rest", "hidden.lan?x=1", "hidden.lan#x",
		"hidden.lan:0", "hidden.lan:x", "hidden.lan:", "[hidden.lan]", "[fd00::1", "[fd00::1]x", "a b",
		"admin:hidden@10.0.0.2", "https://admin:hidden@10.0.0.2", "https://admin:hid/den@10.0.0.2", "hidden://admin:x@h",
	} {
		_, err := parseAddress(address)
		if err == nil {
			t.Errorf("%q: no error", address)
		} else if strings.Contains(err.Error(), "hid") || strings.Contains(err.Error(), "10.0.0.2") {
			t.Errorf("%q: the error shows the address: %v", address, err)
		}
	}
}

// RouterOS refuses "%2A", so the "*" of an ID must stay as it is.
func TestIDStaysRaw(t *testing.T) {
	req, err := http.NewRequest(http.MethodPatch, "https://h/rest/interface/bridge/port/*1A", nil)
	if err != nil || req.URL.EscapedPath() != "/rest/interface/bridge/port/*1A" {
		t.Fatalf("%q %v", req.URL.EscapedPath(), err)
	}
}

func TestTLS(t *testing.T) {
	d := layout(t, mikrotiktest.WithTLS())
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, d.CertPEM(), 0o600); err != nil {
		t.Fatal(err)
	}
	pin := strings.ToUpper(d.CertSHA256())
	colons := pin[:2] + ":" + pin[2:]
	wrong := strings.Repeat("ab", 32)
	localhost := strings.Replace(d.URL(), "127.0.0.1", "localhost", 1)
	for _, tc := range []struct {
		name, address string
		options       map[string]string
		want          string // empty: Open works
	}{
		{"system CAs", d.URL(), nil, "certificate"},
		{"ca_file", d.URL(), map[string]string{"ca_file": ca}, ""},
		{"ca_file, wrong name", localhost, map[string]string{"ca_file": ca}, "localhost"},
		{"cert_sha256", d.URL(), map[string]string{"cert_sha256": pin}, ""},
		{"cert_sha256 with colons, other name", localhost, map[string]string{"cert_sha256": colons}, ""},
		{"wrong cert_sha256", d.URL(), map[string]string{"cert_sha256": wrong}, "the device sent " + d.CertSHA256()},
		{"both options", d.URL(), map[string]string{"cert_sha256": pin, "ca_file": ca}, "only one"},
		{"short fingerprint", d.URL(), map[string]string{"cert_sha256": "abcd"}, "64 hex digits"},
		{"pin with http", "http://127.0.0.1:1", map[string]string{"cert_sha256": pin}, "need https"},
		{"ca_file with http", "http://127.0.0.1:1", map[string]string{"ca_file": ca}, "need https"},
		{"no file", d.URL(), map[string]string{"ca_file": ca + ".none"}, "ca_file"},
		{"endless file", d.URL(), map[string]string{"ca_file": "/dev/zero"}, "not a regular file"},
		{"http to the network", "http://192.0.2.1", nil, "password"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config(d)
			cfg.Address, cfg.Options = tc.address, tc.options
			tg, err := Open(t.Context(), cfg)
			switch {
			case tc.want == "" && err != nil:
				t.Fatal(err)
			case tc.want == "":
				_ = tg.Close()
			case err == nil || !strings.Contains(err.Error(), tc.want):
				t.Fatalf("error %v, want %q", err, tc.want)
			}
		})
	}
}

// secrets fails when text has the password or a base64 form of it.
func noSecrets(t *testing.T, cfg driver.TargetConfig, text string) {
	t.Helper()
	for _, s := range []string{cfg.Password, cfg.Username + ":" + cfg.Password} {
		for _, form := range []string{s, base64.StdEncoding.EncodeToString([]byte(s)), base64.RawStdEncoding.EncodeToString([]byte(s))} {
			if form != cfg.Username+":"+cfg.Password && strings.Contains(text, form) {
				t.Fatalf("the password is in %q", text)
			}
		}
	}
}

func TestPasswordIsNeverShown(t *testing.T) {
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	d := layout(t)
	cfg := config(d)
	echo := "bad request with " + d.Password +
		" " + base64.StdEncoding.EncodeToString([]byte(d.Password)) +
		" Basic " + base64.StdEncoding.EncodeToString([]byte(d.Username+":"+d.Password))
	var fail atomic.Value
	fail.Store("system/resource")
	d.OnRequest(func(r mikrotiktest.Request) *mikrotiktest.Fault {
		if strings.HasPrefix(r.Path, fail.Load().(string)) {
			return &mikrotiktest.Fault{Status: 400, Detail: echo}
		}
		return nil
	})
	_, err := Open(t.Context(), cfg)
	if err == nil || !strings.Contains(err.Error(), "bad request with ***") {
		t.Fatal(err)
	}
	noSecrets(t, cfg, err.Error())

	fail.Store("nothing")
	tg := open(t, cfg)
	p := plan(t, tg, desired(ids(1, 10), port(2, 10, ids(10), nil)))
	fail.Store(menuRow + "/")
	d.OnRequest(func(r mikrotiktest.Request) *mikrotiktest.Fault {
		if r.Method != http.MethodGet {
			return &mikrotiktest.Fault{Status: 400, Detail: echo}
		}
		return nil
	})
	for _, r := range apply(t, tg, p).GetResults() {
		noSecrets(t, cfg, r.GetError())
	}
	d.OnRequest(func(mikrotiktest.Request) *mikrotiktest.Fault {
		return &mikrotiktest.Fault{Status: 400, Detail: strings.Repeat("x", 290) + echo}
	})
	for _, r := range apply(t, tg, p).GetResults() {
		noSecrets(t, cfg, r.GetError())
		if strings.Contains(r.GetError(), d.Password[:8]) || len(r.GetError()) > 500 {
			t.Fatalf("long device text: %q", r.GetError())
		}
	}
	_, err = tg.CollectPorts(t.Context(), 1)
	if err == nil {
		t.Fatal("no error")
	}
	noSecrets(t, cfg, err.Error())
	if !strings.Contains(log.String(), "1=ether1 2=ether2") {
		t.Fatalf("the log does not show the port numbers: %s", log.String())
	}
	noSecrets(t, cfg, log.String())
}

func TestRedirectAndForeignBody(t *testing.T) {
	var hits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer other.Close()
	var status atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status.Load() == http.StatusFound {
			http.Redirect(w, r, other.URL, http.StatusFound)
			return
		}
		w.WriteHeader(int(status.Load()))
		_, _ = w.Write([]byte("<html>device page " + r.Header.Get("Authorization") + "</html>"))
	}))
	defer srv.Close()
	cfg := driver.TargetConfig{Name: "lab", Address: srv.URL, Username: "admin", Password: "fake-Passw0rd"}
	for code, want := range map[int32]string{
		http.StatusFound:     "does not follow redirects",
		http.StatusForbidden: "/ip/service/webserver",
		http.StatusOK:        "not the expected JSON",
	} {
		status.Store(code)
		_, err := Open(t.Context(), cfg)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "device page") {
			t.Fatalf("status %d: %v, want %q", code, err, want)
		}
		noSecrets(t, cfg, err.Error())
	}
	if hits.Load() != 0 {
		t.Fatal("the redirect was followed")
	}
}

func TestCurrentSystem(t *testing.T) {
	mgmt := func(t *testing.T, tg *Target) int32 {
		t.Helper()
		cur, err := tg.CurrentSystem(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		return cur.GetMgmtVlan()
	}
	d := layout(t)
	d.Must("DELETE", menuPort+"/"+d.ID(menuPort, "interface", "ether8"), nil)
	cfg := config(d)
	cfg.ProtectedPorts = ids(1, 8)
	tg := open(t, cfg)
	move := func(iface string) {
		d.Patch("ip/address", "address", "127.0.0.1/8", map[string]string{"interface": iface})
	}
	for _, tc := range []struct {
		iface string
		want  int32
	}{{"mgmt", 99}, {"bridge", 1}, {"ether8", 0}, {"lo", 0}, {"ether2", 1}} {
		move(tc.iface) // the actual interface of a bridge port is the bridge
		if got := mgmt(t, tg); got != tc.want {
			t.Errorf("address on %s: %d, want %d", tc.iface, got, tc.want)
		}
	}
	move("mgmt")
	d.Patch("ip/address", "address", "127.0.0.1/8", map[string]string{"address": "192.0.2.1/24"})
	if got := mgmt(t, tg); got != 0 {
		t.Errorf("unknown address: %d", got)
	}
	d.OnRequest(func(r mikrotiktest.Request) *mikrotiktest.Fault {
		if r.Path == "ip/address" {
			return &mikrotiktest.Fault{Status: 500, Detail: "failure"}
		}
		return nil
	})
	if _, err := tg.CurrentSystem(t.Context(), 1); err == nil {
		t.Error("a read error must be an error")
	}
}

func TestMgmtVLAN(t *testing.T) {
	st := &state{
		bridge: "bridge", self: member{pvid: 1, frameTypes: admitAll},
		ifaces: map[string]ifaceRecord{
			"lo": {Type: "loopback"}, "ether1": {Type: "ether"}, "ether9": {Type: "ether"}, "wg": {Type: "wg"}, "outer": {Type: "vlan"},
		},
		bridged: map[string]*member{"ether1": {}},
		vlanIfs: map[string]int{"mgmt": 99, "iot": 20, "outer": 99},
		service: map[string]bool{"outer": true},
	}
	row := func(address, iface string) addressRecord { return addressRecord{Address: address, Interface: iface} }
	own := row("10.0.99.2/24", "mgmt")
	for _, tc := range []struct {
		name  string
		local string // address of unibridge
		rows  []addressRecord
		want  int
	}{
		{"direct", "10.0.99.9", []addressRecord{own, row("10.0.20.2/24", "iot")}, 99},
		{"bridge", "10.0.99.9", []addressRecord{row("10.0.99.2/24", "bridge")}, 1},
		{"actual interface", "10.0.99.9", []addressRecord{{Address: "10.0.99.2/24", Interface: "ether1", Actual: "bridge"}}, 1},
		{"off the bridge", "10.0.99.9", []addressRecord{row("10.0.99.2/24", "ether9")}, 0},
		{"unknown interface", "10.0.99.9", []addressRecord{row("10.0.99.2/24", "wg")}, 0},
		{"not found", "10.0.99.9", []addressRecord{row("10.0.99.3/24", "mgmt")}, 0},
		{"disabled", "10.0.99.9", []addressRecord{{Address: "10.0.99.2/24", Interface: "mgmt", Disabled: "true"}}, 0},
		{"routed, one VLAN", "10.5.0.1", []addressRecord{own, row("10.0.98.2/24", "mgmt"), row("192.0.2.1/24", "ether9"), row("127.0.0.1/8", "lo")}, 99},
		{"routed, other VLAN", "10.5.0.1", []addressRecord{own, row("10.0.20.2/24", "iot")}, 0},
		{"routed, unknown", "10.5.0.1", []addressRecord{own, row("10.9.0.1/24", "wg")}, 0},
		{"service tag", "10.0.99.9", []addressRecord{row("10.0.99.2/24", "outer")}, 0},
		{"same subnet, other VLAN", "10.0.99.9", []addressRecord{own, row("10.0.99.3/24", "iot")}, 0},
		{"same subnet, off the bridge", "10.0.99.9", []addressRecord{own, row("10.0.99.3/24", "ether9")}, 0},
		{"same subnet, same VLAN", "10.0.99.9", []addressRecord{own, row("10.0.99.3/24", "mgmt")}, 99},
		{"same address twice", "10.0.99.9", []addressRecord{own, row("10.0.99.2/24", "iot")}, 0},
	} {
		got := st.mgmtVLAN(tc.rows, netip.MustParseAddr(tc.local), netip.MustParseAddr("10.0.99.2"))
		if got != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, got, tc.want)
		}
	}
	st.self.frameTypes = admitTagged
	if got := st.mgmtVLAN([]addressRecord{row("fd00::2/64", "bridge")}, netip.MustParseAddr("fd00::9"), netip.MustParseAddr("fd00::2")); got != 0 {
		t.Errorf("bridge that takes tagged frames only: %d", got)
	}
}
