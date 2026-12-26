// SPDX-License-Identifier: BSD-2-Clause

// Package inform runs one UniFi inform session per unit on top of unifi-emu's inform.Session.
package inform

import (
	"crypto/sha256"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"

	"oddparts.dev/unifi-emu/catalog"
	"oddparts.dev/unifi-emu/inform"
)

// MaxSerialLen is the longest serial that Network 11 accepts.
const MaxSerialLen = 12

// The device types of the model catalog that unibridge presents.
const (
	TypeSwitch      = "usw"
	TypeAccessPoint = "uap"
)

// radioNames are the fixed radio names of an access point, by UniFi radio code. The names matter: with wifi0 and wifi1
// the controller makes two interfaces with one name and puts WLANs into a wrong bridge. 6 GHz (rax0) is not supported.
var radioNames = map[string]string{"ng": "ra0", "na": "rai0"}

// HasRadio reports whether unibridge can present a radio of this access point model. Some uap models are not access
// points, for example a smart plug.
func HasRadio(prof catalog.ModelProfile) bool {
	return slices.ContainsFunc(prof.Radios, func(r inform.Radio) bool { return radioNames[r.Radio] != "" })
}

// IdentityInput is what identity derivation needs.
type IdentityInput struct {
	Target    string
	Index     int32
	Hostname  string // the unit name
	Model     string // UniFi model code, for example US8
	MAC       string // "auto" or a MAC address
	Serial    string // "auto" or at most MaxSerialLen characters
	DeviceMAC string // the real MAC the driver reports; may be empty
	IP        string // management IP to report
	// Bands are the radio codes (ng, na) that the device has. Only an access point uses them.
	Bands []string
}

// Identity is the resolved identity of a unit.
type Identity struct {
	Descriptor inform.Descriptor
	Profile    catalog.ModelProfile
}

// ResolveIdentity builds the inform Descriptor of a unit from its model profile.
func ResolveIdentity(in IdentityInput) (Identity, error) {
	prof, ok := catalog.Profile(in.Model)
	if !ok {
		return Identity{}, fmt.Errorf("inform: unknown UniFi model %q (not in the model catalog)", in.Model)
	}
	var radios []inform.Radio
	switch prof.Type {
	case TypeSwitch:
	case TypeAccessPoint:
		for _, r := range prof.Radios {
			if name := radioNames[r.Radio]; name != "" && slices.Contains(in.Bands, r.Radio) {
				r.Name = name
				radios = append(radios, r)
			}
		}
		if len(radios) == 0 {
			return Identity{}, fmt.Errorf("inform: model %q and the device have no 2.4 GHz or 5 GHz radio in common", in.Model)
		}
	default:
		return Identity{}, fmt.Errorf("inform: model %q has type %q, only switches (usw) and access points (uap) are supported",
			in.Model, prof.Type)
	}
	mac, err := ResolveMAC(in.MAC, in.DeviceMAC, in.Target, in.Index)
	if err != nil {
		return Identity{}, err
	}
	serial := in.Serial
	switch {
	case serial == "" || serial == "auto":
		serial = strings.ToUpper(strings.ReplaceAll(mac, ":", ""))
	case len(serial) > MaxSerialLen:
		return Identity{}, fmt.Errorf("inform: serial %q is longer than %d characters", serial, MaxSerialLen)
	}
	fwCaps := prof.FWCaps
	if fwCaps == 0 {
		fwCaps = inform.PlaceholderFWCaps
	}
	ip := in.IP
	if ip == "" {
		ip = "127.0.0.1"
	}
	return Identity{
		Profile: prof,
		Descriptor: inform.Descriptor{
			MAC:          mac,
			Serial:       serial,
			Model:        prof.Model,
			ModelDisplay: prof.ModelDisplay,
			Version:      prof.Version,
			IP:           ip,
			Hostname:     in.Hostname,
			Type:         prof.Type,
			FWCaps:       fwCaps,
			UDAPIVersion: prof.UDAPIVersion,
			UDAPICaps:    prof.UDAPICaps,
			Ports:        prof.Ports,
			Radios:       radios,
			HWCaps:       prof.HWCaps,
		},
	}, nil
}

// ResolveMAC returns the unit MAC in lower-case colon form. "auto" derives it from the
// device MAC (locally administered bit set, multicast bit cleared) or, when the driver
// reports none, from SHA-256 of "target/index". The result is stable across restarts.
func ResolveMAC(cfgMAC, deviceMAC, target string, index int32) (string, error) {
	if cfgMAC != "" && cfgMAC != "auto" {
		hw, err := net.ParseMAC(cfgMAC)
		if err != nil || len(hw) != 6 {
			return "", fmt.Errorf("inform: mac %q is not a MAC address", cfgMAC)
		}
		return hw.String(), nil
	}
	var b [6]byte
	if hw, err := net.ParseMAC(deviceMAC); err == nil && len(hw) == 6 {
		copy(b[:], hw)
	} else {
		h := sha256.Sum256([]byte(fmt.Sprintf("%s/%d", target, index)))
		copy(b[:], h[:6])
	}
	b[0] = b[0]&^0x01 | 0x02
	return net.HardwareAddr(b[:]).String(), nil
}

// OutboundIP returns the local IP address the host uses to reach the controller at
// informURL, or "" when it cannot tell. No packet is sent (UDP connect only).
func OutboundIP(informURL string) string {
	u, err := url.Parse(informURL)
	if err != nil {
		return ""
	}
	port := u.Port()
	if port == "" {
		port = "80"
	}
	conn, err := net.Dial("udp", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		return ""
	}
	defer func() { _ = conn.Close() }()
	if a, ok := conn.LocalAddr().(*net.UDPAddr); ok {
		return a.IP.String()
	}
	return ""
}
