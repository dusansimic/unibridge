// SPDX-License-Identifier: BSD-2-Clause

//go:build linux

package linuxbridge

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unsafe"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netlink/nl"
	"golang.org/x/sys/unix"
)

// These are settings of the whole netlink library. That is fine: nothing else in the binary uses
// it. They are set in init, so there is no data race.
func init() {
	nl.EnableErrorMessageReporting = true // the error texts of the kernel and of switch drivers
	_ = netlink.SetSocketTimeout(5 * time.Second)
}

// netlinkKernel talks to the kernel of this network namespace.
type netlinkKernel struct {
	sock int // for the ethtool ioctls
}

func newKernel() (kernel, error) {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("socket for ethtool: %w", err)
	}
	return &netlinkKernel{sock: fd}, nil
}

func (k *netlinkKernel) close() error { return unix.Close(k.sock) }

// dump reads again when the kernel says that the list changed during the read. A partial list
// is never used.
func dump[T any](read func() (T, error)) (T, error) {
	var (
		out T
		err error
	)
	for range 5 {
		if out, err = read(); !errors.Is(err, netlink.ErrDumpInterrupted) {
			return out, err
		}
	}
	var zero T
	return zero, fmt.Errorf("the kernel list kept changing: %w", err)
}

func (k *netlinkKernel) read(bridge string) (*bridgeState, error) {
	links, err := dump(netlink.LinkList)
	if err != nil {
		return nil, fmt.Errorf("list interfaces: %w", err)
	}
	var br *netlink.Bridge
	for _, l := range links {
		if l.Attrs().Name != bridge {
			continue
		}
		b, ok := l.(*netlink.Bridge)
		if !ok {
			return nil, fmt.Errorf("%s is not a bridge", bridge)
		}
		br = b
	}
	if br == nil {
		return nil, fmt.Errorf("there is no interface %s", bridge)
	}
	protocol, err := bridgeProtocol(br.Index)
	if err != nil {
		return nil, fmt.Errorf("read the VLAN protocol of %s: %w", bridge, err)
	}
	vlans, err := dump(netlink.BridgeVlanList)
	if err != nil {
		return nil, fmt.Errorf("list bridge VLANs: %w", err)
	}
	vlansOf := func(index int) map[int32]vlanFlags {
		out := map[int32]vlanFlags{}
		for _, v := range vlans[int32(index)] {
			out[int32(v.Vid)] = vlanFlags{untagged: v.EngressUntag(), pvid: v.PortVID()}
		}
		return out
	}

	st := &bridgeState{
		index:     br.Index,
		mac:       br.HardwareAddr.String(),
		filtering: br.VlanFiltering != nil && *br.VlanFiltering,
		protocol:  protocol,
		vlans:     vlansOf(br.Index),
		uppers:    map[string]int32{},
		members:   map[string]*portState{},
	}
	for _, l := range links {
		a := l.Attrs()
		// NetNsID -1: the parent index is one of this network namespace.
		if v, ok := l.(*netlink.Vlan); ok && a.ParentIndex == br.Index && a.NetNsID == -1 &&
			v.VlanProtocol == netlink.VLAN_PROTOCOL_8021Q {
			st.uppers[a.Name] = int32(v.VlanId)
		}
		if a.MasterIndex != br.Index {
			continue
		}
		p := &portState{
			name:    a.Name,
			index:   a.Index,
			up:      a.RawFlags&unix.IFF_UP != 0,
			carrier: a.RawFlags&unix.IFF_LOWER_UP != 0,
			permMAC: a.PermHWAddr.String(),
			vlans:   vlansOf(a.Index),
		}
		if s := a.Statistics; s != nil {
			p.rxPackets, p.txPackets = s.RxPackets, s.TxPackets
			p.rxBytes, p.txBytes = s.RxBytes, s.TxBytes
			p.rxErrors, p.txErrors = s.RxErrors, s.TxErrors
		}
		k.linkSettings(p)
		if info, err := unix.IoctlGetEthtoolDrvinfo(k.sock, p.name); err == nil {
			p.dsa = unix.ByteSliceToString(info.Driver[:]) == "dsa"
		}
		st.members[p.name] = p
	}
	return st, nil
}

// bridgeProtocol reads IFLA_BR_VLAN_PROTOCOL, which the library does not parse.
func bridgeProtocol(index int) (uint16, error) {
	req := nl.NewNetlinkRequest(unix.RTM_GETLINK, unix.NLM_F_ACK)
	msg := nl.NewIfInfomsg(unix.AF_UNSPEC)
	msg.Index = int32(index)
	req.AddData(msg)
	msgs, err := req.Execute(unix.NETLINK_ROUTE, unix.RTM_NEWLINK)
	if err != nil {
		return 0, err
	}
	if len(msgs) != 1 || len(msgs[0]) < msg.Len() {
		return 0, errors.New("unexpected answer of the kernel")
	}
	// Walk down IFLA_LINKINFO -> IFLA_INFO_DATA -> IFLA_BR_VLAN_PROTOCOL.
	data := msgs[0][msg.Len():]
	for _, typ := range []uint16{unix.IFLA_LINKINFO, nl.IFLA_INFO_DATA, nl.IFLA_BR_VLAN_PROTOCOL} {
		attrs, err := nl.ParseRouteAttr(data)
		if err != nil {
			return 0, err
		}
		data = nil
		for _, a := range attrs {
			if a.Attr.Type&^(unix.NLA_F_NESTED|unix.NLA_F_NET_BYTEORDER) == typ {
				data = a.Value
			}
		}
		if data == nil {
			return 0, fmt.Errorf("the kernel did not send attribute %d", typ)
		}
	}
	if len(data) < 2 {
		return 0, errors.New("short VLAN protocol attribute")
	}
	return binary.BigEndian.Uint16(data), nil
}

// linkModeWords is the largest number of words per link mode mask (the count is a signed byte).
const linkModeWords = 127

// linkSettings is struct ethtool_link_settings with room for its three masks.
type linkSettings struct {
	cmd, speed                                                         uint32
	duplex, port, phyAddress, autoneg, mdioSupport, tpMdix, tpMdixCtrl uint8
	nwords                                                             int8
	transceiver, masterSlaveCfg, masterSlaveState, rateMatching        uint8
	reserved                                                           [7]uint32
	masks                                                              [3 * linkModeWords]uint32
}

// ifreqData is struct ifreq with a data pointer. The padding makes it at least as large as the
// kernel struct on 32 and 64 bit.
type ifreqData struct {
	name [unix.IFNAMSIZ]byte
	data unsafe.Pointer
	_    [24]byte
}

// ethtool runs the ioctl. x/sys has no call for ETHTOOL_GLINKSETTINGS, so unsafe is needed.
func (k *netlinkKernel) ethtool(name string, s *linkSettings) error {
	var ifr ifreqData
	copy(ifr.name[:unix.IFNAMSIZ-1], name)
	ifr.data = unsafe.Pointer(s)                                                                                  //nolint:gosec // see above
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(k.sock), unix.SIOCETHTOOL, uintptr(unsafe.Pointer(&ifr))) //nolint:gosec // see above
	if errno != 0 {
		return errno
	}
	return nil
}

// speedModes are the full duplex link modes of 10 Mbit/s to 10 Gbit/s.
var speedModes = []struct {
	mbps int32
	bits []int
}{
	{10, []int{unix.ETHTOOL_LINK_MODE_10baseT_Full_BIT}},
	{100, []int{unix.ETHTOOL_LINK_MODE_100baseT_Full_BIT}},
	{1000, []int{
		unix.ETHTOOL_LINK_MODE_1000baseT_Full_BIT, unix.ETHTOOL_LINK_MODE_1000baseX_Full_BIT,
		unix.ETHTOOL_LINK_MODE_1000baseKX_Full_BIT,
	}},
	{2500, []int{unix.ETHTOOL_LINK_MODE_2500baseT_Full_BIT, unix.ETHTOOL_LINK_MODE_2500baseX_Full_BIT}},
	{5000, []int{unix.ETHTOOL_LINK_MODE_5000baseT_Full_BIT}},
	{10000, []int{
		unix.ETHTOOL_LINK_MODE_10000baseT_Full_BIT, unix.ETHTOOL_LINK_MODE_10000baseKX4_Full_BIT,
		unix.ETHTOOL_LINK_MODE_10000baseKR_Full_BIT, unix.ETHTOOL_LINK_MODE_10000baseCR_Full_BIT,
		unix.ETHTOOL_LINK_MODE_10000baseSR_Full_BIT, unix.ETHTOOL_LINK_MODE_10000baseLR_Full_BIT,
	}},
}

// linkSettings reads speed, duplex and the supported speeds. A device without them (a wireless
// or tunnel interface, for example) keeps them unknown.
func (k *netlinkKernel) linkSettings(p *portState) {
	// Handshake: the kernel answers a request for 0 words with the negative number of words.
	s := linkSettings{cmd: unix.ETHTOOL_GLINKSETTINGS}
	if k.ethtool(p.name, &s) != nil || s.nwords >= 0 || s.nwords < -linkModeWords {
		return
	}
	s = linkSettings{cmd: unix.ETHTOOL_GLINKSETTINGS, nwords: -s.nwords}
	if k.ethtool(p.name, &s) != nil || s.nwords <= 0 {
		return
	}
	if int32(s.speed) > 0 { // SPEED_UNKNOWN is -1
		p.speed = int32(s.speed)
		p.fullDuplex = s.duplex == 1 // DUPLEX_FULL
		p.forced = s.autoneg == 0    // AUTONEG_DISABLE
	}
	supported := s.masks[:s.nwords]
	for _, m := range speedModes {
		for _, bit := range m.bits {
			if bit/32 < len(supported) && supported[bit/32]&(1<<(bit%32)) != 0 {
				p.speeds = append(p.speeds, m.mbps)
				break
			}
		}
	}
}

func link(p *portState) netlink.Link {
	return &netlink.Device{LinkAttrs: netlink.LinkAttrs{Index: p.index, Name: p.name}}
}

// The VLAN writes set neither "self" nor "master": the kernel then changes the bridge port.

func (k *netlinkKernel) setVLAN(p *portState, vid int32, f vlanFlags) error {
	return netlink.BridgeVlanAdd(link(p), uint16(vid), f.pvid, f.untagged, false, false)
}

func (k *netlinkKernel) delVLAN(p *portState, vid int32) error {
	return netlink.BridgeVlanDel(link(p), uint16(vid), false, false, false, false)
}

func (k *netlinkKernel) setUp(p *portState, up bool) error {
	if up {
		return netlink.LinkSetUp(link(p))
	}
	return netlink.LinkSetDown(link(p))
}

func (k *netlinkKernel) host() (model, release string) {
	model = "Linux bridge"
	for _, path := range []string{"/proc/device-tree/model", "/sys/class/dmi/id/product_name"} {
		if b, err := os.ReadFile(path); err == nil { //nolint:gosec // fixed paths
			if s := strings.TrimSpace(strings.Trim(string(b), "\x00")); s != "" {
				model = s
				break
			}
		}
	}
	var u unix.Utsname
	if unix.Uname(&u) == nil {
		release = unix.ByteSliceToString(u.Release[:])
	}
	return model, release
}

// bootID also has the cookie of the network namespace: after a container restart the kernel is the
// same, and the new bridge can have the same index. The inode of the namespace does not help,
// because the kernel uses the numbers again. Before Linux 5.14 there is no cookie.
func (k *netlinkKernel) bootID() (string, error) {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", fmt.Errorf("read the boot id: %w", err)
	}
	id := strings.TrimSpace(string(b))
	cookie, err := unix.GetsockoptUint64(k.sock, unix.SOL_SOCKET, unix.SO_NETNS_COOKIE)
	switch {
	case errors.Is(err, unix.ENOPROTOOPT):
		return id, nil
	case err != nil:
		return "", fmt.Errorf("read the cookie of the network namespace: %w", err)
	}
	return fmt.Sprintf("%s netns %d", id, cookie), nil
}

func (k *netlinkKernel) canWrite() error {
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var data [2]unix.CapUserData
	if err := unix.Capget(&hdr, &data[0]); err != nil {
		return fmt.Errorf("read the capabilities: %w", err)
	}
	if data[0].Effective&(1<<unix.CAP_NET_ADMIN) == 0 {
		return errors.New("the process has no CAP_NET_ADMIN capability, it cannot change the bridge")
	}
	return nil
}
