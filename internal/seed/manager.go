// SPDX-License-Identifier: BSD-2-Clause

// Package seed copies the port config of an adopted switch into the UniFi controller before the first push, so that the
// first push changes nothing or only little on the device.
//
// Nothing is written without Apply, with the digest of the plan that an admin saw. The writes are new VLAN-only networks
// and the port overrides of the one device. An existing network is never changed, and nothing is rolled back. The
// mapping is in mapping.go.
package seed

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/dusansimic/unibridge/internal/core"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	"github.com/dusansimic/unibridge/internal/store"
	"github.com/dusansimic/unibridge/internal/unifiapi"
)

var (
	// ErrStale means that the plan of the admin is not the current one. Nothing was written.
	ErrStale = errors.New("the plan is not current any more, make a new plan")
	// ErrNothing means that the plan has no write.
	ErrNothing = errors.New("there is nothing to write")
)

const (
	// storeTimeout limits the store calls of the record. They do not end with a request.
	storeTimeout = 5 * time.Second
	// settleTime is a wait after new networks. UniFi changes the ports of all devices then: it excludes the new network
	// from each port that has a custom list (measured on 10.6.109 and 11.1.61: 0.1 s after the answer). A port write
	// must not meet that change, because each of the two replaces all overrides of the device.
	settleTime = 3 * time.Second
)

// Connection is the connection to the controller API. controller.Manager implements it.
type Connection interface {
	// Client returns a client and the etag of the connection.
	Client(ctx context.Context) (*unifiapi.Client, string, error)
}

// Engine is the part of core.Engine that the manager uses.
type Engine interface {
	BeforeFirstPush(ctx context.Context, unitID string, fn func(context.Context, core.SeedUnit) error) error
	Publish(ev store.Event)
}

// Options configures a Manager.
type Options struct {
	Store      store.SeedStore
	Connection Connection
	Engine     Engine
	Logger     *slog.Logger
}

// Manager makes, applies and lists seeds.
type Manager struct {
	o    Options
	wait func(context.Context, time.Duration) error // a test replaces it
}

func wait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// New returns a Manager.
func New(o Options) *Manager {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	return &Manager{o: o, wait: wait}
}

// Load marks the seeds that ran when unibridge stopped. A problem is only logged: it must not stop unibridge.
func (m *Manager) Load(ctx context.Context) {
	m.interrupt(ctx, "")
}

// interrupt ends the records of the unit (all units: "") that say "running" although no seed runs. For one unit, call it
// only inside BeforeFirstPush: then no other seed of the unit runs, and such a record is one that could not be saved.
func (m *Manager) interrupt(ctx context.Context, unitID string) {
	rows, err := m.o.Store.ListRunningSeeds(ctx)
	if err != nil {
		m.o.Logger.Warn("reading the unfinished seeds failed", "error", err)
		return
	}
	for _, row := range rows {
		if unitID != "" && row.UnitID != unitID {
			continue
		}
		skipRest(row.Writes) // a write that was sent is "unknown" already
		row.Status, row.FinishedAt = store.SeedInterrupted, time.Now()
		row.Error = "the result of the seed is not known, for example because unibridge stopped; check the config in UniFi"
		if err := m.o.Store.UpdateSeed(ctx, row); err != nil {
			m.o.Logger.Warn("saving an interrupted seed failed", "seed_id", row.ID, "error", err)
		}
	}
}

// built is a plan with what its writes need.
type built struct {
	plan     *plan
	api      *adminv1.SeedPlan
	client   *unifiapi.Client
	deviceID string
	networks []unifiapi.Network // of the site, before the writes
}

// build reads both sides and makes the plan. It writes nothing.
func (m *Manager) build(ctx context.Context, unit core.SeedUnit, create []int32) (*built, error) {
	m.interrupt(ctx, unit.ID)
	client, etag, err := m.o.Connection.Client(ctx)
	if err != nil {
		return nil, err
	}
	device, err := client.Device(ctx, unit.MAC)
	if err != nil {
		return nil, err
	}
	networks, err := client.Networks(ctx)
	if err != nil {
		return nil, err
	}
	p, err := makePlan(input{unit: unit, networks: networks, overrides: device.Overrides, create: create})
	if err != nil {
		return nil, err
	}
	b := &built{plan: p, client: client, deviceID: device.ID, networks: networks, api: &adminv1.SeedPlan{
		UnitId: unit.ID, ControllerUrl: client.URL(), Site: client.Site(), DeviceName: device.Name,
		MissingVlans: p.missing, Changes: p.changes, Writes: p.writes, Skipped: p.skipped, Notes: p.notes,
		FirstPushHeld: unit.HoldsFirstPush,
	}}
	if b.api.Digest, err = digest(etag, device.ID, p, b.api); err != nil {
		return nil, fmt.Errorf("seed: %w", err)
	}
	return b, nil
}

// digest identifies all that the admin sees and all that the seed writes. api has no digest yet.
func digest(etag, deviceID string, p *plan, api *adminv1.SeedPlan) (string, error) {
	shown, err := proto.MarshalOptions{Deterministic: true}.Marshal(api)
	if err != nil {
		return "", err
	}
	type port struct{ Before, After unifiapi.Override }
	ports := make([]port, 0, len(p.ports))
	for _, w := range p.ports {
		ports = append(ports, port{w.before, w.apply(w.before)})
	}
	b, err := json.Marshal(struct {
		Connection, Device string
		Shown              []byte
		Ports              []port
	}{etag, deviceID, shown, ports})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// Plan returns what a seed of the unit writes. createVLANs are the missing VLANs that get a new network.
func (m *Manager) Plan(ctx context.Context, unitID string, createVLANs []int32) (*adminv1.SeedPlan, error) {
	var out *adminv1.SeedPlan
	err := m.o.Engine.BeforeFirstPush(ctx, unitID, func(ctx context.Context, unit core.SeedUnit) error {
		b, err := m.build(ctx, unit, createVLANs)
		if err == nil {
			out = b.api
		}
		return err
	})
	return out, err
}

// Apply makes the plan again and writes it, only when it has the given digest. An error means that nothing was written.
// A write that fails shows in the returned seed.
func (m *Manager) Apply(ctx context.Context, unitID string, createVLANs []int32, digest, user string) (*adminv1.Seed, error) {
	var out *adminv1.Seed
	err := m.o.Engine.BeforeFirstPush(ctx, unitID, func(ctx context.Context, unit core.SeedUnit) error {
		b, err := m.build(ctx, unit, createVLANs)
		switch {
		case err != nil:
			return err
		case b.api.GetDigest() != digest:
			return ErrStale
		case len(b.plan.writes) == 0:
			return ErrNothing
		}
		out, err = m.write(ctx, unit, b, user)
		return err
	})
	return out, err
}

// sameNetworks reports whether the networks of the site are the ones of the plan and the created ones. A name does not
// matter. Another network would be on ports with a custom list, or a port would lose its network, and no admin saw that.
func sameNetworks(now, planned []unifiapi.Network, created map[string]string) bool {
	type network struct {
		purpose string
		tagged  bool
		vlan    unifiapi.VLANID
	}
	index := func(in []unifiapi.Network) map[string]network {
		out := map[string]network{}
		for _, n := range in {
			out[n.ID] = network{n.Purpose, n.VLANEnabled, n.VLAN}
		}
		return out
	}
	got := index(now)
	for _, id := range created {
		if _, ok := got[id]; !ok {
			return false
		}
		delete(got, id)
	}
	return maps.Equal(got, index(planned))
}

// run is a seed that writes.
type run struct {
	m       *Manager
	unit    core.SeedUnit
	request context.Context // its end stops only the steps before the first write
	record  store.Seed
	started bool // a write was sent
}

// write records the seed, writes it and records the result. An error means that nothing was written.
func (m *Manager) write(ctx context.Context, unit core.SeedUnit, b *built, user string) (*adminv1.Seed, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("seed: %w", err)
	}
	r := &run{m: m, unit: unit, request: ctx}
	row := store.Seed{UnitID: unit.ID, Status: store.SeedRunning, CreatedBy: user, Changes: b.plan.changes}
	for _, w := range b.plan.writes {
		row.Writes = append(row.Writes, proto.CloneOf(w))
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancel()
	var err error
	if r.record, err = m.o.Store.CreateSeed(sctx, row); err != nil { // before the first write
		return nil, fmt.Errorf("seed: %w", err)
	}
	r.finish(r.writeAll(b))
	return toAPI(r.record), nil
}

// writeAll creates the networks one at a time, and then writes all port overrides in one request. It stops at the first
// error.
func (r *run) writeAll(b *built) error {
	ids := map[string]string{} // placeholder -> id of a new network
	for i, n := range b.plan.creates {
		err := r.send([]int{i}, func(ctx context.Context) []error {
			made, err := b.client.CreateNetwork(ctx, n.name, n.vlan)
			if err == nil {
				ids[fmt.Sprintf("%s%d", newNetworkID, n.vlan)] = made.ID
			}
			return []error{err}
		})
		if err != nil {
			return fmt.Errorf("creating the network for VLAN %d failed: %w", n.vlan, err)
		}
	}
	if len(b.plan.ports) == 0 {
		return nil
	}

	// A fresh read directly before the write.
	ctx := r.request
	if r.started {
		var err error
		if ctx, err = r.unit.Write(); err != nil {
			return err
		}
		if err := r.m.wait(ctx, settleTime); err != nil {
			return fmt.Errorf("waiting for UniFi after the new networks failed, so no port is written: %w", err)
		}
	}
	networks, err := b.client.Networks(ctx)
	if err != nil {
		return fmt.Errorf("reading the networks again failed, so no port is written: %w", err)
	}
	device, err := b.client.Device(ctx, r.unit.MAC)
	switch {
	case err != nil:
		return fmt.Errorf("reading the device again failed, so no port is written: %w", err)
	case device.ID != b.deviceID:
		return errors.New("the device in UniFi is another one now, so no port is written")
	case !sameNetworks(networks, b.networks, ids):
		return errors.New("someone changed the networks in UniFi, so no port is written")
	}
	if port, changed := changedPort(device.Overrides, b.plan.ports, ids); changed {
		return fmt.Errorf("someone changed port %d in UniFi, so no port is written", port)
	}
	ports := make([]portWrite, len(b.plan.ports))
	indexes := make([]int, len(ports))
	for i, w := range b.plan.ports {
		ports[i], indexes[i] = w.withIDs(ids), len(b.plan.creates)+i
	}
	sent := merge(device.Overrides, ports)
	var others []int32
	err = r.send(indexes, func(ctx context.Context) []error {
		out := make([]error, len(ports))
		fail := func(err error) []error {
			for i := range out {
				out[i] = err
			}
			return out
		}
		if err := b.client.SetPortOverrides(ctx, device.ID, sent); err != nil {
			return fail(err)
		}
		// The console can change values without an error, and after new networks also a little later.
		if len(ids) > 0 {
			if err := r.m.wait(ctx, settleTime); err != nil {
				return fail(fmt.Errorf("%w: it was sent, but the time limit ended before the check: %w", unifiapi.ErrNoAnswer, err))
			}
		}
		got, err := b.client.Device(ctx, r.unit.MAC)
		if err != nil {
			return fail(fmt.Errorf("%w: it was sent, but reading it back failed: %w", unifiapi.ErrNoAnswer, err))
		}
		var written map[int32]bool
		written, others = lost(sent, got.Overrides, ports)
		for i, w := range ports {
			if written[w.unifiPort] {
				out[i] = unifiapi.ErrNotStored
			}
		}
		return out
	})
	switch {
	case err != nil:
		return fmt.Errorf("writing the ports failed: %w", err)
	case len(others) > 0:
		return fmt.Errorf("%w: the override of port %d, which unibridge did not change, is different now", unifiapi.ErrNotStored, others[0])
	}
	return nil
}

// send is the only place that writes. fn does one request and returns the result of each of the given writes. The record
// says "unknown" before the request starts, so that a stop of unibridge leaves a true record.
func (r *run) send(indexes []int, fn func(context.Context) []error) error {
	if !r.started {
		if err := r.request.Err(); err != nil {
			return fmt.Errorf("the request ended before the first write: %w", err)
		}
	}
	ctx, err := r.unit.Write()
	if err != nil {
		return err
	}
	set := func(i int, status adminv1.SeedWriteStatus, text string) {
		r.record.Writes[indexes[i]].Status, r.record.Writes[indexes[i]].Error = status, text
	}
	for i := range indexes {
		set(i, adminv1.SeedWriteStatus_SEED_WRITE_STATUS_UNKNOWN, "")
	}
	if err := r.save(); err != nil {
		for i := range indexes {
			set(i, adminv1.SeedWriteStatus_SEED_WRITE_STATUS_UNSPECIFIED, "")
		}
		return fmt.Errorf("saving the record failed, so nothing more is sent: %w", err)
	}
	r.started = true
	var first error
	for i, err := range fn(ctx) {
		switch {
		case err == nil:
			set(i, adminv1.SeedWriteStatus_SEED_WRITE_STATUS_DONE, "")
			continue
		case errors.Is(err, unifiapi.ErrNoAnswer):
			set(i, adminv1.SeedWriteStatus_SEED_WRITE_STATUS_UNKNOWN, err.Error())
		default:
			set(i, adminv1.SeedWriteStatus_SEED_WRITE_STATUS_FAILED, err.Error())
		}
		first = cmp.Or(first, err)
	}
	// Each result is saved directly. After an error the final save has it too.
	if err := r.save(); err != nil {
		r.m.o.Logger.Warn("saving the result of a seed write failed", "seed_id", r.record.ID, "error", err)
	}
	return first
}

func (r *run) save(evs ...*store.Event) error {
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()
	return r.m.o.Store.UpdateSeed(ctx, r.record, evs...)
}

// finish records the end of the seed with its event. err is why it stopped, nil when all writes are done.
func (r *run) finish(err error) {
	skipRest(r.record.Writes)
	r.record.Status, r.record.FinishedAt = store.SeedApplied, time.Now().Truncate(time.Millisecond) // as the store keeps it
	kind, did := core.EventSeedApplied, "applied"
	if err != nil {
		r.record.Status, r.record.Error = store.SeedFailed, err.Error()
		kind, did = core.EventSeedFailed, "failed"
	}
	count := map[adminv1.SeedWriteStatus]int{}
	for _, w := range r.record.Writes {
		count[w.GetStatus()]++
	}
	done, total := count[adminv1.SeedWriteStatus_SEED_WRITE_STATUS_DONE], len(r.record.Writes)
	// All users can read events: no name of a network and no error text.
	ev := &store.Event{
		UnitID: r.record.UnitID, Kind: kind,
		Message: fmt.Sprintf("seed of the UniFi config %s: %d of %d writes done, by %s", did, done, total, r.record.CreatedBy),
		Data: map[string]any{
			"seed_id": r.record.ID, "by": r.record.CreatedBy, "writes": total, "done": done,
			"failed":  count[adminv1.SeedWriteStatus_SEED_WRITE_STATUS_FAILED],
			"unknown": count[adminv1.SeedWriteStatus_SEED_WRITE_STATUS_UNKNOWN],
			"skipped": count[adminv1.SeedWriteStatus_SEED_WRITE_STATUS_SKIPPED],
		},
	}
	if err := r.save(ev); err != nil {
		r.m.o.Logger.Error("the result of a seed is not saved", "seed_id", r.record.ID, "unit", r.record.UnitID,
			"status", r.record.Status, "done", done, "writes", total, "error", err)
		return
	}
	r.m.o.Engine.Publish(*ev)
}

// skipRest marks the writes that were never sent.
func skipRest(writes []*adminv1.SeedWrite) {
	for _, w := range writes {
		if w.GetStatus() == adminv1.SeedWriteStatus_SEED_WRITE_STATUS_UNSPECIFIED {
			w.Status = adminv1.SeedWriteStatus_SEED_WRITE_STATUS_SKIPPED
		}
	}
}

var statusToAPI = map[store.SeedStatus]adminv1.SeedStatus{
	store.SeedRunning:     adminv1.SeedStatus_SEED_STATUS_RUNNING,
	store.SeedApplied:     adminv1.SeedStatus_SEED_STATUS_APPLIED,
	store.SeedFailed:      adminv1.SeedStatus_SEED_STATUS_FAILED,
	store.SeedInterrupted: adminv1.SeedStatus_SEED_STATUS_INTERRUPTED,
}

func toAPI(s store.Seed) *adminv1.Seed {
	out := &adminv1.Seed{
		Id: s.ID, UnitId: s.UnitID, Status: statusToAPI[s.Status], Writes: slices.Clone(s.Writes), Error: s.Error,
		CreatedBy: s.CreatedBy, CreatedAt: timestamppb.New(s.CreatedAt),
	}
	if !s.FinishedAt.IsZero() {
		out.FinishedAt = timestamppb.New(s.FinishedAt)
	}
	return out
}

// List returns the seeds of a unit, the newest first.
func (m *Manager) List(ctx context.Context, unitID string) ([]*adminv1.Seed, error) {
	rows, err := m.o.Store.ListSeeds(ctx, unitID)
	if err != nil {
		return nil, fmt.Errorf("seed: %w", err)
	}
	out := make([]*adminv1.Seed, 0, len(rows))
	for _, row := range rows {
		out = append(out, toAPI(row))
	}
	return out, nil
}
