// SPDX-License-Identifier: BSD-2-Clause

package targets

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/config"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	"github.com/dusansimic/unibridge/internal/redact"
)

func lookupMap(m map[string]string) config.Lookup {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func parseTargets(t *testing.T, targets string, env map[string]string) []config.Target {
	t.Helper()
	cfg, err := config.Parse([]byte("controller:\n  inform_url: http://127.0.0.1:8080/inform\n"+targets), lookupMap(env))
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Targets
}

func TestConvertFileTarget(t *testing.T) {
	env := map[string]string{"SW_PASS": "pass-from-env", "DRV_TOKEN": "token-from-env", "SW_ADDR": "192.0.2.10"}
	cases := []struct {
		name    string
		yaml    string
		options map[string]string // plain options of the spec
		secrets map[string]string // secret options: variable name, "" for a stored one
		values  map[string]string
		address string
	}{
		{
			name: "defaults", yaml: `
targets:
  - name: a
    driver: sim
    units: [{}]
`,
		},
		{
			name: "variables stay references", address: "192.0.2.10", yaml: `
targets:
  - name: a
    driver: remote
    address: ${SW_ADDR}
    credentials: {password_env: SW_PASS}
    options: {token: "${DRV_TOKEN}", ca_file: /etc/ca.pem}
    units: [{index: 2, mac: "02:00:00:00:00:01", serial: ABC}]
`,
			options: map[string]string{"ca_file": "/etc/ca.pem"},
			secrets: map[string]string{"token": "DRV_TOKEN"},
		},
		{
			name: "literal secrets are sealed", address: "http://192.0.2.11:80/x?token=[redacted]", yaml: `
targets:
  - name: a
    driver: remote
    address: http://192.0.2.11:80/x?token=literal-address-pw
    options: {token: literal-token-1, proxy: "http://u:literal-proxy-pw@host", timeout: 3s}
    poll: 20s
    unhealthy_after: 5
    units:
      - ports: {uplink: 2, protected: [3], map: {2: 1, 3: 2}}
        gate: {enabled: false, max_ports: 4, auto_approve: [wide-change]}
`,
			options: map[string]string{"timeout": "3s"},
			secrets: map[string]string{"token": "", "proxy": ""},
			values: map[string]string{
				"address": "http://192.0.2.11:80/x?token=literal-address-pw", "secret_options.token": "literal-token-1",
				"secret_options.proxy": "http://u:literal-proxy-pw@host",
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			file := parseTargets(t, c.yaml, env)[0]
			d := fromFile(&file)
			if !maps.Equal(d.spec.GetOptions(), c.options) {
				t.Fatalf("options %v", d.spec.GetOptions())
			}
			got := map[string]string{}
			for k, v := range d.spec.GetSecretOptions() {
				got[k] = v.GetEnv()
				if v.GetValue() != "" || v.GetStored() != (v.GetEnv() == "") {
					t.Fatalf("secret %s: %v", k, v)
				}
			}
			if !maps.Equal(got, c.secrets) || !maps.Equal(d.values, c.values) {
				t.Fatalf("secrets %v values %v", got, d.values)
			}
			if c.address != "" && d.spec.GetAddress() != c.address {
				t.Fatalf("address %q", d.spec.GetAddress())
			}
			text, err := encodeSpec(d.spec)
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range d.values {
				if strings.Contains(text, v) {
					t.Fatalf("the spec has a secret: %s", text)
				}
			}

			// The other way, over the stored form.
			spec, err := decodeSpec(text)
			if err != nil || !proto.Equal(spec, d.spec) {
				t.Fatalf("decode: %v %v", spec, err)
			}
			back := toConfig(draft{spec: spec, values: d.values}, lookupMap(env))
			if back.Problem != nil || !back.Managed {
				t.Fatalf("problem %v", back.Problem)
			}
			if !slices.Equal(back.SecretNames, slices.Sorted(maps.Keys(c.secrets))) {
				t.Fatalf("secret names %v", back.SecretNames)
			}
			back.Managed, back.SecretNames = false, nil
			if len(back.Options) == 0 {
				back.Options = file.Options
			}
			if len(back.OptionEnv) == 0 {
				back.OptionEnv = file.OptionEnv
			}
			if !reflect.DeepEqual(back, file) {
				t.Fatalf("got  %+v\nwant %+v", back, file)
			}
		})
	}
}

func TestConvertSpecProblems(t *testing.T) {
	spec := &adminv1.TargetSpec{
		Name: "a", Driver: "remote", Address: "[redacted]@host", UsernameEnv: "NO_USER",
		Password:      &adminv1.Secret{Stored: true},
		SecretOptions: map[string]*adminv1.Secret{"token": {Env: "NO_TOKEN"}, "other": {Stored: true}},
	}
	got := toConfig(draft{spec: spec}, lookupMap(nil))
	if got.Problem == nil {
		t.Fatal("want a problem")
	}
	if text := got.Problem.Error(); redact.Text(text) != text {
		t.Fatalf("the log would mask the problem: %q", redact.Text(text))
	}
	for _, want := range []string{
		"NO_USER is not set (username_env)", "enter it again (password)", "enter it again (address)",
		"NO_TOKEN is not set (secret_options.token)", "enter it again (secret_options.other)",
	} {
		if !strings.Contains(got.Problem.Error(), want) {
			t.Errorf("problem has no %q: %v", want, got.Problem)
		}
	}
	if got.Poll != config.DefaultPoll || got.UnhealthyAfter != config.DefaultUnhealthyAfter || got.Poll < time.Second {
		t.Fatalf("defaults %+v", got)
	}
}

func TestAddress(t *testing.T) {
	cases := []struct{ in, masked string }{
		{"", ""},
		{"10.0.0.1", "10.0.0.1"},
		{"unix:///run/a@b.sock", "unix:///run/a@b.sock"},
		{"https://host:8443/path", "https://host:8443/path"},
		{"https://user:pw@host", "https://[redacted]@host"},
		{"user:pw@10.0.0.1", "[redacted]@10.0.0.1"},
		{"https://u:p@ss@host", "https://[redacted]@host"},
		{"https://host?token=abcdef", "https://host?token=[redacted]"},
	}
	for _, c := range cases {
		got := maskAddress(c.in)
		if got != c.masked || (config.AddressSecrets(c.in) != nil) != (c.in != c.masked) || maskAddress(got) != got {
			t.Errorf("%q: %q, want %q", c.in, got, c.masked)
		}
	}
}
