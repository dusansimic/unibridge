// SPDX-License-Identifier: BSD-2-Clause

package mikrotik

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/driver"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/model/diff"
)

const (
	tagProtected = "protected-port"
	verifyWait   = 500 * time.Millisecond
)

// opaque is the driver-private part of a SwitchPlan.
type opaque struct {
	Version int             `json:"v"`
	MAC     string          `json:"mac"`
	Bridge  string          `json:"bridge"`
	Ports   []string        `json:"ports"`
	Desired json.RawMessage `json:"desired"`
}

// checkPorts returns an error for a port that does not exist. That is not a refusal: the port numbers come from the
// config of unibridge, and the push must wait until they are correct.
func checkPorts(des *modelv1.SwitchConfig, ports int) error {
	for _, pc := range des.GetPorts() {
		if n := pc.GetIndex(); n < 1 || int(n) > ports {
			return fmt.Errorf("port %d does not exist on this switch", n)
		}
	}
	return nil
}

// checkDesired returns an error for a request that no switch can do.
func checkDesired(des *modelv1.SwitchConfig) error {
	checkVLAN := func(ids ...int32) error {
		for _, id := range ids {
			if id < 1 || id > maxVLAN {
				return fmt.Errorf("VLAN %d is not in the range 1 to %d", id, maxVLAN)
			}
		}
		return nil
	}
	for _, v := range des.GetVlans() {
		if err := checkVLAN(v.GetId()); err != nil {
			return err
		}
	}
	for _, pc := range des.GetPorts() {
		n := pc.GetIndex()
		ids := slices.Concat(pc.GetUntagged(), pc.GetTagged())
		if pc.Pvid != nil {
			ids = append(ids, pc.GetPvid())
		}
		if pc.GetNoVlan() && (pc.GetTagAll() || len(ids) > 0) {
			return fmt.Errorf("port %d has both no_vlan and VLANs", n)
		}
		if err := checkVLAN(ids...); err != nil {
			return fmt.Errorf("port %d: %w", n, err)
		}
		for _, id := range pc.GetTagged() {
			if slices.Contains(pc.GetUntagged(), id) {
				return fmt.Errorf("port %d is both tagged and untagged in VLAN %d", n, id)
			}
		}
	}
	return nil
}

// normalize returns a copy of desired where "allow all" ports list every VLAN as tagged.
func normalize(desired, current *modelv1.SwitchConfig) *modelv1.SwitchConfig {
	dn := proto.Clone(desired).(*modelv1.SwitchConfig)
	vlans := dn.GetVlans()
	if len(vlans) == 0 {
		vlans = current.GetVlans()
	}
	for _, pc := range dn.GetPorts() {
		if !pc.GetTagAll() {
			continue
		}
		pc.TagAll = false
		if len(dn.GetVlans())+len(pc.GetUntagged())+len(pc.GetTagged()) == 0 {
			continue // a push without VLANs says nothing about the native VLAN, so it must not remove it
		}
		for _, v := range vlans {
			if !slices.Contains(pc.GetUntagged(), v.GetId()) && !slices.Contains(pc.GetTagged(), v.GetId()) {
				pc.Tagged = append(pc.Tagged, v.GetId())
			}
		}
		slices.Sort(pc.Tagged)
	}
	return dn
}

// membershipString has the format of package diff, which the safety gate reads: "U:1 T:10,20".
func membershipString(tagged, untagged vlanSet) string {
	var parts []string
	for _, p := range []struct {
		prefix string
		set    vlanSet
	}{{"U:", untagged}, {"T:", tagged}} {
		var ids []string
		for _, v := range p.set.sorted() {
			ids = append(ids, strconv.Itoa(int(v)))
		}
		if len(ids) > 0 {
			parts = append(parts, p.prefix+strings.Join(ids, ","))
		}
	}
	return cmp.Or(strings.Join(parts, " "), "none")
}

// membershipTexts makes the texts of a membership change of port n, which is in the bridge and has desired VLANs.
// They are equal when nothing differs. The safety gate compares them, so the old value lists only the VLANs that work
// now: a blocked VLAN that starts to work is a change. A blocked VLAN that goes away or gets the other mode stays in
// the list, so that the gate sees that too. Settings that change are at the end of both texts.
func membershipTexts(st *state, n int32, pc *modelv1.PortConfig) (oldValue, newValue string) {
	p := st.ports[n-1]
	cur := p.bridge
	wantTagged, wantUntagged := setOf(pc.GetTagged()), setOf(pc.GetUntagged())
	tagged, untagged := st.membership(p.Name)
	maps.DeleteFunc(tagged, func(v int, _ bool) bool { return untagged[v] }) // as package diff does
	switch cur.frameTypes {
	case admitUntagged:
		maps.DeleteFunc(tagged, func(v int, _ bool) bool { return wantTagged[v] })
	case admitTagged:
		maps.DeleteFunc(untagged, func(v int, _ bool) bool { return wantUntagged[v] })
	}
	oldValue, newValue = membershipString(tagged, untagged), membershipString(wantTagged, wantUntagged)
	if !cur.ingress {
		oldValue += " ingress-filtering=no"
		newValue += " ingress-filtering=yes"
	}
	if want := frameTypesFor(wantTagged, wantUntagged, cur.frameTypes); want != cur.frameTypes {
		oldValue += " frame-types=" + cur.frameTypes
		newValue += " frame-types=" + want
	}
	return oldValue, newValue
}

// rank orders the changes: VLAN creates, port changes by port, the rest, VLAN deletes.
func rank(c *modelv1.Change) (int, int32) {
	switch {
	case c.GetKind() == vlanCreate:
		return 0, c.GetVlan()
	case c.GetKind() == vlanDelete:
		return 3, c.GetVlan()
	case c.GetPort() > 0 && c.GetKind() != modelv1.ChangeKind_CHANGE_KIND_MIRROR && c.GetKind() != modelv1.ChangeKind_CHANGE_KIND_LAG:
		return 1, c.GetPort()
	}
	return 2, 0
}

// changes lists what differs between the reading and the desired state.
func (t *Target) changes(st *state, dn *modelv1.SwitchConfig) []*modelv1.Change {
	current := st.config()
	own := st.ownVLANs()
	var out []*modelv1.Change
	for _, c := range diff.Switch(current, dn) {
		switch {
		case c.GetKind() == modelv1.ChangeKind_CHANGE_KIND_PORT_NAME:
			continue // names live in the bridge only
		case c.GetKind() == vlanDelete && (c.GetVlan() == defaultVLAN || own[int(c.GetVlan())]):
			continue // the device uses the VLAN itself, UniFi does not know that
		}
		out = append(out, c)
	}
	sc := scopeOf(out)
	// A VLAN that exists only because a port has it as PVID goes away with that port. Make it permanent.
	exists := st.vlans()
	for _, v := range dn.GetVlans() {
		id := int(v.GetId())
		if exists[id] && st.static[id] == nil && id != defaultVLAN && !own[id] && !sc[key{vlanCreate, v.GetId()}] {
			sc[key{vlanCreate, v.GetId()}] = true
			out = append(out, &modelv1.Change{Kind: vlanCreate, Vlan: v.GetId(), Field: "vlan", NewValue: strconv.Itoa(id)})
		}
	}
	// The driver makes the texts of the membership changes itself. It also adds a change when only settings differ.
	for n, pc := range desiredPorts(dn) {
		if t.protected[n] || st.ports[n-1].bridge == nil || !managed(pc) {
			continue
		}
		oldValue, newValue := membershipTexts(st, n, pc)
		i := slices.IndexFunc(out, func(c *modelv1.Change) bool { return c.GetKind() == portVLANs && c.GetPort() == n })
		switch {
		case i >= 0:
			out[i].OldValue, out[i].NewValue = oldValue, newValue
		case oldValue != newValue:
			out = append(out, &modelv1.Change{Kind: portVLANs, Port: n, Field: "membership", OldValue: oldValue, NewValue: newValue})
		}
	}
	slices.SortStableFunc(out, func(a, b *modelv1.Change) int {
		ra, na := rank(a)
		rb, nb := rank(b)
		return cmp.Or(ra-rb, cmp.Compare(na, nb))
	})
	return out
}

// PlanPorts compares the current state with desired and lists the changes. It does not write.
// Changes that the driver refuses stay in the plan and Apply reports them. Changes of protected ports get the tag
// "protected-port".
func (t *Target) PlanPorts(ctx context.Context, unit int32, desired *modelv1.SwitchConfig) (*modelv1.SwitchPlan, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	unlock, err := t.lock(ctx)
	if err != nil {
		return nil, t.wrap("plan", err)
	}
	defer unlock()
	if desired == nil {
		desired = &modelv1.SwitchConfig{}
	}
	if err := checkPorts(desired, len(t.keys)); err != nil {
		return nil, t.wrap("plan", err)
	}
	if err := checkDesired(desired); err != nil {
		return nil, fmt.Errorf("mikrotik: plan: %w", &driver.RefusedError{Reason: err.Error()})
	}
	st, err := t.read(ctx)
	if err != nil {
		return nil, t.wrap("plan", err)
	}
	dn := normalize(desired, st.config())
	changes := t.changes(st, dn)
	b := buildSteps(st, dn, scopeOf(changes), t.protected)
	for _, c := range changes {
		if k, ok := keyOf(c); ok && b.refused[k].protected {
			c.Tags = append(c.Tags, tagProtected)
		}
	}
	raw, err := protojson.Marshal(dn)
	if err != nil {
		return nil, t.wrap("plan", err)
	}
	op, err := json.Marshal(opaque{Version: 1, MAC: t.mac, Bridge: t.bridge, Ports: t.keys, Desired: raw})
	if err != nil {
		return nil, t.wrap("plan", err)
	}
	return &modelv1.SwitchPlan{Changes: changes, Opaque: op}, nil
}

// checkPlan returns the desired state of a plan that this target made for this device.
func (t *Target) checkPlan(ctx context.Context, plan *modelv1.SwitchPlan) (*modelv1.SwitchConfig, error) {
	var op opaque
	if err := json.Unmarshal(plan.GetOpaque(), &op); err != nil || op.Version != 1 {
		return nil, errors.New("the plan has no mikrotik state; plan it with this driver again")
	}
	var ifs []ifaceRecord
	if err := t.c.get(ctx, menuInterface, ifaceProperties, &ifs); err != nil {
		return nil, err
	}
	ethers := etherInterfaces(ifs)
	if len(ethers) == 0 {
		return nil, errors.New("the device has no ethernet interface")
	}
	mac, err := t.baseMAC(ctx, ethers[0])
	if err != nil {
		return nil, err
	}
	switch {
	case op.MAC != t.mac || mac != t.mac:
		return nil, fmt.Errorf("the plan is for the device %s, the device that answers is %s", op.MAC, mac)
	case op.Bridge != t.bridge || !slices.Equal(op.Ports, t.keys):
		return nil, errors.New("the bridge or the port list changed since the plan was made; plan again")
	}
	desired := &modelv1.SwitchConfig{}
	if err := protojson.Unmarshal(op.Desired, desired); err != nil {
		return nil, fmt.Errorf("the plan state is not readable: %w", err)
	}
	if err := cmp.Or(checkPorts(desired, len(t.keys)), checkDesired(desired)); err != nil {
		return nil, fmt.Errorf("the plan state: %w", err)
	}
	return desired, nil
}

// unsupported returns why the driver cannot try this change, or "".
func (t *Target) unsupported(c *modelv1.Change) string {
	k, ok := keyOf(c)
	switch {
	case !ok:
		return fmt.Sprintf("change kind %s is not supported by this driver", c.GetKind())
	case slices.Contains(c.GetTags(), tagProtected):
		return "refused: the change touches a protected port"
	case (k.kind == vlanCreate || k.kind == vlanDelete) && (k.n < 1 || k.n > maxVLAN):
		return fmt.Sprintf("VLAN %d is not in the range 1 to %d", k.n, maxVLAN)
	case k.kind != vlanCreate && k.kind != vlanDelete && (k.n < 1 || int(k.n) > len(t.keys)):
		return fmt.Sprintf("port %d does not exist on this switch", k.n)
	}
	return ""
}

// ApplyPorts writes the plan in a safe order: create VLANs, add names to VLAN table entries, bridge ports, remove
// names from entries, enable and disable, delete VLANs. It reads the device first and skips what is already in place,
// so applying a plan twice writes nothing the second time. It reads the VLAN table again before each write to it. At
// the end it reads the device again and reports a change as failed when it is not in effect. A failed write does not
// stop the writes that do not depend on it.
func (t *Target) ApplyPorts(ctx context.Context, unit int32, plan *modelv1.SwitchPlan) (*modelv1.ApplyResult, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	changes := plan.GetChanges()
	res := &modelv1.ApplyResult{}
	if len(changes) == 0 {
		return res, nil
	}
	failAll := func(err error) (*modelv1.ApplyResult, error) {
		for i := range changes {
			res.Results = append(res.Results, &modelv1.ChangeResult{ChangeIndex: int32(i), Error: t.c.clean(err.Error())})
		}
		return res, nil
	}
	unlock, err := t.lock(ctx)
	if err != nil {
		return failAll(err)
	}
	defer unlock()
	desired, err := t.checkPlan(ctx, plan)
	if err != nil {
		return failAll(err)
	}
	sc := scope{}
	for _, c := range changes {
		if t.unsupported(c) == "" {
			k, _ := keyOf(c)
			sc[k] = true
		}
	}
	st, err := t.read(ctx)
	if err != nil {
		return failAll(fmt.Errorf("read the device: %w", err))
	}

	b := buildSteps(st, desired, sc, t.protected)
	failures := map[key]error{}
	for _, s := range b.steps {
		var serr error
		busy := slices.IndexFunc(s.needs, func(k key) bool { return failures[k] != nil })
		switch {
		case ctx.Err() != nil:
			serr = fmt.Errorf("%s: skipped: %w", s.desc, ctx.Err())
		case busy >= 0:
			serr = fmt.Errorf("%s: skipped, an earlier step failed: %w", s.desc, failures[s.needs[busy]])
		default:
			now, req, err := st, &s.req, error(nil)
			if s.vlan != 0 {
				now, req, err = t.recompute(ctx, st, desired, sc, s, failures, b.refused)
			}
			if err == nil && req != nil {
				err = t.write(ctx, now, *req)
			}
			if err != nil {
				serr = fmt.Errorf("%s: %w", s.desc, err)
			}
		}
		if serr == nil {
			continue
		}
		for _, k := range s.keys {
			if failures[k] == nil {
				failures[k] = serr
			}
		}
	}

	pending, verr := t.verify(ctx, desired, sc, failures, b.refused)
	for i, c := range changes {
		k, _ := keyOf(c)
		msg := t.unsupported(c)
		switch {
		case msg != "":
		case b.refused[k].why != "":
			msg = "refused: " + b.refused[k].why
		case failures[k] != nil:
			msg = failures[k].Error()
		case verr != nil:
			msg = "could not verify: " + verr.Error()
		case pending[k]:
			msg = "not in effect after apply (verification failed)"
		}
		res.Results = append(res.Results, &modelv1.ChangeResult{ChangeIndex: int32(i), Ok: msg == "", Error: t.c.clean(msg)})
	}
	return res, nil
}

// verify reads the device again and returns the keys that are not in effect. It also runs when ctx is done,
// because writes can be on the device. A second read after a short wait gives the device time to settle.
func (t *Target) verify(ctx context.Context, desired *modelv1.SwitchConfig, sc scope,
	failures map[key]error, refused map[key]refusal,
) (scope, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*t.c.timeout+verifyWait)
	defer cancel()
	for again := true; ; again = false {
		st, err := t.read(ctx)
		if err != nil {
			return nil, err
		}
		pending := pendingKeys(st, desired, sc, t.protected)
		left := slices.ContainsFunc(slices.Collect(maps.Keys(pending)), func(k key) bool {
			return failures[k] == nil && refused[k].why == ""
		})
		if !left || !again {
			return pending, nil
		}
		select {
		case <-ctx.Done():
			return pending, nil
		case <-time.After(verifyWait):
		}
	}
}

// pendingKeys are the changes that still need a write or whose result the reading does not show.
func pendingKeys(st *state, desired *modelv1.SwitchConfig, sc scope, prot map[int32]bool) scope {
	pending := scope{}
	for _, s := range buildSteps(st, desired, sc, prot).steps {
		for _, k := range s.keys {
			pending[k] = true
		}
	}
	// A change can need no write and still not be in effect, for example a membership from a dynamic entry.
	ports, vlans := desiredPorts(desired), st.vlans()
	for k := range sc {
		switch k.kind {
		case vlanDelete:
			pending[k] = pending[k] || vlans[int(k.n)]
		case portPVID:
			p, pc := st.ports[k.n-1], ports[k.n]
			pending[k] = pending[k] || (p.bridge != nil && pc != nil && pc.Pvid != nil && p.bridge.pvid != int(pc.GetPvid()))
		case portVLANs:
			if pc := ports[k.n]; pc != nil && managed(pc) {
				tagged, untagged := st.membership(st.ports[k.n-1].Name)
				pending[k] = pending[k] || !slices.Equal(tagged.sorted(), setOf(pc.GetTagged()).sorted()) ||
					!slices.Equal(untagged.sorted(), setOf(pc.GetUntagged()).sorted())
			}
		}
	}
	maps.DeleteFunc(pending, func(_ key, p bool) bool { return !p })
	return pending
}
