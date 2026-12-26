// SPDX-License-Identifier: BSD-2-Clause

package linuxbridge

// vlanProtocol8021Q is the only VLAN protocol of the bridge that the driver works with.
const vlanProtocol8021Q = 0x8100

// vlanFlags describes one VLAN entry of a bridge port.
type vlanFlags struct{ untagged, pvid bool }

// portState is one port of the bridge as the kernel reports it.
type portState struct {
	name  string
	index int

	up, carrier        bool  // IFF_UP and IFF_LOWER_UP
	speed              int32 // Mbit/s, 0: unknown
	fullDuplex, forced bool  // forced: auto-negotiation is off and the speed is known
	speeds             []int32
	dsa                bool // a port of a switch chip (DSA)
	permMAC            string

	rxPackets, txPackets, rxBytes, txBytes, rxErrors, txErrors uint64

	vlans map[int32]vlanFlags
}

// bridgeState is one reading of the bridge and its members.
type bridgeState struct {
	index     int
	mac       string
	filtering bool
	protocol  uint16
	vlans     map[int32]vlanFlags   // entries of the bridge interface itself
	uppers    map[string]int32      // 802.1Q VLAN interfaces directly on the bridge: name -> VLAN id
	members   map[string]*portState // all bridge members by name
}

// kernel is all the driver needs from the system. Tests replace it with a fake.
type kernel interface {
	read(bridge string) (*bridgeState, error)
	setVLAN(p *portState, vid int32, f vlanFlags) error // add or change
	delVLAN(p *portState, vid int32) error
	setUp(p *portState, up bool) error
	host() (model, release string)
	bootID() (string, error)
	canWrite() error // CAP_NET_ADMIN
	close() error
}
