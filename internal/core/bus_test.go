// SPDX-License-Identifier: BSD-2-Clause

package core

import (
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/dusansimic/unibridge/internal/store"
)

func TestBusDropsForSlowSubscribers(t *testing.T) {
	st, err := store.OpenSQLite(t.Context(), filepath.Join(t.TempDir(), "b.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	b := newBus(st, slog.New(slog.DiscardHandler), time.Now)
	slow, unsubSlow := b.subscribe() // never read
	fast, unsubFast := b.subscribe()
	defer unsubFast()

	got := 0
	for i := range subscriberBuffer + 20 {
		ev := b.emit("u/1", EventError, "n", map[string]any{"i": i})
		if ev.ID == 0 {
			t.Fatal("event must be persisted and get an ID")
		}
		<-fast
		got++
	}
	if len(slow) != subscriberBuffer {
		t.Fatalf("slow channel holds %d", len(slow))
	}
	if d := b.dropped.Load(); d != 20 {
		t.Fatalf("dropped %d, want 20", d)
	}
	if got != subscriberBuffer+20 {
		t.Fatal("the fast subscriber must get every event")
	}
	unsubSlow()
	unsubSlow()
	b.close()
	b.close()
	if _, ok := <-fast; ok {
		t.Fatal("close must close the channels")
	}
}
