// SPDX-License-Identifier: BSD-2-Clause

package config

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) Lookup {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

const minimal = `
controller:
  inform_url: http://127.0.0.1:8080/inform
targets:
  - name: sw
    driver: sim
    units:
      - model: US8
`

func TestDefaults(t *testing.T) {
	c, err := Parse([]byte(minimal), env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.Admin.Listen != DefaultListen || c.Admin.SessionTTL != DefaultSessionTTL || c.Admin.IdleTTL != DefaultIdleTTL {
		t.Errorf("admin defaults: %+v", c.Admin)
	}
	if c.Database.Path != DefaultDatabasePath || c.Events.Retention != DefaultEventRetention {
		t.Errorf("db/events defaults: %+v %+v", c.Database, c.Events)
	}
	if c.Controller.ForgetAfter != DefaultForgetAfter {
		t.Errorf("controller defaults: %+v", c.Controller)
	}
	if c.Debug.RecordDir != "" {
		t.Errorf("the record mode must be off by default: %+v", c.Debug)
	}
	tg := c.Targets[0]
	if tg.Poll != 15*time.Second || tg.UnhealthyAfter != 3 {
		t.Errorf("target defaults: %+v", tg)
	}
	u := tg.Units[0]
	if u.Index != 1 || u.MAC != Auto || u.Serial != Auto || !u.Gate.GateEnabled() || u.Gate.MaxPorts != 2 {
		t.Errorf("unit defaults: %+v", u)
	}
}

func TestLog(t *testing.T) {
	c, err := Parse([]byte(minimal), env(nil))
	if err != nil || c.Log != (Log{}) {
		t.Fatalf("the default must stay empty: %+v %v", c, err)
	}
	c, err = Parse([]byte(minimal+"log: { format: text, level: \"${LEVEL}\" }\n"), env(map[string]string{"LEVEL": "debug"}))
	if err != nil || c.Log != (Log{Format: "text", Level: "debug"}) {
		t.Fatalf("%+v %v", c, err)
	}
	_, err = Parse([]byte(minimal+"log: { format: xml, level: loud }\n"), env(nil))
	if err == nil || !strings.Contains(err.Error(), "log.format") || !strings.Contains(err.Error(), "log.level") {
		t.Fatalf("want both errors, got %v", err)
	}
}

func TestPeekLog(t *testing.T) {
	for in, want := range map[string]Log{
		"log: { format: json, level: warn }\nnope: 1\ntargets: 3\n":      {Format: "json", Level: "warn"},
		"log: { format: \"${UB_TEST_NOPE:-text}\", level: loud }\n":      {Format: "text"},
		"log: { format: [json], level: ${UB_TEST_NOPE} }\ntargets: []\n": {},
		"log: json\n": {},
		"log:\n":      {},
		"log: {\n":    {},
		"":            {},
	} {
		if got := PeekLog([]byte(in)); got != want {
			t.Errorf("%q: %+v, want %+v", in, got, want)
		}
	}
}

func TestRecordDir(t *testing.T) {
	c, err := Parse([]byte(minimal+"debug: { record_dir: /data/record }\n"), env(nil))
	if err != nil || c.Debug.RecordDir != "/data/record" {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestExpansion(t *testing.T) {
	src := `
controller:
  inform_url: http://127.0.0.1:${PORT}/inform
admin:
  listen: ${ADDR:-127.0.0.1:9000}
database:
  path: ${DATA}/x.db
targets:
  - name: sw
    driver: sim
    poll: ${POLL}
    units:
      - index: ${IDX}
        ports: { uplink: 1 }
# comment with ${UNDEFINED_IN_COMMENT}
`
	c, err := Parse([]byte(src), env(map[string]string{"PORT": "18080", "DATA": "/tmp/d", "POLL": "5s", "IDX": "3"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Controller.InformURL != "http://127.0.0.1:18080/inform" || c.Admin.Listen != "127.0.0.1:9000" ||
		c.Database.Path != "/tmp/d/x.db" || c.Targets[0].Poll != 5*time.Second || c.Targets[0].Units[0].Index != 3 {
		t.Errorf("unexpected: %+v", c)
	}
}

func TestMissingEnv(t *testing.T) {
	_, err := Parse([]byte(strings.Replace(minimal, "8080", "${PORT}", 1)), env(nil))
	if err == nil || !strings.Contains(err.Error(), "PORT") {
		t.Fatalf("want undefined variable error, got %v", err)
	}
}

func TestValidation(t *testing.T) {
	tests := []struct {
		name, mutate, with, wantErr string
	}{
		{"hostname inform", "127.0.0.1:8080", "controller.local:8080", "IP literal"},
		{"forget on one reply", "controller:", "controller:\n  forget_after: 1", "forget_after"},
		{"https inform", "http://127.0.0.1", "https://127.0.0.1", "http scheme"},
		{"long serial", "model: US8", "model: US8\n        serial: ABCDEFGHIJKLM", "serial"},
		{"bad mac", "model: US8", "model: US8\n        mac: nope", "mac"},
		{"missing driver", "driver: sim", "driver: \"\"", "driver is required"},
		{"bad rule", "model: US8", "model: US8\n        gate: { auto_approve: [bogus] }", "unknown rule"},
		{"bad listen", "controller:", "admin: { listen: nope }\ncontroller:", "admin.listen"},
		{"unknown field", "driver: sim", "driver: sim\n    bogus: 1", "bogus"},
		{"cut value", "driver: sim", "driver: sim\n    options: {}\n    ? a@b\n    : 1", "line 7: field [redacted] not found in type config.Target (not shown"},
		{"typo and a comment with an at sign", "driver: sim", "# me@example.com\n    driver: sim\n    bogus: h", "field bogus not found"},
		{"tag", "driver: sim", "driver: sim\n    options: { token: !Summer }", "line 7: a value that starts with ! needs quotes"},
		{"empty units", "units:\n      - model: US8", "units: []", "units must not be empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := strings.Replace(minimal, tt.mutate, tt.with, 1)
			if src == minimal {
				t.Fatal("mutation did not apply")
			}
			_, err := Parse([]byte(src), env(nil))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("want error containing %q, got %v", tt.wantErr, err)
			}
		})
	}
}

func TestAddress(t *testing.T) {
	parse := func(addr string) (*Config, error) {
		return Parse([]byte(strings.Replace(minimal, "driver: sim", "driver: sim\n    address: \"${A}\"", 1)), env(map[string]string{"A": addr}))
	}
	for _, addr := range []string{
		"", "192.0.2.5", "192.0.2.5:9000", "switch.example", "switch.example:9000", "2001:db8::1", "[2001:db8::1]:9000", "fe80::1%40g0",
		"http://127.0.0.1:9000", "https://driver.example:9443", "https://[2001:db8::1]:9443/", "https://driver.example/lab%401",
		"unix:///run/unibridge/sim.sock", "unix:///run/driver@1.sock", "unix:///run/driver%401.sock", "unix://@abstract", "unix://./driver@1.sock",
	} {
		if cfg, err := parse(addr); err != nil || cfg.Targets[0].Address != addr {
			t.Errorf("%q must be valid: %v", addr, err)
		}
	}
	for _, addr := range []string{
		"https://admin:S3cret@192.0.2.5:9443", "HTTPS://admin:S3cret@h", "https://S3token@h", "https://:S3cret@h", "https://admin:S3@cret@h",
		"https://admin:S3/cret@h", "https://S3/token@h", "https://admin:12/S3@h", "https://admin:S3?c#ret@h", "https://admin:S3 cret@h",
		"https://admin:S3%zzcret@h", "https://admin:S3%40cret@h", "https://admin:S3cret%40h", "https://admin%3AS3cret%40h",
		"https://admin:S3/cret%40h", "admin:S3cret@192.0.2.5", "admin:S3cret%40192.0.2.5", "S3token@h", "//admin:S3cret@h", "admin:S3/cret@h",
		"unix://admin:S3cret@/run/x.sock", "unix://admin:S3/cret@/run/x.sock", "unix://S3token@/run/x.sock", "unix://admin:S3cret%40/run/x.sock",
		"tcp://admin:S3cret@h:1", "http:/admin:S3cret@h", `https:\\admin:S3cret@h`,
	} {
		_, err := parse(addr)
		if err == nil || strings.Contains(err.Error(), "S3") || strings.Contains(err.Error(), "admin") {
			t.Errorf("%q: %v", addr, err)
			continue
		}
		for _, want := range []string{"targets[0].address", "credentials.username_env", "credentials.password_env"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%q: no %s in %v", addr, want, err)
			}
		}
	}
}

func TestInformURL(t *testing.T) {
	parse := func(line string) (*Config, error) {
		return Parse([]byte(strings.Replace(minimal, "http://127.0.0.1:8080/inform", line, 1)), env(nil))
	}
	for _, u := range []string{
		"http://192.0.2.1:8080/inform", "http://192.0.2.1/inform", "http://[2001:db8::1]:8080/inform", "http://[2001:db8::1]/inform",
		"http://[fe80::1%25eth0]:8080/inform", "http://192.0.2.1:8080/a%40b",
	} {
		if cfg, err := parse(u); err != nil || cfg.Controller.InformURL != u {
			t.Errorf("%q must be valid: %v", u, err)
		}
	}
	const refused = "must not have a user name or a password"
	for u, want := range map[string]string{
		"http://admin:S3cret@192.0.2.1:8080/inform":     refused,
		"http://admin:S3cret@[2001:db8::1]:8080/inform": refused,
		"http://S3token@192.0.2.1:8080/inform":          refused,
		"http://:S3cret@192.0.2.1:8080/inform":          refused,
		"http://admin:12/S3@192.0.2.1:8080/inform":      refused,
		"http://admin:S3cret%40192.0.2.1:8080/inform":   refused,
		"http://admin:12/S3%40192.0.2.1:8080/inform":    "IP literal",
		"http://admin:12 #S3@192.0.2.1:8080/inform":     "IP literal", // YAML cuts the value at the " #"
	} {
		_, err := parse(u)
		if err == nil || !strings.Contains(err.Error(), "controller.inform_url: ") || !strings.Contains(err.Error(), want) ||
			strings.Contains(err.Error(), "S3") || strings.Contains(err.Error(), "admin") {
			t.Errorf("%q: %v", u, err)
		}
	}
}

func TestYAMLTags(t *testing.T) {
	src := strings.Replace(minimal, "driver: sim", "driver: sim\n    options: { a: !!str 12, b: \"!x\", c: \"${V}\" }", 1)
	cfg, err := Parse([]byte(src), env(map[string]string{"V": "!y"}))
	if err != nil {
		t.Fatal(err)
	}
	if o := cfg.Targets[0].Options; o["a"] != "12" || o["b"] != "!x" || o["c"] != "!y" {
		t.Errorf("options: %v", o)
	}
}

func TestUniqueTargetNames(t *testing.T) {
	src := minimal + `
  - name: sw
    driver: sim
    units:
      - model: US8
`
	if _, err := Parse([]byte(src), env(nil)); err == nil || !strings.Contains(err.Error(), "not unique") {
		t.Fatalf("want uniqueness error, got %v", err)
	}
}

func TestSerialMaxLenOK(t *testing.T) {
	src := strings.Replace(minimal, "model: US8", "model: US8\n        serial: ABCDEFGHIJKL", 1)
	if _, err := Parse([]byte(src), env(nil)); err != nil {
		t.Fatalf("12 char serial must be valid: %v", err)
	}
}

func TestCredentials(t *testing.T) {
	cr := Credentials{UsernameEnv: "U", PasswordEnv: "P"}
	u, p, err := cr.Resolve(env(map[string]string{"U": "admin", "P": "pw"}))
	if err != nil || u != "admin" || p != "pw" {
		t.Fatalf("got %q %q %v", u, p, err)
	}
	if _, _, err := cr.Resolve(env(map[string]string{"U": "admin"})); err == nil {
		t.Fatal("want error for missing password variable")
	}
	if u, p, err := (Credentials{}).Resolve(env(nil)); err != nil || u != "" || p != "" {
		t.Fatalf("empty credentials: %q %q %v", u, p, err)
	}
}

func TestShippedConfigs(t *testing.T) {
	vars := env(map[string]string{
		"UB_CTRL_PORT": "18080", "UB_ADMIN_ADDR": "127.0.0.1:18000", "UB_DATA_DIR": "/tmp/ub",
	})
	for _, f := range []string{"../../config/dev.yaml", "../../unibridge.example.yaml"} {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		c, err := Parse(data, vars)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if f == "../../config/dev.yaml" && (len(c.Targets) != 3 || c.Targets[1].Units[0].Model != "USMINI" || c.Targets[2].Units[0].Model != "UAL6") {
			t.Errorf("dev.yaml unexpected: %+v", c.Targets)
		}
	}
}

func TestUplinkIsAlwaysProtected(t *testing.T) {
	cases := []struct {
		name  string
		ports string
		up    int32
		prot  []int32
	}{
		{"unset", "", 1, []int32{1}},
		{"uplink only", "{ uplink: 3 }", 3, []int32{3}},
		{"protected without uplink", "{ uplink: 3, protected: [5, 2] }", 3, []int32{2, 3, 5}},
		{"protected with uplink", "{ uplink: 3, protected: [3, 4] }", 3, []int32{3, 4}},
		{"empty list cannot opt out", "{ uplink: 2, protected: [] }", 2, []int32{2}},
		{"default uplink", "{ protected: [4] }", 1, []int32{1, 4}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ports := ""
			if tc.ports != "" {
				ports = "        ports: " + tc.ports + "\n"
			}
			src := strings.Replace(minimal, "      - model: US8\n", "      - model: US8\n"+ports, 1)
			c, err := Parse([]byte(src), env(nil))
			if err != nil {
				t.Fatal(err)
			}
			u := c.Targets[0].Units[0]
			if u.Ports.Uplink != tc.up || !slices.Equal(u.Ports.Protected, tc.prot) {
				t.Fatalf("uplink %d protected %v, want %d %v", u.Ports.Uplink, u.Ports.Protected, tc.up, tc.prot)
			}
			// The helper gives the same answer on a config that did not go through Parse.
			raw := Ports{Uplink: u.Ports.Uplink}
			if !slices.Equal(raw.EffectiveProtected(), []int32{tc.up}) {
				t.Fatalf("EffectiveProtected = %v", raw.EffectiveProtected())
			}
		})
	}
}

func TestSecureCookiesDefault(t *testing.T) {
	c, err := Parse([]byte(minimal), env(nil))
	if err != nil || c.Admin.SecureCookies {
		t.Fatalf("default must be false: %v %v", c.Admin.SecureCookies, err)
	}
	c, err = Parse([]byte("admin: { secure_cookies: true }\n"+minimal), env(nil))
	if err != nil || !c.Admin.SecureCookies {
		t.Fatalf("secure_cookies not read: %v", err)
	}
}
