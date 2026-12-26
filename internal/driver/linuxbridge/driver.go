// SPDX-License-Identifier: BSD-2-Clause

// Package linuxbridge is the driver "linux-bridge" for a VLAN-aware bridge of the Linux kernel
// on the host where unibridge runs. It uses netlink and needs CAP_NET_ADMIN.
//
// Facets: switch and system (the management VLAN, read only). One unit, index 1.
// TargetConfig.Address is the name of the bridge. Username and password are not used.
//
// Options (TargetConfig.Options):
//
//	ports           required: comma-separated interface names, the position is the device port number
//	mgmt_interface  interface with the management traffic: the bridge or a VLAN interface on it
//	state_file      absolute path, keeps the port settings across a reboot
//	dsa_counters    "true" reports the traffic counters of DSA ports (default "false")
//
// The kernel has no VLAN table: a VLAN exists while a port carries it. The driver writes only
// to listed ports that are not protected, never to the bridge itself or to other members.
package linuxbridge

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/dusansimic/unibridge/internal/driver"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// Name is the registered driver name.
const Name = "linux-bridge"

const unitIndex = 1

func init() {
	driver.Register(Name, "VLAN-aware Linux bridge of this host (netlink)", Open)
}

// Target is a Linux bridge. It implements driver.Target, driver.SwitchFacet and driver.SystemFacet.
type Target struct {
	name, bridge string
	ports        []string // the position is the device port number - 1
	protected    map[int32]bool
	mgmtIf       string
	stateFile    string
	dsaCounters  bool
	k            kernel
	log          *slog.Logger

	// sem serializes operations that read-modify-write. It is a channel so a waiter can give up with its context.
	sem chan struct{}

	saved stateFile // the content of the state file
}

var (
	_ driver.Target      = (*Target)(nil)
	_ driver.SwitchFacet = (*Target)(nil)
	_ driver.SystemFacet = (*Target)(nil)
)

// Open checks the configuration and the bridge, and restores the saved settings after a reboot.
func Open(ctx context.Context, cfg driver.TargetConfig) (driver.Target, error) {
	k, err := newKernel()
	if err != nil {
		return nil, fmt.Errorf("linux-bridge: %w", err)
	}
	t, err := open(ctx, cfg, k)
	if err != nil {
		_ = k.close()
		return nil, fmt.Errorf("linux-bridge: %w", err)
	}
	return t, nil
}

func open(ctx context.Context, cfg driver.TargetConfig, k kernel) (*Target, error) {
	t, err := configure(cfg)
	if err != nil {
		return nil, err
	}
	t.k = k
	if len(t.ports) == 0 {
		// Never number ports automatically: a new interface would move the numbers, and a
		// protected number would then mean another port.
		st, err := k.read(t.bridge)
		if err != nil {
			return nil, fmt.Errorf("option ports is required: %w", err)
		}
		return nil, fmt.Errorf("option ports is required: the members of %s are %s",
			t.bridge, strings.Join(slices.Sorted(maps.Keys(st.members)), ","))
	}
	for _, p := range cfg.ProtectedPorts {
		if p < 1 || int(p) > len(t.ports) {
			return nil, fmt.Errorf("protected port %d does not exist (ports 1 to %d)", p, len(t.ports))
		}
		t.protected[p] = true
	}
	if len(t.protected) == 0 {
		t.log.Warn("no protected ports: the driver can write every port of the option ports")
	}
	st, err := t.readState(ctx)
	if err != nil {
		return nil, err
	}
	if err := k.canWrite(); err != nil {
		return nil, err
	}
	if t.mgmtIf != "" {
		if _, err := t.mgmtVLAN(st); err != nil {
			return nil, err
		}
	}
	if t.stateFile == "" {
		t.log.Warn("no state_file: the kernel forgets the bridge settings at a reboot")
		return t, nil
	}
	if err := t.restore(ctx, st); err != nil {
		return nil, err
	}
	return t, nil
}

// configure reads the options. It does not touch the system. Errors never show option values.
func configure(cfg driver.TargetConfig) (*Target, error) {
	t := &Target{
		name:      cfg.Name,
		bridge:    cfg.Address,
		protected: map[int32]bool{},
		log:       slog.Default().With("driver", Name, "target", cfg.Name),
		sem:       make(chan struct{}, 1),
	}
	if t.bridge == "" {
		return nil, errors.New("address (the name of the bridge) is required")
	}
	for name, v := range cfg.Options {
		switch name {
		case "ports":
			if v == "" {
				continue
			}
			for _, p := range strings.Split(v, ",") {
				p = strings.TrimSpace(p)
				if p == "" {
					return nil, errors.New("option ports has an empty name")
				}
				if slices.Contains(t.ports, p) {
					return nil, errors.New("option ports lists an interface twice")
				}
				t.ports = append(t.ports, p)
			}
		case "mgmt_interface":
			t.mgmtIf = v
		case "state_file":
			if v != "" && !filepath.IsAbs(v) {
				return nil, errors.New("option state_file must be an absolute path")
			}
			t.stateFile = v
		case "dsa_counters":
			b, err := strconv.ParseBool(v)
			if err != nil {
				return nil, errors.New("option dsa_counters must be true or false")
			}
			t.dsaCounters = b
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

// readState reads the bridge and checks that the driver can work with it. It never returns a
// partial state.
func (t *Target) readState(ctx context.Context) (*bridgeState, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	st, err := t.k.read(t.bridge)
	if err != nil {
		return nil, err
	}
	if !st.filtering {
		return nil, fmt.Errorf("VLAN filtering is off on %s; turn it on with `ip link set %s type bridge vlan_filtering 1` "+
			"(the driver does not do it, it changes protected ports too)", t.bridge, t.bridge)
	}
	if st.protocol != vlanProtocol8021Q {
		return nil, fmt.Errorf("the VLAN protocol of %s is 0x%04x, only 802.1Q (0x8100) is supported", t.bridge, st.protocol)
	}
	for _, name := range t.ports {
		if st.members[name] == nil {
			return nil, fmt.Errorf("%s is not a port of the bridge %s", name, t.bridge)
		}
	}
	return st, nil
}

// port returns the state of the device port i (1-based).
func (t *Target) port(st *bridgeState, i int32) *portState { return st.members[t.ports[i-1]] }

// mac prefers the permanent MAC of port 1: the MAC of a bridge can change when a member joins.
func (t *Target) mac(st *bridgeState) string {
	if m := t.port(st, 1).permMAC; m != "" {
		return strings.ToLower(m)
	}
	return strings.ToLower(st.mac)
}

func checkUnit(unit int32) error {
	if unit != unitIndex {
		return fmt.Errorf("linux-bridge: no unit %d (this target has one unit, index %d)", unit, unitIndex)
	}
	return nil
}

// Describe reports the host and the MAC of the bridge.
func (t *Target) Describe(ctx context.Context) (*modelv1.TargetInfo, error) {
	st, err := t.readState(ctx)
	if err != nil {
		return nil, fmt.Errorf("linux-bridge describe: %w", err)
	}
	model, release := t.k.host()
	mac := t.mac(st)
	facets := []modelv1.Facet{modelv1.Facet_FACET_SWITCH, modelv1.Facet_FACET_SYSTEM}
	return &modelv1.TargetInfo{
		Name:     t.name,
		Driver:   Name,
		Vendor:   "Linux",
		Model:    model,
		Firmware: release,
		Mac:      mac,
		Facets:   facets,
		Units:    []*modelv1.UnitInfo{{Index: unitIndex, Mac: mac, Facets: facets}},
	}, nil
}

// Health reads the bridge and checks it.
func (t *Target) Health(ctx context.Context) error {
	if _, err := t.readState(ctx); err != nil {
		return fmt.Errorf("linux-bridge health: %w", err)
	}
	return nil
}

// Close releases the kernel sockets. The bridge keeps its settings.
func (t *Target) Close() error { return t.k.close() }
