// SPDX-License-Identifier: BSD-2-Clause

package targets

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/dusansimic/unibridge/internal/config"
	"github.com/dusansimic/unibridge/internal/core"
	_ "github.com/dusansimic/unibridge/internal/driver/remote"
	_ "github.com/dusansimic/unibridge/internal/driver/sim"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	"github.com/dusansimic/unibridge/internal/redact"
	"github.com/dusansimic/unibridge/internal/secretbox"
	"github.com/dusansimic/unibridge/internal/store"
)

type event struct {
	unit, kind, msg string
	data            map[string]any
}

// fakeRuntime runs the commit of a replace and records what the manager asked for.
type fakeRuntime struct {
	mu       sync.Mutex
	replaced []string
	last     *config.Target
	events   []event
	problem  error // of each target, until a replace
}

func (f *fakeRuntime) ReplaceTarget(name string, next *config.Target, commit func() error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if commit != nil {
		if err := commit(); err != nil {
			return err
		}
	}
	f.problem = nil
	f.replaced = append(f.replaced, name)
	f.last = next
	return nil
}

func (f *fakeRuntime) TargetProblem(string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.problem
}

func (f *fakeRuntime) Publish(ev store.Event) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ev.ID == 0 || ev.At.IsZero() {
		panic("the event is not stored")
	}
	f.events = append(f.events, event{ev.UnitID, ev.Kind, ev.Message, ev.Data})
}

type env struct {
	t    *testing.T
	ctx  context.Context
	path string
	st   *store.SQLite
	rt   *fakeRuntime
	m    *Manager
	logs *strings.Builder
}

func newEnv(t *testing.T, file ...config.Target) *env {
	t.Helper()
	e := &env{t: t, ctx: context.Background(), path: filepath.Join(t.TempDir(), "u.db")}
	st, err := store.OpenSQLite(e.ctx, e.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	e.st = st
	e.load(file...)
	return e
}

// load makes a new manager, as a restart does, and returns the targets for the runtime.
func (e *env) load(file ...config.Target) []config.Target {
	e.t.Helper()
	e.rt, e.logs = &fakeRuntime{}, &strings.Builder{}
	e.m = New(Options{Store: e.st, Box: secretbox.New(e.path + ".key"), Logger: slog.New(slog.NewTextHandler(e.logs, nil))})
	out, err := e.m.Load(e.ctx, file)
	if err != nil {
		e.t.Fatal(err)
	}
	e.m.Start(e.rt)
	return out
}

func (e *env) list() (map[string]*adminv1.Target, adminv1.FileTargets) {
	e.t.Helper()
	list, file, err := e.m.List(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[string]*adminv1.Target{}
	for _, x := range list {
		out[x.GetSpec().GetName()] = x
	}
	return out, file
}

func (e *env) get(name string) *adminv1.Target {
	e.t.Helper()
	list, _ := e.list()
	if list[name] == nil {
		e.t.Fatalf("no target %s", name)
	}
	return list[name]
}

func (e *env) create(spec *adminv1.TargetSpec) *adminv1.Target {
	e.t.Helper()
	out, err := e.m.Create(e.ctx, spec, true, "alice")
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

// update edits the stored spec of a target and sends it, confirmed.
func (e *env) update(name string, edit func(*adminv1.TargetSpec)) (*adminv1.Target, error) {
	e.t.Helper()
	cur := e.get(name)
	spec := proto.CloneOf(cur.GetSpec())
	edit(spec)
	return e.m.Update(e.ctx, spec, cur.GetEtag(), true, "alice")
}

func simSpec(name string) *adminv1.TargetSpec {
	return &adminv1.TargetSpec{Name: name, Driver: "sim", Units: []*adminv1.UnitSpec{{Index: 1}}}
}

const fileYAML = `
targets:
  - name: office
    driver: sim
    credentials: {password_env: UB_TEST_PASS}
    options: {ports: "8", token: literal-token-123}
    units: [{index: 1}]
  - name: lab
    driver: sim
    units: [{index: 1}]
`

var testEnv = map[string]string{"UB_TEST_PASS": "env-password-123"}

func fileTargets(t *testing.T) []config.Target {
	t.Helper()
	t.Setenv("UB_TEST_PASS", testEnv["UB_TEST_PASS"])
	return parseTargets(t, fileYAML, testEnv)
}

func TestImport(t *testing.T) {
	file := fileTargets(t)
	e := newEnv(t, file...)
	imported := func() {
		t.Helper()
		if evs, err := e.st.ListEvents(e.ctx, "", 10, 0); err != nil || len(evs) != 1 || evs[0].Kind != core.EventConfigImported || evs[0].UnitID != "" {
			t.Fatalf("events %+v %v", evs, err)
		}
	}
	imported()
	list, state := e.list()
	if state != adminv1.FileTargets_FILE_TARGETS_IGNORED || len(list) != 2 {
		t.Fatalf("%v %v", state, list)
	}
	office := list["office"].GetSpec()
	if office.GetPassword().GetEnv() != "UB_TEST_PASS" || !office.GetSecretOptions()["token"].GetStored() ||
		office.GetOptions()["token"] != "" || office.GetOptions()["ports"] != "8" || list["office"].GetProblem() != "" {
		t.Fatalf("office %v", list["office"])
	}
	row, err := e.st.GetTarget(e.ctx, "office")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(row.Spec+row.Secrets, "literal-token") || strings.Contains(row.Spec, "env-password") {
		t.Fatalf("row %+v", row)
	}

	// The same file again: the targets come from the database.
	got := e.load(file...)
	if len(got) != 2 || got[0].Name != "office" || !got[0].Managed || got[0].Options["token"] != "literal-token-123" || got[0].Problem != nil {
		t.Fatalf("loaded %+v", got)
	}
	if _, state := e.list(); state != adminv1.FileTargets_FILE_TARGETS_IGNORED {
		t.Fatal(state)
	}
	if n := strings.Count(e.logs.String(), "level=WARN"); n != 1 || strings.Contains(e.logs.String(), "not the same") {
		t.Fatalf("logs %s", e.logs)
	}
	imported()

	// A changed file has no effect.
	changed := parseTargets(t, strings.Replace(fileYAML, `ports: "8"`, `ports: "5"`, 1), testEnv)
	got = e.load(changed...)
	if len(got) != 2 || got[0].Options["ports"] != "8" {
		t.Fatalf("loaded %+v", got)
	}
	if _, state := e.list(); state != adminv1.FileTargets_FILE_TARGETS_IGNORED_CHANGED || !strings.Contains(e.logs.String(), "not the same") {
		t.Fatalf("%v %s", state, e.logs)
	}

	// Another literal secret only is not a change: the hash has no secret values.
	e.load(parseTargets(t, strings.Replace(fileYAML, "literal-token-123", "literal-token-456", 1), testEnv)...)
	if _, state := e.list(); state != adminv1.FileTargets_FILE_TARGETS_IGNORED {
		t.Fatal(state)
	}

	e.load()
	if _, state := e.list(); state != adminv1.FileTargets_FILE_TARGETS_NONE || strings.Contains(e.logs.String(), "level=WARN") {
		t.Fatalf("%v %s", state, e.logs)
	}
}

func TestImportFailsAsAWhole(t *testing.T) {
	file := fileTargets(t)
	file[1].Units[0].Model = "NO-SUCH-MODEL"
	e := newEnv(t)
	m := New(Options{Store: e.st, Box: secretbox.New(e.path + ".key")})
	if _, err := m.Load(e.ctx, file); err == nil || !strings.Contains(err.Error(), "NO-SUCH-MODEL") || !strings.Contains(err.Error(), `"lab"`) {
		t.Fatalf("load: %v", err)
	}
	rows, err := e.st.ListTargets(e.ctx)
	if err != nil || len(rows) != 0 {
		t.Fatalf("rows %v %v", rows, err)
	}
	if _, done, err := e.st.GetTargetImport(e.ctx); done || err != nil {
		t.Fatalf("import row: %v %v", done, err)
	}
}

func TestImportOfHugeLimits(t *testing.T) {
	file := fileTargets(t)
	file[0].UnhealthyAfter, file[0].Units[0].Gate.MaxPorts = 3_000_000_000, 5_000_000_000
	e := newEnv(t, file...)
	got := e.load()
	if got[0].Problem != nil || got[0].UnhealthyAfter != math.MaxInt32 || got[0].Units[0].Gate.MaxPorts != math.MaxInt32 {
		t.Fatalf("%+v", got[0])
	}
}

func TestCreateWithoutFileThenFileIsIgnored(t *testing.T) {
	e := newEnv(t)
	if _, done, _ := e.st.GetTargetImport(e.ctx); done {
		t.Fatal("an empty file is not an import")
	}
	out := e.create(simSpec("ui"))
	if out.GetEtag() == "" || out.GetUpdatedBy() != "alice" || out.GetUpdatedAt() == nil || out.GetSpec().GetPoll().AsDuration() != config.DefaultPoll {
		t.Fatalf("created %v", out)
	}
	got := e.load(fileTargets(t)...)
	if len(got) != 1 || got[0].Name != "ui" {
		t.Fatalf("loaded %+v", got)
	}
	if _, state := e.list(); state != adminv1.FileTargets_FILE_TARGETS_IGNORED_CHANGED {
		t.Fatal(state)
	}
}

func TestLostAndWrongKey(t *testing.T) {
	for _, wrong := range []bool{false, true} {
		t.Run(fmt.Sprint("wrong=", wrong), func(t *testing.T) {
			e := newEnv(t)
			spec := simSpec("sw")
			spec.Password = &adminv1.Secret{Value: "first-password-1"}
			spec.SecretOptions = map[string]*adminv1.Secret{"token": {Value: "first-token-1"}}
			e.create(spec)
			e.create(simSpec("plain"))
			key := e.path + ".key"
			if err := os.Remove(key); err != nil {
				t.Fatal(err)
			}
			want := "the key file is missing: " + key
			if wrong {
				if _, err := secretbox.New(key).Seal("x", []byte("y")); err != nil {
					t.Fatal(err)
				}
				want = "wrong key or changed data"
			}

			got := e.load()
			if len(got) != 2 || got[0].Problem == nil || !strings.Contains(got[0].Problem.Error(), want) || got[1].Problem != nil {
				t.Fatalf("loaded %+v", got)
			}
			bad := e.get("sw")
			if text := bad.GetProblem(); redact.Text(text) != text {
				t.Fatalf("the log would mask the problem: %q", redact.Text(text))
			}
			if !strings.Contains(bad.GetProblem(), want) || !strings.Contains(bad.GetProblem(), "enter the secrets") ||
				!bad.GetSpec().GetPassword().GetStored() {
				t.Fatalf("list %v", bad)
			}

			_, err := e.update("sw", func(s *adminv1.TargetSpec) { s.Poll = durationpb.New(2e9) })
			var invalid *InvalidError
			if !errors.As(err, &invalid) || !strings.Contains(err.Error(), "password: ") || !strings.Contains(err.Error(), "secret_options.token: ") {
				t.Fatalf("update with stored: %v", err)
			}
			out, err := e.update("sw", func(s *adminv1.TargetSpec) {
				s.Password = &adminv1.Secret{Value: "second-password-2"}
				s.SecretOptions["token"] = &adminv1.Secret{Value: "second-token-2"}
			})
			if err != nil || out.GetProblem() != "" {
				t.Fatalf("repair: %v %v", out, err)
			}
			if e.rt.last.Credentials.Password != "second-password-2" || e.rt.last.Options["token"] != "second-token-2" {
				t.Fatalf("runtime %+v", e.rt.last)
			}

			// A target with secrets that cannot be opened can be deleted too.
			if err := os.Remove(key); err != nil {
				t.Fatal(err)
			}
			if err := e.m.Delete(e.ctx, "sw", out.GetEtag(), true, "alice"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDamagedSpec(t *testing.T) {
	e := newEnv(t)
	e.create(simSpec("sw"))
	db, err := sql.Open("sqlite", e.path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec("UPDATE targets SET spec = '{not json'"); err != nil {
		t.Fatal(err)
	}
	if got := e.load(); len(got) != 0 {
		t.Fatalf("loaded %+v", got)
	}
	if !strings.Contains(e.logs.String(), "cannot be read") {
		t.Fatalf("logs %s", e.logs)
	}
	bad := e.get("sw")
	if bad.GetProblem() == "" || bad.GetSpec().GetDriver() != "" {
		t.Fatalf("list %v", bad)
	}
	open := simSpec("sw")
	off := false
	open.Units[0].Gate = &adminv1.GateSpec{Enabled: &off}
	_, err = e.m.Update(e.ctx, open, bad.GetEtag(), false, "alice")
	var confirm *ConfirmError
	if !errors.As(err, &confirm) || len(confirm.Changes) != 2 || confirm.Changes[0].GetKind() != adminv1.SafetyChangeKind_SAFETY_CHANGE_KIND_DEVICE ||
		confirm.Changes[1].GetField() != "gate.enabled" {
		t.Fatalf("update: %v", err)
	}
	out, err := e.m.Update(e.ctx, simSpec("sw"), bad.GetEtag(), true, "alice")
	if err != nil || out.GetProblem() != "" || e.rt.last == nil {
		t.Fatalf("repair: %v %v", out, err)
	}
	if _, err := db.Exec("UPDATE targets SET spec = '{not json'"); err != nil {
		t.Fatal(err)
	}
	if err := e.m.Delete(e.ctx, "sw", out.GetEtag(), true, "alice"); err != nil {
		t.Fatal(err)
	}
}

func TestValidation(t *testing.T) {
	t.Setenv("UB_TEST_SET", "value-of-the-variable")
	e := newEnv(t)
	other := simSpec("other")
	other.Units[0].Mac = "02:00:00:00:00:09"
	e.create(other)

	const secret = "hunter2-secret-value"
	cases := map[string]struct {
		edit func(*adminv1.TargetSpec)
		want string
	}{
		"name":          {func(s *adminv1.TargetSpec) { s.Name = "Bad Name" }, `name "Bad Name" must match`},
		"driver":        {func(s *adminv1.TargetSpec) { s.Driver = "nope" }, `unknown driver "nope"`},
		"no units":      {func(s *adminv1.TargetSpec) { s.Units = nil }, "units must not be empty"},
		"poll":          {func(s *adminv1.TargetSpec) { s.Poll = durationpb.New(1) }, "poll must be at least 1s"},
		"model":         {func(s *adminv1.TargetSpec) { s.Units[0].Model = "XYZ" }, "units[0].model"},
		"uplink":        {func(s *adminv1.TargetSpec) { s.Units[0].Ports = &adminv1.PortSpec{Uplink: 99} }, "units[0].ports.uplink"},
		"map uplink":    {func(s *adminv1.TargetSpec) { s.Units[0].Ports = &adminv1.PortSpec{Map: map[int32]int32{2: 1}} }, "units[0].ports.map"},
		"gate rule":     {func(s *adminv1.TargetSpec) { s.Units[0].Gate = &adminv1.GateSpec{AutoApprove: []string{"vlan-mode"}} }, "units[0].gate.auto_approve"},
		"value and env": {func(s *adminv1.TargetSpec) { s.Password = &adminv1.Secret{Value: secret, Env: "UB_TEST_SET"} }, "password: set a value or an environment variable, not both"},
		"env name":      {func(s *adminv1.TargetSpec) { s.Password = &adminv1.Secret{Env: secret} }, "password.env: not the name of an environment variable"},
		"env not set":   {func(s *adminv1.TargetSpec) { s.UsernameEnv = "UB_TEST_UNSET" }, "username_env: environment variable UB_TEST_UNSET is not set"},
		"two users":     {func(s *adminv1.TargetSpec) { s.Username, s.UsernameEnv = "a", "UB_TEST_SET" }, "set username or username_env, not both"},
		"stored":        {func(s *adminv1.TargetSpec) { s.Password = &adminv1.Secret{Stored: true} }, "enter the password again"},
		"stored option": {func(s *adminv1.TargetSpec) { s.SecretOptions = map[string]*adminv1.Secret{"token": {Stored: true}} }, "enter the token again"},
		"secret name":   {func(s *adminv1.TargetSpec) { s.Options = map[string]string{"token": secret} }, "options.token: this looks like a secret, mark it as a secret"},
		"secret value":  {func(s *adminv1.TargetSpec) { s.Options = map[string]string{"proxy": "http://u:" + secret + "@h"} }, "options.proxy: this looks like a secret"},
		"address user":  {func(s *adminv1.TargetSpec) { s.Address = "admin:" + secret + "@192.0.2.1" }, "address: must not have a user name"},
		"option name":   {func(s *adminv1.TargetSpec) { s.Options = map[string]string{"": "x"} }, "option name must not be empty"},
		"secret option name": {func(s *adminv1.TargetSpec) {
			s.SecretOptions = map[string]*adminv1.Secret{"": {Value: secret}}
		}, "option name must not be empty"},
		"both option maps": {func(s *adminv1.TargetSpec) {
			s.Options = map[string]string{"ports": "8"}
			s.SecretOptions = map[string]*adminv1.Secret{"ports": {Value: secret}}
		}, "the option is in options too"},
		"mac of another target": {func(s *adminv1.TargetSpec) { s.Units[0].Mac = "02-00-00-00-00-09" }, "units[0].mac: unit other/1 has the MAC"},
		"mac two times": {func(s *adminv1.TargetSpec) {
			s.Units = []*adminv1.UnitSpec{{Index: 1, Mac: "02:00:00:00:00:01"}, {Index: 2, Mac: "02:00:00:00:00:01"}}
		}, "units[1].mac: unit sw/1 has the MAC"},
		"secret in a wrong field": {func(s *adminv1.TargetSpec) {
			s.Password, s.Units[0].Mac = &adminv1.Secret{Value: secret}, secret
		}, `units[0].mac "[redacted]"`},
	}
	for name, c := range cases {
		spec := simSpec("sw")
		c.edit(spec)
		_, err := e.m.Create(e.ctx, spec, true, "alice")
		var invalid *InvalidError
		if !errors.As(err, &invalid) {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "targets[") {
			t.Errorf("%s: %q does not fit %q", name, err, c.want)
		}
	}
	if list, _ := e.list(); len(list) != 1 || len(e.rt.replaced) != 1 {
		t.Fatalf("a refused spec must change nothing: %v %v", list, e.rt.replaced)
	}
	if _, err := e.m.Create(e.ctx, simSpec("other"), true, "alice"); !errors.Is(err, ErrExists) {
		t.Fatalf("exists: %v", err)
	}
	if _, err := e.m.Create(e.ctx, nil, true, "alice"); err == nil {
		t.Fatal("nil spec")
	}
}

// A unit with "auto" can keep its stored MAC, so another unit cannot take it.
func TestMACOfAnAutoUnit(t *testing.T) {
	e := newEnv(t)
	const mac = "02:00:00:00:00:21"
	e.create(simSpec("sw"))
	if err := e.st.UpsertUnit(e.ctx, store.Unit{ID: "sw/1", Target: "sw", MAC: mac}); err != nil {
		t.Fatal(err)
	}
	other := simSpec("other")
	other.Units[0].Mac = mac
	if _, err := e.m.Create(e.ctx, other, true, "alice"); err == nil || !strings.Contains(err.Error(), "unit sw/1 has the MAC") {
		t.Fatal(err)
	}
	if _, err := e.update("sw", func(s *adminv1.TargetSpec) { s.Units[0].Mac = mac }); err != nil {
		t.Fatalf("its own MAC: %v", err)
	}
}

// config.ValidateTargets quotes a wrong value.
func TestQuotedSecretInAnError(t *testing.T) {
	e := newEnv(t)
	spec := simSpec("sw")
	const secret = `odd"value\zq92`
	spec.Password, spec.Units[0].Mac = &adminv1.Secret{Value: secret}, secret
	if _, err := e.m.Create(e.ctx, spec, true, "alice"); err == nil || strings.Contains(err.Error(), "zq92") || !strings.Contains(err.Error(), redact.Mask) {
		t.Fatal(err)
	}
}

func TestUnchangedNamesAndAddressStayValid(t *testing.T) {
	t.Setenv("lower_case_pass", "value-of-the-variable")
	file := parseTargets(t, `
targets:
  - name: old
    driver: sim
    address: http://192.0.2.5?token=address-password
    credentials: {password_env: lower_case_pass}
    units: [{index: 1}]
`, nil)
	e := newEnv(t, file...)
	cur := e.get("old")
	if cur.GetSpec().GetAddress() != "http://192.0.2.5?token=[redacted]" || cur.GetProblem() != "" {
		t.Fatalf("%v", cur)
	}
	if _, err := e.update("old", func(s *adminv1.TargetSpec) { s.Poll = durationpb.New(3e9) }); err != nil {
		t.Fatal(err)
	}
	if e.rt.last.Address != "http://192.0.2.5?token=address-password" || e.rt.last.Credentials.PasswordEnv != "lower_case_pass" {
		t.Fatalf("%+v", e.rt.last)
	}
	// A new name must have the usual form.
	t.Setenv("other_lower_case", "x")
	_, err := e.update("old", func(s *adminv1.TargetSpec) { s.Password = &adminv1.Secret{Env: "other_lower_case"} })
	if err == nil || strings.Contains(err.Error(), "other_lower_case") {
		t.Fatalf("%v", err)
	}
	_, err = e.update("old", func(s *adminv1.TargetSpec) { s.Address = "http://eve:x@192.0.2.6" })
	if err == nil {
		t.Fatal("a new address with a user part")
	}
}

func TestNoChangeDoesNothing(t *testing.T) {
	e := newEnv(t)
	spec := simSpec("sw")
	spec.Password = &adminv1.Secret{Value: "a-password-value"}
	first := e.create(spec)
	n, events := len(e.rt.replaced), len(e.rt.events)
	out, err := e.update("sw", func(*adminv1.TargetSpec) {})
	if err != nil || out.GetEtag() != first.GetEtag() || len(e.rt.replaced) != n || len(e.rt.events) != events {
		t.Fatalf("%v %v", out, err)
	}
	// Defaults that are written out are no change either.
	out, err = e.update("sw", func(s *adminv1.TargetSpec) { s.Poll, s.Units[0].Gate, s.Units[0].Ports = nil, nil, nil })
	if err != nil || out.GetEtag() != first.GetEtag() {
		t.Fatalf("%v %v", out, err)
	}
	// A new secret value is a change, also when it is the same text, and it is not a safety change.
	cur := e.get("sw")
	spec = proto.CloneOf(cur.GetSpec())
	spec.Password = &adminv1.Secret{Value: "a-password-value"}
	out, err = e.m.Update(e.ctx, spec, cur.GetEtag(), false, "bob")
	if err != nil || out.GetEtag() == first.GetEtag() || out.GetUpdatedBy() != "bob" {
		t.Fatalf("%v %v", out, err)
	}
}

// A target that did not start, for example without its key file, starts with a save when the problem is solved.
func TestSaveWithoutAChangeStartsAStoppedTarget(t *testing.T) {
	e := newEnv(t)
	first := e.create(simSpec("sw"))
	n := len(e.rt.replaced)
	e.rt.problem = errors.New("the key file is missing")
	if p := e.get("sw").GetProblem(); !strings.Contains(p, "save it again") || !strings.Contains(p, "the key file is missing") {
		t.Fatalf("problem %q", p)
	}
	e.rt.events = nil
	out, err := e.update("sw", func(*adminv1.TargetSpec) {})
	if err != nil || out.GetProblem() != "" || out.GetEtag() != first.GetEtag() || len(e.rt.replaced) != n+1 {
		t.Fatalf("%v %v", out, err)
	}
	if len(e.rt.events) != 1 || !strings.Contains(e.rt.events[0].msg, "target sw started again by alice") {
		t.Fatalf("events %+v", e.rt.events)
	}
	e.rt.problem = core.ErrDriverStuck
	if p := e.get("sw").GetProblem(); p != core.ErrDriverStuck.Error() {
		t.Fatalf("problem %q", p)
	}
}

// A delete, and a new target whose gate does not hold the first push, need a confirmation: the two together release a
// push that waits.
func TestDeleteAndCreateNeedConfirmed(t *testing.T) {
	e := newEnv(t)
	spec := simSpec("sw")
	spec.Units = []*adminv1.UnitSpec{{Index: 1}, {Index: 2}}
	cur := e.create(spec)
	e.adopted("sw/1", "sw/2")
	changes := func(err error) (out []string) {
		t.Helper()
		var confirm *ConfirmError
		if !errors.As(err, &confirm) {
			t.Fatalf("want a ConfirmError: %v", err)
		}
		for _, x := range confirm.Changes {
			out = append(out, fmt.Sprint(x.GetKind(), " ", x.GetUnitIndex(), " ", x.GetField(), " ", x.GetBefore(), ">", x.GetAfter()))
		}
		return out
	}

	n := len(e.rt.replaced)
	got := changes(e.m.Delete(e.ctx, "sw", cur.GetEtag(), false, "alice"))
	if want := []string{"SAFETY_CHANGE_KIND_UNIT_REMOVED 1 units US8>", "SAFETY_CHANGE_KIND_UNIT_REMOVED 2 units US8>"}; !slices.Equal(got, want) {
		t.Fatalf("delete %q", got)
	}
	if _, dropped := e.reset("sw/1", "sw/2"); len(e.rt.replaced) != n || dropped != nil || e.get("sw").GetEtag() != cur.GetEtag() {
		t.Fatal("nothing may change without confirmed")
	}
	if err := e.m.Delete(e.ctx, "sw", cur.GetEtag(), true, "alice"); err != nil {
		t.Fatal(err)
	}

	off := false
	spec.Units[0].Gate = &adminv1.GateSpec{Enabled: &off}
	spec.Units[1].Gate = &adminv1.GateSpec{AutoApprove: []string{"wide-change", "first-push"}}
	_, err := e.m.Create(e.ctx, proto.CloneOf(spec), false, "alice")
	want := []string{
		"SAFETY_CHANGE_KIND_GATE 1 gate.enabled >false",
		"SAFETY_CHANGE_KIND_GATE 2 gate.auto_approve >wide-change, first-push",
	}
	if got := changes(err); !slices.Equal(got, want) {
		t.Fatalf("create %q", got)
	}
	if list, _ := e.list(); len(list) != 0 || len(e.rt.replaced) != n+1 {
		t.Fatal("nothing may change without confirmed")
	}
	if _, err := e.m.Create(e.ctx, spec, true, "alice"); err != nil {
		t.Fatal(err)
	}
	// A gate that holds the first push needs no confirmation.
	safe := simSpec("safe")
	safe.Units[0].Gate = &adminv1.GateSpec{AutoApprove: []string{"wide-change"}}
	if _, err := e.m.Create(e.ctx, safe, false, "alice"); err != nil {
		t.Fatal(err)
	}
}

func TestStaleEtag(t *testing.T) {
	e := newEnv(t)
	first := e.create(simSpec("sw"))
	a, b := proto.CloneOf(first.GetSpec()), proto.CloneOf(first.GetSpec())
	a.Poll, b.Poll = durationpb.New(2e9), durationpb.New(3e9)
	if _, err := e.m.Update(e.ctx, a, first.GetEtag(), false, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.Update(e.ctx, b, first.GetEtag(), false, "bob"); !errors.Is(err, store.ErrStale) {
		t.Fatalf("second editor: %v", err)
	}
	if err := e.m.Delete(e.ctx, "sw", first.GetEtag(), true, "bob"); !errors.Is(err, store.ErrStale) {
		t.Fatalf("delete: %v", err)
	}
	if _, err := e.m.Update(e.ctx, a, "", false, "bob"); !errors.Is(err, store.ErrStale) {
		t.Fatalf("no etag: %v", err)
	}
	if got := e.get("sw"); got.GetSpec().GetPoll().AsDuration().Seconds() != 2 || got.GetUpdatedBy() != "alice" {
		t.Fatalf("%v", got)
	}
	if _, err := e.m.Update(e.ctx, simSpec("none"), "x", false, "bob"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if err := e.m.Delete(e.ctx, "none", "x", true, "bob"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
}

// adopted marks the units as they are after their first push.
func (e *env) adopted(ids ...string) {
	e.t.Helper()
	for _, id := range ids {
		target, _, _ := strings.Cut(id, "/")
		if err := e.st.UpsertUnit(e.ctx, store.Unit{ID: id, Target: target}); err != nil {
			e.t.Fatal(err)
		}
		yes := true
		if err := e.st.SetRuntimeState(e.ctx, id, true, &yes, "connected"); err != nil {
			e.t.Fatal(err)
		}
		if _, err := e.st.CreatePlan(e.ctx, store.Plan{UnitID: id, CfgVersion: "v", Status: store.PlanHeld}); err != nil {
			e.t.Fatal(err)
		}
	}
}

// reset returns the units that must see a held first push again, and the units without a held plan.
func (e *env) reset(ids ...string) (first, dropped []string) {
	e.t.Helper()
	for _, id := range ids {
		row, err := e.st.GetUnit(e.ctx, id)
		if err != nil {
			e.t.Fatal(err)
		}
		if !row.FirstPushDone {
			first = append(first, id)
		}
		held, err := e.st.ListPlans(e.ctx, store.PlanFilter{Status: store.PlanHeld, UnitID: id})
		if err != nil {
			e.t.Fatal(err)
		}
		if len(held) == 0 {
			dropped = append(dropped, id)
		}
	}
	return first, dropped
}

func TestSafetyChanges(t *testing.T) {
	t.Setenv("UB_TEST_SET", "value-of-the-variable")
	const (
		uplink    = adminv1.SafetyChangeKind_SAFETY_CHANGE_KIND_UPLINK
		protected = adminv1.SafetyChangeKind_SAFETY_CHANGE_KIND_PROTECTED_PORTS
		portmap   = adminv1.SafetyChangeKind_SAFETY_CHANGE_KIND_PORT_MAP
		device    = adminv1.SafetyChangeKind_SAFETY_CHANGE_KIND_DEVICE
		identity  = adminv1.SafetyChangeKind_SAFETY_CHANGE_KIND_IDENTITY
		gateKind  = adminv1.SafetyChangeKind_SAFETY_CHANGE_KIND_GATE
		removed   = adminv1.SafetyChangeKind_SAFETY_CHANGE_KIND_UNIT_REMOVED
	)
	all := []string{"sw/1", "sw/2"}
	one := []string{"sw/1"}
	unit := func(s *adminv1.TargetSpec) *adminv1.UnitSpec { return s.Units[0] }
	cases := []struct {
		name    string
		edit    func(*adminv1.TargetSpec)
		changes []string // "kind unit field before>after"
		first   []string
		dropped []string
	}{
		{
			name: "uplink", edit: func(s *adminv1.TargetSpec) { unit(s).Ports.Uplink = 3 },
			changes: []string{fmt.Sprint(uplink, " 1 ports.uplink 1>3"), fmt.Sprint(protected, " 1 ports.protected 1, 2>1, 2, 3")},
			first:   one,
		},
		{
			// The old uplink is only protected while it is in the list.
			name: "uplink moves", edit: func(s *adminv1.TargetSpec) { unit(s).Ports.Uplink, unit(s).Ports.Protected = 2, []int32{2} },
			changes: []string{fmt.Sprint(uplink, " 1 ports.uplink 1>2"), fmt.Sprint(protected, " 1 ports.protected 1, 2>2")},
			first:   one,
		},
		{
			name: "protected", edit: func(s *adminv1.TargetSpec) { unit(s).Ports.Protected = []int32{1} },
			changes: []string{fmt.Sprint(protected, " 1 ports.protected 1, 2>1")}, first: one,
		},
		{
			name: "port map", edit: func(s *adminv1.TargetSpec) { unit(s).Ports.Map = map[int32]int32{1: 1, 2: 3} },
			changes: []string{fmt.Sprint(portmap, " 1 ports.map same numbers>1:1, 2:3")}, first: one,
		},
		{
			name: "driver", edit: func(s *adminv1.TargetSpec) { s.Driver, s.Address = "remote", "unix:///run/d.sock" },
			changes: []string{fmt.Sprint(device, " 0 driver sim>remote"), fmt.Sprint(device, " 0 address >unix:///run/d.sock")}, first: all,
		},
		{
			name: "option", edit: func(s *adminv1.TargetSpec) { s.Options = map[string]string{"ports": "8"} },
			changes: []string{fmt.Sprint(device, " 0 options.ports >8")}, first: all,
		},
		{
			name: "new secret option", edit: func(s *adminv1.TargetSpec) {
				s.SecretOptions["token"] = &adminv1.Secret{Value: "another-token-value"}
			},
			changes: []string{fmt.Sprint(device, " 0 secret_options.token >")}, first: all,
		},
		{
			name: "secret option from env", edit: func(s *adminv1.TargetSpec) { s.SecretOptions["token"] = &adminv1.Secret{Env: "UB_TEST_SET"} },
			changes: []string{fmt.Sprint(device, " 0 secret_options.token >")}, first: all,
		},
		{
			name: "model", edit: func(s *adminv1.TargetSpec) { unit(s).Model = "US24" },
			changes: []string{fmt.Sprint(identity, " 1 model US8>US24")}, first: one,
		},
		{
			name: "mac and serial", edit: func(s *adminv1.TargetSpec) { unit(s).Mac, unit(s).Serial = "02:00:00:00:00:07", "XY" },
			changes: []string{fmt.Sprint(identity, " 1 mac auto>02:00:00:00:00:07"), fmt.Sprint(identity, " 1 serial auto>XY")}, first: one,
		},
		{
			name: "looser gate", edit: func(s *adminv1.TargetSpec) {
				off := false
				unit(s).Gate = &adminv1.GateSpec{Enabled: &off, MaxPorts: 5, AutoApprove: []string{"wide-change"}}
			},
			changes: []string{
				fmt.Sprint(gateKind, " 1 gate.enabled true>false"), fmt.Sprint(gateKind, " 1 gate.max_ports 2>5"),
				fmt.Sprint(gateKind, " 1 gate.auto_approve >wide-change"),
			},
		},
		{name: "stricter gate", edit: func(s *adminv1.TargetSpec) { unit(s).Gate.MaxPorts = 1 }},
		{name: "poll and password", edit: func(s *adminv1.TargetSpec) {
			s.Poll, s.Password = durationpb.New(2e9), &adminv1.Secret{Value: "another-password"}
		}},
		{
			name: "unit removed", edit: func(s *adminv1.TargetSpec) { s.Units = s.Units[:1] },
			changes: []string{fmt.Sprint(removed, " 2 units US8>")}, dropped: []string{"sw/2"},
		},
		{
			// It can be a unit of before, with a push that waits.
			name: "new units", edit: func(s *adminv1.TargetSpec) {
				off := false
				s.Units = append(s.Units, &adminv1.UnitSpec{Index: 3, Gate: &adminv1.GateSpec{Enabled: &off}},
					&adminv1.UnitSpec{Index: 4, Gate: &adminv1.GateSpec{AutoApprove: []string{"first-push"}}}, &adminv1.UnitSpec{Index: 5})
			},
			changes: []string{fmt.Sprint(gateKind, " 3 gate.enabled >false"), fmt.Sprint(gateKind, " 4 gate.auto_approve >first-push")},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			spec := simSpec("sw")
			spec.Units = []*adminv1.UnitSpec{{Index: 1, Ports: &adminv1.PortSpec{Protected: []int32{2}}}, {Index: 2}}
			spec.SecretOptions = map[string]*adminv1.Secret{"token": {Value: "first-token-value"}}
			cur := e.create(spec)
			e.adopted(all...)
			next := proto.CloneOf(cur.GetSpec())
			c.edit(next)

			_, err := e.m.Update(e.ctx, proto.CloneOf(next), cur.GetEtag(), false, "alice")
			var got []string
			var confirm *ConfirmError
			switch {
			case errors.As(err, &confirm):
				for _, x := range confirm.Changes {
					got = append(got, fmt.Sprint(x.GetKind(), " ", x.GetUnitIndex(), " ", x.GetField(), " ", x.GetBefore(), ">", x.GetAfter()))
				}
				if e.get("sw").GetEtag() != cur.GetEtag() || len(e.rt.replaced) != 1 {
					t.Fatal("nothing may change without confirmed")
				}
				if first, dropped := e.reset(all...); first != nil || dropped != nil {
					t.Fatal("no unit may change without confirmed", first, dropped)
				}
				if _, err := e.m.Update(e.ctx, next, cur.GetEtag(), true, "alice"); err != nil {
					t.Fatal(err)
				}
			case err != nil:
				t.Fatal(err)
			}
			if !slices.Equal(got, c.changes) {
				t.Fatalf("changes\ngot  %q\nwant %q", got, c.changes)
			}
			first, dropped := e.reset(all...)
			if !slices.Equal(first, c.first) || !slices.Equal(dropped, c.dropped) {
				t.Fatalf("first push %v, dropped %v", first, dropped)
			}
			for _, x := range e.rt.events {
				b, _ := protojson.Marshal(e.get("sw"))
				if s := fmt.Sprint(x.msg, x.data, string(b)); strings.Contains(s, "token-value") || strings.Contains(s, "another-password") {
					t.Fatalf("a secret: %s", s)
				}
			}
		})
	}
}

func TestEventsOfAChange(t *testing.T) {
	e := newEnv(t)
	spec := simSpec("sw")
	spec.Units = []*adminv1.UnitSpec{{Index: 1, Ports: &adminv1.PortSpec{Protected: []int32{3}}}, {Index: 2}}
	e.create(spec)
	e.adopted("sw/1", "sw/2")
	e.rt.events = nil
	out, err := e.update("sw", func(s *adminv1.TargetSpec) {
		s.Units = s.Units[:1]
		s.Units[0].Ports.Protected = []int32{1}
		s.Password = &adminv1.Secret{Value: "a-password-value"}
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(e.rt.events) != 2 {
		t.Fatalf("events %+v", e.rt.events)
	}
	ev := e.rt.events[0]
	if ev.kind != core.EventConfigUpdated || ev.unit != "" || !strings.Contains(ev.msg, "target sw changed by alice") ||
		ev.data["target"] != "sw" || ev.data["by"] != "alice" {
		t.Fatalf("event %+v", ev)
	}
	if got := ev.data["changed"].([]string); !slices.Equal(got, []string{"password", "units[0].ports.protected", "units[1]"}) {
		t.Fatalf("changed %q", got)
	}
	want := []string{"sw/1: protected ports 1, 3 -> 1", "sw/2: unit removed"}
	if got := ev.data["safety"].([]string); !slices.Equal(got, want) {
		t.Fatalf("safety %q", got)
	}
	if ev := e.rt.events[1]; ev.kind != core.EventPlanSuperseded || ev.unit != "sw/2" {
		t.Fatalf("event %+v", ev)
	}

	e.rt.events = nil
	if err := e.m.Delete(e.ctx, "sw", out.GetEtag(), true, "bob"); err != nil {
		t.Fatal(err)
	}
	// Unit 1 has the only held plan: the plan of unit 2 is gone already.
	if len(e.rt.events) != 2 || e.rt.events[0].kind != core.EventConfigDeleted || e.rt.events[1].unit != "sw/1" {
		t.Fatalf("events %+v", e.rt.events)
	}
	if _, dropped := e.reset("sw/1"); len(dropped) != 1 {
		t.Fatal("the held plan of a deleted target stays")
	}
	// The unit rows stay, and the same target sees a held first push.
	e.create(simSpec("sw"))
	if first, _ := e.reset("sw/1"); len(first) != 1 {
		t.Fatal("first push")
	}
}

// All users can read the events, but only admins the config.
func TestEventsHaveNoDeviceValues(t *testing.T) {
	e := newEnv(t)
	spec := simSpec("sw")
	spec.Address, spec.Options = "10.9.8.7", map[string]string{"link_flap": "77"}
	e.create(spec)
	if _, err := e.update("sw", func(s *adminv1.TargetSpec) {
		s.Address, s.Options["link_flap"] = "10.9.8.8", "78"
	}); err != nil {
		t.Fatal(err)
	}
	ev := e.rt.events[len(e.rt.events)-1]
	if got := ev.data["safety"].([]string); !slices.Equal(got, []string{"sw: address changed", "sw: options.link_flap changed"}) {
		t.Fatalf("safety %q", got)
	}
	if s := fmt.Sprint(ev); strings.Contains(s, "10.9.8") || strings.Contains(s, "77") || strings.Contains(s, "78") {
		t.Fatalf("a value: %s", s)
	}
}

// compare must know each field of the spec: a field that it does not know is lost without an error.
func TestCompareKnowsAllFields(t *testing.T) {
	off := false // no field has its default value: clearing it must be a change
	full := func() *adminv1.TargetSpec {
		return &adminv1.TargetSpec{
			Name: "sw", Driver: "sim", Address: "192.0.2.1", Username: "u", Password: &adminv1.Secret{Env: "A"},
			Options: map[string]string{"a": "1"}, SecretOptions: map[string]*adminv1.Secret{"b": {Env: "B"}},
			Poll: durationpb.New(5e9), UnhealthyAfter: 5,
			Units: []*adminv1.UnitSpec{{
				Index: 2, Model: "US16P150", Mac: "02:00:00:00:00:01", Serial: "S1",
				Ports: &adminv1.PortSpec{Uplink: 2, Protected: []int32{1, 2}, Map: map[int32]int32{1: 1}},
				Gate:  &adminv1.GateSpec{Enabled: &off, MaxPorts: 3, AutoApprove: []string{"wide-change"}},
			}},
		}
	}
	lookup := func(string) (string, bool) { return "value", true }
	changed := func(next *adminv1.TargetSpec) bool {
		old := full()
		return len(compare(side{old, toConfig(draft{spec: old}, lookup)}, side{next, toConfig(draft{spec: next}, lookup)}, nil).fields) > 0
	}
	if changed(full()) {
		t.Fatal("the same spec is a change")
	}
	// Each field of each message gets cleared, or set when full does not set it.
	count := 0
	walk := func(path string, at func(*adminv1.TargetSpec) protoreflect.Message) {
		fields := at(full()).Descriptor().Fields()
		for i := range fields.Len() {
			f := fields.Get(i)
			name := path + string(f.Name())
			if name == "name" { // cannot change
				continue
			}
			next := full()
			switch m := at(next); {
			case m.Has(f):
				m.Clear(f)
			case f.Kind() == protoreflect.StringKind && !f.IsList() && !f.IsMap():
				m.Set(f, protoreflect.ValueOfString("X"))
			default:
				t.Errorf("full has no %s: add it to this test", name)
				continue
			}
			count++
			if !changed(next) {
				t.Errorf("compare does not see a change of %s", name)
			}
		}
	}
	walk("", func(s *adminv1.TargetSpec) protoreflect.Message { return s.ProtoReflect() })
	walk("units.", func(s *adminv1.TargetSpec) protoreflect.Message { return s.Units[0].ProtoReflect() })
	walk("units.ports.", func(s *adminv1.TargetSpec) protoreflect.Message { return s.Units[0].Ports.ProtoReflect() })
	walk("units.gate.", func(s *adminv1.TargetSpec) protoreflect.Message { return s.Units[0].Gate.ProtoReflect() })
	if count < 18 {
		t.Fatalf("only %d fields", count)
	}
}

// An access point unit has no ports settings: the spec that an editor gets has none, and a request with some is refused.
func TestAccessPointUnit(t *testing.T) {
	e := newEnv(t)
	spec := simSpec("wifi")
	spec.Options = map[string]string{"radios": "2g,5g"}
	spec.Units[0].Model, spec.Units[0].Ports = "UAL6", nil
	if got := e.create(spec).GetSpec().GetUnits()[0]; got.GetPorts() != nil {
		t.Fatalf("ports %v", got.GetPorts())
	}
	if got, err := e.update("wifi", func(s *adminv1.TargetSpec) { s.UnhealthyAfter = 9 }); err != nil || got.GetSpec().GetUnits()[0].GetPorts() != nil {
		t.Fatalf("update: %v, %v", got, err)
	}
	_, err := e.update("wifi", func(s *adminv1.TargetSpec) {
		s.Units[0].Ports = &adminv1.PortSpec{Uplink: 1, Protected: []int32{1, 2}}
	})
	if err == nil || !strings.Contains(err.Error(), "units[0].ports") {
		t.Fatalf("ports of an access point: %v", err)
	}
}

func TestConfigOptions(t *testing.T) {
	o := ConfigOptions()
	drivers := map[string]bool{}
	for _, d := range o.GetDrivers() {
		drivers[d.GetName()] = d.GetDescription() != ""
	}
	if !drivers["sim"] || !drivers["remote"] {
		t.Fatalf("drivers %v", o.GetDrivers())
	}
	i := slices.IndexFunc(o.GetModels(), func(m *adminv1.ModelOption) bool { return m.GetModel() == "US8" })
	if i < 0 || o.GetModels()[i].GetPortCount() < 8 || o.GetModels()[i].GetDisplay() == "" {
		t.Fatalf("models %v", o.GetModels())
	}
	i = slices.IndexFunc(o.GetModels(), func(m *adminv1.ModelOption) bool { return m.GetModel() == "UAL6" })
	if i < 0 || o.GetModels()[i].GetPortCount() != 0 || o.GetModels()[i].GetKind() != adminv1.UnitKind_UNIT_KIND_ACCESS_POINT {
		t.Fatalf("models %v", o.GetModels())
	}
	if slices.ContainsFunc(o.GetModels(), func(m *adminv1.ModelOption) bool { return m.GetModel() == "UP1" }) {
		t.Fatal("a smart plug is not an access point")
	}
	if !slices.Equal(o.GetGateRules(), []string{"first-push", "wide-change", "mgmt-path", "vlan-removal"}) {
		t.Fatalf("rules %v", o.GetGateRules())
	}
}
