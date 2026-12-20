// SPDX-License-Identifier: BSD-2-Clause

package tplinkess

import (
	"context"
	"fmt"

	"github.com/davidlukac/escp-go/model"
)

// newProtectedGate returns the escp-go write gate that refuses writes that would
// change a protected port. It is the second guard: the driver already skips such
// changes in Apply.
//
// escp-go's own safety.PortGate refuses every port with a link, which would block
// normal use (access ports with devices), so the driver uses its own gate with
// the protected ports of the target. It also refuses every write method that
// the driver never uses.
//
// A VLAN write names all member ports, protected or not. The gate lets it pass
// when the protected ports keep the same membership.
func newProtectedGate(protected model.PortSet) model.WriteGate {
	return func(ctx context.Context, sw model.Reader, op model.Operation) error {
		switch op.Name {
		case model.MethodSetVLANMode:
			return nil // needed to enable 802.1Q; Plan marks it, core gates it
		case model.MethodSetPort, model.MethodSetPVIDs, model.MethodSetPortMirror:
			return refuseIfNamed(protected, op.Ports, op.Name)
		case model.MethodSetLAG:
			if err := refuseIfNamed(protected, op.Ports, op.Name); err != nil {
				return err
			}
			if protected.IsEmpty() {
				return nil
			}
			lags, err := sw.LAGs(ctx)
			if err != nil {
				return fmt.Errorf("tplink-ess gate: %w", err)
			}
			for _, l := range lags {
				if l.ID == op.Replaces.LAG {
					return refuseIfNamed(protected, l.Ports, op.Name)
				}
			}
			return nil
		case model.MethodSetDot1QVLAN, model.MethodDeleteDot1QVLAN:
			id := op.Replaces.Dot1QVLAN
			if op.Name == model.MethodDeleteDot1QVLAN && id == 1 {
				return fmt.Errorf("tplink-ess gate: VLAN 1 cannot be deleted")
			}
			if protected.IsEmpty() {
				return nil
			}
			q, err := sw.Dot1Q(ctx)
			if err != nil {
				return fmt.Errorf("tplink-ess gate: %w", err)
			}
			var old model.PortSet
			for _, v := range q.VLANs {
				if v.ID == id {
					old = v.Tagged.Union(v.Untagged)
				}
			}
			newMembers := op.Ports
			if op.Name == model.MethodDeleteDot1QVLAN {
				newMembers = 0
			}
			if old.Intersect(protected) != newMembers.Intersect(protected) {
				return fmt.Errorf("%w: VLAN %d (%s)", ErrProtectedPort, id, op.Name)
			}
			return nil
		default:
			return fmt.Errorf("tplink-ess gate: write %s is not used by unibridge", op.Name)
		}
	}
}

func refuseIfNamed(protected, named model.PortSet, m model.Method) error {
	if hit := protected.Intersect(named); !hit.IsEmpty() {
		return fmt.Errorf("%w: %s names port %s", ErrProtectedPort, m, hit)
	}
	return nil
}
