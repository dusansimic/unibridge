// SPDX-License-Identifier: BSD-2-Clause

package store

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"sync"
	"testing"
)

func names(t *testing.T, s *SQLite) []string {
	t.Helper()
	list, err := s.ListTargets(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, v := range list {
		out = append(out, v.Name)
	}
	return out
}

// seedUnit makes a unit that did its first push and has one held plan.
func seedUnit(t *testing.T, s *SQLite, id string) {
	t.Helper()
	ctx := context.Background()
	adopted := true
	for _, err := range []error{
		s.UpsertUnit(ctx, Unit{ID: id, Target: "a", Index: 1, MAC: "02:00:00:00:00:01", Serial: "020000000001", Model: "US8"}),
		s.SaveSessionState(ctx, id, `{"k":1}`),
		s.SetRuntimeState(ctx, id, true, &adopted, "connected"),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.CreatePlan(ctx, Plan{UnitID: id, CfgVersion: "v1", Status: PlanHeld}); err != nil {
		t.Fatal(err)
	}
}

func unitState(t *testing.T, s *SQLite, id string) (Unit, int) {
	t.Helper()
	ctx := context.Background()
	u, err := s.GetUnit(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	held, err := s.ListPlans(ctx, PlanFilter{UnitID: id, Status: PlanHeld})
	if err != nil {
		t.Fatal(err)
	}
	return u, len(held)
}

func TestTargets(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)

	if _, ok, err := s.GetTargetImport(ctx); ok || err != nil {
		t.Fatalf("new database: import %v %v", ok, err)
	}
	if list, err := s.ListTargets(ctx); err != nil || len(list) != 0 {
		t.Fatalf("new database: %v %v", list, err)
	}

	a, err := s.SaveTarget(ctx, Target{Name: "b-first", Spec: "{}", Secrets: "v1:x", UpdatedBy: "alice"}, "", UnitReset{})
	if err != nil {
		t.Fatal(err)
	}
	if a.Position != 1 || !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(a.ETag) || a.CreatedAt.IsZero() ||
		!a.UpdatedAt.Equal(a.CreatedAt) || a.Secrets != "v1:x" || a.UpdatedBy != "alice" {
		t.Fatalf("created %+v", a)
	}
	imp, ok, err := s.GetTargetImport(ctx)
	if !ok || err != nil || imp.FileHash != "" || imp.At.IsZero() {
		t.Fatalf("import row after a create: %+v %v %v", imp, ok, err)
	}
	b, err := s.SaveTarget(ctx, Target{Name: "a-second", Spec: "{}"}, "", UnitReset{})
	if err != nil || b.Position != 2 || b.ETag == a.ETag {
		t.Fatalf("second: %+v %v", b, err)
	}
	if _, err := s.SaveTarget(ctx, Target{Name: "a-second", Spec: "x"}, "", UnitReset{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("create of a name that exists: %v", err)
	}
	if got := names(t, s); !slices.Equal(got, []string{"b-first", "a-second"}) {
		t.Fatalf("order by position: %v", got)
	}
	if err := s.ImportTargets(ctx, []Target{{Name: "c", Spec: "{}"}}, "h"); !errors.Is(err, ErrConflict) {
		t.Fatalf("import after a create: %v", err)
	}

	up, err := s.SaveTarget(ctx, Target{Name: "b-first", Position: 9, Spec: `{"n":1}`, UpdatedBy: "bob"}, a.ETag, UnitReset{})
	if err != nil {
		t.Fatal(err)
	}
	if up.ETag == a.ETag || up.Position != 1 || !up.CreatedAt.Equal(a.CreatedAt) || up.Spec != `{"n":1}` || up.Secrets != "" || up.UpdatedBy != "bob" {
		t.Fatalf("updated %+v", up)
	}
	if got, err := s.GetTarget(ctx, "b-first"); err != nil || got != up {
		t.Fatalf("GetTarget: %+v %v", got, err)
	}
	if _, err := s.SaveTarget(ctx, Target{Name: "b-first", Spec: "old"}, a.ETag, UnitReset{}); !errors.Is(err, ErrStale) {
		t.Fatalf("old etag: %v", err)
	}
	if _, err := s.SaveTarget(ctx, Target{Name: "none", Spec: "{}"}, a.ETag, UnitReset{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update of a missing target: %v", err)
	}
	if _, err := s.GetTarget(ctx, "none"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetTarget of a missing target: %v", err)
	}

	for name, expect := range map[string]string{"b-first": a.ETag, "a-second": ""} {
		if err := s.DeleteTarget(ctx, name, expect, UnitReset{}); !errors.Is(err, ErrStale) {
			t.Fatalf("delete %s with a wrong etag: %v", name, err)
		}
	}
	if err := s.DeleteTarget(ctx, "b-first", up.ETag, UnitReset{}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteTarget(ctx, "b-first", up.ETag, UnitReset{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	if err := s.DeleteTarget(ctx, "a-second", b.ETag, UnitReset{}); err != nil {
		t.Fatal(err)
	}
	// The import stays when all targets are gone, so the file is not imported again.
	if _, ok, err := s.GetTargetImport(ctx); !ok || err != nil {
		t.Fatalf("import row after the deletes: %v %v", ok, err)
	}
}

func TestImportTargets(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)

	// A failed import writes nothing.
	if err := s.ImportTargets(ctx, []Target{{Name: "x", Spec: "{}"}, {Name: "x", Spec: "{}"}}, "h"); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate names: %v", err)
	}
	if _, ok, err := s.GetTargetImport(ctx); ok || err != nil || len(names(t, s)) != 0 {
		t.Fatalf("a failed import left data: %v %v %v", ok, err, names(t, s))
	}

	if err := s.ImportTargets(ctx, []Target{{Name: "z", Spec: "1"}, {Name: "a", Spec: "2", Secrets: "v1:x"}}, "hash"); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListTargets(ctx)
	if err != nil || len(list) != 2 || list[0].Name != "z" || list[1].Secrets != "v1:x" || list[0].Position != 1 ||
		list[1].Position != 2 || list[0].ETag == "" || list[0].ETag == list[1].ETag {
		t.Fatalf("imported %+v %v", list, err)
	}
	if imp, ok, err := s.GetTargetImport(ctx); !ok || err != nil || imp.FileHash != "hash" {
		t.Fatalf("import row: %+v %v %v", imp, ok, err)
	}
	if err := s.ImportTargets(ctx, []Target{{Name: "other", Spec: "{}"}}, "h2"); !errors.Is(err, ErrConflict) {
		t.Fatalf("second import: %v", err)
	}
	// A create after the import keeps the import row.
	if _, err := s.SaveTarget(ctx, Target{Name: "new", Spec: "{}"}, "", UnitReset{}); err != nil {
		t.Fatal(err)
	}
	if imp, _, _ := s.GetTargetImport(ctx); imp.FileHash != "hash" {
		t.Fatalf("file hash changed: %q", imp.FileHash)
	}
}

func TestUnitReset(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	seedUnit(t, s, "a/1")
	seedUnit(t, s, "a/2")
	seedUnit(t, s, "a/3")

	tg, err := s.SaveTarget(ctx, Target{Name: "a", Spec: "{}"}, "", UnitReset{FirstPush: []string{"a/1", "none/1"}, DropHeld: []string{"none/1"}})
	if err != nil {
		t.Fatal(err)
	}
	u, held := unitState(t, s, "a/1")
	if u.FirstPushDone || held != 1 || u.SessionState == "" || u.Adopted == nil {
		t.Fatalf("first-push reset: %+v held %d", u, held)
	}

	tg, err = s.SaveTarget(ctx, Target{Name: "a", Spec: "{}"}, tg.ETag, UnitReset{DropHeld: []string{"a/2"}})
	if err != nil {
		t.Fatal(err)
	}
	if u, held := unitState(t, s, "a/2"); !u.FirstPushDone || held != 0 {
		t.Fatalf("drop held: %+v held %d", u, held)
	}

	// A stale write changes no unit.
	if _, err := s.SaveTarget(ctx, Target{Name: "a", Spec: "{}"}, "old", UnitReset{FirstPush: []string{"a/3"}, DropHeld: []string{"a/3"}}); !errors.Is(err, ErrStale) {
		t.Fatalf("stale: %v", err)
	}
	if u, held := unitState(t, s, "a/3"); !u.FirstPushDone || held != 1 {
		t.Fatalf("a stale write changed the unit: %+v held %d", u, held)
	}

	if err := s.DeleteTarget(ctx, "a", tg.ETag, UnitReset{DropHeld: []string{"a/3"}}); err != nil {
		t.Fatal(err)
	}
	// The unit row stays.
	if u, held := unitState(t, s, "a/3"); held != 0 || u.Adopted == nil {
		t.Fatalf("delete: %+v held %d", u, held)
	}

	if err := s.ResetAdoption(ctx, "a/3"); err != nil {
		t.Fatal(err)
	}
	u, _ = unitState(t, s, "a/3")
	if u.SessionState != "" || u.FirstPushDone || u.Adopted != nil || u.InformState != "" || u.MAC == "" {
		t.Fatalf("reset adoption: %+v", u)
	}
	if err := s.ResetAdoption(ctx, "none/1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reset of a missing unit: %v", err)
	}
}

// A failure in the unit reset rolls back the whole write.
func TestTargetRollback(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	seedUnit(t, s, "a/1")
	seedUnit(t, s, "a/2")
	// The reset of a/1 works, then the plans of a/2 cannot change.
	if _, err := s.wdb.ExecContext(ctx, `CREATE TRIGGER fail_plans BEFORE UPDATE ON plans BEGIN SELECT RAISE(ABORT, 'test failure'); END`); err != nil {
		t.Fatal(err)
	}
	reset := UnitReset{FirstPush: []string{"a/1"}, DropHeld: []string{"a/2"}}
	untouched := func() {
		t.Helper()
		if u, _ := unitState(t, s, "a/1"); !u.FirstPushDone {
			t.Fatal("the first-push mark was cleared")
		}
		if _, held := unitState(t, s, "a/2"); held != 1 {
			t.Fatal("the held plan is gone")
		}
	}

	noEvents := func() {
		t.Helper()
		if evs, err := s.ListEvents(ctx, "", 10, 0); err != nil || len(evs) != 0 {
			t.Fatalf("an event of a write that failed: %+v %v", evs, err)
		}
	}

	if _, err := s.SaveTarget(ctx, Target{Name: "a", Spec: "{}"}, "", reset, &Event{Kind: "k"}); err == nil {
		t.Fatal("create: want an error")
	}
	if _, ok, _ := s.GetTargetImport(ctx); ok || len(names(t, s)) != 0 {
		t.Fatalf("create was not rolled back: %v %v", ok, names(t, s))
	}
	untouched()
	noEvents()

	tg, err := s.SaveTarget(ctx, Target{Name: "a", Spec: "{}"}, "", UnitReset{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveTarget(ctx, Target{Name: "a", Spec: "new"}, tg.ETag, reset, &Event{Kind: "k"}); err == nil {
		t.Fatal("update: want an error")
	}
	if err := s.DeleteTarget(ctx, "a", tg.ETag, reset, &Event{Kind: "k"}); err == nil {
		t.Fatal("delete: want an error")
	}
	if got, err := s.GetTarget(ctx, "a"); err != nil || got != tg {
		t.Fatalf("update or delete was not rolled back: %+v %v", got, err)
	}
	untouched()
	noEvents()

	ev := &Event{Kind: "deleted"}
	if err := s.DeleteTarget(ctx, "a", tg.ETag, UnitReset{}, ev); err != nil || ev.ID == 0 || ev.At.IsZero() {
		t.Fatalf("%+v %v", ev, err)
	}
	if evs, err := s.ListEvents(ctx, "", 10, 0); err != nil || len(evs) != 1 || evs[0].ID != ev.ID || evs[0].Kind != "deleted" {
		t.Fatalf("%+v %v", evs, err)
	}
}

// Two writers with the same etag: one wins, the other gets ErrStale. They use two handles, as two processes do.
func TestTargetConcurrentWriters(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	other, err := OpenSQLite(ctx, s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	tg, err := s.SaveTarget(ctx, Target{Name: "a", Spec: "{}"}, "", UnitReset{})
	if err != nil {
		t.Fatal(err)
	}
	for range 20 {
		stores := []*SQLite{s, s, other, other}
		errs := make([]error, len(stores))
		var wg sync.WaitGroup
		for i, st := range stores {
			wg.Go(func() {
				_, errs[i] = st.SaveTarget(ctx, Target{Name: "a", Spec: "{}"}, tg.ETag, UnitReset{})
			})
		}
		wg.Wait()
		won := 0
		for _, err := range errs {
			switch {
			case err == nil:
				won++
			case !errors.Is(err, ErrStale):
				t.Fatalf("loser: %v", err)
			}
		}
		if won != 1 {
			t.Fatalf("%d writers won", won)
		}
		if tg, err = s.GetTarget(ctx, "a"); err != nil {
			t.Fatal(err)
		}
	}
}
