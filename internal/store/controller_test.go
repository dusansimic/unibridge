// SPDX-License-Identifier: BSD-2-Clause

package store

import (
	"context"
	"errors"
	"testing"
)

func TestController(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	get := func() (Controller, bool) {
		t.Helper()
		c, ok, err := s.GetController(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return c, ok
	}
	count := func() int {
		t.Helper()
		evs, err := s.ListEvents(ctx, "", 100, 0)
		if err != nil {
			t.Fatal(err)
		}
		return len(evs)
	}
	if c, ok := get(); ok {
		t.Fatalf("new database: %+v", c)
	}
	in := Controller{URL: "https://192.0.2.1", Site: "default", Fingerprint: "ab", KeySealed: "v1:x", UpdatedBy: "alice"}
	if _, err := s.SaveController(ctx, in, "0123456789abcdef", &Event{Kind: "k"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("replace without a row: %v", err)
	}
	ev := &Event{Kind: "k"}
	a, err := s.SaveController(ctx, in, "", ev)
	if err != nil {
		t.Fatal(err)
	}
	if ev.ID == 0 || len(a.ETag) != 16 || a.UpdatedAt.IsZero() {
		t.Fatalf("created %+v, event %+v", a, ev)
	}
	want := in
	want.ETag, want.UpdatedAt = a.ETag, a.UpdatedAt
	if got, ok := get(); !ok || got != want || a != want {
		t.Fatalf("stored %+v", got)
	}
	// A refused write changes nothing and writes no event.
	for name, err := range map[string]error{
		"create again": func() error { _, err := s.SaveController(ctx, Controller{}, "", &Event{Kind: "k"}); return err }(),
		"old etag":     func() error { _, err := s.SaveController(ctx, Controller{}, "old", &Event{Kind: "k"}); return err }(),
		"delete":       s.DeleteController(ctx, "old", &Event{Kind: "k"}),
		"delete empty": s.DeleteController(ctx, "", &Event{Kind: "k"}),
	} {
		if !errors.Is(err, ErrStale) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got, _ := get(); got != want || count() != 1 {
		t.Fatalf("changed: %+v, %d events", got, count())
	}
	b, err := s.SaveController(ctx, Controller{URL: "https://192.0.2.2", Site: "lab", KeyEnv: "UNIFI_KEY"}, a.ETag, &Event{Kind: "k"})
	if err != nil || b.ETag == a.ETag || b.KeySealed != "" || b.KeyEnv != "UNIFI_KEY" || b.Fingerprint != "" {
		t.Fatalf("replaced %+v %v", b, err)
	}
	if err := s.DeleteController(ctx, b.ETag, &Event{Kind: "k"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := get(); ok || count() != 3 {
		t.Fatalf("after delete: %d events", count())
	}
	if err := s.DeleteController(ctx, b.ETag); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete again: %v", err)
	}
}
