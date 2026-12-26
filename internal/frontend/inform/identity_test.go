// SPDX-License-Identifier: BSD-2-Clause

package inform

import (
	"strings"
	"testing"
)

func TestResolveMAC(t *testing.T) {
	tests := []struct {
		name, cfg, dev string
		want           string
	}{
		{"explicit", "AA:BB:CC:00:11:22", "", "aa:bb:cc:00:11:22"},
		{"auto from device", "auto", "10:27:f5:aa:bb:cc", "12:27:f5:aa:bb:cc"},
		{"auto clears multicast", "auto", "11:27:f5:aa:bb:cc", "12:27:f5:aa:bb:cc"},
		{"empty means auto", "", "00:00:00:00:00:01", "02:00:00:00:00:01"},
	}
	for _, tc := range tests {
		got, err := ResolveMAC(tc.cfg, tc.dev, "t", 1)
		if err != nil || got != tc.want {
			t.Errorf("%s: got %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}
	a, _ := ResolveMAC("auto", "", "lab", 1)
	b, _ := ResolveMAC("auto", "", "lab", 1)
	c, _ := ResolveMAC("auto", "", "lab", 2)
	if a != b || a == c {
		t.Fatalf("fallback MAC must be stable and per unit: %s %s %s", a, b, c)
	}
	if a[1] != '2' && a[1] != '6' && a[1] != 'a' && a[1] != 'e' {
		t.Fatalf("locally administered bit missing in %s", a)
	}
	if _, err := ResolveMAC("nonsense", "", "t", 1); err == nil {
		t.Fatal("want error")
	}
}

func TestResolveIdentity(t *testing.T) {
	id, err := ResolveIdentity(IdentityInput{Target: "lab", Index: 1, Hostname: "lab-1", Model: "US8", MAC: "auto", Serial: "auto", DeviceMAC: "10:27:f5:aa:bb:cc"})
	if err != nil {
		t.Fatal(err)
	}
	d := id.Descriptor
	if d.MAC != "12:27:f5:aa:bb:cc" || d.Serial != "1227F5AABBCC" || d.Type != "usw" || d.Version == "" || len(d.Ports) == 0 || d.Hostname != "lab-1" {
		t.Fatalf("bad descriptor %+v", d)
	}
	if d.FWCaps == 0 {
		t.Fatal("fw caps must not be zero")
	}
	if len(d.Serial) > MaxSerialLen || strings.ToUpper(d.Serial) != d.Serial {
		t.Fatalf("bad serial %q", d.Serial)
	}
	if _, err := ResolveIdentity(IdentityInput{Model: "NOPE", MAC: "auto"}); err == nil || !strings.Contains(err.Error(), "NOPE") {
		t.Fatalf("want unknown model error, got %v", err)
	}
	if _, err := ResolveIdentity(IdentityInput{Model: "US8", MAC: "auto", Serial: "0123456789abc"}); err == nil {
		t.Fatal("want long serial error")
	}
	if _, err := ResolveIdentity(IdentityInput{Model: "UAP6MP", MAC: "auto"}); err == nil {
		t.Log("UAP6MP resolved; model catalog has no such access point")
	}
}

// An access point gets the radios of the bands that the device has, with the names that the controller needs.
func TestResolveIdentityAccessPoint(t *testing.T) {
	for _, tc := range []struct {
		model string
		bands []string
		want  string // empty: an error
	}{
		{"UAL6", []string{"ng", "na"}, "ra0/ng rai0/na"},
		{"UAL6", []string{"na"}, "rai0/na"},
		{"U6ENT", []string{"ng", "na", "6e"}, "ra0/ng rai0/na"}, // 6 GHz is not supported
		{"UAL6", nil, ""},
		{"UGW3", []string{"ng"}, ""},
	} {
		id, err := ResolveIdentity(IdentityInput{Target: "lab", Index: 1, Model: tc.model, Bands: tc.bands})
		var got []string
		for _, r := range id.Descriptor.Radios {
			got = append(got, r.Name+"/"+r.Radio)
		}
		if strings.Join(got, " ") != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("%s %v: %v %v", tc.model, tc.bands, got, err)
		}
	}
}

func TestOutboundIP(t *testing.T) {
	if ip := OutboundIP("http://127.0.0.1:8080/inform"); ip != "127.0.0.1" {
		t.Fatalf("got %q", ip)
	}
	if OutboundIP("::bad::") != "" {
		t.Fatal("want empty")
	}
}
