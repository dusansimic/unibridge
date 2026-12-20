// SPDX-License-Identifier: BSD-2-Clause

package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

func openTest(t *testing.T) *SQLite {
	t.Helper()
	s, err := OpenSQLite(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestUsers(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)

	u, err := s.CreateUser(ctx, "alice", "hash1", true)
	if err != nil {
		t.Fatal(err)
	}
	if u.ID == 0 || !u.IsAdmin || u.Username != "alice" {
		t.Fatalf("unexpected user %+v", u)
	}
	if _, err := s.CreateUser(ctx, "alice", "x", false); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate user: want ErrConflict, got %v", err)
	}
	got, err := s.GetUserByUsername(ctx, "alice")
	if err != nil || got.ID != u.ID {
		t.Fatalf("GetUserByUsername: %+v %v", got, err)
	}
	if _, err := s.GetUserByID(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if _, err := s.CreateUser(ctx, "bob", "h", false); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListUsers(ctx)
	if err != nil || len(list) != 2 || list[0].Username != "alice" {
		t.Fatalf("ListUsers: %+v %v", list, err)
	}
	if err := s.UpdateUserPassword(ctx, u.ID, "hash2"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetUserByID(ctx, u.ID)
	if got.PasswordHash != "hash2" {
		t.Fatalf("password not updated: %q", got.PasswordHash)
	}
	if err := s.UpdateUserPassword(ctx, 999, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if err := s.DeleteUser(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUser(ctx, u.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestSessions(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	u, _ := s.CreateUser(ctx, "alice", "h", false)
	now := time.Now().Truncate(time.Millisecond)

	mk := func(id string, exp time.Time) Session {
		return Session{IDHash: id, UserID: u.ID, CreatedAt: now, LastSeenAt: now, ExpiresAt: exp, UserAgent: "ua", IP: "1.2.3.4"}
	}
	if err := s.CreateSession(ctx, mk("a", now.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSession(ctx, mk("b", now.Add(-time.Hour))); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetSession(ctx, "a")
	if err != nil || !got.ExpiresAt.Equal(now.Add(time.Hour)) || got.UserAgent != "ua" {
		t.Fatalf("GetSession: %+v %v", got, err)
	}
	later := now.Add(time.Minute)
	if err := s.TouchSession(ctx, "a", later); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetSession(ctx, "a")
	if !got.LastSeenAt.Equal(later) {
		t.Fatalf("touch not applied: %v", got.LastSeenAt)
	}
	if err := s.TouchSession(ctx, "zzz", later); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	all, _ := s.ListSessions(ctx)
	forUser, _ := s.ListSessionsForUser(ctx, u.ID)
	if len(all) != 2 || len(forUser) != 2 {
		t.Fatalf("list sizes: %d %d", len(all), len(forUser))
	}
	n, err := s.DeleteExpiredSessions(ctx, now)
	if err != nil || n != 1 {
		t.Fatalf("DeleteExpired: %d %v", n, err)
	}
	if err := s.DeleteSession(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSession(ctx, "a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	_ = s.CreateSession(ctx, mk("c", now.Add(time.Hour)))
	if err := s.DeleteSessionsForUser(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.ListSessions(ctx); len(l) != 0 {
		t.Fatalf("sessions left: %d", len(l))
	}
	// Deleting a user cascades to its sessions.
	_ = s.CreateSession(ctx, mk("d", now.Add(time.Hour)))
	_ = s.DeleteUser(ctx, u.ID)
	if l, _ := s.ListSessions(ctx); len(l) != 0 {
		t.Fatalf("cascade failed: %d sessions", len(l))
	}
}

func TestUnits(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	u := Unit{ID: "lab/1", Target: "lab", Index: 1, MAC: "02:00:00:00:00:01", Serial: "020000000001", Model: "US8"}
	if err := s.UpsertUnit(ctx, u); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSessionState(ctx, u.ID, `{"a":1}`); err != nil {
		t.Fatal(err)
	}
	// Upsert must not clobber runtime state.
	u.Model = "USMINI"
	if err := s.UpsertUnit(ctx, u); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetUnit(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Model != "USMINI" || got.SessionState != `{"a":1}` || got.Healthy || !got.LastInformAt.IsZero() || got.Adopted != nil {
		t.Fatalf("unexpected unit %+v", got)
	}
	at := time.Now().Truncate(time.Millisecond)
	if err := s.SetHealth(ctx, u.ID, true, at); err != nil {
		t.Fatal(err)
	}
	if err := s.SetHealth(ctx, u.ID, false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetUnit(ctx, u.ID)
	if got.Healthy || !got.LastInformAt.Equal(at) {
		t.Fatalf("health/last inform wrong: %+v", got)
	}
	yes := true
	if err := s.SetRuntimeState(ctx, u.ID, true, &yes, "connected"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetUnit(ctx, u.ID)
	if !got.FirstPushDone || got.Adopted == nil || !*got.Adopted || got.InformState != "connected" {
		t.Fatalf("runtime state wrong: %+v", got)
	}
	_ = s.UpsertUnit(ctx, Unit{ID: "lab/2", Target: "lab", Index: 2, MAC: "m", Serial: "s", Model: "US8"})
	list, err := s.ListUnits(ctx)
	if err != nil || len(list) != 2 || list[0].ID != "lab/1" {
		t.Fatalf("ListUnits: %+v %v", list, err)
	}
	if _, err := s.GetUnit(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if err := s.SaveSessionState(ctx, "nope", "{}"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestPlans(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	_ = s.UpsertUnit(ctx, Unit{ID: "lab/1", Target: "lab", Index: 1, MAC: "m", Serial: "s", Model: "US8"})
	_ = s.UpsertUnit(ctx, Unit{ID: "lab/2", Target: "lab", Index: 2, MAC: "m2", Serial: "s2", Model: "US8"})

	mk := func(unit string, st PlanStatus) Plan {
		return Plan{
			UnitID: unit, CfgVersion: "cfg1", SystemCfgSHA256: "abc", Status: st,
			Changes:     []*modelv1.Change{{Kind: modelv1.ChangeKind_CHANGE_KIND_PORT_PVID, Port: 3, OldValue: "1", NewValue: "10", Tags: []string{"protected-port"}}},
			GateReasons: []string{"first-push"},
		}
	}
	p1, err := s.CreatePlan(ctx, mk("lab/1", PlanHeld))
	if err != nil {
		t.Fatal(err)
	}
	if p1.ID == 0 || len(p1.Changes) != 1 || p1.Changes[0].GetNewValue() != "10" || p1.Changes[0].GetTags()[0] != "protected-port" {
		t.Fatalf("unexpected plan %+v", p1)
	}
	p2, _ := s.CreatePlan(ctx, mk("lab/1", PlanHeld))
	p3, _ := s.CreatePlan(ctx, mk("lab/2", PlanHeld))

	n, err := s.SupersedeHeld(ctx, "lab/1")
	if err != nil || n != 2 {
		t.Fatalf("SupersedeHeld: %d %v", n, err)
	}
	got, _ := s.GetPlan(ctx, p2.ID)
	if got.Status != PlanSuperseded || got.DecidedAt.IsZero() {
		t.Fatalf("not superseded: %+v", got)
	}
	held, err := s.ListPlans(ctx, PlanFilter{Status: PlanHeld})
	if err != nil || len(held) != 1 || held[0].ID != p3.ID {
		t.Fatalf("held plans: %+v %v", held, err)
	}
	byUnit, _ := s.ListPlans(ctx, PlanFilter{UnitID: "lab/1"})
	if len(byUnit) != 2 || byUnit[0].ID != p2.ID {
		t.Fatalf("by unit (newest first): %+v", byUnit)
	}
	all, _ := s.ListPlans(ctx, PlanFilter{Limit: 2})
	if len(all) != 2 {
		t.Fatalf("limit: %d", len(all))
	}
	res := &modelv1.ApplyResult{Results: []*modelv1.ChangeResult{{ChangeIndex: 0, Ok: false, Error: "boom"}}}
	if err := s.SetPlanStatus(ctx, p3.ID, PlanFailed, "alice", res); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetPlan(ctx, p3.ID)
	if got.Status != PlanFailed || got.DecidedBy != "alice" || got.Result.GetResults()[0].GetError() != "boom" {
		t.Fatalf("status/result: %+v", got)
	}
	if err := s.SetPlanStatus(ctx, 999, PlanApplied, "x", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	// Foreign key: plan for an unknown unit is rejected.
	if _, err := s.CreatePlan(ctx, mk("ghost/1", PlanHeld)); err == nil {
		t.Fatal("expected foreign key error")
	}
}

func TestPlanCommitErrors(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	_ = s.UpsertUnit(ctx, Unit{ID: "lab/1", Target: "lab", Index: 1, MAC: "m", Serial: "s", Model: "US8"})
	want := []CommitError{{Key: "switch.port.1.pvid", Message: "port 1 is protected"}}
	p, err := s.CreatePlan(ctx, Plan{UnitID: "lab/1", CfgVersion: "v", Status: PlanHeld, CommitErrors: want})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.CommitErrors) != 1 || p.CommitErrors[0] != want[0] {
		t.Fatalf("commit errors lost: %+v", p.CommitErrors)
	}
	if err := s.SetPlanCommitErrors(ctx, p.ID, nil); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetPlan(ctx, p.ID)
	if len(got.CommitErrors) != 0 {
		t.Fatalf("commit errors not cleared: %+v", got.CommitErrors)
	}
	if err := s.SetPlanCommitErrors(ctx, 999, want); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestEvents(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	base := time.Now().Truncate(time.Millisecond)
	var ids []int64
	for i, unit := range []string{"a/1", "a/1", "b/1", "a/1"} {
		e, err := s.InsertEvent(ctx, Event{UnitID: unit, Kind: "health", Message: "m", Data: map[string]any{"n": float64(i)}, At: base.Add(time.Duration(i) * time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, e.ID)
	}
	all, err := s.ListEvents(ctx, "", 10, 0)
	if err != nil || len(all) != 4 || all[0].ID != ids[3] || all[0].Data["n"] != float64(3) {
		t.Fatalf("all: %+v %v", all, err)
	}
	a, _ := s.ListEvents(ctx, "a/1", 10, 0)
	if len(a) != 3 {
		t.Fatalf("unit filter: %d", len(a))
	}
	page, _ := s.ListEvents(ctx, "", 2, ids[2])
	if len(page) != 2 || page[0].ID != ids[1] {
		t.Fatalf("paging: %+v", page)
	}
	n, err := s.DeleteEventsOlderThan(ctx, base.Add(90*time.Minute))
	if err != nil || n != 2 {
		t.Fatalf("DeleteOlderThan: %d %v", n, err)
	}
	if rest, _ := s.ListEvents(ctx, "", 10, 0); len(rest) != 2 {
		t.Fatalf("left: %d", len(rest))
	}
}

func TestUnhandledKeys(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	t1 := time.Now().Truncate(time.Millisecond)
	t2 := t1.Add(time.Minute)
	_ = s.TouchUnhandledKey(ctx, "a/1", "foo.bar", t1)
	_ = s.TouchUnhandledKey(ctx, "a/1", "foo.bar", t2)
	_ = s.TouchUnhandledKey(ctx, "b/1", "baz", t1)
	l, err := s.ListUnhandledKeys(ctx, "a/1")
	if err != nil || len(l) != 1 {
		t.Fatalf("list: %+v %v", l, err)
	}
	if l[0].Count != 2 || !l[0].FirstSeen.Equal(t1) || !l[0].LastSeen.Equal(t2) {
		t.Fatalf("counters: %+v", l[0])
	}
	if all, _ := s.ListUnhandledKeys(ctx, ""); len(all) != 2 {
		t.Fatalf("all: %d", len(all))
	}
}

func TestBackupAndReopen(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	_, _ = s.CreateUser(ctx, "alice", "h", true)
	dest := filepath.Join(t.TempDir(), "backup.db")
	if err := s.Backup(ctx, dest); err != nil {
		t.Fatal(err)
	}
	if err := s.Backup(ctx, dest); err == nil {
		t.Fatal("second backup to the same path must fail")
	}
	b, err := OpenSQLite(ctx, dest)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	if _, err := b.GetUserByUsername(ctx, "alice"); err != nil {
		t.Fatalf("backup lacks data: %v", err)
	}
}
