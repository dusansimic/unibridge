// SPDX-License-Identifier: BSD-2-Clause

// Package openwrt is the driver "openwrt" for the access point part of an OpenWrt device. It runs on the device
// itself and uses the programs uci, ubus, iw and hostapd.
//
// Facet: wireless. One unit, index 1. TargetConfig.Address, Username and Password are not used.
//
// Options (TargetConfig.Options):
//
//	networks   "0=lan,20=iot": the OpenWrt interface of each VLAN, 0 is untagged (default "0=lan")
//	radios     wifi-device sections in the order of the radio numbers (default: all, sorted by name)
//	mgmt_wlan  SSIDs that carry management traffic, separated by commas, or "none" for a wired device. Without
//	           it the management path is not known, and each change that can cut Wi-Fi gets the tag mgmt-path.
//
// The driver owns the wifi-iface sections with the name ub_<WLAN id>_<radio section> and never writes another
// one. It also writes the channel, the width, the TX power, the country and the on/off state of the radios.
package openwrt

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dusansimic/unibridge/internal/driver"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// Name is the registered driver name.
const Name = "openwrt"

const unitIndex = 1

func init() {
	driver.Register(Name, "Wi-Fi of this OpenWrt access point (uci, ubus)", Open)
}

// Target is the access point. It implements driver.Target and driver.WirelessFacet.
type Target struct {
	name     string
	radios   []string         // wifi-device sections; the radio number is the position plus 1
	networks map[int32]string // VLAN -> OpenWrt interface
	mgmt     map[string]bool  // SSIDs with management traffic; nil: not known
	wpa3     bool
	sys      runner
	control  func(ctx context.Context, ifname string) string // the state of an interface from hostapdState
	root     string                                          // the root of all file paths, empty on a device
	log      *slog.Logger

	// The limits of an apply. Tests make them short.
	total, waitLimit, poll time.Duration
	stopLimit              time.Duration // for the stop of an open WLAN, also when total is over

	// sem serializes Plan and Apply. It is a channel so a waiter can give up with its context.
	sem chan struct{}

	mu      sync.Mutex
	secrets map[string]bool // passphrases that no error may show
}

var (
	_             driver.Target        = (*Target)(nil)
	_             driver.WirelessFacet = (*Target)(nil)
	sectionName                        = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	programs                           = []string{"uci", "ubus", "iw", "hostapd"}
	errNoWireless                      = errors.New("no Wi-Fi config (/etc/config/wireless has no wifi-device section; run `wifi config`)")
)

// Open checks the options, the programs and the config of the device.
func Open(ctx context.Context, cfg driver.TargetConfig) (driver.Target, error) {
	if runtime.GOOS != "linux" {
		return nil, errors.New("openwrt: this driver needs Linux")
	}
	for _, p := range programs {
		if _, err := exec.LookPath(p); err != nil {
			return nil, fmt.Errorf("openwrt: the program %s is missing; this driver runs on the OpenWrt device", p)
		}
	}
	t, err := open(ctx, cfg, execRunner{}, "")
	if err != nil {
		return nil, fmt.Errorf("openwrt: %w", err)
	}
	return t, nil
}

func open(ctx context.Context, cfg driver.TargetConfig, sys runner, root string) (*Target, error) {
	t, err := configure(cfg)
	if err != nil {
		return nil, err
	}
	t.sys, t.root = sys, root
	t.control = func(ctx context.Context, ifname string) string {
		return hostapdState(ctx, t.path("/var/run/hostapd/"+ifname))
	}
	if t.mgmt == nil {
		t.log.Warn(`no mgmt_wlan: the management path is not known, so each change that can cut Wi-Fi is held. ` +
			`Set mgmt_wlan=none when the device is managed over a cable`)
	}
	_ = os.RemoveAll(t.path(stagingDir)) // left over when the process stopped in an apply

	wifi, _, err := t.show(ctx, "wireless", "")
	if err != nil {
		return nil, fmt.Errorf("cannot read the Wi-Fi config: %w", err)
	}
	var all []string
	for _, s := range wifi {
		if s.typ == "wifi-device" {
			all = append(all, s.name)
		}
	}
	if len(all) == 0 {
		return nil, errNoWireless
	}
	if len(t.radios) == 0 {
		t.radios = slices.Sorted(slices.Values(all))
	}
	for _, r := range t.radios {
		if !slices.Contains(all, r) {
			return nil, fmt.Errorf("option radios: the Wi-Fi config has no radio %q (it has %s)", r, strings.Join(all, ", "))
		}
	}

	for _, s := range wifi {
		// For example after a change of the option radios. The driver changes only the radios that it manages.
		_, ours := t.managed(s)
		if strings.HasPrefix(s.name, "ub_") && s.typ == "wifi-iface" && !ours && !uciBool(s.get("disabled")) {
			t.log.Warn("a WLAN of unibridge is on a radio that the driver does not manage: it stays on the air as it is. "+
				"Delete the section when you do not want it", "section", s.name)
		}
	}

	network, _, err := t.show(ctx, "network", "")
	if err != nil {
		return nil, fmt.Errorf("cannot read the network config: %w", err)
	}
	for _, vlan := range slices.Sorted(maps.Keys(t.networks)) {
		name := t.networks[vlan]
		if s := network.find(name); s == nil || s.typ != "interface" {
			return nil, fmt.Errorf("option networks: /etc/config/network has no interface %q", name)
		}
	}

	// hostapd -v<feature> exits with 0 when hostapd has the feature.
	_, err = t.run(ctx, "", "hostapd", "-vsae")
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	t.wpa3 = err == nil
	if !t.wpa3 {
		t.log.Warn("hostapd cannot do SAE: no WPA3")
	}
	board := t.board()
	for _, r := range t.radios {
		if t.phy(wifi.find(r), board) == "" {
			t.log.Warn("no Wi-Fi hardware found for a radio", "radio", r)
		}
	}
	return t, nil
}

// configure reads the options. It does not touch the system. Errors never show option values.
func configure(cfg driver.TargetConfig) (*Target, error) {
	if cfg.Address != "" {
		return nil, errors.New("address is not used: the driver configures the device that it runs on")
	}
	if len(cfg.ProtectedPorts) > 0 {
		return nil, errors.New("this target has no ports, so no protected ports")
	}
	t := &Target{
		name:      cfg.Name,
		networks:  map[int32]string{0: "lan"},
		log:       slog.Default().With("driver", Name, "target", cfg.Name),
		total:     50 * time.Second,
		waitLimit: 40 * time.Second,
		poll:      time.Second,
		stopLimit: 5 * time.Second,
		sem:       make(chan struct{}, 1),
		secrets:   map[string]bool{},
	}
	for name, v := range cfg.Options {
		switch name {
		case "networks":
			if v == "" {
				continue
			}
			t.networks = map[int32]string{}
			used := map[string]bool{}
			for _, item := range strings.Split(v, ",") {
				id, network, ok := strings.Cut(strings.TrimSpace(item), "=")
				vlan, err := strconv.ParseInt(id, 10, 32)
				if !ok || err != nil || vlan < 0 || vlan > 4094 || !sectionName.MatchString(network) {
					return nil, errors.New(`option networks must be a list such as "0=lan,20=iot": VLAN 0 to 4094 = interface name`)
				}
				if t.networks[int32(vlan)] != "" || used[network] {
					return nil, errors.New("option networks lists a VLAN or an interface twice")
				}
				t.networks[int32(vlan)], used[network] = network, true
			}
		case "radios":
			if v == "" {
				continue
			}
			for _, r := range strings.Split(v, ",") {
				r = strings.TrimSpace(r)
				if !sectionName.MatchString(r) || slices.Contains(t.radios, r) {
					return nil, errors.New("option radios must list section names, each one time")
				}
				t.radios = append(t.radios, r)
			}
		case "mgmt_wlan":
			if v == "" {
				continue
			}
			t.mgmt = map[string]bool{}
			if v == "none" {
				continue
			}
			for _, ssid := range strings.Split(v, ",") {
				if ssid == "" || ssid == "none" {
					return nil, errors.New(`option mgmt_wlan must be "none" or a list of SSIDs`)
				}
				t.mgmt[ssid] = true
			}
		default:
			return nil, fmt.Errorf("unknown option %q", name)
		}
	}
	return t, nil
}

// lock takes the operation semaphore or gives up with the context.
func (t *Target) lock(ctx context.Context) (func(), error) {
	select {
	case t.sem <- struct{}{}:
		return func() { <-t.sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func checkUnit(unit int32) error {
	if unit != unitIndex {
		return fmt.Errorf("openwrt: no unit %d (this target has one unit, index %d)", unit, unitIndex)
	}
	return nil
}

// Describe reports the device and the MAC of its first radio.
func (t *Target) Describe(ctx context.Context) (*modelv1.TargetInfo, error) {
	wifi, _, err := t.show(ctx, "wireless", "")
	if err != nil {
		return nil, fmt.Errorf("openwrt describe: %w", err)
	}
	board := t.board()
	mac := ""
	if dev := wifi.find(t.radios[0]); dev != nil {
		if phy := t.phy(dev, board); phy != "" {
			mac = t.readLine("/sys/class/ieee80211/" + phy + "/macaddress")
		}
	}
	if mac == "" {
		mac = t.readLine("/sys/class/net/br-lan/address")
	}
	if mac == "" {
		return nil, errors.New("openwrt describe: cannot read the MAC address")
	}
	mac = strings.ToLower(mac)
	facets := []modelv1.Facet{modelv1.Facet_FACET_WIRELESS}
	return &modelv1.TargetInfo{
		Name:     t.name,
		Driver:   Name,
		Vendor:   "OpenWrt",
		Model:    board.Model.Name,
		Firmware: t.release(),
		Mac:      mac,
		Facets:   facets,
		Units:    []*modelv1.UnitInfo{{Index: unitIndex, Mac: mac, Facets: facets}},
	}, nil
}

// Health asks netifd for the state of the radios.
func (t *Target) Health(ctx context.Context) error {
	if _, err := t.status(ctx); err != nil {
		return fmt.Errorf("openwrt health: %w", err)
	}
	return nil
}

// Close waits for an apply that runs: a process that ends in the middle leaves a radio down that needs its old
// settings. The device keeps its config.
func (t *Target) Close() error {
	select {
	case t.sem <- struct{}{}:
		<-t.sem
		return nil
	default:
	}
	t.log.Info("waiting for the end of an apply")
	select {
	case t.sem <- struct{}{}:
		<-t.sem
		return nil
	case <-time.After(t.total + 2*t.stopLimit):
		return errors.New("openwrt: an apply did not end")
	}
}
