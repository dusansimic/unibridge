// SPDX-License-Identifier: BSD-2-Clause

// Package mikrotik is the driver "mikrotik" for MikroTik switches with RouterOS v7, over the REST API.
//
// Facets: switch and system. The system facet reads the management VLAN, it does not write.
//
// The driver manages ports of one bridge with vlan-filtering. It never changes the bridge itself, VLAN interfaces
// or addresses, and it never turns vlan-filtering on. The config numbers the units from 1, this driver has unit 1.
//
// Options (TargetConfig.Options):
//
//	bridge       name of the bridge (default: the only bridge of the device)
//	ports        interface names in port order, port 1 first (default: all ether interfaces by default name)
//	timeout      per request, Go duration (default 10s, 1s to 60s)
//	ca_file      PEM file with the CA to trust instead of the system CAs
//	cert_sha256  SHA-256 fingerprint of the certificate of the device
//
// See docs/drivers/mikrotik.md.
package mikrotik

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dusansimic/unibridge/internal/driver"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// Name is the registered driver name.
const Name = "mikrotik"

func init() {
	driver.Register(Name, "MikroTik switches with RouterOS v7 over the REST API", Open)
}

// ErrProtectedPort is returned by the write guard for a write that would change a protected port.
var ErrProtectedPort = errors.New("mikrotik: write refused, it would change a protected port")

const (
	defaultTimeout = 10 * time.Second
	minTimeout     = time.Second
	maxTimeout     = 60 * time.Second
)

// Target is a RouterOS switch. It implements driver.Target, driver.SwitchFacet and driver.SystemFacet.
// Open sets all fields, after that they do not change.
type Target struct {
	name      string
	c         *client
	protected map[int32]bool

	bridge string    // name of the bridge
	keys   []string  // hardware key of each port, port 1 first
	byName bool      // the keys are the interface names of the option "ports"
	mac    string    // base MAC
	speeds [][]int32 // link speeds of each port

	// sem serializes operations that read-modify-write. It is a channel so a waiter can give up with its context.
	sem chan struct{}
}

var (
	_ driver.Target      = (*Target)(nil)
	_ driver.SwitchFacet = (*Target)(nil)
	_ driver.SystemFacet = (*Target)(nil)
)

// Open checks the configuration, finds the ports and checks the bridge layout. It does not write.
func Open(ctx context.Context, cfg driver.TargetConfig) (driver.Target, error) {
	t, err := configure(cfg)
	if err != nil {
		return nil, fmt.Errorf("mikrotik: %w", err)
	}
	if err := t.discover(ctx, cfg.ProtectedPorts); err != nil {
		_ = t.Close()
		return nil, t.wrap("open", err)
	}
	return t, nil
}

// configure checks the address, the credentials and the options. It sends nothing.
func configure(cfg driver.TargetConfig) (*Target, error) {
	o := cfg.Options
	for _, name := range slices.Sorted(maps.Keys(o)) {
		if !slices.Contains([]string{"bridge", "ports", "timeout", "ca_file", "cert_sha256"}, name) {
			return nil, fmt.Errorf("unknown option %q", name)
		}
	}
	e, err := parseAddress(cfg.Address)
	if err != nil {
		return nil, err
	}
	if cfg.Username == "" || cfg.Password == "" {
		return nil, errors.New("username and password are required")
	}
	timeout := defaultTimeout
	if v := o["timeout"]; v != "" {
		if timeout, err = time.ParseDuration(v); err != nil || timeout < minTimeout || timeout > maxTimeout {
			return nil, fmt.Errorf("option timeout: want a duration from %s to %s", minTimeout, maxTimeout)
		}
	}
	tc, err := tlsConfig(e.scheme, o["ca_file"], o["cert_sha256"])
	if err != nil {
		return nil, err
	}
	t := &Target{
		name: cfg.Name, bridge: o["bridge"], protected: map[int32]bool{}, sem: make(chan struct{}, 1),
		c: newClient(e, cfg.Username, cfg.Password, timeout, tc),
	}
	if v := o["ports"]; v != "" {
		t.byName = true
		for _, name := range strings.Split(v, ",") {
			name = strings.TrimSpace(name)
			if name == "" || slices.Contains(t.keys, name) {
				return nil, errors.New("option ports: the list has an empty or a duplicate name")
			}
			t.keys = append(t.keys, name)
		}
	}
	return t, nil
}

// discover reads the identity and the ports of the device.
func (t *Target) discover(ctx context.Context, protected []int32) error {
	res, err := t.resource(ctx)
	if err != nil {
		return err
	}
	if major, _, _ := strings.Cut(res.Version, "."); major != "7" {
		return fmt.Errorf("the device runs RouterOS %s, this driver needs version 7", t.c.deviceText(res.Version))
	}
	var ifs []ifaceRecord
	if err := t.c.get(ctx, menuInterface, ifaceProperties, &ifs); err != nil {
		return err
	}
	ethers := etherInterfaces(ifs)
	if len(ethers) == 0 {
		return errors.New("the device has no ethernet interface")
	}
	if t.mac, err = t.baseMAC(ctx, ethers[0]); err != nil {
		return err
	}
	if !t.byName {
		for _, i := range ethers {
			if slices.Contains(t.keys, i.hwName()) {
				return fmt.Errorf("two ethernet interfaces have the name %q", i.hwName())
			}
			t.keys = append(t.keys, i.hwName())
		}
	}
	for _, name := range t.keys {
		if !slices.ContainsFunc(ethers, func(i ifaceRecord) bool { return !t.byName || i.Name == name }) {
			return fmt.Errorf("option ports: the device has no ethernet interface %q", name)
		}
	}
	ports, err := t.findPorts(ifs)
	if err != nil {
		return err
	}
	for _, p := range protected {
		if p < 1 || int(p) > len(t.keys) {
			return fmt.Errorf("protected port %d does not exist, the device has the ports 1 to %d", p, len(t.keys))
		}
		t.protected[p] = true
	}
	// A wrong port number protects the wrong port, so show the numbers.
	list := make([]string, len(ports))
	names := make([]string, len(ports))
	for i, p := range ports {
		names[i] = p.Name
		list[i] = fmt.Sprintf("%d=%s", i+1, p.Name)
		if !t.byName && p.Name != p.hwName() {
			list[i] += " (" + p.hwName() + ")"
		}
	}
	slog.Default().With("driver", Name, "target", t.name).Info("port numbers", "ports", t.c.clean(strings.Join(list, " ")))

	st, err := t.read(ctx)
	if err != nil {
		return err
	}
	t.bridge = st.bridge
	t.speeds, err = t.linkSpeeds(ctx, names)
	return err
}

// baseMAC is the factory MAC of the first ethernet interface in default order.
func (t *Target) baseMAC(ctx context.Context, first ifaceRecord) (string, error) {
	var eth []struct {
		ID   string `json:".id"`
		Orig string `json:"orig-mac-address"`
	}
	if err := t.c.get(ctx, menuEthernet, "orig-mac-address", &eth); err != nil {
		return "", err
	}
	for _, e := range eth {
		if e.ID == first.ID && e.Orig != "" {
			return strings.ToLower(e.Orig), nil
		}
	}
	return strings.ToLower(first.MAC), nil
}

type resourceRecord struct {
	Version   string `json:"version"`
	BoardName string `json:"board-name"`
}

func (t *Target) resource(ctx context.Context) (resourceRecord, error) {
	var r resourceRecord
	err := t.c.do(ctx, "GET", "system/resource", nil, &r)
	return r, err
}

// wrap adds the driver name and the operation to an error, and removes secrets from its text.
func (t *Target) wrap(op string, err error) error {
	text := "mikrotik: " + op + ": " + t.c.clean(err.Error())
	for _, ctxErr := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, ctxErr) {
			return fmt.Errorf("%s: %w", strings.TrimSuffix(text, ": "+ctxErr.Error()), ctxErr)
		}
	}
	return errors.New(text)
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

// unitIndex is the index of the only unit. The config numbers the units from 1.
const unitIndex = 1

func checkUnit(unit int32) error {
	if unit != unitIndex {
		return fmt.Errorf("mikrotik: no unit %d (this target has one unit, index %d)", unit, unitIndex)
	}
	return nil
}

// Describe reads the model and the RouterOS version.
func (t *Target) Describe(ctx context.Context) (*modelv1.TargetInfo, error) {
	res, err := t.resource(ctx)
	if err != nil {
		return nil, t.wrap("describe", err)
	}
	facets := []modelv1.Facet{modelv1.Facet_FACET_SWITCH, modelv1.Facet_FACET_SYSTEM}
	return &modelv1.TargetInfo{
		Name:     t.name,
		Driver:   Name,
		Vendor:   "MikroTik",
		Model:    res.BoardName,
		Firmware: res.Version,
		Mac:      t.mac,
		Facets:   facets,
		Units:    []*modelv1.UnitInfo{{Index: unitIndex, Mac: t.mac, Facets: facets}},
	}, nil
}

// Health reads the system resources. That proves the device answers and the login works.
func (t *Target) Health(ctx context.Context) error {
	if _, err := t.resource(ctx); err != nil {
		return t.wrap("health", err)
	}
	return nil
}

// Close drops the open connections.
func (t *Target) Close() error {
	t.c.http.CloseIdleConnections()
	return nil
}
