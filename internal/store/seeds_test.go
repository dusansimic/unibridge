// SPDX-License-Identifier: BSD-2-Clause

package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

func TestSeeds(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	in := Seed{
		UnitID: "sw/1", Status: SeedRunning, CreatedBy: "alice", Changes: []*modelv1.Change{{Port: 2, NewValue: "U:20"}},
		Writes: []*adminv1.SeedWrite{{Vlan: 20}, {Port: 2, Fields: []*adminv1.SeedField{{Name: "forward", After: "native"}}}},
	}
	first, err := s.CreateSeed(ctx, in)
	if err != nil || first.ID == 0 || first.CreatedAt.IsZero() || !first.FinishedAt.IsZero() {
		t.Fatal(first, err)
	}
	if _, err := s.CreateSeed(ctx, Seed{UnitID: "other/1", Status: SeedApplied}); err != nil {
		t.Fatal(err)
	}
	if running, err := s.ListRunningSeeds(ctx); err != nil || len(running) != 1 || running[0].ID != first.ID {
		t.Fatal(running, err)
	}

	first.Status, first.Error, first.FinishedAt = SeedFailed, "no", time.UnixMilli(5000)
	first.Writes[0].Status = adminv1.SeedWriteStatus_SEED_WRITE_STATUS_FAILED
	ev := &Event{UnitID: "sw/1", Kind: "seed.failed"}
	if err := s.UpdateSeed(ctx, first, ev); err != nil || ev.ID == 0 {
		t.Fatal(err, ev)
	}
	got, err := s.ListSeeds(ctx, "sw/1")
	if err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
	g := got[0]
	if g.Status != SeedFailed || g.Error != "no" || !g.FinishedAt.Equal(time.UnixMilli(5000)) || g.CreatedBy != "alice" ||
		len(g.Writes) != 2 || !proto.Equal(g.Writes[0], first.Writes[0]) || !proto.Equal(g.Changes[0], in.Changes[0]) {
		t.Fatalf("%+v", g)
	}

	// The event and the change are one transaction.
	lost := &Event{Kind: "seed.applied"}
	if err := s.UpdateSeed(ctx, Seed{ID: 99}, lost); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if evs, err := s.ListEvents(ctx, "", 10, 0); err != nil || len(evs) != 1 {
		t.Fatal(evs, err)
	}
}
