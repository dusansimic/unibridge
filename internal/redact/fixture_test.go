// SPDX-License-Identifier: BSD-2-Clause

package redact

import (
	"encoding/json"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"oddparts.dev/unifi-emu/inform"
)

func decode(t *testing.T, s string) map[string]any {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	var m map[string]any
	if err := d.Decode(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

func encode(t *testing.T, m map[string]any) string {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Each value of these documents that is a secret or an identity must be gone after the redaction.
func TestFixtureLeavesNoSecret(t *testing.T) {
	tests := map[string]struct {
		doc  string
		gone []string
	}{
		"known secrets": {
			`{"_type":"setparam","x_authkey":"0123456789abcdef0123456789abcdef","x_passphrase":"correct horse","key":"k-1234",
			  "mgmt_cfg":"cfgversion=1111222233334444\nauthkey=fedcba9876543210fedcba9876543210\nled_enabled=true",
			  "system_cfg":"users.1.name=jdoe\nusers.1.password=$1$abcdefgh$0123456789abcdefghijkl\nsshd.auth.key.1.value=AAAAB3NzaC1yc2E\nsshd.auth.key.1.comment=me@laptop\nunifi.key=00ff00ff\nswitch.snmp.community=public1"}`,
			[]string{"0123456789abcdef", "correct horse", "k-1234", "fedcba98", "jdoe", "$1$", "AAAAB3", "me@laptop", "00ff00ff", "public1"},
		},
		"unknown fields": {
			`{"new_thing":"hunter2","deep":[{"list":["hunter3"]}],"pin_code":84736251,"blob":{"x":"MIIBszCCARwCCQ"},
			  "system_cfg":"radius.1.data=hunter4\nswitch.future=Hunter5\nMIICWwIBAAKBgQDabc\nabCD12==\nswitch.port.1.note=call me"}`,
			[]string{"hunter", "Hunter5", "84736251", "MII", "abCD12", "call me"},
		},
		"secrets under a safe key": {
			`{"udapi_version":{"version":"$5$salt"},"version":"$6$salt$hash","model":"ssh-rsa AAAA","cfgversion":"0123456789abcdef0123456789abcdef",
			  "x_password":"swordfish","commit_errors":[{"key":"switch.port.1","message":"login with swordfish failed at 10.1.2.3."}]}`,
			[]string{"$6$", "AAAA", "0123456789", "swordfish", "10.1.2.3"},
		},
		"identities": {
			`{"mac":"9a:bc:5d:e7:31:0c","serial":"9ABC5DE7310C","ip":"192.168.1.5","hostname":"living-room","blocked_sta":"a4:83:e7:00:11:22\nA4-83-E7-00-11-23",
			  "inform_url":"http://93.184.216.34:8080/inform","mgmt_url":"https://user:pw1@home.example.org:8443/manage/site/x7f3k2?token=abc",
			  "port_table":[{"name":"Bedroom laptop","mac_table":[{"mac":"a483.e700.1122"}]}],"commit_errors":[{"message":"syslog 2a00:1450:4001::8a is not reachable"}],
			  "system_cfg":"switch.port.2.name=Bedroom TV\nunifi.siteid=1f0c7a52-6d3e-4c91-9b84-2a5e8d7f6031\nsyslog.remote.ip=172.16.4.4\nntpclient.1.server=ntp.home.example.org"}`,
			[]string{"9a:bc", "9ABC5D", "192.168", "living", "a4:83", "A4-83", "93.184", "home.example", "pw1", "token", "x7f3k2", "Bedroom", "a483", "2a00", "1f0c7a52", "2a5e8d7f6031", "172.16"},
		},
		"keys": {
			`{"clients":{"a4:83:e7:00:11:22":true,"alice@home.example":true},"tokens":{"hunter2":true},"wlan":{"MyHouse-5G":[1]},"Bob's TV":true,
			  "commit_errors":[{"key":"radius.alice.secret"}],"system_cfg":"radius.alice.secret=1\nusers.bob.status=enabled\nswitch.port.1.carol=on\nroute.7788.up=true"}`,
			[]string{"a4:83", "alice", "hunter2", "MyHouse", "Bob", "bob", "carol", "7788"},
		},
		"short numbers": {
			`{"pin_code":1234,"code":"5678","port_table":[{"pin":4321}],
			  "system_cfg":"radius.1.pin=12345\nusers.1.name=23456\nradius.1.user=3456\nswitch.port.1.pvid=99887766\nsyslog.level=letmein"}`,
			[]string{"1234", "5678", "4321", "23456", "3456", "99887766", "letmein"},
		},
		"values that look like pseudonyms": {
			`{"mac":"02:00:00:12:34:56","serial":"020000123457","ip":"198.18.3.4","hostname":"name-1234abcd",
			  "mgmt_url":"https://host-1234abcd.invalid/manage/site/id-1234abcd","system_cfg":"unifi.siteid=00000000-0000-4000-8000-0123456789ab\nsyslog.remote.ip=2001:db8::77"}`,
			[]string{"12:34:56", "123457", "198.18.3.4", "1234abcd", "0123456789ab", "2001:db8::77"},
		},
		"variants of unknown data": {
			`{"alice-pc":true,"port_table":[{"rx_pin":2345,"rx_bytes":7}],"access_token":[true,false,true],"key":true,"switch_caps":{"bob_caps":7654321},
			  "commit_errors":[{"key":"radius.203.0.113.44.secret"}],
			  "system_cfg":"users.1.name=default\nradius.203.0.113.44.secret=x\nroute.10.20.up=enabled\nradius.1.user=unknown\nsshd.auth.key.1.comment=none\nalice.1.status=auto"}`,
			[]string{"alice-pc", "2345", "true", "bob", "7654321", "203.0.113", "=default", "10.20", "unknown", "none", "alice", "auto"},
		},
		"text of another form": {
			`{"blocked_sta":"a4:83:e7:00:11:22 alice-pc","version":"10.1.2.3","model":"Alice Switch 1","ip":"fe80::1%alice-laptop","inform_url":"http://[fe80::1%25alice-laptop]:8080/inform",
			  "uri":"file://alice/x","mgmt_url":"alice","system_cfg":"syslog.remote.ip=fe80::1%alice\nsystem.timezone=alice\nntpclient.1.server=alice.pool.ntp.org\nswitch.port.1.opmode=alice"}`,
			[]string{"alice", "Alice", "a4:83", "10.1.2.3", "fe80"},
		},
		"an index before an address": {
			`{"commit_errors":[{"key":"radius.224.203.0.113.44/24.secret"}],"system_cfg":"radius.127.203.0.113.44/24.secret=x\nacl.239.203.0.113.44/32=x\nroute.255.203.0.113.44:80.up=x\nnetconf.203.0/16.ip=x"}`,
			[]string{"203", "113", "44"},
		},
		"the region": {
			`{"system_cfg":"system.timezone=CET-1CEST,M3.5.0,M10.5.0/3\nlocale.timezone=<+0330>-3:30\nsystem.timezone=GMT0BST,M3.5.0/1,M10.5.0\nlocale.timezone=Asia/Tokyo\nntpclient.1.server=0.europe.pool.ntp.org\nntpclient.2.server=us.pool.ntp.org"}`,
			[]string{"CET", "CEST", "M3.5.0", "0330", "3:30", "GMT", "BST", "Asia", "Tokyo", "europe", "us.pool"},
		},
	}
	f, check := NewFixture([]byte("salt")), NewFixtureCheck()
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			in := decode(t, tc.doc)
			before := encode(t, in)
			got := f.Map(in)
			for _, s := range tc.gone {
				if !strings.Contains(before, s) {
					t.Fatalf("%q is not in the input", s)
				}
				if strings.Contains(encode(t, got), s) {
					t.Errorf("%q is still in %s", s, encode(t, got))
				}
			}
			if encode(t, in) != before {
				t.Error("the input was modified")
			}
			if reflect.DeepEqual(in, check.Map(in)) && name != "values that look like pseudonyms" {
				t.Error("the check does not find the secrets")
			}
			// The replay tests use this to check the committed fixtures.
			if again := check.Map(got); !reflect.DeepEqual(got, again) {
				t.Errorf("the check changed redacted data:\n%s\n%s", encode(t, got), encode(t, again))
			}
		})
	}
}

// What the reconciler and the session read must survive.
func TestFixtureKeepsConfig(t *testing.T) {
	doc := `{"_type":"setparam","cfgversion":"62c04202ca9bb578","blocked_sta":"","interval":10,"cmd":"port-recovery","port":3,"port_idx":3,"unit_id":1,"source_interface":"if!eth4","outlet_table":[{"index":2}],"live_update":false,"uptime":1305249,
		"model":"US8","version":"7.4.1.16850","server_time_in_utc":"1798198935167","ip":"127.0.0.1","netmask":"255.255.255.0","commit_errors":[{"key":"switch.vlan.*.port.9.mode","message":"invalid value"}],
		"sys_stats":{"cpu":1.5,"mem_total":134217728},"port_table":[{"name":"Port 3","speed":1000,"tx_bytes-r":0,"mac_table":[]}],
		"mgmt_cfg":"capability=notif,fastapply-bg,notif-assoc-stat\nselfrun_guest_mode=pass\nmgmt_url=https://127.0.0.1:8443/manage/site/default\nuse_aes_gcm=1\n",
		"system_cfg":"# switch\nswitch.managementvlan=1\nswitch.vlan.2.id=10\nswitch.vlan.2.port.3.mode=untagged\nswitch.port.3.pvid=20\nswitch.port.3.name=Port 3\nswitch.port.3.opmode=switch\nswitch.mtu=9216\nunifi.version=11.1.61\nunifi.mcip=239.254.127.63\nsystem.timezone=UTC\nlocale.timezone=UTC0\nntpclient.1.server=0.ubnt.pool.ntp.org\n"}`
	in := decode(t, doc)
	if got := NewFixture(nil).Map(in); !reflect.DeepEqual(got, in) {
		t.Errorf("got  %s\nwant %s", encode(t, got), encode(t, in))
	}
	if NewFixture(nil).Map(nil) != nil {
		t.Error("Map(nil) must be nil")
	}
}

func TestFixturePseudonyms(t *testing.T) {
	doc := `{"mac":"9a:bc:5d:e7:31:0c","serial":"9ABC5DE7310C","hostname":"9A-BC-5D-E7-31-0C","commit_errors":[{"key":"switch.port.1","message":"protected port: configuration is not applied"}],"ip":"10.0.0.7","inform_url":"http://10.0.0.7:8080/inform",
		"blocked_sta":"9a:bc:5d:e7:31:0c\n9a:bc:5d:e7:31:0d","system_cfg":"syslog.remote.ip=10.0.0.7\nresolv.nameserver.1.ip=10.0.0.8"}`
	f := NewFixture([]byte("a"))
	got := f.Map(decode(t, doc))
	mac, ip := got["mac"].(string), got["ip"].(string)
	if !strings.HasPrefix(mac, "02:00:00:") || !strings.HasPrefix(ip, "198.1") {
		t.Fatalf("mac %q ip %q", mac, ip)
	}
	if want := strings.ToUpper(strings.ReplaceAll(mac, ":", "")); got["serial"] != want {
		t.Errorf("serial %v, want %v", got["serial"], want)
	}
	if got["inform_url"] != "http://"+ip+":8080/inform" {
		t.Errorf("inform_url %v", got["inform_url"])
	}
	a, b, _ := strings.Cut(got["blocked_sta"].(string), "\n")
	// An identity in a key has the same pseudonym as in a value.
	upper, name := strings.ToUpper(strings.ReplaceAll(mac, ":", "-")), f.leaf("alice", "hostname")
	cisco := strings.ReplaceAll(mac, ":", "")
	cisco = cisco[:4] + "." + cisco[4:8] + "." + cisco[8:]
	public, v6 := f.leaf("203.0.113.44", "ip"), f.leaf("2a00:1450:4001::8a", "ip")
	const realUUID = "1f0c7a52-6d3e-4c91-9b84-2a5e8d7f6031"
	uuid := f.leaf(realUUID, "request_id")
	for key, want := range map[string]string{
		"acl.10.0.0.7.status":            "ACL." + ip + ".STATUS",
		"radius.10.203.0.113.44.secret":  "RADIUS.TEN." + public + ".SECRET",
		"radius.203.0.113.44.10.secret":  "RADIUS." + public + ".TEN.SECRET",
		"netconf.10.203.0.113.44.ip":     "netconf.TEN." + public + ".IP",
		"radius.10.203.0.113.45.secret":  "RADIUS.RUN.SECRET", // not in another place of the document
		"route.203.0.113.44.10.0.0.7":    "route.BOTH",        // two addresses
		"radius.2a00:1450:4001::8a.name": "RADIUS." + v6 + ".NAME",
		"acl.9a:bc:5d:e7:31:0c.status":   "ACL." + mac + ".STATUS",
		"acl.10.9A-BC-5D-E7-31-0C.ip":    "ACL.TEN." + upper + ".IP",
		"acl.9abc.5de7.310c.status":      "ACL." + cisco + ".STATUS",
		"unifi." + realUUID + ".key":     "unifi." + uuid + ".KEY",
		"users.alice.status":             "users." + strings.Replace(name, "name", "id", 1) + ".STATUS",
		// A known word in another position.
		"users.switch.password":  "users.SWITCH.PASSWORD",
		"users.status.status":    "users.STATUS.STATUS",
		"users.status.password":  "users.STATUS.PASSWORD",
		"dhcpc.status.3.name":    "dhcpc.STATUS.THREE.NAME",
		"switch.port.3.stp.name": "switch.port.3.STP.NAME",
		"users.1.port.name":      "users.1.PORT.NAME",
		"switch.port.3.switch":   "switch.port.3.SWITCH",
		"switch.port.3.name.key": "switch.port.3.NAME.KEY",
		"users.N.password":       "users.LETTER.PASSWORD",
	} {
		for word, real := range map[string]string{
			"RADIUS": "radius", "TEN": "10", "SECRET": "secret", "ACL": "acl", "STATUS": "status", "IP": "ip", "NAME": "name",
			"KEY": "key", "SWITCH": "switch", "PASSWORD": "password", "PORT": "port", "LETTER": "N", "THREE": "3", "STP": "stp",
			"RUN": "10.203.0.113.45", "BOTH": "203.0.113.44.10.0.0.7",
		} {
			want = regexp.MustCompile(`\b`+word+`\b`).ReplaceAllString(want, f.pseudo("id", real))
		}
		got := f.Map(map[string]any{
			"ip": "10.0.0.7", "system_cfg": "syslog.remote.ip=203.0.113.44\n" + key + "=enabled",
			"commit_errors": []any{map[string]any{"key": key}},
		})
		if cfg := "syslog.remote.ip=" + public + "\n" + want + "=[redacted]"; got["system_cfg"] != cfg {
			t.Errorf("%s: got %v, want %s", key, got["system_cfg"], cfg)
		}
		if e := got["commit_errors"].([]any)[0].(map[string]any)["key"]; e != want {
			t.Errorf("%s: got %v in commit_errors, want %s", key, e, want)
		}
		if again := NewFixtureCheck().Map(got); !reflect.DeepEqual(again, got) {
			t.Errorf("%s: the check changed %v to %v", key, got, again)
		}
	}
	// An IPv6 multicast address can have a part of a MAC address or a public prefix.
	for _, s := range []string{"ff02::1:ffe7:310c", "ff3e:40:2a00:1450:4001::1", "fe80::98bc:5dff:fee7:310c"} {
		if got := f.leaf(s, "ip"); !strings.HasPrefix(got, "2001:db8:") {
			t.Errorf("%s becomes %s", s, got)
		}
	}
	if o := f.Map(map[string]any{"9a:bc:5d:e7:31:0c": 1, "10.0.0.7": 1}); o[mac] != Mask || o[ip] != Mask {
		t.Errorf("an address as a field name has another pseudonym: %v", o)
	}
	if a != mac || b == mac || len(b) != len(mac) {
		t.Errorf("blocked_sta %q", got["blocked_sta"])
	}
	if cfg := got["system_cfg"].(string); !strings.HasPrefix(cfg, "syslog.remote.ip="+ip+"\n") || strings.HasSuffix(cfg, "="+ip) {
		t.Errorf("system_cfg %q", cfg)
	}
	if other := NewFixture([]byte("b")).Map(decode(t, doc)); other["mac"] == mac || other["ip"] == ip {
		t.Error("the pseudonyms must depend on the salt")
	}
}

// An index directly before an address must not make a part of the address readable, whatever the number is: 224.203.0.113 is
// a multicast address, and 224.203.0.113.44/24 is not.
func TestFixtureHidesAddressesInKeys(t *testing.T) {
	f, check := NewFixture([]byte("salt")), NewFixtureCheck()
	r := rand.New(rand.NewPCG(36, 0))
	pick := func(list ...string) string { return list[r.IntN(len(list))] }
	pseudonyms := regexp.MustCompile(`id-[0-9a-f]{8}|198\.1[89]\.\d+\.\d+|(?i:02:00:00(:[0-9a-f]{2}){3}|0200\.00[0-9a-f]{2}\.[0-9a-f]{4})|2001:db8::[0-9a-f:]+`)
	split := regexp.MustCompile(`[^0-9a-zA-Z]+`)
	for i := range 4 * 1000 {
		index := strconv.Itoa(i % 1000)
		// The numbers of the address are not in the other parts of the key.
		n := map[string]bool{index: true, "18": true, "19": true, "1": true, "2": true, "3": true, "10": true, "24": true, "80": true}
		octet := func() string {
			for {
				if s := strconv.Itoa(r.IntN(256)); !n[s] {
					n[s] = true
					return s
				}
			}
		}
		a := []string{octet(), octet(), octet(), octet()}
		real := a
		addr := strings.Join(a, ".")
		switch r.IntN(8) {
		case 0:
			real = a[:2+r.IntN(2)] // a short prefix: 203.0.113/24
			addr = strings.Join(real, ".") + "/24"
		case 1:
			real = []string{"9abc", "5de7", "310c"}
			addr = strings.Join(real, ".")
		case 2:
			real = []string{"9a", "bc", "5d", "e7", "31", "0c"}
			addr = strings.Join(real, ":")
		case 3:
			real = []string{"2a00", "1450", "4001", "8a"}
			addr = "2a00:1450:4001::8a"
		}
		if n["31"] && strings.HasPrefix(addr, "9a:") {
			continue
		}
		key := pick("", "acl.", "radius.10.", "x.224.", "netconf.", "dhcpc.", "switch.port.", "switch.vlan.2.port.", "resolv.nameserver.", "sshd.auth.key.", "switch.port.3.name.") +
			index + "." + addr + pick("", "/24", ":80", "-80", "_80", "%eth0") + pick("", ".secret", ".ip", ".status", ".10", ".10.3.ip", "."+strings.Join([]string{"10", "3", "2", "1"}, "."))
		// The same numbers can also be in another place, alone or with the index.
		other := pick("127.0.0.1", strings.Join(a, "."), index+"."+strings.Join(a[:3], "."))
		in := map[string]any{"ip": other, "system_cfg": key + "=enabled", "commit_errors": []any{map[string]any{"key": key}}}
		got := f.Map(in)
		cfg, errKey := got["system_cfg"].(string), got["commit_errors"].([]any)[0].(map[string]any)["key"].(string)
		if cfg != errKey+"="+Mask {
			t.Fatalf("%s: %q in system_cfg, %q in commit_errors", key, cfg, errKey)
		}
		for _, part := range split.Split(pseudonyms.ReplaceAllString(errKey, ""), -1) {
			if slices.Contains(real, part) {
				t.Fatalf("%q (with ip %s) becomes %q: %s is readable", key, other, errKey, part)
			}
		}
		if again := check.Map(got); !reflect.DeepEqual(again, got) {
			t.Fatalf("%s: the check changed %v to %v", key, got, again)
		}
	}
}

// The replay sees a change of the time zone, but not the time zone.
func TestFixtureTimeZonePseudonyms(t *testing.T) {
	got := NewFixture(nil).Map(map[string]any{"system_cfg": "system.timezone=CET-1CEST\nlocale.timezone=CET-1CEST\nsystem.timezone=EST5EDT"})
	m := regexp.MustCompile(`^system\.timezone=(id-\w{8})\nlocale\.timezone=(id-\w{8})\nsystem\.timezone=(id-\w{8})$`).FindStringSubmatch(got["system_cfg"].(string))
	if m == nil || m[1] != m[2] || m[1] == m[3] {
		t.Fatalf("got %v", got)
	}
}

// The replay tests compare the messages, so a masked one hides a difference.
func TestFixtureKeepsCommitErrors(t *testing.T) {
	message := regexp.MustCompile(`(?:reject\(.*, |Message:\s+(?:fmt\.Sprintf\()?)"([^"]+)"`)
	f, n := NewFixture(nil), 0
	for _, dir := range []string{"../class", "../core"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			src, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range message.FindAllStringSubmatch(string(src), -1) {
				n++
				if strings.Contains(m[1], "%s") {
					continue // a composed message: the tests of internal/class check it
				}
				text := strings.ReplaceAll(m[1], "%d", "4094")
				if got := f.leaf(text, "commit_errors.message"); got != text {
					t.Errorf("%s: %q becomes %q", file, text, got)
				}
			}
		}
	}
	if n < 20 {
		t.Fatalf("only %d messages found", n)
	}
}

// The default inform key does not adopt a device, so the replay must know it. It is public.
func TestFixtureDefaultKey(t *testing.T) {
	f := NewFixture(nil)
	in := map[string]any{"key": inform.DefaultKey, "x_authkey": "a1", "mgmt_cfg": "authkey=" + inform.DefaultKey + "\nx_authkey=12345678\nmgmt.key=" + inform.DefaultKey}
	got := f.Map(in)
	id := f.pseudo("id", "x_authkey")
	want := map[string]any{
		"key": DefaultKeyMask, "x_authkey": Mask,
		"mgmt_cfg": "authkey=" + DefaultKeyMask + "\n" + id + "=" + Mask + "\n" + f.pseudo("id", "mgmt") + "." + f.pseudo("id", "key") + "=" + Mask,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if again := NewFixtureCheck().Map(got); !reflect.DeepEqual(again, got) {
		t.Errorf("the check changed %v to %v", got, again)
	}
}
