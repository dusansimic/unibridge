// SPDX-License-Identifier: BSD-2-Clause

// Package class holds the UniFi device class logic: system_cfg parsing and
// inform payload builders. Files: router.go, switch.go, wireless.go, system.go,
// payload.go, payload_wireless.go.
package class

import (
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// PortMap maps UniFi ports to device ports.
type PortMap struct {
	ProfilePorts int32           // port count of the UniFi model profile (e.g. 8 for US8)
	ToDevice     map[int32]int32 // UniFi port_idx -> device port index (identity by default; unmapped => not present)
	Uplink       int32           // UniFi port_idx
	Protected    []int32         // UniFi port_idx
}

// UnitContext carries per-unit facts needed by parsers and payload builders.
type UnitContext struct {
	Model    string
	PortMap  PortMap
	Caps     *modelv1.Capabilities
	MgmtVLAN int32 // read from the device; 0 when it is not known

	// Wireless units only.
	Radios   []Radio               // the radio map
	Wireless *modelv1.WirelessInfo // radios and capabilities of the device
	Country  string                // the country that the device uses now, from the last snapshot
}

// Radio is a UniFi radio of an access point and the device radio that it stands for.
type Radio struct {
	Name  string // the name in the inform and in system_cfg, for example rai0
	Code  string // the UniFi radio code: ng or na
	Index int32  // the radio of the device
}

// CommitError is a rejected key with a reason, reported in the inform payload.
type CommitError struct{ Key, Message string }

// Parsed is the result of parsing a system_cfg push.
type Parsed struct {
	Switch    *modelv1.SwitchConfig   // desired, in DEVICE port indices; nil if the push has no switch keys
	Wireless  *modelv1.WirelessConfig // desired, with passphrases; nil if the push says nothing about Wi-Fi
	System    *modelv1.SystemConfig   // nil if none
	Unhandled []string                // keys no module claims (key names only, never values)
	Rejected  []CommitError           // keys claimed but unsupported by Caps / invalid / protected
}
