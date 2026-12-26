// SPDX-License-Identifier: BSD-2-Clause

// Package tplinkess is the driver "tplink-ess" for TP-Link Easy Smart switches
// (TL-SG108E V6), built on github.com/davidlukac/escp-go (ESCP over UDP).
//
// Facets: switch only. The switch has no management VLAN and no system settings
// that UniFi can push, so the driver does not list FACET_SYSTEM.
//
// Options (TargetConfig.Options):
//
//	timeout                    wait per ESCP attempt, Go duration (default 3s, at most 30s)
//	retries                    extra attempts per request (default 2)
//	mac                        pin the switch MAC (aa:bb:cc:dd:ee:ff); a device with another MAC is never written
//	broadcast_addr             IPv4 broadcast address for discovery (default 255.255.255.255)
//	allow_unverified_firmware  "true" allows writes on firmware builds that escp-go did not verify
//	switch_port, host_port     UDP ports, for tests with a fake switch only
//
// escp-go binds UDP 0.0.0.0:29809 and the switch answers by broadcast. It cannot bind
// to one interface, so there is no "interface" option. See docs/drivers/tplink-ess.md.
package tplinkess

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/davidlukac/escp-go"
	"github.com/davidlukac/escp-go/model"
	"github.com/davidlukac/escp-go/safety"

	"github.com/dusansimic/unibridge/internal/driver"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// Name is the registered driver name.
const Name = "tplink-ess"

func init() {
	driver.Register(Name, "TP-Link Easy Smart switches (TL-SG108E V6) over ESCP", Open)
}

// ErrProtectedPort is returned by the write gate for a write that would change a protected port.
var ErrProtectedPort = errors.New("tplink-ess: write refused, it would change a protected port")

// Target is a TL-SG108E reached over ESCP. It implements driver.Target and driver.SwitchFacet.
type Target struct {
	cfg       driver.TargetConfig
	c         *escp.Client
	protected model.PortSet

	// sem serializes operations that read-modify-write. It is a channel so a waiter can give up with its context.
	sem chan struct{}

	mu        sync.Mutex
	info      model.Info
	portCount int
	maxVLANs  int
}

var (
	_ driver.Target      = (*Target)(nil)
	_ driver.SwitchFacet = (*Target)(nil)
)

// Open validates the configuration, creates the ESCP client and reads the switch identity
// with one discovery probe (no login yet; the first read logs in).
func Open(ctx context.Context, cfg driver.TargetConfig) (driver.Target, error) {
	t, err := New(cfg)
	if err != nil {
		return nil, err
	}
	if _, err := t.refreshInfo(ctx); err != nil {
		_ = t.Close()
		return nil, fmt.Errorf("tplink-ess: reaching the switch: %w", err)
	}
	return t, nil
}

// New builds a Target and sends nothing.
func New(cfg driver.TargetConfig) (*Target, error) { return newTarget(cfg, nil) }

// newTarget is New with one more write gate, which runs after the other ones. Tests use it to act directly
// before a write.
func newTarget(cfg driver.TargetConfig, last model.WriteGate) (*Target, error) {
	ec, protected, err := clientConfig(cfg)
	if err != nil {
		return nil, err
	}
	if last != nil {
		ec.WriteGate = safety.Chain(ec.WriteGate, last)
	}
	c, err := escp.Dial(ec)
	if err != nil {
		return nil, fmt.Errorf("tplink-ess: %w", err)
	}
	t := &Target{cfg: cfg, c: c, protected: protected, sem: make(chan struct{}, 1)}
	return t, nil
}

// hostRe has the characters of an IPv4 address or a host name. A host name has no other ones, see hosts(5).
var hostRe = regexp.MustCompile(`^[A-Za-z0-9._-]*$`)

func clientConfig(cfg driver.TargetConfig) (escp.Config, model.PortSet, error) {
	var ec escp.Config
	var protected model.PortSet
	for _, p := range cfg.ProtectedPorts {
		id := model.PortID(p)
		if err := id.Validate(); err != nil {
			return ec, 0, fmt.Errorf("tplink-ess: protected port %d: %w", p, err)
		}
		protected = protected.Union(id.AsSet())
	}
	if cfg.Username == "" || cfg.Password == "" {
		return ec, 0, errors.New("tplink-ess: username and password are required")
	}
	o := cfg.Options
	ec = escp.Config{
		Host:     cfg.Address,
		Username: cfg.Username,
		Password: model.Password(cfg.Password),
	}
	if v := o["mac"]; v != "" {
		mac, err := model.ParseMAC(v)
		if err != nil {
			return ec, 0, fmt.Errorf("tplink-ess: option mac: %w", err)
		}
		ec.MAC = mac
	}
	if cfg.Address == "" && ec.MAC.IsZero() {
		return ec, 0, errors.New("tplink-ess: address (switch IP) or option mac is required")
	}
	if !hostRe.MatchString(cfg.Address) { // escp shows the host in its errors, and a wrong address can have a password
		return ec, 0, errors.New("tplink-ess: the address must be an IPv4 address or a host name, without a scheme or a port")
	}
	if v := o["timeout"]; v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return ec, 0, fmt.Errorf("tplink-ess: option timeout: %w", err)
		}
		ec.Timeout = d
	}
	if v := o["retries"]; v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return ec, 0, fmt.Errorf("tplink-ess: option retries: %w", err)
		}
		ec.Retries = n
	}
	if v := o["broadcast_addr"]; v != "" {
		a, err := netip.ParseAddr(v)
		if err != nil {
			return ec, 0, fmt.Errorf("tplink-ess: option broadcast_addr: %w", err)
		}
		ec.BroadcastAddr = a
	}
	for name, dst := range map[string]*int{"switch_port": &ec.SwitchPort, "host_port": &ec.HostPort} {
		if v := o[name]; v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				return ec, 0, fmt.Errorf("tplink-ess: option %s: %w", name, err)
			}
			*dst = n
		}
	}
	allowUnverified := false
	if v := o["allow_unverified_firmware"]; v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return ec, 0, fmt.Errorf("tplink-ess: option allow_unverified_firmware: %w", err)
		}
		allowUnverified = b
	}
	gates := []model.WriteGate{}
	if !allowUnverified {
		gates = append(gates, safety.FirmwareGate())
	}
	gates = append(gates, newProtectedGate(protected))
	ec.WriteGate = safety.Chain(gates...)
	if err := ec.Validate(); err != nil {
		return ec, 0, fmt.Errorf("tplink-ess: %w", err)
	}
	return ec, protected, nil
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

func (t *Target) refreshInfo(ctx context.Context) (model.Info, error) {
	info, err := t.c.Info(ctx)
	if err != nil {
		return model.Info{}, err
	}
	t.mu.Lock()
	t.info = info
	t.mu.Unlock()
	return info, nil
}

// unitIndex is the index of the only unit. The config numbers the units from 1.
const unitIndex = 1

func checkUnit(unit int32) error {
	if unit != unitIndex {
		return fmt.Errorf("tplink-ess: no unit %d (this target has one unit, index %d)", unit, unitIndex)
	}
	return nil
}

// Describe reads the switch identity with a discovery probe.
func (t *Target) Describe(ctx context.Context) (*modelv1.TargetInfo, error) {
	info, err := t.refreshInfo(ctx)
	if err != nil {
		return nil, fmt.Errorf("tplink-ess describe: %w", err)
	}
	mac := info.MAC.String()
	return &modelv1.TargetInfo{
		Name:     t.cfg.Name,
		Driver:   Name,
		Vendor:   "TP-Link",
		Model:    strings.TrimSpace(info.Model),
		Firmware: info.Firmware.String(),
		Mac:      mac,
		Facets:   []modelv1.Facet{modelv1.Facet_FACET_SWITCH},
		Units: []*modelv1.UnitInfo{{
			Index:  unitIndex,
			Mac:    mac,
			Facets: []modelv1.Facet{modelv1.Facet_FACET_SWITCH},
		}},
	}, nil
}

// Health logs in and reads the port table. That proves the switch answers and the credentials work.
func (t *Target) Health(ctx context.Context) error {
	if _, err := t.c.Ports(ctx); err != nil {
		return fmt.Errorf("tplink-ess health: %w", err)
	}
	return nil
}

// Close releases the UDP socket and the claim on the switch.
func (t *Target) Close() error { return t.c.Close() }
