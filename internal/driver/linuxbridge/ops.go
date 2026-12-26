// SPDX-License-Identifier: BSD-2-Clause

package linuxbridge

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
)

// portWant is what a port must look like.
type portWant struct {
	vlans   map[int32]vlanFlags // nil: not managed
	enabled *bool               // nil: not managed
}

// portError is the first error of each kind of setting of one port.
type portError struct{ vlan, enable error }

// write makes the ports match want and returns the number of kernel writes. The order is safe:
// all disables, then the VLANs port by port, then the enables, so that a port never comes up in
// its old VLAN. It skips what is done. After a failed VLAN write the port keeps its other
// VLANs and is not enabled; the other ports go on.
func (t *Target) write(ctx context.Context, st *bridgeState, want map[int32]portWant, failed map[int32]*portError) (writes int) {
	nums := slices.Sorted(maps.Keys(want))
	count := func(err error) error {
		if err == nil {
			writes++
		}
		return err
	}
	for _, n := range nums {
		p, w := t.port(st, n), want[n]
		if w.enabled != nil && !*w.enabled && p.up {
			if err := count(t.setUp(ctx, p, false)); err != nil {
				failed[n].enable = fmt.Errorf("disable %s: %w", p.name, err)
			}
		}
	}
	for _, n := range nums {
		p, w := t.port(st, n), want[n]
		if w.vlans == nil || failed[n].vlan != nil {
			continue
		}
		cur := maps.Clone(p.vlans)
		set := func(vid int32) error {
			f := w.vlans[vid]
			if have, ok := cur[vid]; ok && have == f {
				return nil
			}
			if err := count(t.setVLAN(ctx, p, vid, f)); err != nil {
				return fmt.Errorf("set VLAN %d on %s: %w", vid, p.name, err)
			}
			if f.pvid { // the kernel takes the PVID from the old VLAN
				for id, have := range cur {
					have.pvid = false
					cur[id] = have
				}
			}
			cur[vid] = f
			return nil
		}
		failed[n].vlan = func() error {
			// First the VLAN that becomes the PVID, then the other entries, then the deletes.
			if id := pvidOf(w.vlans); id != 0 {
				if err := set(id); err != nil {
					return err
				}
			}
			for _, vid := range slices.Sorted(maps.Keys(w.vlans)) {
				if err := set(vid); err != nil {
					return err
				}
			}
			for _, vid := range slices.Sorted(maps.Keys(p.vlans)) {
				if _, keep := w.vlans[vid]; keep {
					continue
				}
				if err := count(t.delVLAN(ctx, p, vid)); err != nil {
					return fmt.Errorf("delete VLAN %d from %s: %w", vid, p.name, err)
				}
			}
			return nil
		}()
	}
	for _, n := range nums {
		p, w, e := t.port(st, n), want[n], failed[n]
		if w.enabled == nil || !*w.enabled || p.up {
			continue
		}
		if e.vlan != nil {
			e.enable = fmt.Errorf("%s is not enabled: %w", p.name, e.vlan)
		} else if err := count(t.setUp(ctx, p, true)); err != nil {
			e.enable = fmt.Errorf("enable %s: %w", p.name, err)
		}
	}
	return writes
}

// guard is the second check, right before every kernel write: only a listed port that is not
// protected is written.
func (t *Target) guard(ctx context.Context, p *portState) error {
	i := slices.Index(t.ports, p.name)
	switch {
	case i < 0:
		return errors.New("refused: not a listed port")
	case t.protected[int32(i+1)]:
		return fmt.Errorf("refused: port %d is protected", i+1)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("skipped: %w", err)
	}
	return nil
}

func (t *Target) setVLAN(ctx context.Context, p *portState, vid int32, f vlanFlags) error {
	if err := t.guard(ctx, p); err != nil {
		return err
	}
	return t.k.setVLAN(p, vid, f)
}

func (t *Target) delVLAN(ctx context.Context, p *portState, vid int32) error {
	if err := t.guard(ctx, p); err != nil {
		return err
	}
	return t.k.delVLAN(p, vid)
}

func (t *Target) setUp(ctx context.Context, p *portState, up bool) error {
	if err := t.guard(ctx, p); err != nil {
		return err
	}
	return t.k.setUp(p, up)
}
