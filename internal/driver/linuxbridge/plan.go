// SPDX-License-Identifier: BSD-2-Clause

package linuxbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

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
	Target  string          `json:"target"`
	Desired json.RawMessage `json:"desired"`
}

// identity names the device that a plan is for.
func (t *Target) identity(st *bridgeState) string {
	return t.bridge + " " + t.mac(st) + " " + strings.Join(t.ports, ",")
}

// scope says which settings of a port a plan changes.
type scope struct{ membership, pvid, enable bool }

// scopeOf collects the settings to write. Changes that are tagged as protected are left out.
func scopeOf(changes []*modelv1.Change) map[int32]scope {
	out := map[int32]scope{}
	for _, c := range changes {
		if slices.Contains(c.GetTags(), tagProtected) {
			continue
		}
		s := out[c.GetPort()]
		switch c.GetKind() {
		case modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP:
			s.membership = true
		case modelv1.ChangeKind_CHANGE_KIND_PORT_PVID:
			s.pvid = true
		case modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE:
			s.enable = true
		default:
			continue
		}
		out[c.GetPort()] = s
	}
	return out
}

func desiredPorts(cfg *modelv1.SwitchConfig) map[int32]*modelv1.PortConfig {
	out := map[int32]*modelv1.PortConfig{}
	for _, pc := range cfg.GetPorts() {
		out[pc.GetIndex()] = pc
	}
	return out
}

// expandTagAll returns a copy of desired where "allow all" ports list every VLAN as tagged.
// The safety gate reads "T:*" as every VLAN, so it would not see that such a port loses the
// management VLAN.
func expandTagAll(desired, current *modelv1.SwitchConfig) *modelv1.SwitchConfig {
	out := proto.Clone(desired).(*modelv1.SwitchConfig)
	table := out.GetVlans()
	if len(table) == 0 {
		table = current.GetVlans()
	}
	for _, pc := range out.GetPorts() {
		if !pc.GetTagAll() {
			continue
		}
		if len(out.GetVlans())+len(pc.GetUntagged())+len(pc.GetTagged()) == 0 {
			// A push without VLANs says nothing about the native VLAN. It must not remove it.
			pc.TagAll = false
			continue
		}
		for _, v := range table {
			if !slices.Contains(pc.Untagged, v.GetId()) && !slices.Contains(pc.Tagged, v.GetId()) {
				pc.Tagged = append(pc.Tagged, v.GetId())
			}
		}
		slices.Sort(pc.Tagged)
		pc.TagAll = false
	}
	return out
}

// validate checks the values that can never work.
func (t *Target) validate(desired *modelv1.SwitchConfig) error {
	checkID := func(id int32) error {
		if id < 1 || id > maxVLANID {
			return fmt.Errorf("VLAN %d is out of range (1 to %d)", id, maxVLANID)
		}
		return nil
	}
	for _, v := range desired.GetVlans() {
		if err := checkID(v.GetId()); err != nil {
			return err
		}
	}
	for _, pc := range desired.GetPorts() {
		n := pc.GetIndex()
		if n < 1 || int(n) > len(t.ports) {
			return fmt.Errorf("port %d does not exist on this bridge", n)
		}
		ids := slices.Concat(pc.GetUntagged(), pc.GetTagged())
		if pc.Pvid != nil {
			ids = append(ids, pc.GetPvid())
		}
		if pc.GetNoVlan() && len(ids) > 0 {
			return fmt.Errorf("port %d has both no_vlan and the VLANs %v", n, ids)
		}
		for _, id := range ids {
			if err := checkID(id); err != nil {
				return fmt.Errorf("port %d: %w", n, err)
			}
		}
		for _, id := range pc.GetTagged() {
			if slices.Contains(pc.GetUntagged(), id) {
				return fmt.Errorf("port %d is both tagged and untagged in VLAN %d", n, id)
			}
		}
	}
	return nil
}

// desiredPVID returns the PVID that des asks for. A port with tagged VLANs only (UniFi: native
// network "none") or with no VLAN must have no PVID, or untagged frames would still get into a
// VLAN: id is 0 then.
func desiredPVID(des *modelv1.PortConfig) (id int32, managed bool) {
	if des.GetPvid() != 0 {
		return des.GetPvid(), true
	}
	return 0, des.GetNoVlan() || len(des.GetUntagged()) == 0 && len(des.GetTagged()) > 0
}

// wantVLANs returns the VLANs of a port after a plan that changes what s names.
func wantVLANs(cur map[int32]vlanFlags, des *modelv1.PortConfig, s scope) (map[int32]vlanFlags, error) {
	want := maps.Clone(cur)
	if want == nil {
		want = map[int32]vlanFlags{}
	}
	if s.membership {
		// The diff never lists a change for an empty membership without no_vlan: it means "not managed".
		if !des.GetNoVlan() && len(des.GetUntagged())+len(des.GetTagged()) == 0 {
			return nil, errors.New("the plan has no VLAN membership for the port")
		}
		clear(want)
		for _, id := range des.GetUntagged() {
			want[id] = vlanFlags{untagged: true}
		}
		for _, id := range des.GetTagged() {
			want[id] = vlanFlags{}
		}
		// The port keeps its PVID while it keeps that VLAN.
		if id := pvidOf(cur); id != 0 {
			if f, ok := want[id]; ok {
				f.pvid = true
				want[id] = f
			}
		}
	}
	if s.pvid {
		pvid, managed := desiredPVID(des)
		if !managed {
			return nil, errors.New("the plan has no PVID for the port")
		}
		if _, ok := want[pvid]; !ok && pvid != 0 {
			return nil, pvidNotCarried(pvid)
		}
		for id, f := range want {
			f.pvid = id == pvid
			want[id] = f
		}
	}
	return want, nil
}

func pvidNotCarried(id int32) error {
	return fmt.Errorf("the PVID is VLAN %d, which the port would not carry", id)
}

// PlanPorts compares the bridge with desired and lists the changes. It does not write to the
// bridge. Changes of protected ports get the tag "protected-port" and are refused by Apply.
func (t *Target) PlanPorts(ctx context.Context, unit int32, desired *modelv1.SwitchConfig) (*modelv1.SwitchPlan, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	unlock, err := t.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	st, err := t.readState(ctx)
	if err != nil {
		return nil, fmt.Errorf("linux-bridge plan: %w", err)
	}
	if desired == nil {
		desired = &modelv1.SwitchConfig{}
	}
	current := t.config(st)
	dn := expandTagAll(desired, current)
	for _, pc := range dn.GetPorts() {
		if n := pc.GetIndex(); n < 1 || int(n) > len(t.ports) {
			// Not a refusal: the port map of unibridge does not agree with the option ports. The push must wait for the fix.
			return nil, fmt.Errorf("linux-bridge plan: port %d does not exist on this bridge", n)
		}
	}
	if err := t.validate(dn); err != nil {
		return nil, fmt.Errorf("linux-bridge plan: %w", &driver.RefusedError{Reason: err.Error()})
	}
	changes := diff.Switch(current, dn)
	ports := desiredPorts(dn)
	// The diff does not know "no PVID". A change of its own lets the gate see that the management VLAN is lost.
	for i := range t.ports {
		n := int32(i + 1)
		old := pvidOf(t.port(st, n).vlans)
		if id, managed := desiredPVID(ports[n]); managed && id == 0 && old != 0 {
			changes = append(changes, &modelv1.Change{
				Kind: modelv1.ChangeKind_CHANGE_KIND_PORT_PVID, Port: n, Field: "pvid",
				OldValue: strconv.Itoa(int(old)), NewValue: "none",
			})
		}
	}

	sc := scopeOf(changes)
	written := map[int32]bool{} // VLANs on the ports that the driver may write, after the plan
	for i := range t.ports {
		n := int32(i + 1)
		pc := ports[n]
		want, err := wantVLANs(t.port(st, n).vlans, pc, sc[n])
		if err == nil && pc != nil && pc.Pvid != nil {
			if _, ok := want[pc.GetPvid()]; !ok {
				err = pvidNotCarried(pc.GetPvid())
			}
		}
		if err != nil {
			return nil, fmt.Errorf("linux-bridge plan: %w", &driver.RefusedError{Reason: fmt.Sprintf("port %d: %v", n, err)})
		}
		if !t.protected[n] {
			for id := range want {
				written[id] = true
			}
		}
	}
	changes = slices.DeleteFunc(changes, func(c *modelv1.Change) bool {
		switch c.GetKind() {
		case modelv1.ChangeKind_CHANGE_KIND_PORT_NAME:
			return true // names live in the bridge only
		case modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE:
			// Nothing would be written, and the change would come back with each push.
			return !written[c.GetVlan()]
		case modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE:
			// Only a protected port or one that UniFi does not manage carries it: that port keeps it.
			return !slices.ContainsFunc(t.managed(ports), func(n int32) bool { return carries(t.port(st, n), c.GetVlan()) })
		}
		return false
	})
	for _, c := range changes {
		protected := false
		switch c.GetKind() {
		case modelv1.ChangeKind_CHANGE_KIND_PORT_PVID, modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP,
			modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE, modelv1.ChangeKind_CHANGE_KIND_PORT_SPEED:
			protected = t.protected[c.GetPort()]
		}
		if protected {
			c.Tags = append(c.Tags, tagProtected)
		}
	}
	// A port that already has what UniFi wants gets no change and no apply. Without this, the
	// state file would keep an older setting, and a restore would bring that back.
	if err := t.record(st, ports); err != nil {
		t.log.Error("saving the state file failed, a reboot can bring back older settings", "error", err)
	}
	raw, err := protojson.Marshal(dn)
	if err != nil {
		return nil, fmt.Errorf("linux-bridge plan: %w", err)
	}
	op, err := json.Marshal(opaque{Version: 1, Target: t.identity(st), Desired: raw})
	if err != nil {
		return nil, fmt.Errorf("linux-bridge plan: %w", err)
	}
	return &modelv1.SwitchPlan{Changes: changes, Opaque: op}, nil
}

// managed returns the ports of the desired config that the driver may write.
func (t *Target) managed(ports map[int32]*modelv1.PortConfig) []int32 {
	return slices.DeleteFunc(slices.Sorted(maps.Keys(ports)), func(n int32) bool { return t.protected[n] })
}

func carries(p *portState, vid int32) bool {
	_, ok := p.vlans[vid]
	return ok
}

// refusal says why a change is never written, or nil.
func (t *Target) refusal(c *modelv1.Change) error {
	n := c.GetPort()
	tagged := slices.Contains(c.GetTags(), tagProtected)
	protected := func(n int32) error { return fmt.Errorf("refused: port %d is protected", n) }
	switch c.GetKind() {
	case modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE, modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE:
		return nil // they write nothing: the membership changes do the work
	case modelv1.ChangeKind_CHANGE_KIND_PORT_PVID, modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP,
		modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE:
		if n < 1 || int(n) > len(t.ports) {
			return fmt.Errorf("port %d does not exist on this bridge", n)
		}
		if t.protected[n] || tagged {
			return protected(n)
		}
		return nil
	}
	if t.protected[n] || tagged {
		return protected(n)
	}
	return fmt.Errorf("change kind %s is not supported by this driver", c.GetKind())
}

// ApplyPorts writes the plan. A write goes only to a port that a PVID, membership or enable
// change names and that is not protected. It reads the bridge first and skips what is done, so
// applying a plan twice writes nothing the second time. A change is ok only when a second read
// shows it in effect.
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
		return failAll(errors.New("the plan has no linux-bridge state; plan it with this driver again"))
	}
	desired := &modelv1.SwitchConfig{}
	if err := protojson.Unmarshal(op.Desired, desired); err != nil {
		return failAll(fmt.Errorf("the plan state is not readable: %w", err))
	}
	if err := t.validate(desired); err != nil {
		return failAll(err)
	}
	st, err := t.readState(ctx)
	if err != nil {
		return failAll(fmt.Errorf("read bridge: %w", err))
	}
	if id := t.identity(st); op.Target != id {
		return failAll(fmt.Errorf("the plan is for the bridge %q, this target is %q", op.Target, id))
	}

	refused := make([]error, len(changes))
	var allowed []*modelv1.Change
	for i, c := range changes {
		if refused[i] = t.refusal(c); refused[i] == nil {
			allowed = append(allowed, c)
		}
	}
	ports := desiredPorts(desired)
	want := map[int32]portWant{}
	failed := map[int32]*portError{}
	sc := scopeOf(allowed)
	for n, s := range sc {
		pc, e, w := ports[n], &portError{}, portWant{}
		if s.membership || s.pvid {
			w.vlans, e.vlan = wantVLANs(t.port(st, n).vlans, pc, s)
		}
		if s.enable {
			if pc == nil || pc.Enabled == nil {
				e.enable = errors.New("the plan has no enable state for the port")
			} else {
				w.enabled = pc.Enabled
			}
		}
		want[n], failed[n] = w, e
	}
	t.write(ctx, st, want, failed)

	// Verify: a write without error is not proof.
	after, verr := t.readState(context.WithoutCancel(ctx))
	res := &modelv1.ApplyResult{}
	for i, c := range changes {
		err := refused[i]
		switch {
		case err != nil:
		case verr != nil:
			err = fmt.Errorf("could not verify: %w", verr)
		default:
			err = t.verify(after, c, ports, sc, failed)
		}
		cr := &modelv1.ChangeResult{ChangeIndex: int32(i), Ok: err == nil}
		if err != nil {
			cr.Error = err.Error()
		}
		res.Results = append(res.Results, cr)
	}
	if verr == nil {
		// The changes are in effect, so a failed save does not change the results.
		if err := t.record(after, ports); err != nil {
			t.log.Error("saving the state file failed, a reboot loses these changes", "error", err)
		}
	}
	return res, nil
}

// verify returns nil when the change c is in effect in st.
func (t *Target) verify(st *bridgeState, c *modelv1.Change, ports map[int32]*modelv1.PortConfig,
	sc map[int32]scope, failed map[int32]*portError,
) error {
	notInEffect := func(errs ...error) error {
		for _, err := range errs {
			if err != nil {
				return err
			}
		}
		return errors.New("not in effect after apply")
	}
	n, vid := c.GetPort(), c.GetVlan()
	switch c.GetKind() {
	case modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE:
		var errs []error
		for i := range t.ports {
			p := int32(i + 1)
			if carries(t.port(st, p), vid) {
				return nil
			}
			if e := failed[p]; e != nil && slices.Contains(slices.Concat(ports[p].GetUntagged(), ports[p].GetTagged()), vid) {
				errs = append(errs, e.vlan)
			}
		}
		return notInEffect(errs...)
	case modelv1.ChangeKind_CHANGE_KIND_VLAN_DELETE:
		for _, p := range t.managed(ports) {
			if !carries(t.port(st, p), vid) {
				continue
			}
			if !sc[p].membership {
				return fmt.Errorf("VLAN %d stays on port %d (%s), which this plan does not change", vid, p, t.ports[p-1])
			}
			return notInEffect(failed[p].vlan)
		}
		return nil
	}
	p, pc, e := t.port(st, n), ports[n], failed[n]
	switch c.GetKind() {
	case modelv1.ChangeKind_CHANGE_KIND_PORT_PVID:
		if id, managed := desiredPVID(pc); !managed || pvidOf(p.vlans) != id {
			return notInEffect(e.vlan)
		}
	case modelv1.ChangeKind_CHANGE_KIND_PORT_MEMBERSHIP:
		if !membershipMatches(p.vlans, pc) {
			return notInEffect(e.vlan)
		}
	case modelv1.ChangeKind_CHANGE_KIND_PORT_ENABLE:
		if pc == nil || pc.Enabled == nil || p.up != pc.GetEnabled() {
			return notInEffect(e.enable)
		}
	}
	return nil
}
