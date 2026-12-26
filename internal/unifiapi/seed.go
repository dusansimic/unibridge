// SPDX-License-Identifier: BSD-2-Clause

// The calls of the seed: the port config of one device. These are the only writes of the client: a new VLAN-only network,
// and the port overrides of one device. Nothing is deleted, and a network is never changed.

package unifiapi

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	maxText = 128 // runes of a text of the console that unibridge shows

	// PurposeVLANOnly is the purpose of a network without a gateway and DHCP.
	PurposeVLANOnly = "vlan-only"
)

// idRe is the form of an id of the console: 24 hexadecimal digits, or a UUID on newer versions. An id goes into a path.
var idRe = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// URL returns the address of the console.
func (c *Client) URL() string { return c.cfg.URL }

// Site returns the short name of the site.
func (c *Client) Site() string { return c.cfg.Site }

// Text makes a text of the console safe to show: valid UTF-8, not too long and without the key.
func (c *Client) Text(s string) string {
	s = strings.ToValidUTF8(c.scrub(s), "?")
	if r := []rune(s); len(r) > maxText {
		s = string(r[:maxText])
	}
	return s
}

// VLANID is the VLAN of a network. The console sends a number or a text. Another value is 0.
type VLANID int32

// UnmarshalJSON implements json.Unmarshaler. It never fails, so that one odd network does not hide all others.
func (v *VLANID) UnmarshalJSON(b []byte) error {
	n, err := strconv.ParseInt(strings.Trim(string(b), `"`), 10, 32)
	if err != nil {
		n = 0
	}
	*v = VLANID(n)
	return nil
}

// Network is a network of the site. It has no "enabled": UniFi sends a disabled network to a switch as an enabled one, and
// a port uses it in the same way (measured on 10.6.109 and 11.1.61).
type Network struct {
	ID          string `json:"_id"`
	Name        string `json:"name"`
	Purpose     string `json:"purpose"`
	VLANEnabled bool   `json:"vlan_enabled"`
	VLAN        VLANID `json:"vlan"`
}

// Override is one object of port_overrides. The values stay as the console sent them, so that unknown fields and large
// numbers do not change.
type Override map[string]json.RawMessage

// Device is a device of the site.
type Device struct {
	ID        string     `json:"_id"`
	MAC       string     `json:"mac"`
	Name      string     `json:"name"`
	Adopted   bool       `json:"adopted"`
	Overrides []Override `json:"port_overrides"`
}

func (c *Client) sitePath(path string) string { return "s/" + url.PathEscape(c.cfg.Site) + "/" + path }

// Networks reads the networks of the site.
func (c *Client) Networks(ctx context.Context) ([]Network, error) {
	defer c.http.CloseIdleConnections()
	var out []Network
	if err := c.do(ctx, http.MethodGet, c.sitePath("rest/networkconf"), nil, &out); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Name = c.Text(out[i].Name)
	}
	return out, nil
}

// Device reads the adopted device with this MAC address.
func (c *Client) Device(ctx context.Context, mac string) (Device, error) {
	defer c.http.CloseIdleConnections()
	hw, err := net.ParseMAC(mac)
	if err != nil || len(hw) != 6 {
		return Device{}, errors.New("unifiapi: not a MAC address")
	}
	var devs []Device
	if err := c.do(ctx, http.MethodGet, c.sitePath("stat/device/"+hw.String()), nil, &devs); err != nil {
		return Device{}, err
	}
	if len(devs) != 1 || !strings.EqualFold(devs[0].MAC, hw.String()) || !devs[0].Adopted {
		return Device{}, &Error{Kind: ErrDevice, detail: hw.String()}
	}
	if !idRe.MatchString(devs[0].ID) {
		return Device{}, &Error{Kind: ErrNotConsole, detail: "the id of the device has an unknown form"}
	}
	d := devs[0]
	d.Name = c.Text(d.Name)
	return d, nil
}

// CreateNetwork makes a VLAN-only network and returns it.
func (c *Client) CreateNetwork(ctx context.Context, name string, vlan int32) (Network, error) {
	defer c.http.CloseIdleConnections()
	in := struct {
		Name        string `json:"name"`
		Purpose     string `json:"purpose"`
		Enabled     bool   `json:"enabled"`
		VLANEnabled bool   `json:"vlan_enabled"`
		VLAN        int32  `json:"vlan"`
	}{name, PurposeVLANOnly, true, true, vlan}
	var out []Network
	if err := c.do(ctx, http.MethodPost, c.sitePath("rest/networkconf"), in, &out); err != nil {
		return Network{}, err
	}
	if len(out) != 1 || !idRe.MatchString(out[0].ID) || int32(out[0].VLAN) != vlan || out[0].Purpose != PurposeVLANOnly ||
		!out[0].VLANEnabled {
		return Network{}, &Error{Kind: ErrNoAnswer, detail: "UniFi made another network than this one, check the networks in UniFi"}
	}
	n := out[0]
	n.Name = c.Text(n.Name)
	return n, nil
}

// SetPortOverrides replaces the port overrides of a device. It changes nothing else of the device. The console can
// change values without an error, so read the device again after it.
func (c *Client) SetPortOverrides(ctx context.Context, deviceID string, overrides []Override) error {
	defer c.http.CloseIdleConnections()
	if !idRe.MatchString(deviceID) {
		return errors.New("unifiapi: not a device id")
	}
	if overrides == nil {
		overrides = []Override{} // never "null"
	}
	in := struct {
		Overrides []Override `json:"port_overrides"`
	}{overrides}
	return c.do(ctx, http.MethodPut, c.sitePath("rest/device/"+deviceID), in, nil)
}
