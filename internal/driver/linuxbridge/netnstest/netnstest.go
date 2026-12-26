// SPDX-License-Identifier: BSD-2-Clause

// Package netnstest runs a test in a new user and network namespace, so that a test against the
// real kernel never touches the interfaces of the host. It works without root on Linux and skips
// on other systems and where the kernel does not allow user namespaces. With UB_REQUIRE_NETNS=1
// such a test fails and does not skip (for CI).
//
// The helpers use the ip and bridge commands. They are an oracle that does not depend on the
// netlink library of the driver.
package netnstest

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const (
	envChild  = "UNIBRIDGE_TEST_NETNS"
	envParent = "UNIBRIDGE_TEST_PARENT_NETNS" // the network namespace that must not change
)

// BridgeMAC is the MAC address of br0.
const BridgeMAC = "02:00:00:00:00:fe"

// Run runs f in a child process of the test binary that has its own namespaces.
func Run(t *testing.T, f func(*testing.T)) {
	t.Helper()
	if !inside() {
		run(t)
		return
	}
	for _, tool := range []string{"ip", "bridge"} {
		if _, err := exec.LookPath(tool); err != nil {
			unavailable(t, "the %s command is missing: %v", tool, err)
		}
	}
	for _, args := range [][]string{{"link", "add", "nsprobe", "type", "bridge"}, {"link", "del", "nsprobe"}} {
		if out, err := exec.CommandContext(t.Context(), "ip", args...).CombinedOutput(); err != nil { //nolint:gosec // fixed arguments
			unavailable(t, "cannot make a bridge in the namespace: %v: %s", err, out)
		}
	}
	f(t)
}

// inside is true only in the child that Run started: it is in another network namespace than
// its parent. An environment variable alone is not enough to change interfaces.
func inside() bool {
	ns, err := os.Readlink("/proc/self/ns/net")
	parent := os.Getenv(envParent)
	return err == nil && parent != "" && ns != parent && os.Getenv(envChild) == "1"
}

func unavailable(t *testing.T, format string, args ...any) {
	t.Helper()
	msg := fmt.Sprintf(format, args...)
	if os.Getenv("UB_REQUIRE_NETNS") == "1" {
		t.Fatal(msg)
	}
	t.Skip(msg)
}

// Cmd runs a command in the namespace and returns its output.
func Cmd(t *testing.T, name string, args ...string) []byte {
	t.Helper()
	if !inside() {
		t.Fatal("netnstest: refused outside of the test namespace")
	}
	out, err := exec.CommandContext(t.Context(), name, args...).CombinedOutput() //nolint:gosec // test helper
	if err != nil {
		t.Fatalf("%s %s: %v: %s", name, strings.Join(args, " "), err, out)
	}
	return out
}

// IP runs the ip command.
func IP(t *testing.T, args ...string) []byte {
	t.Helper()
	return Cmd(t, "ip", args...)
}

// Bridge sets lo up and makes br0 with VLAN filtering and the veth ports p1..pN with the peers
// h1..hN, all up.
func Bridge(t *testing.T, ports int) {
	t.Helper()
	IP(t, "link", "set", "lo", "up")
	for i := 1; i <= ports; i++ {
		p, h := fmt.Sprintf("p%d", i), fmt.Sprintf("h%d", i)
		IP(t, "link", "add", p, "type", "veth", "peer", "name", h)
		IP(t, "link", "set", p, "up")
		IP(t, "link", "set", h, "up")
	}
	AddBridge(t, ports)
}

// AddBridge makes br0 and adds p1..pN to it, for example after br0 was deleted.
func AddBridge(t *testing.T, ports int) {
	t.Helper()
	IP(t, "link", "add", "br0", "address", BridgeMAC, "type", "bridge", "vlan_filtering", "1")
	IP(t, "link", "set", "br0", "up")
	for i := 1; i <= ports; i++ {
		IP(t, "link", "set", fmt.Sprintf("p%d", i), "master", "br0")
	}
}

func decode(t *testing.T, v any, name string, args ...string) {
	t.Helper()
	if err := json.Unmarshal(Cmd(t, name, args...), v); err != nil {
		t.Fatalf("decode the output of %s: %v", name, err)
	}
}

// VLANs returns the bridge VLAN entries by interface, as `bridge vlan show` reports them, for
// example "1 pvid untagged" or "10".
func VLANs(t *testing.T) map[string][]string {
	t.Helper()
	var rows []struct {
		Name  string `json:"ifname"`
		VLANs []struct {
			ID    int      `json:"vlan"`
			Flags []string `json:"flags"`
		} `json:"vlans"`
	}
	decode(t, &rows, "bridge", "-j", "vlan", "show")
	out := map[string][]string{}
	for _, r := range rows {
		for _, v := range r.VLANs {
			s := fmt.Sprint(v.ID)
			if slices.Contains(v.Flags, "PVID") {
				s += " pvid"
			}
			if slices.Contains(v.Flags, "Egress Untagged") {
				s += " untagged"
			}
			out[r.Name] = append(out[r.Name], s)
		}
	}
	return out
}

// Link is what `ip -s link show` reports about one interface.
type Link struct {
	Flags []string `json:"flags"`
	Stats struct {
		RX struct {
			Packets uint64 `json:"packets"`
			Bytes   uint64 `json:"bytes"`
		} `json:"rx"`
		TX struct {
			Packets uint64 `json:"packets"`
			Bytes   uint64 `json:"bytes"`
		} `json:"tx"`
	} `json:"stats64"`
}

// Up reports if the interface is administratively up.
func (l Link) Up() bool { return slices.Contains(l.Flags, "UP") }

// Show returns one interface.
func Show(t *testing.T, name string) Link {
	t.Helper()
	var links []Link
	decode(t, &links, "ip", "-j", "-s", "link", "show", "dev", name)
	if len(links) != 1 {
		t.Fatalf("interface %s: %d entries", name, len(links))
	}
	return links[0]
}
