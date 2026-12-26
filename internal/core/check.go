// SPDX-License-Identifier: BSD-2-Clause

package core

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"oddparts.dev/unifi-emu/catalog"

	"github.com/dusansimic/unibridge/internal/config"
	"github.com/dusansimic/unibridge/internal/driver"
)

// CheckTarget checks that a target can start: the driver exists, the credentials resolve and each unit has its own
// index and a known switch model. It does no device I/O.
func CheckTarget(t *config.Target) error {
	if _, err := driver.Lookup(t.Driver); err != nil {
		return err
	}
	if _, _, err := t.Credentials.Resolve(lookupEnv); err != nil {
		return err
	}
	seen := map[int32]bool{}
	for i := range t.Units {
		u := &t.Units[i]
		prof, ok := catalog.Profile(u.Model)
		if !ok {
			return fmt.Errorf("units[%d].model: unknown UniFi model %q", i, u.Model)
		}
		if prof.Type != "usw" {
			return fmt.Errorf("units[%d].model: model %q is a %q, only switches (usw) are supported", i, u.Model, prof.Type)
		}
		if seen[u.Index] {
			return fmt.Errorf("units[%d].index: duplicate unit %s", i, config.UnitID(t.Name, u.Index))
		}
		seen[u.Index] = true
	}
	return nil
}

// CheckTargetPorts checks the port numbers of each unit against its model. It is for edits only: an old config file can
// have other values and still start. CheckTarget reports an unknown model, so such a unit is skipped here.
func CheckTargetPorts(t *config.Target) error {
	var errs []error
	for i := range t.Units {
		u := &t.Units[i]
		prof, ok := catalog.Profile(u.Model)
		if !ok {
			continue
		}
		n := int32(len(prof.Ports))
		check := func(field string, p int32) {
			if p < 1 || p > n {
				errs = append(errs, fmt.Errorf("units[%d].ports.%s: port %d is not a port of %s (1 to %d)", i, field, p, u.Model, n))
			}
		}
		uplink := u.Ports.UplinkPort()
		check("uplink", uplink)
		for _, p := range u.Ports.Protected {
			if p != uplink { // the defaults add the uplink to the list
				check("protected", p)
			}
		}
		if len(u.Ports.Map) == 0 {
			continue
		}
		used := map[int32]int32{} // device port -> UniFi port
		for _, k := range slices.Sorted(maps.Keys(u.Ports.Map)) {
			check("map", k)
			dev := u.Ports.Map[k]
			if other, dup := used[dev]; dup {
				errs = append(errs, fmt.Errorf("units[%d].ports.map: ports %d and %d both use device port %d", i, other, k, dev))
			}
			used[dev] = k
		}
		if _, ok := u.Ports.Map[uplink]; !ok {
			errs = append(errs, fmt.Errorf("units[%d].ports.map: the uplink port %d has no entry", i, uplink))
		}
	}
	return errors.Join(errs...)
}
