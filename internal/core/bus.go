// SPDX-License-Identifier: BSD-2-Clause

package core

import (
	"context"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dusansimic/unibridge/internal/store"
)

func lookupEnv(k string) (string, bool) { return os.LookupEnv(k) }

const subscriberBuffer = 64

// bus stores events and fans them out to subscribers without ever blocking the sender.
type bus struct {
	st  store.Store
	log *slog.Logger
	now func() time.Time

	mu      sync.Mutex
	next    int
	subs    map[int]chan Event
	closed  bool
	dropped atomic.Uint64
}

func newBus(st store.Store, log *slog.Logger, now func() time.Time) *bus {
	return &bus{st: st, log: log, now: now, subs: map[int]chan Event{}}
}

// emit persists the event and sends it to every subscriber. A full subscriber channel drops the event.
func (b *bus) emit(unitID, kind, msg string, data map[string]any) Event {
	ev := Event{UnitID: unitID, Kind: kind, Message: msg, Data: data, At: b.now()}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if saved, err := b.st.InsertEvent(ctx, store.Event{UnitID: unitID, Kind: kind, Message: msg, Data: data, At: ev.At}); err == nil {
		ev.ID, ev.At = saved.ID, saved.At
	} else {
		b.log.Error("saving an event failed", "unit", unitID, "kind", kind, "error", err)
	}
	b.publish(ev)
	return ev
}

// publish sends an event to every subscriber. It does not store it.
func (b *bus) publish(ev Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, ch := range b.subs {
		select {
		case ch <- ev:
		default:
			b.dropped.Add(1)
		}
	}
}

func (b *bus) subscribe() (<-chan Event, func()) {
	ch := make(chan Event, subscriberBuffer)
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		close(ch)
		return ch, func() {}
	}
	id := b.next
	b.next++
	b.subs[id] = ch
	b.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if c, ok := b.subs[id]; ok {
				delete(b.subs, id)
				close(c)
			}
		})
	}
}

func (b *bus) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	for id, ch := range b.subs {
		delete(b.subs, id)
		close(ch)
	}
}
