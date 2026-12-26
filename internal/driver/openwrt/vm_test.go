// SPDX-License-Identifier: BSD-2-Clause

//go:build openwrtvm

// The test of the driver and of unibridge-agent in an OpenWrt VM with simulated radios. scripts/openwrt-vm.sh
// (mise run test:openwrt) starts the VM, installs the agent and runs this test. phy0 is the access point, and
// phy1 is a client in its own network namespace.
package openwrt_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/drivertest"
	"github.com/dusansimic/unibridge/internal/driver/remote"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

const (
	clientMAC = "02:00:00:00:01:00" // phy1 of mac80211_hwsim

	homeKey = "fixture-home-key"
	// Each WLAN key and SSID has characters that need care.
	key1 = `p$$ = #1 "q" \ 'z`
	key2 = "fixture pass 02"
	key3 = `fixture'pass\03`
	ssid = `ub "1" 'a' #=$\ x`
)

// The network has VLAN 1 for lan and VLAN 20 for iot, both on the bridge br-lan. The old config comes back when the
// test does not reach the VM after the change.
const networkSetup = `
( sleep 40; [ -f /tmp/net-ok ] || { cp /root/network.test /etc/config/network; ubus call network reload; } ) >/dev/null 2>&1 </dev/null &
rm -f /tmp/net-ok
uci -q batch <<'X'
set network.v1=bridge-vlan
set network.v1.device=br-lan
set network.v1.vlan=1
add_list network.v1.ports=eth0:u*
set network.v20=bridge-vlan
set network.v20.device=br-lan
set network.v20.vlan=20
add_list network.v20.ports=eth0:t
set network.lan.device=br-lan.1
set network.iot=interface
set network.iot.device=br-lan.20
set network.iot.proto=none
X
uci commit network
ubus call network reload
`

// The radios and two WLANs of somebody else.
const wirelessSetup = `
cat > /etc/config/wireless <<'X'

config wifi-device 'radio0'
	option type 'mac80211'
	option path 'virtual/mac80211_hwsim/hwsim0'
	option band '2g'
	option channel '1'
	option htmode 'HE20'
	option country 'US'

config wifi-device 'radio1'
	option type 'mac80211'
	option path 'virtual/mac80211_hwsim/hwsim1'
	option band '5g'
	option channel '36'
	option htmode 'HE80'
	option country 'US'
	option disabled '1'

config wifi-iface 'default_radio0'
	option device 'radio0'
	option network 'lan'
	option mode 'ap'
	option ssid 'OpenWrt'
	option encryption 'none'
	option disabled '1'

config wifi-iface
	option device 'radio1'
	option network 'lan'
	option mode 'ap'
	option ssid 'home net # = x'
	option encryption 'psk2+ccmp'
	option key '` + homeKey + `'
	option disabled '1'
	list maclist '02:00:00:00:00:99'

X
uci set wireless.radio0.channel=1
uci commit wireless
ubus call network reload
`

// The client is phy1 in the network namespace sta.
const clientSetup = `
ip netns list | grep -qw sta || ip netns add sta
if [ -d /sys/class/ieee80211/phy1 ]; then iw phy phy1 set netns name sta; fi
ip netns exec sta iw dev sta0 info >/dev/null 2>&1 || ip netns exec sta iw phy phy1 interface add sta0 type managed
ip netns exec sta ip link set sta0 up
ip netns exec sta ip addr add 192.168.1.50/24 dev sta0 2>/dev/null || true
`

const clientStop = `
for p in $(pgrep -f 'wpa_supplicant .*-i sta0'); do kill $p; done
sleep 1
`

type machine struct {
	t   *testing.T
	ssh string
}

// try runs a shell script in the VM. The script goes through stdin into a file: it has passphrases, which must not be
// in the arguments of a process.
func (m machine) try(script string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, m.ssh, `f=/tmp/vm-test.$$; cat > $f; sh $f </dev/null; r=$?; rm -f $f; exit $r`) //nolint:gosec // from the test script
	cmd.Stdin = strings.NewReader(script)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("%w: %s", err, errOut.String())
	}
	return out.String(), nil
}

func (m machine) run(script string) string {
	m.t.Helper()
	out, err := m.try(script)
	if err != nil {
		m.t.Fatalf("in the VM: %v\n%s", err, out)
	}
	return out
}

type vmTest struct {
	m       machine
	tg      *remote.Target
	answers strings.Builder // every RPC answer but the plans
}

func eventually(t *testing.T, what string, limit time.Duration, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(limit); !ok(); time.Sleep(500 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s", what)
		}
	}
}

func (s *vmTest) waitAgent(t *testing.T) {
	t.Helper()
	eventually(t, "the agent answers", 90*time.Second, func() bool {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		return s.tg.Health(ctx) == nil
	})
}

// agent sets options of the agent and restarts it.
func (s *vmTest) agent(t *testing.T, options string) {
	t.Helper()
	s.m.run(options + "\nuci commit unibridge-agent\n/etc/init.d/unibridge-agent restart")
	time.Sleep(time.Second)
	s.waitAgent(t)
}

func (s *vmTest) plan(t *testing.T, desired *modelv1.WirelessConfig) *modelv1.WirelessPlan {
	t.Helper()
	plan, err := s.tg.PlanWireless(t.Context(), 1, desired)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// apply returns the error of each change, "" for a good one.
func (s *vmTest) apply(t *testing.T, plan *modelv1.WirelessPlan) []string {
	t.Helper()
	res, err := s.tg.ApplyWireless(t.Context(), 1, plan)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range res.GetResults() {
		s.answers.WriteString(r.GetError() + "\n")
		out = append(out, r.GetError())
	}
	return out
}

func (s *vmTest) applyOK(t *testing.T, desired *modelv1.WirelessConfig) {
	t.Helper()
	plan := s.plan(t, desired)
	start := time.Now()
	for i, e := range s.apply(t, plan) {
		if e != "" {
			t.Errorf("change %d (%v): %s", i, plan.GetChanges()[i].GetKind(), e)
		}
	}
	t.Logf("apply of %d changes: %.1f s", len(plan.GetChanges()), time.Since(start).Seconds())
	if again := s.plan(t, desired); len(again.GetChanges()) != 0 {
		t.Errorf("the plan after apply has %d changes", len(again.GetChanges()))
	}
}

func (s *vmTest) snapshot(t *testing.T) *modelv1.WirelessSnapshot {
	t.Helper()
	start := time.Now()
	snap, err := s.tg.CollectWireless(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	// Right after a boot the programs of the VM are slow.
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("collect took %s", d)
	}
	s.answers.WriteString(snap.String() + "\n")
	return snap
}

// allUp waits until the WLANs with these ids run.
func (s *vmTest) allUp(t *testing.T, ids ...string) {
	t.Helper()
	eventually(t, "the WLANs run", 90*time.Second, func() bool {
		var up []string
		for _, w := range s.snapshot(t).GetWlans() {
			if w.GetUp() && w.GetId() != "" {
				up = append(up, w.GetId())
			}
		}
		slices.Sort(up)
		return slices.Equal(up, ids)
	})
}

// connect starts the client with one WLAN and reports if the access point authorized it.
func (s *vmTest) connect(t *testing.T, w *modelv1.WlanConfig, keyMgmt string, limit time.Duration) bool {
	t.Helper()
	network := fmt.Sprintf("ssid=%s\nscan_ssid=1\nscan_freq=2412\nkey_mgmt=%s\n", hex.EncodeToString([]byte(w.GetSsid())), keyMgmt)
	switch keyMgmt {
	case "WPA-PSK":
		network += "psk=\"" + w.GetPassphrase() + "\"\n"
	case "SAE":
		network += "sae_password=\"" + w.GetPassphrase() + "\"\nieee80211w=2\n"
	}
	s.m.run(clientStop + "cat > /tmp/sta.conf <<'X'\nnetwork={\n" + network + "}\nX\n" +
		"ip netns exec sta wpa_supplicant -B -i sta0 -D nl80211 -c /tmp/sta.conf >/dev/null")
	for deadline := time.Now().Add(limit); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		for _, c := range s.snapshot(t).GetClients() {
			if c.GetMac() == clientMAC && c.GetWlanId() == w.GetId() && c.GetAuthorized() {
				return true
			}
		}
	}
	return false
}

// ifnames returns the interface of each section.
func (s *vmTest) ifnames(t *testing.T) map[string]string {
	t.Helper()
	var status map[string]struct {
		Interfaces []struct{ Section, Ifname string }
	}
	if err := json.Unmarshal([]byte(s.m.run("ubus -S call network.wireless status")), &status); err != nil {
		t.Fatal("cannot read the status")
	}
	out := map[string]string{}
	for _, r := range status {
		for _, i := range r.Interfaces {
			out[i.Section] = i.Ifname
		}
	}
	return out
}

// pvid returns the untagged VLAN of a port of br-lan.
func (s *vmTest) pvid(t *testing.T, ifname string) int {
	t.Helper()
	var dev struct {
		VLANs []struct {
			ID    int
			Ports []string
		} `json:"bridge-vlans"`
	}
	if err := json.Unmarshal([]byte(s.m.run(`ubus -S call network.device status '{"name":"br-lan"}'`)), &dev); err != nil {
		t.Fatal(err)
	}
	for _, v := range dev.VLANs {
		if slices.Contains(v.Ports, ifname+":*") {
			return v.ID
		}
	}
	return 0
}

// The sampler writes the start of the arguments of each process that has a key or the token in them, until the file
// /tmp/leak-stop exists. echo is a part of the shell, so the sampler puts no key into arguments.
const sampler = `
rm -f /tmp/leak /tmp/leak-stop
( while [ ! -e /tmp/leak-stop ]; do
	for f in $(grep -l -F -f /tmp/leak-pattern /proc/[0-9]*/cmdline 2>/dev/null); do
		a=$(tr '\000' ' ' < $f 2>/dev/null)
		if echo "$a" | grep -q -F -f /tmp/leak-pattern; then echo "$a" | cut -c1-60; fi
	done
done > /tmp/leak ) >/dev/null 2>&1 </dev/null &
`

// netifd of OpenWrt gives the config of a radio, with the keys, to its setup script as an argument. unibridge cannot
// change that; docs/drivers/openwrt.md has it.
const netifdSetup = "/usr/bin/ucode ./mac80211.sh mac80211 "

// foreign returns the text of the WLANs of somebody else in the config file.
func (s *vmTest) foreign(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, block := range strings.Split(s.m.run("cat /etc/config/wireless"), "\n\n") {
		block = strings.TrimSpace(block)
		if strings.HasPrefix(block, "config wifi-iface") && !strings.HasPrefix(block, "config wifi-iface 'ub_") {
			out = append(out, block)
		}
	}
	return out
}

func radios(set func(*modelv1.RadioConfig)) []*modelv1.RadioConfig {
	r := &modelv1.RadioConfig{Radio: 1}
	set(r)
	return []*modelv1.RadioConfig{r}
}

func channel(n int32) []*modelv1.RadioConfig {
	return radios(func(r *modelv1.RadioConfig) { r.Channel = proto.Int32(n) })
}

func TestVM(t *testing.T) {
	ssh, address, token, ca := os.Getenv("UB_OPENWRT_SSH"), os.Getenv("UB_OPENWRT_URL"), os.Getenv("UB_OPENWRT_TOKEN"), os.Getenv("UB_OPENWRT_CA")
	if ssh == "" || address == "" || token == "" || ca == "" {
		t.Fatal("run this test with scripts/openwrt-vm.sh")
	}
	tg, err := remote.New(driver.TargetConfig{Name: "vm", Driver: "remote", Address: address, Options: map[string]string{"token": token, "ca_file": ca}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tg.Close() })
	m := machine{t: t, ssh: ssh}
	s := &vmTest{m: m, tg: tg}
	s.waitAgent(t)

	// A client from an earlier run goes away first. When a network namespace ends, its radio comes back.
	m.run(clientStop + "ip netns del sta 2>/dev/null; uci -q revert wireless; true")
	m.run("cp /etc/config/wireless /root/wireless.test; cp /etc/config/network /root/network.test")
	t.Cleanup(func() {
		_, err := m.try(clientStop + `ip netns del sta; uci -q revert wireless
cp /root/wireless.test /etc/config/wireless; cp /root/network.test /etc/config/network; ubus call network reload
rm -f /tmp/leak /tmp/leak-pattern /tmp/leak-stop /tmp/sta.conf`)
		if err != nil {
			t.Log("cleanup:", err)
		}
	})
	m.run(networkSetup)
	time.Sleep(3 * time.Second)
	m.run("touch /tmp/net-ok")
	m.run(wirelessSetup)
	eventually(t, "both radios", 30*time.Second, func() bool {
		_, err := m.try("[ -d /sys/class/ieee80211/phy0 ] && [ -d /sys/class/ieee80211/phy1 ]")
		return err == nil
	})

	if !t.Run("conformance", func(t *testing.T) {
		s.agent(t, "uci -q delete unibridge-agent.main.radios; true")
		drivertest.Run(t, tg)
	}) {
		return
	}

	wlans := []*modelv1.WlanConfig{
		{Radio: 1, Id: "w1", Ssid: ssid, Security: modelv1.WlanSecurity_WLAN_SECURITY_WPA2_PSK, Passphrase: key1},
		{Radio: 1, Id: "w-2", Ssid: "ub mixed ü", Security: modelv1.WlanSecurity_WLAN_SECURITY_WPA2_WPA3_PSK, Passphrase: key2, Vlan: 20},
		{Radio: 1, Id: "w3", Ssid: "ub-wpa3", Security: modelv1.WlanSecurity_WLAN_SECURITY_WPA3_SAE, Passphrase: key3},
		{Radio: 1, Id: "w4", Ssid: "ub-open", Security: modelv1.WlanSecurity_WLAN_SECURITY_OPEN, Vlan: 20, ClientIsolation: true},
	}
	sections := map[string]string{"w1": "ub_w1_radio0", "w-2": "ub_wZ12_radio0", "w3": "ub_w3_radio0", "w4": "ub_w4_radio0"}
	desired := &modelv1.WirelessConfig{Wlans: wlans}
	ids := []string{"w-2", "w1", "w3", "w4"}

	// Before the client takes the second radio. While hostapd looks for a channel or for radar it has no ubus object.
	t.Run("5 GHz", func(t *testing.T) {
		w := &modelv1.WlanConfig{Radio: 2, Id: "w5", Ssid: "ub-5", Security: modelv1.WlanSecurity_WLAN_SECURITY_WPA2_PSK, Passphrase: key2}
		for name, r := range map[string]*modelv1.RadioConfig{
			"automatic channel": {Radio: 2, Enabled: proto.Bool(true), Channel: proto.Int32(0), WidthMhz: proto.Int32(40)},
			"DFS channel":       {Radio: 2, Enabled: proto.Bool(true), Channel: proto.Int32(60), WidthMhz: proto.Int32(40)},
		} {
			t.Run(name, func(t *testing.T) {
				s.applyOK(t, &modelv1.WirelessConfig{Radios: []*modelv1.RadioConfig{r}, Wlans: []*modelv1.WlanConfig{w}})
				for _, got := range s.snapshot(t).GetWlans() {
					if got.GetId() == w.Id && got.GetSsid() != w.Ssid {
						t.Errorf("WLAN %v", got)
					}
				}
			})
		}
		s.applyOK(t, &modelv1.WirelessConfig{Radios: []*modelv1.RadioConfig{{
			Radio: 2, Enabled: proto.Bool(false), Channel: proto.Int32(36), WidthMhz: proto.Int32(80),
		}}})
	})

	// Channel 13 is good in DE and not in the US. radio1 cannot run 80 MHz on channel 165, so the old country comes back.
	t.Run("country rollback", func(t *testing.T) {
		start := &modelv1.WirelessConfig{
			Radios: []*modelv1.RadioConfig{
				{Radio: 1, Channel: proto.Int32(1)},
				{Radio: 2, Enabled: proto.Bool(true), Channel: proto.Int32(36), WidthMhz: proto.Int32(80)},
			},
			Wlans: []*modelv1.WlanConfig{
				{Radio: 1, Id: "w1", Ssid: ssid, Security: modelv1.WlanSecurity_WLAN_SECURITY_WPA2_PSK, Passphrase: key1},
				{Radio: 2, Id: "w5", Ssid: "ub-5", Security: modelv1.WlanSecurity_WLAN_SECURITY_WPA2_PSK, Passphrase: key2},
			},
		}
		s.applyOK(t, start)
		s.allUp(t, "w1", "w5")
		bad := proto.CloneOf(start)
		bad.Country, bad.Radios[0].Channel, bad.Radios[1].Channel = "DE", proto.Int32(13), proto.Int32(165)
		errs := s.apply(t, s.plan(t, bad))
		if len(errs) != 3 || slices.ContainsFunc(errs, func(e string) bool { return !strings.Contains(e, "old settings are back") }) {
			t.Errorf("apply: %q", errs)
		}
		want := "US 1 US 36"
		if got := strings.Join(strings.Fields(m.run(`for r in radio0 radio1; do uci get wireless.$r.country; uci get wireless.$r.channel; done`)), " "); got != want {
			t.Errorf("%s after the rollback, want %s", got, want)
		}
		s.allUp(t, "w1", "w5")
	})

	// UCI names a section without a name by its position, so this WLAN gets another name when w1 before it goes away.
	t.Run("foreign WLAN without a name", func(t *testing.T) {
		m.run(`s=$(uci add wireless wifi-iface)
uci set wireless.$s.device=radio0; uci set wireless.$s.network=lan; uci set wireless.$s.mode=ap
uci set wireless.$s.ssid=mine; uci set wireless.$s.encryption=none
uci commit wireless; ubus call network reload`)
		runs := func() bool {
			return slices.ContainsFunc(s.snapshot(t).GetWlans(), func(w *modelv1.WlanState) bool { return w.GetSsid() == "mine" && w.GetUp() })
		}
		eventually(t, "the foreign WLAN", 30*time.Second, runs)
		s.applyOK(t, &modelv1.WirelessConfig{Radios: channel(6), Wlans: []*modelv1.WlanConfig{
			{Radio: 1, Id: "w2", Ssid: ssid, Security: modelv1.WlanSecurity_WLAN_SECURITY_WPA2_PSK, Passphrase: key1},
		}})
		s.allUp(t, "w2")
		if !runs() {
			t.Error("the foreign WLAN does not run")
		}
		// netifd does not report it when the radio is off, but it starts again with the radio.
		// netifd takes two radios as one text, and disabled='yes' does not disable a WLAN.
		m.run(`uci set wireless.two=wifi-iface; uci set wireless.two.device='radio0 radio1'; uci set wireless.two.network=lan
uci set wireless.two.mode=ap; uci set wireless.two.ssid=two; uci set wireless.two.encryption=none; uci set wireless.two.disabled=yes
uci set wireless.radio0.disabled=1; uci commit wireless; ubus call network reload`)
		eventually(t, "the foreign WLAN of a radio that is off", 30*time.Second, func() bool {
			snap := s.snapshot(t)
			off := func(ssid string) bool {
				return slices.ContainsFunc(snap.GetWlans(), func(w *modelv1.WlanState) bool {
					return w.GetSsid() == ssid && w.GetId() == "" && w.GetRadio() == 1 && !w.GetUp()
				})
			}
			return !snap.GetRadios()[0].GetUp() && off("mine") && off("two")
		})
		m.run("uci set wireless.radio0.disabled=0; uci commit wireless; ubus call network reload")
		eventually(t, "the foreign WLAN", 30*time.Second, runs)
		eventually(t, "the WLAN on two radios", 30*time.Second, func() bool {
			return slices.ContainsFunc(s.snapshot(t).GetWlans(), func(w *modelv1.WlanState) bool {
				return w.GetSsid() == "two" && w.GetRadio() == 1 && w.GetUp()
			})
		})
		m.run("uci delete wireless.two; uci commit wireless; ubus call network reload")
		s.allUp(t, "w2")
	})

	// The driver does not manage radio1 here, but the country is written to all radios. JP does not allow channel 165.
	t.Run("country rollback for another radio", func(t *testing.T) {
		m.run(`s=$(uci add wireless wifi-iface)
uci set wireless.$s.device=radio1; uci set wireless.$s.network=lan; uci set wireless.$s.mode=ap
uci set wireless.$s.ssid=mine5; uci set wireless.$s.encryption=none
uci set wireless.radio1.channel=165; uci set wireless.radio1.htmode=HE20
uci commit wireless; ubus call network reload`)
		s.agent(t, "uci set unibridge-agent.main.radios=radio0")
		runs := func() bool {
			_, err := m.try("iwinfo | grep -q mine5 && ubus call hostapd.phy1-ap0 get_status | grep -q ENABLED")
			return err == nil
		}
		eventually(t, "the WLAN of radio1", 30*time.Second, runs)
		errs := s.apply(t, s.plan(t, &modelv1.WirelessConfig{Country: "JP", Wlans: []*modelv1.WlanConfig{
			{Radio: 1, Id: "w2", Ssid: ssid, Security: modelv1.WlanSecurity_WLAN_SECURITY_WPA2_PSK, Passphrase: key1},
		}}))
		if len(errs) != 1 || !strings.Contains(errs[0], "old settings are back") {
			t.Errorf("apply: %q", errs)
		}
		if got := strings.Join(strings.Fields(m.run("uci get wireless.radio0.country; uci get wireless.radio1.country")), " "); got != "US US" {
			t.Errorf("countries %s", got)
		}
		eventually(t, "the WLAN of radio1", 10*time.Second, runs)
		s.agent(t, "uci delete unibridge-agent.main.radios")
	})

	t.Run("restart during an apply", func(t *testing.T) {
		plan := s.plan(t, &modelv1.WirelessConfig{Radios: channel(13)})
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = tg.ApplyWireless(t.Context(), 1, plan) // the restart cuts the connection
		}()
		eventually(t, "the new channel", 20*time.Second, func() bool { return strings.TrimSpace(m.run("uci get wireless.radio0.channel")) == "13" })
		m.run("/etc/init.d/unibridge-agent restart")
		<-done
		eventually(t, "the old channel", 60*time.Second, func() bool { return strings.TrimSpace(m.run("uci get wireless.radio0.channel")) == "6" })
		s.waitAgent(t)
	})
	s.applyOK(t, &modelv1.WirelessConfig{Radios: []*modelv1.RadioConfig{
		{Radio: 1, Channel: proto.Int32(1)}, {Radio: 2, Enabled: proto.Bool(false)},
	}})
	m.run(wirelessSetup) // without the additional section
	time.Sleep(3 * time.Second)

	s.agent(t, "uci set unibridge-agent.main.networks=0=lan,20=iot; uci set unibridge-agent.main.radios=radio0")
	m.run(clientSetup)
	foreign := s.foreign(t)
	if len(foreign) != 2 {
		t.Fatalf("%d foreign sections", len(foreign))
	}

	if !t.Run("create", func(t *testing.T) {
		// Look for the keys and the token in the arguments of each process while the apply runs.
		m.run("cat > /tmp/leak-pattern <<'X'\n" + strings.Join([]string{key1, key2, key3, homeKey, token}, "\n") + "\nX\n" + sampler)
		s.applyOK(t, desired)
		s.allUp(t, ids...)
		m.run("touch /tmp/leak-stop; sleep 1")
		for _, line := range strings.Split(strings.TrimSpace(m.run("sort -u /tmp/leak")), "\n") {
			if line != "" && !strings.HasPrefix(line, netifdSetup) {
				t.Errorf("a key or the token is in the arguments of a process: %s", line)
			}
		}
		ifnames := s.ifnames(t)
		for _, w := range wlans {
			want := 1
			if w.GetVlan() != 0 {
				want = int(w.GetVlan())
			}
			if got := s.pvid(t, ifnames[sections[w.GetId()]]); got != want {
				t.Errorf("WLAN %s is in VLAN %d, want %d", w.GetId(), got, want)
			}
		}
		t.Log("memory of the agent: " + m.run("grep -E 'VmRSS|VmHWM' /proc/$(pidof unibridge-agent)/status | tr '\n' ' '"))
	}) {
		return
	}

	t.Run("clients", func(t *testing.T) {
		for _, c := range []struct {
			wlan    *modelv1.WlanConfig
			keyMgmt string
		}{
			{wlans[0], "WPA-PSK"}, {wlans[1], "WPA-PSK"}, {wlans[1], "SAE"}, {wlans[2], "SAE"}, {wlans[3], "NONE"},
		} {
			if !s.connect(t, c.wlan, c.keyMgmt, 20*time.Second) {
				t.Errorf("WLAN %s with %s: the client did not connect", c.wlan.GetId(), c.keyMgmt)
				continue
			}
			// Only the WLANs of lan reach the address of the device.
			_, err := m.try("ip netns exec sta ping -c 2 -W 2 192.168.1.1 >/dev/null")
			if lan := c.wlan.GetVlan() == 0; lan != (err == nil) {
				t.Errorf("WLAN %s: ping of the lan address: %v, lan=%v", c.wlan.GetId(), err, lan)
			}
		}
		if s.connect(t, wlans[2], "WPA-PSK", 8*time.Second) {
			t.Error("a WPA2 client connected to the WPA3 WLAN")
		}
		m.run(clientStop)
	})

	t.Run("foreign sections stay", func(t *testing.T) {
		if got := s.foreign(t); !slices.Equal(got, foreign) {
			t.Error("a foreign section changed")
		}
		for _, w := range s.snapshot(t).GetWlans() {
			if w.GetId() == "" {
				t.Errorf("a foreign WLAN that does not run is in the snapshot: %q", w.GetSsid())
			}
		}
	})

	t.Run("staged changes of another program", func(t *testing.T) {
		changed := proto.CloneOf(desired)
		changed.Wlans[0].Ssid = "ub-renamed"
		plan := s.plan(t, changed)
		file := m.run("cat /etc/config/wireless")
		m.run("uci set wireless.radio0.txpower=7")
		if _, err := tg.PlanWireless(t.Context(), 1, changed); err == nil || !strings.Contains(err.Error(), "not saved yet") {
			t.Errorf("plan: %v", err)
		}
		if errs := s.apply(t, plan); len(errs) != 1 || !strings.Contains(errs[0], "not saved yet") {
			t.Errorf("apply: %q", errs)
		}
		if got := m.run("cat /etc/config/wireless"); got != file {
			t.Error("the config file changed")
		}
		if got := m.run("uci changes wireless"); !strings.Contains(got, "txpower='7'") {
			t.Errorf("the staged change is gone: %q", got)
		}
		m.run("uci revert wireless")
	})

	t.Run("wrong channel", func(t *testing.T) {
		bad := proto.CloneOf(desired)
		bad.Radios = channel(36)
		if _, err := tg.PlanWireless(t.Context(), 1, bad); err == nil || !strings.Contains(err.Error(), "not in the band") {
			t.Errorf("channel 36 on 2.4 GHz: %v", err)
		}
		// Channel 13 is in the band, but not allowed in the US: hostapd does not start.
		bad.Radios = channel(13)
		plan := s.plan(t, bad)
		start := time.Now()
		errs := s.apply(t, plan)
		t.Logf("apply with rollback: %.1f s, %q", time.Since(start).Seconds(), errs)
		if len(errs) != 1 || !strings.Contains(errs[0], "old settings are back") {
			t.Errorf("apply: %q", errs)
		}
		if got := strings.TrimSpace(m.run("uci get wireless.radio0.channel")); got != "1" {
			t.Errorf("channel %s after the rollback", got)
		}
		s.allUp(t, ids...)
		if !s.connect(t, wlans[0], "WPA-PSK", 20*time.Second) {
			t.Error("no client after the rollback")
		}
		m.run(clientStop)
	})

	t.Run("radio settings", func(t *testing.T) {
		changed := proto.CloneOf(desired)
		changed.Radios = radios(func(r *modelv1.RadioConfig) {
			r.Channel, r.WidthMhz, r.TxPowerDbm = proto.Int32(6), proto.Int32(40), proto.Int32(12)
		})
		s.applyOK(t, changed)
		s.allUp(t, ids...)
		if r := s.snapshot(t).GetRadios()[0]; r.GetChannel() != 6 || r.GetTxPowerDbm() != 12 {
			t.Errorf("radio: %v", r)
		}
		changed.Radios = radios(func(r *modelv1.RadioConfig) {
			r.Channel, r.WidthMhz, r.TxPowerDbm = proto.Int32(1), proto.Int32(20), proto.Int32(0)
		})
		s.applyOK(t, changed)
		off := proto.CloneOf(desired)
		off.Radios = radios(func(r *modelv1.RadioConfig) { r.Enabled = proto.Bool(false) })
		s.applyOK(t, off)
		if s.snapshot(t).GetRadios()[0].GetUp() {
			t.Error("the radio is still on")
		}
		off.Radios = radios(func(r *modelv1.RadioConfig) { r.Enabled = proto.Bool(true) })
		s.applyOK(t, off)
		s.allUp(t, ids...)
	})

	keep := func(t *testing.T) {
		t.Helper()
		s.waitAgent(t)
		s.allUp(t, ids...)
		if plan := s.plan(t, desired); len(plan.GetChanges()) != 0 {
			t.Errorf("%d changes", len(plan.GetChanges()))
		}
	}
	t.Run("restart of the agent", func(t *testing.T) {
		m.run("/etc/init.d/unibridge-agent restart")
		time.Sleep(time.Second)
		keep(t)
	})
	t.Run("wifi reload", func(t *testing.T) {
		m.run("wifi reload")
		time.Sleep(5 * time.Second)
		keep(t)
		if !s.connect(t, wlans[0], "WPA-PSK", 20*time.Second) {
			t.Error("no client after wifi reload")
		}
		m.run(clientStop)
	})

	t.Run("secrets", func(t *testing.T) {
		for name, script := range map[string]string{
			"logread":          "logread",
			"ps":               "ps w",
			"the service list": "ubus call service list",
		} {
			if got := strings.TrimSpace(m.run(script + " | grep -c -F -f /tmp/leak-pattern; true")); got != "0" {
				t.Errorf("%s: %s lines with a key or the token", name, got)
			}
		}
		if _, err := m.try("[ ! -e /tmp/unibridge-uci ]"); err != nil {
			t.Error("the staging directory stays")
		}
		for _, secret := range []string{key1, key2, key3, homeKey, token} {
			if strings.Contains(s.answers.String(), secret) {
				t.Error("an RPC answer other than the plan has a key or the token")
			}
		}
		if got := m.run("logread -e unibridge-agent"); !strings.Contains(got, "driver server listening") {
			t.Error("the log of the agent is not in logread")
		}
	})

	t.Run("reboot", func(t *testing.T) {
		boot := m.run("cat /proc/sys/kernel/random/boot_id")
		m.run("(sleep 1; reboot) >/dev/null 2>&1 </dev/null &")
		eventually(t, "the VM comes back", 2*time.Minute, func() bool {
			got, err := m.try("cat /proc/sys/kernel/random/boot_id")
			return err == nil && got != boot
		})
		keep(t)
		m.run(clientSetup)
		if !s.connect(t, wlans[0], "WPA-PSK", 20*time.Second) {
			t.Error("no client after the reboot")
		}
		m.run(clientStop)
	})

	t.Run("delete", func(t *testing.T) {
		s.applyOK(t, &modelv1.WirelessConfig{})
		if got := strings.TrimSpace(m.run("uci show wireless | grep -c '^wireless.ub_'; true")); got != "0" {
			t.Error("managed sections stay")
		}
		if got := s.foreign(t); !slices.Equal(got, foreign) {
			t.Error("a foreign section changed")
		}
		if got := s.snapshot(t).GetWlans(); len(got) != 0 {
			t.Errorf("%d WLANs after the delete", len(got))
		}
	})
}
