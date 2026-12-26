// SPDX-License-Identifier: BSD-2-Clause

package redact

import (
	"reflect"
	"testing"
)

func TestSecretKey(t *testing.T) {
	tests := map[string]bool{
		"authkey":                true,
		"x_authkey":              true,
		"X_AuthKey":              true,
		"mgmt.authkey":           true,
		"users.admin.password":   true,
		"radius.secret":          true,
		"wpa_passphrase":         true,
		"wireless.wpa.psk":       true,
		"sshd.auth.key.1.value":  true,
		"sshd.auth.key.1.status": true,
		"ssh.host.key":           true,
		"key":                    true,
		"keyboard":               false,
		"hostname":               false,
		"switch.port.1.pvid":     false,
		"ntpclient.1.server":     false,
		"monkey":                 false,
		"x_passphrase":           true,
		"aaa.1.sae.psk.1.psk":    true,
		"mesh.psk":               true,
		"mesh_psk":               true,
		"aaa.1.iapp_key":         true,
		"x_iapp_key":             true,
		"wireless.1.wepkey":      true,
		"_default_key":           false,
		"radio.1.psk_free":       false,
	}
	for k, want := range tests {
		if got := SecretKey(k); got != want {
			t.Errorf("SecretKey(%q) = %v, want %v", k, got, want)
		}
	}
}

func TestMap(t *testing.T) {
	in := map[string]any{
		"authkey":    "abc",
		"x_authkey":  "def",
		"model":      "US8",
		"ports":      []any{map[string]any{"idx": 1, "wpa_psk": "zzz"}},
		"mgmt":       map[string]any{"password": "pw", "name": "x"},
		"admin_pass": "ok",
		"names":      []string{"a", "b"},
		"nil":        nil,
	}
	got := Map(in)
	want := map[string]any{
		"authkey":    Mask,
		"x_authkey":  Mask,
		"model":      "US8",
		"ports":      []any{map[string]any{"idx": 1, "wpa_psk": Mask}},
		"mgmt":       map[string]any{"password": Mask, "name": "x"},
		"admin_pass": "ok",
		"names":      []string{"a", "b"},
		"nil":        nil,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
	// Input untouched and deeply copied.
	if in["authkey"] != "abc" || in["mgmt"].(map[string]any)["password"] != "pw" {
		t.Fatal("input was modified")
	}
	got["mgmt"].(map[string]any)["name"] = "changed"
	if in["mgmt"].(map[string]any)["name"] != "x" {
		t.Fatal("copy is not deep")
	}
	if Map(nil) != nil {
		t.Fatal("Map(nil) must be nil")
	}
}

func TestSystemCfg(t *testing.T) {
	in := "switch.port.1.pvid=10\r\nmgmt.authkey=SECRET\nusers.1.password=pw\nsshd.auth.key.1.value=ssh-rsa AAA\nradius.secret=a=b\nnoequals\nntpclient.1.server=pool.ntp.org"
	want := "switch.port.1.pvid=10\r\nmgmt.authkey=[redacted]\nusers.1.password=[redacted]\nsshd.auth.key.1.value=[redacted]\nradius.secret=[redacted]\nnoequals\nntpclient.1.server=pool.ntp.org"
	if got := SystemCfg(in); got != want {
		t.Fatalf("got\n%q\nwant\n%q", got, want)
	}
}
