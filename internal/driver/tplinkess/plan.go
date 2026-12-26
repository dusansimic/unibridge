// SPDX-License-Identifier: BSD-2-Clause

package tplinkess

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/davidlukac/escp-go/model"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/driver"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
)

const tagProtected = "protected-port"

// opaque is the driver-private part of a SwitchPlan.
type opaque struct {
	Version int             `json:"v"`
	MAC     string          `json:"mac"`
	Desired json.RawMessage `json:"desired"`
}

func (t *Target) switchMAC() string {
	if m := t.c.SwitchMAC(); !m.IsZero() {
		return m.String()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.info.MAC.String()
}

// normalize returns a copy of desired where "allow all" ports list every VLAN as tagged.
func normalize(desired *modelv1.SwitchConfig, current *modelv1.SwitchConfig) *modelv1.SwitchConfig {
	dn := proto.Clone(desired).(*modelv1.SwitchConfig)
	var ids []int32
	if len(dn.GetVlans()) > 0 {
		for _, v := range dn.GetVlans() {
			ids = append(ids, v.GetId())
		}
	} else {
		for _, v := range current.GetVlans() {
			ids = append(ids, v.GetId())
		}
	}
	for _, pc := range dn.GetPorts() {
		if !pc.GetTagAll() {
			continue
		}
		for _, id := range ids {
			if !slices.Contains(pc.GetUntagged(), id) && !slices.Contains(pc.GetTagged(), id) {
				pc.Tagged = append(pc.Tagged, id)
			}
		}
		slices.Sort(pc.Tagged)
		pc.TagAll = false
	}
	return dn
}

// PlanPorts compares the current switch state with desired and lists the changes. It does not write.
// Rules: the 802.1Q mode must be on (a change is added when it is not), VLAN 1 is never deleted,
// membership is written as whole VLAN rows, changes of protected ports get the tag "protected-port"
// and are refused by Apply. Apply also refuses to leave a port in no VLAN.
func (t *Target) PlanPorts(ctx context.Context, unit int32, desired *modelv1.SwitchConfig) (*modelv1.SwitchPlan, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	unlock, err := t.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if desired == nil {
		desired = &modelv1.SwitchConfig{}
	}
	st, err := t.readState(ctx)
	if err != nil {
		return nil, fmt.Errorf("tplink-ess plan: %w", err)
	}
	var changes []*modelv1.Change
	if !st.dot1q.Enabled {
		mode, merr := t.c.VLANMode(ctx)
		oldMode := string(mode.Mode)
		if merr != nil {
			oldMode = "unknown"
		}
		changes = append(changes, &modelv1.Change{
			Kind: modelv1.ChangeKind_CHANGE_KIND_SYSTEM_OTHER, Field: fieldVLANMode,
			OldValue: oldMode, NewValue: string(model.VLANModeDot1Q), Tags: []string{"vlan-mode-change"},
		})
		st.assumeDot1QReset() // the switch resets the VLAN table when the mode changes
	}
	current := st.config()
	dn := normalize(desired, current)
	dn.Lags = st.assignLAGs(dn.GetLags(), t.protected)
	for _, c := range diff.Switch(current, dn) {
		switch {
		case c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_PORT_NAME:
			continue // names live in the bridge only
		case c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE && c.GetVlan() == defaultVLAN:
			continue // VLAN 1 cannot be deleted
		}
		changes = append(changes, c)
	}
	b, err := buildSteps(st, dn, scopeOf(changes), t.protected, nil)
	if err != nil {
		for _, pc := range dn.GetPorts() {
			if !st.allPorts().Has(model.PortID(pc.GetIndex())) {
				// Not a refusal: the port map of unibridge is wrong. The push must wait for the fix.
				return nil, fmt.Errorf("tplink-ess plan: port %d does not exist on this switch: %w", pc.GetIndex(), err)
			}
		}
		// buildSteps does no I/O: it fails only for a config that this switch cannot take.
		return nil, fmt.Errorf("tplink-ess plan: %w", &driver.RefusedError{Reason: err.Error()})
	}
	for _, c := range changes {
		k, ok := keyOf(c)
		if _, refused := b.refused[k]; ok && refused && !b.keeps[k] && !slices.Contains(c.Tags, tagProtected) {
			c.Tags = append(c.Tags, tagProtected)
		}
	}
	raw, err := protojson.Marshal(dn)
	if err != nil {
		return nil, fmt.Errorf("tplink-ess plan: %w", err)
	}
	op, err := json.Marshal(opaque{Version: 1, MAC: t.switchMAC(), Desired: raw})
	if err != nil {
		return nil, fmt.Errorf("tplink-ess plan: %w", err)
	}
	return &modelv1.SwitchPlan{Changes: changes, Opaque: op}, nil
}

// ApplyPorts writes the plan in a safe order: VLAN mode, new LAGs (see lags.go), the 802.1Q table (see vlans.go), port
// settings, mirror, LAGs that go away. It reads the switch first and skips what is already in place, so applying a plan twice
// writes nothing the second time. At the end it reads the switch again and reports a change as failed
// when it is not in effect.
// Changes that touch protected ports are refused with a per-change error. This is so also when the switch changed since the
// plan: the gate can let a plan pass without an approval because the driver refuses such a change.
func (t *Target) ApplyPorts(ctx context.Context, unit int32, plan *modelv1.SwitchPlan) (*modelv1.ApplyResult, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	unlock, err := t.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	changes := plan.GetChanges()
	failAll := func(err error) (*modelv1.ApplyResult, error) {
		res := &modelv1.ApplyResult{}
		for i := range changes {
			res.Results = append(res.Results, &modelv1.ChangeResult{ChangeIndex: int32(i), Error: err.Error()})
		}
		return res, nil
	}

	var op opaque
	if err := json.Unmarshal(plan.GetOpaque(), &op); err != nil || op.Version != 1 {
		return failAll(errors.New("the plan has no tplink-ess state; plan it with this driver again"))
	}
	if op.MAC != t.switchMAC() {
		return failAll(fmt.Errorf("the plan is for switch %s, this target is %s", op.MAC, t.switchMAC()))
	}
	desired := &modelv1.SwitchConfig{}
	if err := protojson.Unmarshal(op.Desired, desired); err != nil {
		return failAll(fmt.Errorf("the plan state is not readable: %w", err))
	}
	isProtected := func(c *modelv1.Change) bool { return slices.Contains(c.GetTags(), tagProtected) }
	sc := scopeOf(slices.DeleteFunc(slices.Clone(changes), isProtected))

	st, err := t.readState(ctx)
	if err != nil {
		return failAll(fmt.Errorf("read switch: %w", err))
	}
	failures := map[key]error{}
	if !st.dot1q.Enabled {
		if !sc[modeKey] {
			return failAll(errors.New("the switch is not in 802.1Q mode and the plan does not switch it"))
		}
		err := t.c.SetVLANMode(ctx, model.VLANModeSetting{Mode: model.VLANModeDot1Q})
		if err != nil {
			return failAll(fmt.Errorf("switch to 802.1Q mode: %w", err))
		}
		if st, err = t.readState(ctx); err != nil {
			return failAll(fmt.Errorf("read switch after the mode change: %w", err))
		}
		if !st.dot1q.Enabled {
			return failAll(errors.New("the switch took the change to 802.1Q mode, but it is still in another mode"))
		}
	}
	b, err := buildSteps(st, desired, sc, t.protected, nil)
	if err != nil {
		return failAll(err)
	}
	why := map[key]string{} // the reasons for the changes of protected ports, which are not in sc
	if all, err := buildSteps(st, desired, scopeOf(changes), t.protected, nil); err == nil {
		why = all.refused
	}
	var noLAG map[model.LAGID]string
	var opened []model.PortID // ports that had to be enabled before their LAG, so before their VLANs
	if len(b.lags) > 0 {
		for _, s := range b.lags {
			if s.enables != 0 {
				opened = append(opened, s.enables)
			}
		}
		closeAll := func(err error) error {
			for _, p := range opened {
				cp, _ := st.port(p)
				if cerr := t.closePort(ctx, cp); cerr != nil {
					err = fmt.Errorf("%w; %w", err, cerr)
				}
			}
			return err
		}
		failed, after, err := t.makeLAGs(ctx, b.lags)
		if err != nil {
			return failAll(closeAll(fmt.Errorf("read switch after the LAG writes: %w", err)))
		}
		noLAG, st = failed, after
		if b, err = buildSteps(st, desired, sc, t.protected, noLAG); err != nil {
			return failAll(closeAll(fmt.Errorf("after the LAG writes: %w", err)))
		}
	}
	vres := t.writeVLANs(ctx, b.vlans, st.dot1q)
	waiting := b.vlans.pending(vres.table)
	fail := func(k key, err error) {
		if failures[k] == nil {
			failures[k] = err
		}
	}
	// notSet tells that a port still has VLANs that it must lose, or not all its new ones.
	notSet := func(p model.PortID) bool {
		m, v := membershipKey(p), pvidKey(p)
		return waiting[m] || waiting[v] || vres.stop != nil && (sc[m] || sc[v])
	}
	stillOpen := map[key]error{}
	for _, p := range opened {
		cp, _ := st.port(p)
		if !cp.Enabled || !notSet(p) {
			continue
		}
		if err := t.closePort(ctx, cp); err != nil {
			stillOpen[membershipKey(p)], stillOpen[pvidKey(p)] = err, err
			continue
		}
		fail(key{modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE, int32(p)}, fmt.Errorf("port %d is disabled again, because its VLANs are not set", p))
	}
	for _, s := range b.steps {
		if cerr := ctx.Err(); cerr != nil {
			fail(s.key, fmt.Errorf("%s: skipped: %w", s.desc, cerr))
		} else if s.enables != 0 && notSet(s.enables) {
			fail(s.key, fmt.Errorf("%s: skipped: the port stays disabled, because its VLANs are not set", s.desc))
		} else if err := s.run(ctx, t.c); err != nil {
			fail(s.key, fmt.Errorf("%s: %w", s.desc, err))
		}
	}

	// Verify: read again and list what is still pending.
	pending := map[key]bool{}
	var verifyErr error
	if st2, err := t.readState(context.WithoutCancel(ctx)); err != nil {
		verifyErr = fmt.Errorf("could not verify: %w", err)
	} else if !st2.dot1q.Enabled {
		verifyErr = errors.New("could not verify: the switch is not in 802.1Q mode any more")
	} else if b2, err := buildSteps(st2, desired, sc, t.protected, noLAG); err != nil {
		verifyErr = fmt.Errorf("could not verify: %w", err)
	} else {
		for _, s := range slices.Concat(b2.lags, b2.steps) {
			pending[s.key] = true
		}
		for k := range b2.refused {
			pending[k] = true
		}
		table := tableOf(st2.dot1q)
		for k := range b.vlans.pending(table) {
			failures[k] = errors.New(b.vlans.explain(k, table, vres))
			if err := stillOpen[k]; err != nil {
				failures[k] = fmt.Errorf("%w (%w)", failures[k], err)
			}
		}
	}
	if verifyErr != nil {
		for k, err := range vres.failed {
			failures[k] = err
		}
		for k, err := range stillOpen {
			failures[k] = fmt.Errorf("%w (%w)", cmp.Or(failures[k], verifyErr), err)
		}
	}

	res := &modelv1.ApplyResult{}
	for i, c := range changes {
		cr := &modelv1.ChangeResult{ChangeIndex: int32(i), Ok: true}
		k, known := keyOf(c)
		switch {
		case !known:
			cr.Ok, cr.Error = false, fmt.Sprintf("change kind %s is not supported by this driver", c.GetKind())
		case isProtected(c):
			cr.Ok, cr.Error = false, "refused: "+cmp.Or(why[k], "the change touches a protected port")
		case b.refused[k] != "":
			cr.Ok, cr.Error = false, "refused: "+b.refused[k]
		case failures[k] != nil:
			cr.Ok, cr.Error = false, failures[k].Error()
		case verifyErr != nil:
			cr.Ok, cr.Error = false, verifyErr.Error()
		case pending[k]:
			cr.Ok, cr.Error = false, "not in effect after apply (verification failed)"
		}
		res.Results = append(res.Results, cr)
	}
	return res, nil
}
