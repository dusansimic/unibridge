// SPDX-License-Identifier: BSD-2-Clause

package openwrt

import (
	"slices"
	"strings"
	"testing"
)

func TestParseShow(t *testing.T) {
	cfg, err := parseShow("wireless", strings.Join([]string{
		"wireless.radio0=wifi-device",
		`wireless.radio0.path='platform/soc/x'`,
		"wireless.ub_n=wifi-iface",
		`wireless.ub_n.ssid='it'\''s "x" # = \ $a ü'`,
		`wireless.ub_n.key=''\'''\'''`,
		`wireless.ub_n.network='a' 'b c'`,
		"wireless.ub_n.note='two",
		"lines.x=y'",
		"wireless.cfg093579=wifi-iface",
		"",
	}, "\n"))
	if err != nil {
		t.Fatal(err)
	}
	s := cfg.find("ub_n")
	if len(cfg) != 3 || s.get("ssid") != `it's "x" # = \ $a ü` || s.get("key") != "''" ||
		!slices.Equal(s.opts["network"], []string{"a", "b c"}) || s.get("note") != "two\nlines.x=y" {
		t.Fatalf("%v", s.opts)
	}
	for _, bad := range []string{"x", "wireless.a.b='S3cret", "wireless.a.b=S3cret\n", "other.a=b\n", "wireless.a.b='S3cret'x\n"} {
		if _, err := parseShow("wireless", bad); err == nil || strings.Contains(err.Error(), "S3cret") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestBatch(t *testing.T) {
	old := uciConfig{
		{name: "radio0", typ: "wifi-device", opts: map[string][]string{"channel": {"1"}, "txpower": {"3"}}},
		{name: "ub_a_radio0", typ: "wifi-iface", opts: map[string][]string{"ssid": {"a"}}},
	}
	new_ := old.clone()[:1]
	new_[0].set("channel", "auto")
	new_[0].set("txpower", "")
	new_ = append(new_, &section{name: "ub_b_radio0", typ: "wifi-iface", opts: map[string][]string{"ssid": {"it's"}}})
	got, err := batch("wireless", old, new_)
	want := `delete wireless.ub_a_radio0
delete wireless.radio0.txpower
set wireless.radio0.channel='auto'
set wireless.ub_b_radio0=wifi-iface
set wireless.ub_b_radio0.ssid='it'\''s'
`
	if err != nil || got != want {
		t.Fatalf("%v:\n%s", err, got)
	}
	for _, v := range []string{"a\nb", "a\rb", "a\x00b"} {
		new_[0].set("channel", v)
		if _, err := batch("wireless", old, new_); err == nil {
			t.Errorf("%q must be refused", v)
		}
	}
}

// uci gives a section without a name a name that depends on its position.
func TestEqualIgnoresAnonymousNames(t *testing.T) {
	a := uciConfig{{name: "cfg083579", typ: "wifi-iface"}}
	b := uciConfig{{name: "cfg073579", typ: "wifi-iface"}}
	if !a.equal(b) || a.equal(uciConfig{{name: "named", typ: "wifi-iface"}}) {
		t.Fatal("wrong")
	}
}
