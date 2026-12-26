// SPDX-License-Identifier: BSD-2-Clause

//go:build chr && linux

// The tests in this file start a RouterOS CHR virtual machine with QEMU and KVM. Set UB_CHR_IMAGE to the path of a raw
// CHR disk image. The image file is never changed. See docs/drivers/mikrotik.md.
//
// Network of the VM: ether1 has user-mode networking with restrict=on, so the VM cannot reach the host network or the
// LAN. HTTP and HTTPS are forwarded from free ports on 127.0.0.1. ether2 to ether6 are UDP sockets on 127.0.0.1: one
// datagram is one Ethernet frame, and this process is the other end of each cable.
package mikrotik_test

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

const (
	chrAdminPassword  = "chr-test-admin"
	chrDriverUser     = "unibridge"
	chrDriverPassword = "chr-test-driver"

	// firstNIC and lastNIC are the ether numbers of the interfaces that the test is connected to.
	firstNIC, lastNIC = 2, 6

	bootLimit = 2 * time.Minute
	// frameType is the EtherType for local experiments. RouterOS does not send it.
	frameType = 0x88b5
)

type frame struct {
	ether int
	data  []byte
}

type chrVM struct {
	httpURL   string
	httpsAddr string
	api       *restClient

	exited chan struct{}
	stderr *bytes.Buffer // only read after exited is closed

	nics  map[int]*net.UDPConn
	peers map[int]*net.UDPAddr

	mu     sync.Mutex
	frames []frame
	seq    int

	qmpMu  sync.Mutex
	qmpIn  io.Writer
	qmpOut *bufio.Reader
}

func TestCHR(t *testing.T) {
	image := os.Getenv("UB_CHR_IMAGE")
	if image == "" {
		t.Skip("set UB_CHR_IMAGE to the path of a raw RouterOS CHR disk image (chr-<version>.img) to run the VM tests")
	}
	start := time.Now()
	vm := startCHR(t, image)
	e := vm.prepare(t)
	res := e.api.object(t, "system/resource")
	t.Logf("RouterOS %s on %s, ready after %s", res["version"], res["board-name"], time.Since(start).Round(time.Second))

	t.Run("scenarios", func(t *testing.T) { runScenarios(t, e) })
	for _, s := range []struct {
		name string
		run  func(*testing.T, *env, *chrVM)
	}{
		{"real frames", testFrames},
		{"several ports in one push", testSeveralPorts},
		{"link state", testLinkState},
		{"counters", testCounters},
		{"tls", testTLS},
		{"read-only user", testReadOnlyUser},
		{"interface names", testInterfaceNames},
		// This test moves the management path of the VM, so it is the last one.
		{"management path", testManagementPath},
	} {
		t.Run(s.name, func(t *testing.T) {
			if !vm.alive() {
				t.Fatalf("QEMU exited: %s", vm.stderr)
			}
			s.run(t, e, vm)
		})
	}
}

// ---- virtual machine ----

func freeTCPPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

func listenUDP(t *testing.T) *net.UDPConn {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func nicMAC(ether int) string { return fmt.Sprintf("52:54:00:00:00:%02x", ether) }

func startCHR(t *testing.T, image string) *chrVM {
	t.Helper()
	image, err := filepath.Abs(image)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(image); err != nil {
		t.Fatalf("UB_CHR_IMAGE: %v", err)
	}
	qemu, err := exec.LookPath("qemu-system-x86_64")
	if err != nil {
		t.Fatalf("the VM tests need QEMU: %v", err)
	}
	kvm, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("the VM tests need KVM: %v", err)
	}
	_ = kvm.Close()

	vm := &chrVM{
		exited: make(chan struct{}), stderr: &bytes.Buffer{},
		nics: map[int]*net.UDPConn{}, peers: map[int]*net.UDPAddr{},
	}
	httpPort, httpsPort := freeTCPPort(t), freeTCPPort(t)
	vm.httpURL = fmt.Sprintf("http://127.0.0.1:%d", httpPort)
	vm.httpsAddr = fmt.Sprintf("127.0.0.1:%d", httpsPort)

	args := []string{
		"-enable-kvm", "-m", "256", "-smp", "1", "-display", "none", "-serial", "none", "-monitor", "none",
		"-qmp", "stdio",
		// snapshot=on keeps all writes in a temporary file. A comma in a path is written as two.
		"-drive", "if=virtio,format=raw,snapshot=on,file=" + strings.ReplaceAll(image, ",", ",,"),
		"-netdev", fmt.Sprintf("user,id=n1,restrict=on,hostfwd=tcp:127.0.0.1:%d-:80,hostfwd=tcp:127.0.0.1:%d-:443", httpPort, httpsPort),
		"-device", "virtio-net-pci,netdev=n1,mac=" + nicMAC(1),
	}
	// All sockets of the test are open before the free ports for QEMU are picked, so they cannot get the same port.
	for i := firstNIC; i <= lastNIC; i++ {
		c := listenUDP(t)
		t.Cleanup(func() { _ = c.Close() })
		vm.nics[i] = c
	}
	var reserved []*net.UDPConn
	for i := firstNIC; i <= lastNIC; i++ {
		c := listenUDP(t)
		reserved = append(reserved, c)
		vm.peers[i] = c.LocalAddr().(*net.UDPAddr)
		args = append(args,
			"-netdev", fmt.Sprintf("dgram,id=n%d,local.type=inet,local.host=127.0.0.1,local.port=%d,remote.type=inet,remote.host=127.0.0.1,remote.port=%d",
				i, vm.peers[i].Port, vm.nics[i].LocalAddr().(*net.UDPAddr).Port),
			"-device", fmt.Sprintf("virtio-net-pci,netdev=n%d,mac=%s", i, nicMAC(i)))
	}
	for _, c := range reserved {
		_ = c.Close()
	}

	cmd := exec.Command(qemu, args...)
	cmd.Dir = t.TempDir()
	cmd.Stderr = vm.stderr
	// The kernel kills QEMU when the test process dies, also without the cleanup.
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, stdoutW := io.Pipe()
	cmd.Stdout = stdoutW
	vm.qmpIn, vm.qmpOut = stdin, bufio.NewReader(stdout)

	started := make(chan error, 1)
	go func() {
		// Pdeathsig follows the thread that starts the process, so this goroutine keeps its thread until the end.
		runtime.LockOSThread()
		err := cmd.Start()
		started <- err
		if err == nil {
			_ = cmd.Wait()
		}
		_ = stdoutW.Close()
		close(vm.exited)
	}()
	if err := <-started; err != nil {
		t.Fatalf("start QEMU: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = stdout.Close()
		<-vm.exited
	})

	for i, c := range vm.nics {
		go vm.read(i, c)
	}
	if _, err := vm.qmpOut.ReadBytes('\n'); err != nil { // greeting
		_ = cmd.Process.Kill()
		<-vm.exited
		t.Fatalf("QEMU did not start: %s", vm.stderr)
	}
	vm.qmp(t, "qmp_capabilities", nil)
	return vm
}

func (vm *chrVM) alive() bool {
	select {
	case <-vm.exited:
		return false
	default:
		return true
	}
}

// qmp runs one QEMU monitor command and skips the events before the answer.
func (vm *chrVM) qmp(t *testing.T, command string, arguments map[string]any) {
	t.Helper()
	vm.qmpMu.Lock()
	defer vm.qmpMu.Unlock()
	req := map[string]any{"execute": command}
	if arguments != nil {
		req["arguments"] = arguments
	}
	if err := json.NewEncoder(vm.qmpIn).Encode(req); err != nil {
		t.Fatalf("QMP %s: %v", command, err)
	}
	for {
		line, err := vm.qmpOut.ReadBytes('\n')
		if err != nil {
			t.Fatalf("QMP %s: %v", command, err)
		}
		var reply map[string]json.RawMessage
		if err := json.Unmarshal(line, &reply); err != nil {
			t.Fatalf("QMP %s: %v", command, err)
		}
		if e, ok := reply["error"]; ok {
			t.Fatalf("QMP %s: %s", command, e)
		}
		if _, ok := reply["return"]; ok {
			return
		}
	}
}

// prepare waits for the boot, sets the admin password and makes the user of the driver with the documented policy.
func (vm *chrVM) prepare(t *testing.T) *env {
	t.Helper()
	fresh := newRESTClient(vm.httpURL, "admin", "")
	fresh.hc.Timeout = 2 * time.Second
	deadline := time.Now().Add(bootLimit)
	for {
		status, _, err := fresh.do(http.MethodGet, "system/resource", nil)
		if err == nil && status == http.StatusOK {
			break
		}
		if !vm.alive() {
			t.Fatalf("QEMU exited during the boot: %s", vm.stderr)
		}
		if time.Now().After(deadline) {
			t.Fatalf("RouterOS did not answer in %s (status %d, error %v)", bootLimit, status, err)
		}
		time.Sleep(250 * time.Millisecond)
	}

	fresh.hc.Timeout = 30 * time.Second
	admin := fresh.find(t, "user", "name", "admin")
	// RouterOS closes the session of the user whose password changes, so this request can answer with an error.
	_, _, _ = fresh.do(http.MethodPatch, "user/"+admin[".id"], map[string]string{"password": chrAdminPassword})
	vm.api = newRESTClient(vm.httpURL, "admin", chrAdminPassword)
	vm.api.object(t, "system/resource")

	vm.api.add(t, "user/group", map[string]string{"name": "unibridge", "policy": "read,write,api,rest-api"})
	vm.api.add(t, "user", map[string]string{"name": chrDriverUser, "group": "unibridge", "password": chrDriverPassword})
	e := newEnv(vm.api, vm.httpURL, chrDriverUser, chrDriverPassword)
	e.bridge = map[string]string{"protocol-mode": "none"}
	return e
}

// ---- frames ----

func (vm *chrVM) read(ether int, c *net.UDPConn) {
	buf := make([]byte, 2048)
	for {
		n, err := c.Read(buf)
		if err != nil {
			return
		}
		vm.mu.Lock()
		vm.frames = append(vm.frames, frame{ether: ether, data: bytes.Clone(buf[:n])})
		vm.mu.Unlock()
	}
}

// send puts one broadcast frame into the interface ether<from>, with a VLAN tag when vlan is not 0. A
// negative vlan makes a priority tag (VLAN ID 0). It returns the payload that identifies the frame.
func (vm *chrVM) send(t *testing.T, from, vlan int) []byte {
	t.Helper()
	vm.mu.Lock()
	vm.seq++
	payload := []byte(fmt.Sprintf("unibridge-chr-test-%06d", vm.seq))
	vm.mu.Unlock()

	f := []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x02, 0x00, 0x00, 0x00, 0x00, byte(from)}
	if vlan != 0 {
		f = binary.BigEndian.AppendUint16(f, 0x8100)
		f = binary.BigEndian.AppendUint16(f, uint16(max(vlan, 0)))
	}
	f = binary.BigEndian.AppendUint16(f, frameType)
	f = append(f, payload...)
	for len(f) < 64 {
		f = append(f, 0)
	}
	if _, err := vm.nics[from].WriteToUDP(f, vm.peers[from]); err != nil {
		t.Fatal(err)
	}
	return payload
}

// deliver sends one frame and reports the interfaces where it came out. The value is the VLAN tag, 0 for untagged.
func (vm *chrVM) deliver(t *testing.T, from, vlan int) map[int]int {
	t.Helper()
	vm.mu.Lock()
	vm.frames = nil
	vm.mu.Unlock()
	payload := vm.send(t, from, vlan)
	time.Sleep(300 * time.Millisecond)

	vm.mu.Lock()
	defer vm.mu.Unlock()
	out := map[int]int{}
	for _, f := range vm.frames {
		if len(f.data) < 18 || !bytes.Contains(f.data, payload) {
			continue
		}
		tag := 0
		if binary.BigEndian.Uint16(f.data[12:14]) == 0x8100 {
			tag = int(binary.BigEndian.Uint16(f.data[14:16]) & 0x0fff)
		}
		out[f.ether] = tag
	}
	return out
}

// wantFrames sends frames until the result is want two times in a row. The bridge needs a moment after a change.
func (vm *chrVM) wantFrames(t *testing.T, what string, from, vlan int, want map[int]int) {
	t.Helper()
	var got map[int]int
	same := 0
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); {
		got = vm.deliver(t, from, vlan)
		if maps.Equal(got, want) {
			same++
		} else {
			same = 0
		}
		if same == 2 {
			return
		}
	}
	t.Errorf("%s: frame into ether%d with tag %d came out as %v, want %v (map of ether number to tag)", what, from, vlan, got, want)
}

func testFrames(t *testing.T, e *env, vm *chrVM) {
	e.reset(t)
	s := e.session(t)
	// Device port n is ether<n+1>.
	s.applyOK(t, desired(vlanIDs(1, 10, 20, 99),
		access(2, 20), trunk(3, 1, 20), access(4, 1), access(5, 20)))

	vm.wantFrames(t, "access 20 to trunk tagged and other access port", 3, 0, map[int]int{4: 20, 6: 0})
	vm.wantFrames(t, "access 1 does not reach VLAN 20", 5, 0, map[int]int{2: 0, 4: 0})
	vm.wantFrames(t, "tagged 20 from the trunk", 4, 20, map[int]int{3: 0, 6: 0})
	vm.wantFrames(t, "tagged VLAN that the trunk does not have is dropped", 4, 30, map[int]int{})
	vm.wantFrames(t, "tagged VLAN that the access port does not have is dropped", 5, 20, map[int]int{})

	// ether3 moves to VLAN 10, which the protected uplink ether2 carries tagged.
	s.applyOK(t, desired(vlanIDs(1, 10, 20, 99),
		access(2, 10), trunk(3, 1, 10, 20)))
	vm.wantFrames(t, "after the move to VLAN 10", 3, 0, map[int]int{2: 10, 4: 10})
	vm.wantFrames(t, "VLAN 20 after the move", 4, 20, map[int]int{6: 0})

	// A trunk without an untagged VLAN drops untagged frames.
	s.applyOK(t, desired(vlanIDs(1, 10, 20, 99), tagged(3, 10, 20)))
	vm.wantFrames(t, "untagged frame into a tagged-only trunk", 4, 0, map[int]int{})
	vm.wantFrames(t, "tagged 10 into the tagged-only trunk", 4, 10, map[int]int{2: 10, 3: 0})

	// A port in no VLAN drops each frame, in both directions, also of the VLAN that is still its PVID.
	s.applyOK(t, desired(vlanIDs(1, 10, 20, 99), noVLAN(4), trunk(3, 1, 10, 20)))
	if p := e.api.find(t, "interface/bridge/port", "interface", "ether5"); p["pvid"] != "1" {
		t.Errorf("ether5 pvid=%s", p["pvid"])
	}
	for _, tag := range []int{0, -1, 1, 10, 20, 99} {
		vm.wantFrames(t, fmt.Sprintf("frame with tag %d into a port in no VLAN", tag), 5, tag, map[int]int{})
	}
	vm.wantFrames(t, "VLAN 1 towards a port in no VLAN", 4, 0, map[int]int{2: 0})
	vm.wantFrames(t, "VLAN 10 towards a port in no VLAN", 4, 10, map[int]int{2: 10, 3: 0})
	s.applyOK(t, desired(vlanIDs(1, 10, 20, 99), access(4, 1)))
	vm.wantFrames(t, "VLAN 1 after the way back", 5, 0, map[int]int{2: 0, 4: 0})

	// A disabled port gets and sends nothing.
	s.applyOK(t, desired(vlanIDs(1, 10, 20, 99), disabled(2)))
	vm.wantFrames(t, "frame into a disabled port", 3, 0, map[int]int{})
	vm.wantFrames(t, "frame towards a disabled port", 4, 10, map[int]int{2: 10})

	// A move from tagged to untagged that fails at the bridge port: the port stays in the VLAN.
	e.reset(t)
	e.api.set(t, "interface/bridge/vlan", e.staticRow(t, "99")[".id"], map[string]string{"tagged": "bridge,ether2,ether3"})
	s = e.session(t)
	move := desired(vlanIDs(1, 10, 99), access(2, 99))
	vm.wantFrames(t, "tagged 99 before the move", 2, 99, map[int]int{3: 99})
	plan := s.plan(t, move)
	s.proxy.arm(1, faultFail) // the first write is the bridge port
	s.apply(t, plan)
	s.proxy.arm(0, faultNone)
	vm.wantFrames(t, "tagged 99 after the failed move", 2, 99, map[int]int{3: 99})
	s.applyOK(t, move)
	vm.wantFrames(t, "tagged 99 after the move", 2, 99, map[int]int{3: 0})
}

// testSeveralPorts moves four ports in one push. RouterOS loses frames when one request adds or removes several ports
// whose PVID is the VLAN of the entry, and its tables do not show that. So only frames can find it.
func testSeveralPorts(t *testing.T, e *env, vm *chrVM) {
	const vlan = 30
	ports := []int32{2, 3, 4, 5} // device port n is ether<n+1>
	push := func(s *session, port func(index int32) *modelv1.PortConfig) {
		t.Helper()
		var list []*modelv1.PortConfig
		for _, n := range ports {
			list = append(list, port(n))
		}
		s.applyOK(t, desired(vlanIDs(1, 10, vlan, 99), list...))
	}
	// carries checks that a frame of VLAN v goes from each port to all others. tag is the tag on the ports, uplink the
	// tag on ether2, and -1 means that ether2 is not in the VLAN.
	carries := func(what string, v, tag, uplink int) {
		t.Helper()
		for _, from := range ports {
			want := map[int]int{}
			if uplink >= 0 {
				want[2] = uplink
			}
			for _, to := range ports {
				if to != from {
					want[int(to)+1] = tag
				}
			}
			vm.wantFrames(t, fmt.Sprintf("%s, VLAN %d", what, v), int(from)+1, tag, want)
		}
	}
	accessPort := func(n int32) *modelv1.PortConfig { return access(n, vlan) }

	e.reset(t)
	push(e.session(t), func(n int32) *modelv1.PortConfig { return trunk(n, vlan, 1, 10, 99) })
	carries("access 1 to trunk", 1, 1, 0)
	carries("access 1 to trunk", vlan, 0, -1)

	e.reset(t)
	s := e.session(t)
	push(s, accessPort)
	push(s, func(n int32) *modelv1.PortConfig { return tagged(n, vlan) })
	carries("access to tagged only", vlan, vlan, -1)
	push(s, accessPort)
	carries("tagged only to access", vlan, 0, -1)
	push(s, func(n int32) *modelv1.PortConfig { return trunk(n, 1, vlan) })
	carries("access to trunk", vlan, vlan, -1)
	carries("access to trunk", 1, 0, 0)

	// All ports into no VLAN and back. The PVID stays 1.
	push(s, noVLAN)
	for _, from := range ports {
		for _, tag := range []int{0, 1, vlan} {
			vm.wantFrames(t, fmt.Sprintf("no VLAN, tag %d", tag), int(from)+1, tag, map[int]int{})
		}
	}
	vm.wantFrames(t, "VLAN 1 of the uplink towards ports in no VLAN", 2, 0, map[int]int{})
	push(s, func(n int32) *modelv1.PortConfig { return trunk(n, 1, vlan) })
	carries("no VLAN to trunk", vlan, vlan, -1)
	carries("no VLAN to trunk", 1, 0, 0)
}

func testLinkState(t *testing.T, e *env, vm *chrVM) {
	e.reset(t)
	s := e.session(t)
	waitLink := func(want bool) {
		t.Helper()
		var last *modelv1.PortState
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
			last = portState(t, s.collect(t), 2)
			if last.GetLinkUp() == want {
				return
			}
		}
		t.Errorf("link_up of ether3 = %v, want %v (%v)", last.GetLinkUp(), want, last)
	}
	waitLink(true)
	vm.qmp(t, "set_link", map[string]any{"name": "n3", "up": false})
	waitLink(false)
	if st := portState(t, s.collect(t), 2); !st.GetEnabled() || st.GetSpeedMbps() != 0 {
		t.Errorf("port without link: %v", st)
	}
	if st := portState(t, s.collect(t), 3); !st.GetLinkUp() {
		t.Error("ether4 lost its link too")
	}
	vm.qmp(t, "set_link", map[string]any{"name": "n3", "up": true})
	waitLink(true)
}

func testCounters(t *testing.T, e *env, vm *chrVM) {
	e.reset(t)
	s := e.session(t)
	before := s.collect(t)
	const n = 50
	for range n {
		vm.send(t, 3, 0)
	}
	var in, out *modelv1.PortState
	var after *modelv1.SwitchSnapshot
	rose := func() bool {
		in, out = portState(t, after, 2), portState(t, after, 1)
		b2, b1 := portState(t, before, 2), portState(t, before, 1)
		return in.GetRxPackets() >= b2.GetRxPackets()+n && in.GetRxBytes() >= b2.GetRxBytes()+n*60 &&
			out.GetTxPackets() >= b1.GetTxPackets()+n && out.GetTxBytes() >= b1.GetTxBytes()+n*60
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(500 * time.Millisecond) {
		after = s.collect(t)
		if rose() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("counters did not rise by %d frames: before %v and %v, after %v and %v",
				n, portState(t, before, 2), portState(t, before, 1), in, out)
		}
	}
}

// ---- TLS ----

func testTLS(t *testing.T, e *env, vm *chrVM) {
	e.reset(t)
	e.api.add(t, "certificate", map[string]string{
		"name": "c1", "common-name": "127.0.0.1", "subject-alt-name": "IP:127.0.0.1", "days-valid": "30",
		"key-usage": "digital-signature,key-encipherment,tls-server,key-cert-sign",
	})
	e.api.call(t, http.MethodPost, "certificate/sign", map[string]string{".id": "c1"})
	// RouterOS 7.24 can refuse the new certificate for a moment after sign returns.
	set := map[string]string{".id": "www-ssl", "certificate": "c1", "disabled": "no"}
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		status, data, err := e.api.do(http.MethodPost, "ip/service/set", set)
		if err == nil && status == http.StatusOK {
			break
		}
		t.Logf("www-ssl does not take the certificate yet: status %d, error %v: %s", status, err, data)
		if time.Now().After(deadline) {
			t.Fatal("www-ssl did not take the certificate")
		}
	}

	var der []byte
	for deadline := time.Now().Add(10 * time.Second); der == nil; time.Sleep(200 * time.Millisecond) {
		// The test reads the certificate of its own VM to pin it.
		c, err := tls.DialWithDialer(&net.Dialer{Timeout: 2 * time.Second}, "tcp", vm.httpsAddr, &tls.Config{InsecureSkipVerify: true}) //nolint:gosec
		if err == nil {
			der = c.ConnectionState().PeerCertificates[0].Raw
			_ = c.Close()
			continue
		}
		if time.Now().After(deadline) {
			t.Fatalf("www-ssl does not answer: %v", err)
		}
	}
	sum := sha256.Sum256(der)
	fingerprint := hex.EncodeToString(sum[:])
	if router := e.api.find(t, "certificate", "name", "c1")["fingerprint"]; router != fingerprint {
		t.Errorf("fingerprint on the router %q, on the wire %q", router, fingerprint)
	}
	caFile := filepath.Join(t.TempDir(), "router.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}

	url := "https://" + vm.httpsAddr
	wrong := strings.Repeat("00", sha256.Size)
	for name, tc := range map[string]struct {
		options map[string]string
		ok      bool
	}{
		"system certificates":     {nil, false},
		"cert_sha256":             {map[string]string{"cert_sha256": fingerprint}, true},
		"cert_sha256 with colons": {map[string]string{"cert_sha256": strings.ToUpper(colons(fingerprint))}, true},
		"wrong cert_sha256":       {map[string]string{"cert_sha256": wrong}, false},
		"ca_file":                 {map[string]string{"ca_file": caFile}, true},
	} {
		t.Run(name, func(t *testing.T) {
			tg, err := e.open(t, url, []int32{1}, tc.options)
			if !tc.ok {
				if err == nil {
					t.Fatal("open passed, want a certificate error")
				}
				t.Log(err)
				if tc.options != nil && !strings.Contains(strings.ToLower(strings.ReplaceAll(err.Error(), ":", "")), fingerprint) {
					t.Errorf("the error does not show the fingerprint that the router sent: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			s := e.newSession(t, tg, nil)
			if n := len(s.collect(t).GetPorts()); n != len(devicePorts) {
				t.Errorf("%d ports over TLS", n)
			}
			s.applyOK(t, desired(vlanIDs(1, 10, 99), access(2, 10)))
			s.applyOK(t, desired(vlanIDs(1, 10, 99), access(2, 1)))
		})
	}
}

func colons(s string) string {
	var parts []string
	for i := 0; i+2 <= len(s); i += 2 {
		parts = append(parts, s[i:i+2])
	}
	return strings.Join(parts, ":")
}

// ---- read-only user ----

func testReadOnlyUser(t *testing.T, e *env, _ *chrVM) {
	e.reset(t)
	// The documented policy of a unibridge that must only read.
	e.api.add(t, "user/group", map[string]string{"name": "viewers", "policy": "read,api,rest-api"})
	e.api.add(t, "user", map[string]string{"name": "viewer", "group": "viewers", "password": "chr-test-viewer"})
	viewer := *e
	viewer.user, viewer.pass = "viewer", "chr-test-viewer"
	s := viewer.session(t)

	before := e.deviceState(t)
	plan := s.plan(t, desired(vlanIDs(1, 10, 20, 99), access(2, 20), trunk(3, 1, 10), disabled(5)))
	res := s.apply(t, plan)
	for i, r := range res.GetResults() {
		if r.GetOk() || r.GetError() == "" {
			t.Errorf("change %v passed with a read-only user", plan.GetChanges()[i])
		}
	}
	if len(res.GetResults()) > 0 {
		t.Log("error text:", res.GetResults()[0].GetError())
	}
	if after := e.deviceState(t); after != before {
		t.Errorf("the device changed:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// deviceState holds each setting that the driver can write.
func (e *env) deviceState(t *testing.T) string {
	t.Helper()
	var lines []string
	for _, r := range e.api.list(t, "interface/bridge/vlan") {
		lines = append(lines, "vlan: "+props(r, "vlan-ids", "tagged", "untagged", "dynamic", "disabled", "comment"))
	}
	for _, r := range e.api.list(t, "interface/bridge/port") {
		lines = append(lines, "port: "+props(r, "interface", "pvid", "frame-types", "ingress-filtering"))
	}
	for _, r := range e.api.list(t, "interface/ethernet") {
		lines = append(lines, "ethernet: "+props(r, "name", "disabled"))
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// ---- interface names ----

// testInterfaceNames writes names with each pair of the special characters that the driver allows into a VLAN table
// entry. RouterOS must take each name as it is: another reading can put the protected port into the VLAN.
func testInterfaceNames(t *testing.T, e *env, _ *chrVM) {
	e.reset(t)
	const special = " _.:/+()<>@#=~-"
	names := []string{"<ether2", "_ether2", "<ether2>", "0", "1", "ether02", "ETHER2", "all1", "true"}
	for _, a := range special {
		names = append(names, fmt.Sprintf("ether2%cether4", a))
		for _, b := range special {
			names = append(names, fmt.Sprintf("x%c%cether2", a, b), fmt.Sprintf("ether2%c%c", a, b), fmt.Sprintf("x%cether2%cx", a, b))
		}
	}
	port := e.api.find(t, "interface/ethernet", "name", "ether3")[".id"]
	t.Cleanup(func() { e.api.set(t, "interface/ethernet", port, map[string]string{"name": "ether3"}) })
	row := e.api.add(t, "interface/bridge/vlan", map[string]string{"bridge": "bridge", "vlan-ids": "777"})
	for _, name := range names {
		e.api.set(t, "interface/ethernet", port, map[string]string{"name": name})
		e.api.set(t, "interface/bridge/vlan", row, map[string]string{"tagged": "ether5," + name})
		if got := e.api.find(t, "interface/bridge/vlan", "vlan-ids", "777")["tagged"]; got != "ether5,"+name {
			t.Errorf("name %q: tagged = %q", name, got)
		}
	}
	t.Log(len(names), "names")
}

// ---- management path ----

// managementScript moves ether1, the interface of the test connection, into the bridge. The address moves to the VLAN
// interface mgmt of VLAN 99. It runs on the router, because the connection breaks in the middle.
const managementScript = `:delay 500ms
/interface bridge port add bridge=bridge interface=ether1 pvid=99
/interface bridge vlan set [find vlan-ids=99 dynamic=no] untagged=ether1 tagged=bridge,ether2
/ip dhcp-client remove [find interface=ether1]
/ip address add address=10.0.2.15/24 interface=mgmt`

func testManagementPath(t *testing.T, e *env, vm *chrVM) {
	e.reset(t)
	e.api.call(t, http.MethodPost, "execute", map[string]string{"script": managementScript})

	waiter := newRESTClient(vm.httpURL, "admin", chrAdminPassword)
	waiter.hc.Timeout = 2 * time.Second
	moved := false
	for deadline := time.Now().Add(30 * time.Second); !moved && time.Now().Before(deadline); time.Sleep(250 * time.Millisecond) {
		status, data, err := waiter.do(http.MethodGet, "ip/address", nil)
		if err != nil || status != http.StatusOK {
			continue
		}
		var rows []map[string]string
		if json.Unmarshal(data, &rows) != nil {
			continue
		}
		for _, r := range rows {
			moved = moved || (r["address"] == "10.0.2.15/24" && r["interface"] == "mgmt" && r["invalid"] != "true")
		}
	}
	if !moved {
		t.Fatal("the management path did not move to the VLAN interface")
	}
	e.api.hc.CloseIdleConnections()

	mgmt := *e
	mgmt.ports = append([]string{"ether1"}, devicePorts...)
	mgmt.protected = "ether1"
	s := mgmt.session(t)
	// Device port n is ether<n> now.

	currentMgmt := func() int32 {
		t.Helper()
		cfg, err := s.sys.CurrentSystem(timeoutContext(t), 1)
		if err != nil {
			t.Fatal(err)
		}
		return cfg.GetMgmtVlan()
	}
	// The test connection goes through the port forwarding of QEMU: the device does not have the address 127.0.0.1.
	if v := currentMgmt(); v != 0 {
		t.Errorf("management VLAN through a port forwarding = %d, want 0 (unknown)", v)
	}
	// With this address the device looks like a device with a direct connection.
	id := e.api.add(t, "ip/address", map[string]string{"address": "127.0.0.1/32", "interface": "mgmt"})
	if v := currentMgmt(); v != 99 {
		t.Errorf("management VLAN with the address on the VLAN interface = %d, want 99", v)
	}
	e.api.remove(t, "ip/address", id)

	answers := func(what string) {
		t.Helper()
		if err := s.tg.Health(timeoutContext(t)); err != nil {
			t.Fatalf("the device does not answer after %s: %v", what, err)
		}
	}
	before := mgmt.protectedState(t)

	s.applyOK(t, desired(vlanIDs(1, 10, 20, 99), access(3, 20), trunk(4, 1, 10, 20)))
	answers("the VLAN and PVID changes")
	s.applyOK(t, desired(vlanIDs(1, 10, 20, 99), disabled(5), access(6, 10)))
	answers("the port changes")

	// A failing apply: a change of the protected management port, and a write that does not reach the device.
	plan := s.plan(t, desired(vlanIDs(1, 10, 99), access(1, 10), access(3, 1), trunk(4, 1, 10)))
	for _, c := range plan.GetChanges() {
		c.Tags = nil
	}
	s.proxy.arm(1, faultDrop)
	res := s.apply(t, plan)
	s.proxy.arm(0, faultNone)
	if countErrors(res) == 0 {
		t.Errorf("no error in %v", res.GetResults())
	}
	answers("the failing apply")

	if after := mgmt.protectedState(t); after != before {
		t.Errorf("the rows of ether1 and of the bridge changed:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if port := e.api.find(t, "interface/bridge/port", "interface", "ether1"); port["pvid"] != "99" {
		t.Errorf("pvid of ether1 = %s", port["pvid"])
	}
	t.Log("management VLAN path is intact, last plan had", strconv.Itoa(len(plan.GetChanges())), "changes")
}
