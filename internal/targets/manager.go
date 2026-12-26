// SPDX-License-Identifier: BSD-2-Clause

// Package targets owns the config of the targets. The database holds it. The targets of the config file are imported one
// time.
//
// A secret value is never in the spec of a target, in a response, an event, a log or an error. Stored values are sealed
// in their own column (see internal/secretbox).
package targets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	"oddparts.dev/unifi-emu/catalog"

	"github.com/dusansimic/unibridge/internal/config"
	"github.com/dusansimic/unibridge/internal/core"
	"github.com/dusansimic/unibridge/internal/driver"
	finform "github.com/dusansimic/unibridge/internal/frontend/inform"
	"github.com/dusansimic/unibridge/internal/gate"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	"github.com/dusansimic/unibridge/internal/secretbox"
	"github.com/dusansimic/unibridge/internal/store"
)

// ErrExists is returned by Create when a target with the name exists. A missing target and a wrong etag give
// store.ErrNotFound and store.ErrStale.
var ErrExists = errors.New("targets: a target with this name exists already")

// InvalidError is a spec that cannot be used. Its message has no secret value.
type InvalidError struct{ msg string }

func (e *InvalidError) Error() string { return e.msg }

// ConfirmError means that a write has safety changes and was not confirmed. Nothing was written.
type ConfirmError struct{ Changes []*adminv1.SafetyChange }

func (e *ConfirmError) Error() string {
	return "targets: the request has safety changes, send it again with confirmed = true"
}

// Runtime is the part of core.Engine that the manager uses.
type Runtime interface {
	ReplaceTarget(name string, next *config.Target, commit func() error) error
	// TargetProblem returns why a target does not run, nil when it runs.
	TargetProblem(name string) error
	// Publish sends a stored event to the subscribers.
	Publish(ev store.Event)
}

// Options configures a Manager.
type Options struct {
	Store store.Store
	Box   *secretbox.Box
	// Lookup resolves environment variables. Nil means os.LookupEnv.
	Lookup config.Lookup
	// AddSecrets masks values in the logs.
	AddSecrets func(...string)
	Logger     *slog.Logger
}

// Manager owns the target config.
type Manager struct {
	st         store.Store
	box        *secretbox.Box
	lookup     config.Lookup
	addSecrets func(...string)
	log        *slog.Logger

	// Set by Load and Start, before the first request.
	rt   Runtime
	file adminv1.FileTargets

	mu sync.Mutex // one write at a time
}

// New returns a Manager. Call Load and then Start before the other methods.
func New(o Options) *Manager {
	m := &Manager{st: o.Store, box: o.Box, lookup: o.Lookup, addSecrets: o.AddSecrets, log: o.Logger}
	if m.lookup == nil {
		m.lookup = os.LookupEnv
	}
	if m.addSecrets == nil {
		m.addSecrets = func(...string) {}
	}
	if m.log == nil {
		m.log = slog.Default()
	}
	return m
}

// entry is a stored target as it can be read now.
type entry struct {
	row     store.Target
	spec    *adminv1.TargetSpec // nil: the stored spec cannot be decoded
	specErr error
	values  map[string]string // the stored secret values; nil when they cannot be opened
	openErr error
	cfg     config.Target // with Problem when the target cannot be used; not set when spec is nil
}

// read decodes a row. It never fails: the entry says what is wrong.
func (m *Manager) read(row store.Target) entry {
	e := entry{row: row}
	e.values, e.openErr = m.open(row.Name, row.Secrets)
	e.spec, e.specErr = decodeSpec(row.Spec)
	if e.specErr != nil {
		return e
	}
	e.spec.Name = row.Name
	e.cfg = toConfig(draft{spec: e.spec, values: e.values}, m.lookup)
	if e.openErr != nil {
		e.cfg.Problem = e.openErr // it names the cause, the missing values are only the result
	}
	if e.cfg.Problem == nil {
		if err := config.ValidateTargets([]config.Target{e.cfg}); err != nil {
			e.cfg.Problem = trimTarget(err)
		}
	}
	return e
}

func secretsAAD(name string) string { return "unibridge.target/" + name }

// seal returns the stored form of the secret values, "" when there is none.
func (m *Manager) seal(name string, values map[string]string) (string, error) {
	if len(values) == 0 {
		return "", nil
	}
	b, err := json.Marshal(values)
	if err != nil {
		return "", errors.New("targets: cannot encode the secrets")
	}
	return m.box.Seal(secretsAAD(name), b)
}

func (m *Manager) open(name, sealed string) (map[string]string, error) {
	if sealed == "" {
		return map[string]string{}, nil
	}
	b, err := m.box.Open(secretsAAD(name), sealed)
	if err != nil {
		return nil, fmt.Errorf("%w; enter the secrets of the target again", err)
	}
	var out map[string]string
	if json.Unmarshal(b, &out) != nil {
		return nil, errors.New("targets: the stored secrets are damaged; enter the secrets of the target again")
	}
	return out, nil
}

// Load imports the targets of the config file when the database has no import yet, and returns the targets of the
// database. They are all managed: an error in one of them does not stop unibridge. file has its defaults.
//
// An import needs that all file targets can start. When one cannot, Load fails and imports nothing.
func (m *Manager) Load(ctx context.Context, file []config.Target) ([]config.Target, error) {
	imp, done, err := m.st.GetTargetImport(ctx)
	if err != nil {
		return nil, fmt.Errorf("targets: %w", err)
	}
	m.file = adminv1.FileTargets_FILE_TARGETS_NONE
	if len(file) > 0 {
		hash, err := fileHash(file)
		if err != nil {
			return nil, fmt.Errorf("targets: %w", err)
		}
		if done {
			m.warnIgnored(imp, hash)
		} else {
			if err := m.importFile(ctx, file, hash); err != nil {
				return nil, fmt.Errorf("targets: import: %w", err)
			}
			m.warnIgnored(store.TargetImport{At: time.Now(), FileHash: hash}, hash)
		}
	}

	rows, err := m.st.ListTargets(ctx)
	if err != nil {
		return nil, fmt.Errorf("targets: %w", err)
	}
	out := make([]config.Target, 0, len(rows))
	for _, row := range rows {
		e := m.read(row)
		if e.spec == nil {
			m.log.Error("a target in the database cannot be read and does not run", "target", row.Name, "error", e.specErr)
			continue
		}
		m.addSecrets(resolvedSecrets(&e.cfg, m.lookup)...)
		out = append(out, e.cfg)
	}
	return out, nil
}

func (m *Manager) warnIgnored(imp store.TargetImport, hash string) {
	m.file = adminv1.FileTargets_FILE_TARGETS_IGNORED
	msg := "the targets block of the config file is ignored: the targets are in the database. " +
		"Edit them in the admin UI and remove the block from the file"
	if imp.FileHash != hash {
		m.file = adminv1.FileTargets_FILE_TARGETS_IGNORED_CHANGED
		if imp.FileHash == "" {
			msg += ". The block was never imported, so it has no effect"
		} else {
			msg += ". The block is not the same as at the import, so the change in the file has no effect"
		}
	}
	m.log.Warn(msg, "in_database_since", imp.At.UTC().Format(time.RFC3339))
}

func (m *Manager) importFile(ctx context.Context, file []config.Target, hash string) error {
	for i := range file {
		t := &file[i]
		m.addSecrets(resolvedSecrets(t, m.lookup)...)
		if err := core.CheckTarget(t); err != nil {
			return fmt.Errorf("target %q: %w", t.Name, err)
		}
	}
	rows, names := make([]store.Target, len(file)), make([]string, len(file))
	for i := range file {
		d := fromFile(&file[i])
		spec, err := encodeSpec(d.spec)
		if err != nil {
			return err
		}
		sealed, err := m.seal(file[i].Name, d.values)
		if err != nil {
			return fmt.Errorf("target %q: %w", file[i].Name, err)
		}
		rows[i], names[i] = store.Target{Name: file[i].Name, Spec: spec, Secrets: sealed}, file[i].Name
		// The stored form must work too, before the file is ignored.
		if e := m.read(rows[i]); e.spec == nil || e.cfg.Problem != nil {
			return fmt.Errorf("target %q cannot be stored: %w", file[i].Name, errors.Join(e.specErr, e.cfg.Problem))
		}
	}
	ev := &store.Event{
		Kind: core.EventConfigImported,
		Message: fmt.Sprintf("imported the targets of the config file into the database: %s. Edit them in the admin UI",
			strings.Join(names, ", ")),
		Data: map[string]any{"targets": names},
	}
	if err := m.st.ImportTargets(ctx, rows, hash, ev); err != nil {
		return err
	}
	m.log.Info("event", "kind", ev.Kind, "message", ev.Message)
	return nil
}

// fileHash is the hash of the file targets without their secret values.
func fileHash(file []config.Target) (string, error) {
	h := sha256.New()
	for i := range file {
		b, err := proto.MarshalOptions{Deterministic: true}.Marshal(fromFile(&file[i]).spec)
		if err != nil {
			return "", err
		}
		_, _ = fmt.Fprintf(h, "%d:", len(b))
		_, _ = h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Start sets the runtime.
func (m *Manager) Start(rt Runtime) { m.rt = rt }

// List returns the targets and what became of the targets block of the config file.
func (m *Manager) List(ctx context.Context) ([]*adminv1.Target, adminv1.FileTargets, error) {
	rows, err := m.st.ListTargets(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("targets: %w", err)
	}
	out := make([]*adminv1.Target, len(rows))
	for i, row := range rows {
		out[i] = m.toAPI(m.read(row))
	}
	return out, m.file, nil
}

// toAPI returns a target as the API shows it, without secret values.
func (m *Manager) toAPI(e entry) *adminv1.Target {
	out := &adminv1.Target{Etag: e.row.ETag, UpdatedBy: e.row.UpdatedBy}
	if !e.row.UpdatedAt.IsZero() {
		out.UpdatedAt = timestamppb.New(e.row.UpdatedAt)
	}
	if e.spec == nil {
		out.Spec = &adminv1.TargetSpec{Name: e.row.Name}
		out.Problem = "the stored config cannot be read: delete the target or save it again"
		return out
	}
	s := proto.CloneOf(e.spec)
	s.Address = maskAddress(s.GetAddress())
	if s.Password != nil {
		s.Password.Value = ""
	}
	for _, v := range s.GetSecretOptions() {
		v.Value = ""
	}
	out.Spec = s
	err := e.cfg.Problem
	if err == nil {
		err = core.CheckTarget(&e.cfg)
	}
	if err == nil {
		// The config is correct now, but it was not when the target started.
		if err = m.rt.TargetProblem(e.row.Name); err != nil && !errors.Is(err, core.ErrDriverStuck) {
			err = fmt.Errorf("solved, but the target does not run yet: save it again to start it (%w)", err)
		}
	}
	if err != nil {
		out.Problem = scrub(err.Error(), resolvedSecrets(&e.cfg, m.lookup))
	}
	return out
}

// others returns the specs of the stored targets without the target name.
func (m *Manager) others(ctx context.Context, name string) (map[string]*adminv1.TargetSpec, error) {
	rows, err := m.st.ListTargets(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]*adminv1.TargetSpec{}
	for _, r := range rows {
		if r.Name == name {
			continue
		}
		if s, err := decodeSpec(r.Spec); err == nil {
			out[r.Name] = s
		}
	}
	return out, nil
}

// prepare turns the spec of a request into the new config. secrets are removed from the errors.
func (m *Manager) prepare(ctx context.Context, in *adminv1.TargetSpec, old *entry, secrets []string) (merged, config.Target, error) {
	invalid := func(err error) error { return &InvalidError{msg: scrub(err.Error(), secrets)} }
	if old != nil {
		secrets = slices.AppendSeq(secrets, maps.Values(old.values))
	}
	d, err := m.merge(in, old)
	if err != nil {
		return d, config.Target{}, invalid(err)
	}
	cfg := toConfig(d.draft, m.lookup)
	resolved := resolvedSecrets(&cfg, m.lookup)
	m.addSecrets(resolved...)
	secrets = append(secrets, resolved...)
	if err := validate(&cfg); err != nil {
		return d, cfg, invalid(err)
	}
	others, err := m.others(ctx, cfg.Name)
	if err != nil {
		return d, cfg, fmt.Errorf("targets: %w", err)
	}
	units, err := m.st.ListUnits(ctx)
	if err != nil {
		return d, cfg, fmt.Errorf("targets: %w", err)
	}
	known := map[string]string{}
	for _, u := range units {
		known[u.ID] = u.MAC
	}
	if err := checkMACs(&cfg, others, known); err != nil {
		return d, cfg, invalid(err)
	}
	canonical(d.spec, &cfg)
	return d, cfg, nil
}

func (m *Manager) row(name, user string, d draft) (store.Target, error) {
	spec, err := encodeSpec(d.spec)
	if err != nil {
		return store.Target{}, fmt.Errorf("targets: encode the spec: %w", err)
	}
	sealed, err := m.seal(name, d.values)
	if err != nil {
		return store.Target{}, fmt.Errorf("targets: %w", err)
	}
	return store.Target{Name: name, Spec: spec, Secrets: sealed, UpdatedBy: user}, nil
}

// confirm returns a ConfirmError when there are safety changes without a confirmation. It removes the secrets from them.
func confirm(changes []*adminv1.SafetyChange, confirmed bool, secrets []string) error {
	for _, c := range changes {
		c.Before, c.After = scrub(c.Before, secrets), scrub(c.After, secrets)
	}
	if len(changes) > 0 && !confirmed {
		return &ConfirmError{Changes: changes}
	}
	return nil
}

// changeEvent returns the event of a write.
func changeEvent(kind, target, user, msg string, fields []string, safety []*adminv1.SafetyChange) *store.Event {
	data := map[string]any{"target": target, "by": user}
	if fields != nil {
		data["changed"] = fields
	}
	if len(safety) > 0 {
		texts := make([]string, len(safety))
		for i, s := range safety {
			texts[i] = safetyText(target, s)
		}
		data["safety"] = texts
	}
	return &store.Event{Kind: kind, Message: msg, Data: data}
}

func (m *Manager) publish(evs []*store.Event) {
	for _, ev := range evs {
		m.rt.Publish(*ev)
	}
}

// Create adds a target and starts it. A gate that does not hold the first push needs confirmed: a unit with this id can
// have an adoption and a push that waits, from a deleted target.
func (m *Manager) Create(ctx context.Context, spec *adminv1.TargetSpec, confirmed bool, user string) (*adminv1.Target, error) {
	if spec == nil {
		return nil, &InvalidError{msg: "spec is required"}
	}
	secrets := m.requestSecrets(spec)
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx = context.WithoutCancel(ctx) // a closed browser must not stop an edit in the middle
	name := spec.GetName()
	switch _, err := m.st.GetTarget(ctx, name); {
	case err == nil:
		return nil, ErrExists
	case !errors.Is(err, store.ErrNotFound):
		return nil, fmt.Errorf("targets: %w", err)
	}
	d, cfg, err := m.prepare(ctx, spec, nil, secrets)
	if err != nil {
		return nil, err
	}
	safety := openGates(cfg.Units...)
	if err := confirm(safety, confirmed, nil); err != nil {
		return nil, err
	}
	row, err := m.row(name, user, d.draft)
	if err != nil {
		return nil, err
	}
	evs := []*store.Event{changeEvent(core.EventConfigCreated, name, user,
		fmt.Sprintf("target %s created by %s", name, user), nil, safety)}
	var reset store.UnitReset
	for i := range cfg.Units {
		reset.FirstPush = append(reset.FirstPush, config.UnitID(name, cfg.Units[i].Index))
	}
	var saved store.Target
	err = m.rt.ReplaceTarget(name, &cfg, func() error {
		var err error
		saved, err = m.st.SaveTarget(ctx, row, "", reset, evs...)
		return err
	})
	if errors.Is(err, store.ErrConflict) {
		return nil, ErrExists
	}
	if err != nil {
		return nil, fmt.Errorf("targets: create %s: %w", name, err)
	}
	m.publish(evs)
	return m.toAPI(m.read(saved)), nil
}

// current returns the stored target when its etag is etag.
func (m *Manager) current(ctx context.Context, name, etag string) (entry, error) {
	row, err := m.st.GetTarget(ctx, name)
	if err != nil {
		return entry{}, fmt.Errorf("targets: %w", err)
	}
	if row.ETag != etag {
		return entry{}, store.ErrStale
	}
	return m.read(row), nil
}

// unitRows returns the ids of the stored units of a target.
func (m *Manager) unitRows(ctx context.Context, target string) ([]string, error) {
	rows, err := m.st.ListUnits(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range rows {
		if r.Target == target {
			out = append(out, r.ID)
		}
	}
	return out, nil
}

// droppedPlans returns the events for the held plans of removed units. An error only loses the events, so it is not
// returned.
func (m *Manager) droppedPlans(ctx context.Context, units []string) []*store.Event {
	var out []*store.Event
	for _, id := range units {
		plans, err := m.st.ListPlans(ctx, store.PlanFilter{Status: store.PlanHeld, UnitID: id})
		if err != nil {
			m.log.Warn("reading the held plans failed", "unit", id, "error", err)
			continue
		}
		if len(plans) > 0 {
			out = append(out, &store.Event{
				UnitID: id, Kind: core.EventPlanSuperseded, Message: "held plan superseded: the unit was removed",
				Data: map[string]any{"count": len(plans)},
			})
		}
	}
	return out
}

// Update replaces the spec of a target and restarts its units. A safety change needs confirmed. Without a change nothing
// happens, but a target that does not run starts again.
func (m *Manager) Update(ctx context.Context, spec *adminv1.TargetSpec, etag string, confirmed bool, user string) (*adminv1.Target, error) {
	if spec == nil {
		return nil, &InvalidError{msg: "spec is required"}
	}
	secrets := m.requestSecrets(spec)
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	name := spec.GetName()
	old, err := m.current(ctx, name, etag)
	if err != nil {
		return nil, err
	}
	d, cfg, err := m.prepare(ctx, spec, &old, secrets)
	if err != nil {
		return nil, err
	}

	var c change
	if old.spec != nil {
		c = compare(side{spec: old.spec, cfg: old.cfg}, side{spec: d.spec, cfg: cfg}, d.newValue)
	} else {
		// Nothing is known about the old config, so it can be another device.
		c.fields = []string{"spec"}
		c.safety = []*adminv1.SafetyChange{{
			Kind: adminv1.SafetyChangeKind_SAFETY_CHANGE_KIND_DEVICE, Field: "spec", Before: "cannot be read", After: "new",
		}}
		c.safety = append(c.safety, openGates(cfg.Units...)...)
		rows, err := m.unitRows(ctx, name)
		if err != nil {
			return nil, fmt.Errorf("targets: %w", err)
		}
		for i := range cfg.Units {
			c.reset.FirstPush = append(c.reset.FirstPush, config.UnitID(name, cfg.Units[i].Index))
		}
		for _, id := range rows {
			if !slices.Contains(c.reset.FirstPush, id) {
				c.reset.DropHeld = append(c.reset.DropHeld, id)
			}
		}
	}
	if len(c.fields) == 0 {
		return m.restart(ctx, old, &cfg, user)
	}
	secrets = append(secrets, resolvedSecrets(&cfg, m.lookup)...)
	if err := confirm(c.safety, confirmed, secrets); err != nil {
		return nil, err
	}

	row, err := m.row(name, user, d.draft)
	if err != nil {
		return nil, err
	}
	evs := []*store.Event{changeEvent(core.EventConfigUpdated, name, user,
		fmt.Sprintf("target %s changed by %s: %s", name, user, scrub(strings.Join(c.fields, ", "), secrets)), c.fields, c.safety)}
	var saved store.Target
	err = m.rt.ReplaceTarget(name, &cfg, func() error {
		evs = append(evs, m.droppedPlans(ctx, c.reset.DropHeld)...) // the old target is stopped: no new plan comes
		var err error
		saved, err = m.st.SaveTarget(ctx, row, etag, c.reset, evs...)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("targets: update %s: %w", name, err)
	}
	m.publish(evs)
	return m.toAPI(m.read(saved)), nil
}

// restart starts a target again that does not run, for example after its key file came back. The stored config does not
// change. It does nothing when the target runs.
func (m *Manager) restart(ctx context.Context, e entry, cfg *config.Target, user string) (*adminv1.Target, error) {
	name := e.row.Name
	if m.rt.TargetProblem(name) == nil {
		return m.toAPI(e), nil
	}
	if err := m.rt.ReplaceTarget(name, cfg, nil); err != nil {
		return nil, fmt.Errorf("targets: restart %s: %w", name, err)
	}
	ev, err := m.st.InsertEvent(ctx, *changeEvent(core.EventConfigUpdated, name, user,
		fmt.Sprintf("target %s started again by %s, without a change", name, user), []string{}, nil))
	if err != nil {
		return nil, fmt.Errorf("targets: restart %s: %w", name, err)
	}
	m.rt.Publish(ev)
	return m.toAPI(e), nil
}

// Delete stops a target and removes it. It always needs confirmed. The unit rows stay, so the same target comes back with
// its adoption.
func (m *Manager) Delete(ctx context.Context, name, etag string, confirmed bool, user string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	old, err := m.current(ctx, name, etag)
	if err != nil {
		return err
	}
	units, err := m.unitRows(ctx, name)
	if err != nil {
		return fmt.Errorf("targets: %w", err)
	}
	removed := func(index int32, model string) *adminv1.SafetyChange {
		return &adminv1.SafetyChange{
			Kind: adminv1.SafetyChangeKind_SAFETY_CHANGE_KIND_UNIT_REMOVED, UnitIndex: index, Field: "units", Before: model,
		}
	}
	var safety []*adminv1.SafetyChange
	for i := range old.cfg.Units {
		u := &old.cfg.Units[i]
		safety = append(safety, removed(u.Index, u.Model))
		if id := config.UnitID(name, u.Index); !slices.Contains(units, id) {
			units = append(units, id)
		}
	}
	if len(safety) == 0 { // the stored spec cannot be read
		safety = append(safety, removed(0, ""))
	}
	if err := confirm(safety, confirmed, nil); err != nil {
		return err
	}
	evs := []*store.Event{changeEvent(core.EventConfigDeleted, name, user,
		fmt.Sprintf("target %s deleted by %s", name, user), nil, nil)}
	err = m.rt.ReplaceTarget(name, nil, func() error {
		evs = append(evs, m.droppedPlans(ctx, units)...)
		return m.st.DeleteTarget(ctx, name, etag, store.UnitReset{DropHeld: units}, evs...)
	})
	if err != nil {
		return fmt.Errorf("targets: delete %s: %w", name, err)
	}
	m.publish(evs)
	return nil
}

// ConfigOptions returns the values that a target can use.
func ConfigOptions() *adminv1.GetConfigOptionsResponse {
	out := &adminv1.GetConfigOptionsResponse{}
	for _, d := range driver.List() {
		out.Drivers = append(out.Drivers, &adminv1.DriverOption{Name: d.Name, Description: d.Description})
	}
	for _, name := range catalog.Models() {
		p, _ := catalog.Profile(name)
		switch p.Type { // see core.CheckTarget
		case finform.TypeSwitch:
			out.Models = append(out.Models, &adminv1.ModelOption{
				Model: name, Display: p.ModelDisplay, PortCount: int32(len(p.Ports)), Kind: adminv1.UnitKind_UNIT_KIND_SWITCH,
			})
		case finform.TypeAccessPoint:
			if !finform.HasRadio(p) {
				continue
			}
			out.Models = append(out.Models, &adminv1.ModelOption{
				Model: name, Display: p.ModelDisplay, Kind: adminv1.UnitKind_UNIT_KIND_ACCESS_POINT,
			})
		}
	}
	// vlan-mode and country are not here: auto_approve cannot skip them.
	for _, r := range []gate.Rule{gate.FirstPush, gate.WideChange, gate.MgmtPath, gate.VLANRemoval} {
		out.GateRules = append(out.GateRules, string(r))
	}
	return out
}
