// SPDX-License-Identifier: BSD-2-Clause

package linuxbridge_test

import (
	"bytes"
	"encoding/binary"
	"maps"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/driver"
	"github.com/dusansimic/unibridge/internal/driver/drivertest"
	"github.com/dusansimic/unibridge/internal/driver/linuxbridge"
	"github.com/dusansimic/unibridge/internal/driver/linuxbridge/netnstest"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

type bridgeTarget interface {
	driver.Target
	driver.SwitchFacet
	driver.SystemFacet
}

func targetConfig(ports string, opts ...string) driver.TargetConfig {
	cfg := driver.TargetConfig{
		Name: "lab", Driver: linuxbridge.Name, Address: "br0", ProtectedPorts: []int32{1},
		Options: map[string]string{"ports": ports},
	}
	for _, o := range opts {
		k, v, _ := strings.Cut(o, "=")
		cfg.Options[k] = v
	}
	return cfg
}

func openBridge(t *testing.T, cfg driver.TargetConfig) bridgeTarget {
	t.Helper()
	tg, err := linuxbridge.Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tg.Close() })
	return tg.(bridgeTarget)
}

// apply plans desired, applies it and fails on a change that is not ok.
func apply(t *testing.T, tg bridgeTarget, desired *modelv1.SwitchConfig) {
	t.Helper()
	p, err := tg.PlanPorts(t.Context(), 1, desired)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tg.ApplyPorts(t.Context(), 1, p)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range res.Results {
		if !r.Ok {
			t.Fatalf("change %v: %s", p.Changes[i], r.Error)
		}
	}
}

func port(i, pvid int32, untagged, tagged []int32) *modelv1.PortConfig {
	pc := &modelv1.PortConfig{Index: i, Untagged: untagged, Tagged: tagged}
	if pvid != 0 {
		pc.Pvid = proto.Int32(pvid)
	}
	return pc
}

func wantVLANs(t *testing.T, want map[string][]string) {
	t.Helper()
	got := netnstest.VLANs(t)
	if !maps.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("bridge vlan show:\n %v\nwant\n %v", got, want)
	}
}

func TestKernel(t *testing.T) { netnstest.Run(t, testKernel) }

func testKernel(t *testing.T) {
	netnstest.Bridge(t, 4) // p4 is a member that is not listed
	netnstest.Cmd(t, "bridge", "vlan", "add", "dev", "p2", "vid", "10", "pvid", "untagged")
	netnstest.Cmd(t, "bridge", "vlan", "add", "dev", "p3", "vid", "20")
	state := filepath.Join(t.TempDir(), "state.json")
	cfg := targetConfig("p1,p2,p3", "mgmt_interface=br0", "state_file="+state)
	tg := openBridge(t, cfg)
	def := []string{"1 pvid untagged"}

	t.Run("read", func(t *testing.T) {
		info, err := tg.Describe(t.Context())
		if err != nil || info.Mac != netnstest.BridgeMAC || info.Model == "" || info.Firmware == "" {
			t.Fatalf("describe: %v %v", info, err)
		}
		sw, err := tg.SwitchInfo(t.Context(), 1)
		if err != nil || sw.PortCount != 3 || !sw.Caps.ByteCounters {
			t.Fatalf("switch info: %v %v", sw, err)
		}
		// Traffic into p2 from its peer, and out of p2 from port 1.
		netnstest.IP(t, "link", "set", "h3", "down")
		h1, h2 := openPacket(t, "h1"), openPacket(t, "h2")
		for range 10 {
			h1.send(t, 0)
			h2.send(t, 0)
		}
		var snap *modelv1.SwitchSnapshot
		deadline := time.Now().Add(5 * time.Second)
		for {
			if snap, err = tg.CollectPorts(t.Context(), 1); err != nil {
				t.Fatal(err)
			}
			if p := snap.Ports[1]; p.RxPackets >= 10 && p.TxPackets >= 10 && p.LinkUp && !snap.Ports[2].LinkUp || time.Now().After(deadline) {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		oracle := netnstest.Show(t, "p2")
		p2 := snap.Ports[1]
		if !p2.LinkUp || !p2.Enabled || p2.SpeedMbps != 10000 || !p2.FullDuplex {
			t.Fatalf("link: %v", p2)
		}
		if p3 := snap.Ports[2]; p3.LinkUp || !p3.Enabled {
			t.Fatalf("the peer of p3 is down: %v", p3)
		}
		netnstest.IP(t, "link", "set", "h3", "up")
		if p2.RxPackets < 10 || p2.RxPackets > oracle.Stats.RX.Packets || p2.RxBytes < 600 || p2.RxBytes > oracle.Stats.RX.Bytes {
			t.Fatalf("counters %v, ip says %+v", p2, oracle.Stats)
		}
		if p2.TxPackets < 10 || p2.TxPackets > oracle.Stats.TX.Packets || p2.TxBytes < 600 || p2.TxBytes > oracle.Stats.TX.Bytes {
			t.Fatalf("counters %v, ip says %+v", p2, oracle.Stats)
		}
		c := snap.Config
		if len(c.Vlans) != 3 || c.Ports[1].GetPvid() != 10 || !slices.Equal(c.Ports[1].Untagged, []int32{1, 10}) ||
			!slices.Equal(c.Ports[2].Tagged, []int32{20}) || c.Ports[2].GetPvid() != 1 {
			t.Fatalf("config: %v", c)
		}
		wantVLANs(t, map[string][]string{
			"br0": def, "p1": def, "p2": {"1 untagged", "10 pvid untagged"}, "p3": {"1 pvid untagged", "20"}, "p4": def,
		})
	})

	t.Run("apply", func(t *testing.T) {
		disabled := port(3, 30, []int32{30}, []int32{1, 4094})
		disabled.Enabled = proto.Bool(false)
		desired := &modelv1.SwitchConfig{
			Vlans: []*modelv1.Vlan{{Id: 1}, {Id: 10}, {Id: 30}, {Id: 4094}},
			Ports: []*modelv1.PortConfig{port(2, 10, []int32{10}, []int32{30}), disabled},
		}
		apply(t, tg, desired)
		wantVLANs(t, map[string][]string{
			"br0": def, "p1": def, "p2": {"10 pvid untagged", "30"}, "p3": {"1", "30 pvid untagged", "4094"}, "p4": def,
		})
		for name, up := range map[string]bool{"p1": true, "p2": true, "p3": false, "p4": true} {
			if netnstest.Show(t, name).Up() != up {
				t.Fatalf("%s: want up=%v", name, up)
			}
		}
		p, err := tg.PlanPorts(t.Context(), 1, desired)
		if err != nil || len(p.Changes) != 0 {
			t.Fatalf("changes after apply: %v %v", p, err)
		}
		// A protected port is refused.
		p, err = tg.PlanPorts(t.Context(), 1, &modelv1.SwitchConfig{Ports: []*modelv1.PortConfig{port(1, 10, []int32{10}, nil)}})
		if err != nil {
			t.Fatal(err)
		}
		res, err := tg.ApplyPorts(t.Context(), 1, p)
		if err != nil || len(res.Results) == 0 || slices.ContainsFunc(res.Results, func(r *modelv1.ChangeResult) bool { return r.Ok }) {
			t.Fatalf("protected: %v %v", res, err)
		}
		if got := netnstest.VLANs(t)["p1"]; !slices.Equal(got, def) {
			t.Fatalf("protected port changed: %v", got)
		}
	})

	t.Run("conformance", func(t *testing.T) {
		before := netnstest.VLANs(t)
		drivertest.Run(t, tg)
		wantVLANs(t, before)
	})

	t.Run("restore into a new bridge", func(t *testing.T) {
		netnstest.IP(t, "link", "del", "br0")
		netnstest.AddBridge(t, 4)
		netnstest.IP(t, "link", "set", "p3", "up")
		openBridge(t, cfg)
		wantVLANs(t, map[string][]string{
			"br0": def, "p1": def, "p2": {"10 pvid untagged", "30"}, "p3": {"1", "30 pvid untagged", "4094"}, "p4": def,
		})
		if netnstest.Show(t, "p3").Up() {
			t.Fatal("p3 must be disabled again")
		}
		// The same bridge index in another network namespace is a new bridge too.
		data, err := os.ReadFile(state)
		if err != nil {
			t.Fatal(err)
		}
		other := regexp.MustCompile(`netns \d+`).ReplaceAll(data, []byte("netns 1"))
		if bytes.Equal(other, data) {
			t.Fatalf("no network namespace in %s", data)
		}
		want := netnstest.VLANs(t)
		netnstest.Cmd(t, "bridge", "vlan", "del", "dev", "p2", "vid", "30")
		openBridge(t, cfg) // a restart of the process alone writes nothing
		if slices.Equal(netnstest.VLANs(t)["p2"], want["p2"]) {
			t.Fatal("restored without a new bridge")
		}
		if err := os.WriteFile(state, other, 0o600); err != nil {
			t.Fatal(err)
		}
		openBridge(t, cfg)
		wantVLANs(t, want)
	})

	// The entries of a full trunk do not fit in one message of the kernel.
	t.Run("all VLANs on a port", func(t *testing.T) {
		before := netnstest.VLANs(t)
		for _, p := range []string{"p2", "p3"} {
			netnstest.Cmd(t, "bridge", "vlan", "add", "dev", p, "vid", "1000-3999")
		}
		snap, err := tg.CollectPorts(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range []int{1, 2} {
			if got, want := len(snap.Config.Ports[i].Tagged), 3000; got < want || got > want+2 {
				t.Fatalf("port %d: %d tagged VLANs", i+1, got)
			}
		}
		if n := len(snap.Config.Vlans); n != 3004 { // and 1, 10, 30, 4094
			t.Fatalf("%d VLANs", n)
		}
		for _, p := range []string{"p2", "p3"} {
			netnstest.Cmd(t, "bridge", "vlan", "del", "dev", p, "vid", "1000-3999")
		}
		wantVLANs(t, before)
	})

	t.Run("management VLAN", func(t *testing.T) {
		netnstest.IP(t, "link", "add", "link", "br0", "name", "br0.99", "type", "vlan", "id", "99")
		upper := openBridge(t, targetConfig("p1,p2,p3", "mgmt_interface=br0.99"))
		br := openBridge(t, targetConfig("p1,p2,p3", "mgmt_interface=br0"))
		check := func(tg bridgeTarget, want int32) {
			t.Helper()
			c, err := tg.CurrentSystem(t.Context(), 1)
			if err != nil || c.MgmtVlan != want {
				t.Fatalf("management VLAN %v %v, want %d", c, err, want)
			}
		}
		check(upper, 99)
		check(br, 1)
		netnstest.Cmd(t, "bridge", "vlan", "add", "dev", "br0", "vid", "7", "pvid", "untagged", "self")
		check(br, 7)
		netnstest.IP(t, "link", "del", "br0.99")
		if _, err := upper.CurrentSystem(t.Context(), 1); err == nil {
			t.Fatal("want an error for a removed interface")
		}
	})

	t.Run("refusals", func(t *testing.T) {
		for _, c := range []struct{ attr, value, back, want string }{
			{"vlan_protocol", "802.1ad", "802.1Q", "0x88a8"},
			{"vlan_filtering", "0", "1", "VLAN filtering is off"},
		} {
			netnstest.IP(t, "link", "set", "br0", "type", "bridge", c.attr, c.value)
			if _, err := linuxbridge.Open(t.Context(), targetConfig("p1,p2,p3")); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("open: %v, want %q", err, c.want)
			}
			if err := tg.Health(t.Context()); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("health: %v, want %q", err, c.want)
			}
			netnstest.IP(t, "link", "set", "br0", "type", "bridge", c.attr, c.back)
		}
		for address, want := range map[string]string{"br9": "no interface", "p1": "not a bridge"} {
			cfg := targetConfig("p1,p2,p3")
			cfg.Address = address
			if _, err := linuxbridge.Open(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("open %s: %v", address, err)
			}
		}
		if _, err := linuxbridge.Open(t.Context(), targetConfig("")); err == nil || !strings.Contains(err.Error(), "p1,p2,p3,p4") {
			t.Fatalf("no ports: %v", err)
		}
		err := withoutNetAdmin(t, func() error {
			_, err := linuxbridge.Open(t.Context(), targetConfig("p1,p2,p3"))
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "CAP_NET_ADMIN") {
			t.Fatalf("without the capability: %v", err)
		}
	})
}

// withoutNetAdmin runs f on a thread that has no CAP_NET_ADMIN.
func withoutNetAdmin(t *testing.T, f func() error) error {
	t.Helper()
	done := make(chan error)
	go func() {
		runtime.LockOSThread() // never unlocked: the thread ends with the goroutine
		hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
		var data [2]unix.CapUserData
		err := unix.Capget(&hdr, &data[0])
		if err == nil {
			data[0].Effective &^= 1 << unix.CAP_NET_ADMIN
			err = unix.Capset(&hdr, &data[0])
		}
		if err == nil {
			err = f()
		}
		done <- err
	}()
	return <-done
}

// A real frame must follow the VLANs that the driver wrote.
func TestFrames(t *testing.T) { netnstest.Run(t, testFrames) }

func testFrames(t *testing.T) {
	netnstest.Bridge(t, 4)
	cfg := targetConfig("p1,p2,p3,p4")
	cfg.ProtectedPorts = nil
	tg := openBridge(t, cfg)
	apply(t, tg, &modelv1.SwitchConfig{Ports: []*modelv1.PortConfig{
		port(1, 10, []int32{10}, nil), // access
		port(2, 10, []int32{10}, nil), // access
		port(3, 1, []int32{1}, []int32{10}),
	}}) // port 4 stays in VLAN 1
	var peers [4]packetSocket
	for i, name := range []string{"h1", "h2", "h3", "h4"} {
		peers[i] = openPacket(t, name)
	}
	// An untagged frame into port 1. A new port needs a moment until it forwards.
	got := -1
	for deadline := time.Now().Add(5 * time.Second); got < 0 && time.Now().Before(deadline); {
		peers[0].send(t, 0)
		got = peers[1].receive(t)
	}
	if got != 0 {
		t.Fatalf("access port: VLAN tag %d, want untagged", got)
	}
	if got := peers[2].receive(t); got != 10 {
		t.Fatalf("trunk port: VLAN tag %d, want 10", got)
	}
	if got := peers[3].receive(t); got != -1 {
		t.Fatalf("port of VLAN 1 got the frame (tag %d)", got)
	}
	// A tagged frame into the trunk port leaves the access port untagged.
	peers[2].drain(t)
	peers[1].drain(t)
	peers[2].send(t, 10)
	if got := peers[1].receive(t); got != 0 {
		t.Fatalf("access port: VLAN tag %d, want untagged", got)
	}
	// A port with tagged VLANs only has no PVID: the kernel drops its untagged frames.
	apply(t, tg, &modelv1.SwitchConfig{Ports: []*modelv1.PortConfig{port(3, 0, nil, []int32{1, 10})}})
	for _, p := range peers {
		p.drain(t)
	}
	peers[2].send(t, 0)
	for _, i := range []int{0, 1, 3} {
		if got := peers[i].receive(t); got != -1 {
			t.Fatalf("h%d got an untagged frame of a port without PVID (tag %d)", i+1, got)
		}
	}
	peers[2].send(t, 10)
	if got := peers[1].receive(t); got != 0 {
		t.Fatalf("tagged frame: VLAN tag %d, want untagged", got)
	}
	// A port in no VLAN drops each frame, in both directions.
	apply(t, tg, &modelv1.SwitchConfig{Ports: []*modelv1.PortConfig{{Index: 3, NoVlan: true}}})
	wantVLANs(t, map[string][]string{
		"br0": {"1 pvid untagged"}, "p1": {"10 pvid untagged"}, "p2": {"10 pvid untagged"}, "p4": {"1 pvid untagged"},
	})
	for _, p := range peers {
		p.drain(t)
	}
	for _, tag := range []uint16{0, 1, 10} {
		peers[2].send(t, tag)
	}
	for _, i := range []int{0, 1, 3} {
		if got := peers[i].receive(t); got != -1 {
			t.Fatalf("h%d got a frame of a port in no VLAN (tag %d)", i+1, got)
		}
	}
	peers[2].drain(t)
	peers[0].send(t, 0)
	peers[3].send(t, 0)
	if got := peers[2].receive(t); got != -1 {
		t.Fatalf("the port in no VLAN got a frame (tag %d)", got)
	}
}

// packetSocket sends and receives raw frames on one interface.
type packetSocket struct{ fd int }

var marker = []byte("unibridge-test-frame")

func htons(v uint16) uint16 {
	return binary.NativeEndian.Uint16(binary.BigEndian.AppendUint16(nil, v))
}

func openPacket(t *testing.T, name string) packetSocket {
	t.Helper()
	ifi, err := net.InterfaceByName(name)
	if err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_RAW|unix.SOCK_CLOEXEC, int(htons(unix.ETH_P_ALL)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	for _, err := range []error{
		unix.Bind(fd, &unix.SockaddrLinklayer{Protocol: htons(unix.ETH_P_ALL), Ifindex: ifi.Index}),
		unix.SetsockoptInt(fd, unix.SOL_PACKET, unix.PACKET_AUXDATA, 1),
		unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Usec: 200_000}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	return packetSocket{fd}
}

// send broadcasts a frame of a local experimental EtherType, tagged when vlan is not 0.
func (s packetSocket) send(t *testing.T, vlan uint16) {
	t.Helper()
	frame := []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x02, 0, 0, 0, 0, 0x01}
	if vlan != 0 {
		frame = binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(frame, 0x8100), vlan)
	}
	frame = append(binary.BigEndian.AppendUint16(frame, 0x88b5), marker...)
	frame = append(frame, make([]byte, 40)...)
	if _, err := unix.Write(s.fd, frame); err != nil {
		t.Fatal(err)
	}
}

// receive returns the VLAN of the next test frame that arrives, 0 for an untagged one, or -1
// when none arrives in time.
func (s packetSocket) receive(t *testing.T) int {
	t.Helper()
	buf, oob := make([]byte, 2048), make([]byte, 256)
	for deadline := time.Now().Add(400 * time.Millisecond); time.Now().Before(deadline); {
		n, oobn, _, from, err := unix.Recvmsg(s.fd, buf, oob, 0)
		if err != nil {
			continue
		}
		if ll, ok := from.(*unix.SockaddrLinklayer); ok && ll.Pkttype == unix.PACKET_OUTGOING || !bytes.Contains(buf[:n], marker) {
			continue
		}
		if binary.BigEndian.Uint16(buf[12:]) == 0x8100 {
			return int(binary.BigEndian.Uint16(buf[14:]) & 0x0fff)
		}
		// The kernel usually takes the tag out of the frame and reports it in struct tpacket_auxdata.
		msgs, err := unix.ParseSocketControlMessage(oob[:oobn])
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range msgs {
			if m.Header.Level == unix.SOL_PACKET && m.Header.Type == unix.PACKET_AUXDATA && len(m.Data) >= 18 &&
				binary.NativeEndian.Uint32(m.Data)&unix.TP_STATUS_VLAN_VALID != 0 {
				return int(binary.NativeEndian.Uint16(m.Data[16:]) & 0x0fff)
			}
		}
		return 0
	}
	return -1
}

// drain throws away the frames that are waiting.
func (s packetSocket) drain(t *testing.T) {
	t.Helper()
	for {
		if s.receive(t) == -1 {
			return
		}
	}
}
