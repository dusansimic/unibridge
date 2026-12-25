// SPDX-License-Identifier: BSD-2-Clause

package admin

import (
	"strings"
	"sync"
	"time"
)

const (
	throttleMaxFailures = 5
	throttleWindow      = 15 * time.Minute
)

// throttle limits failed logins per username+IP in memory.
type throttle struct {
	mu   sync.Mutex
	now  func() time.Time
	fail map[string][]time.Time
}

func newThrottle(now func() time.Time) *throttle {
	return &throttle{now: now, fail: map[string][]time.Time{}}
}

func throttleKey(username, ip string) string {
	return strings.ToLower(username) + "|" + ip
}

func (t *throttle) prune(key string) []time.Time {
	cut := t.now().Add(-throttleWindow)
	fs := t.fail[key]
	i := 0
	for i < len(fs) && !fs[i].After(cut) {
		i++
	}
	fs = fs[i:]
	if len(fs) == 0 {
		delete(t.fail, key)
		return nil
	}
	t.fail[key] = fs
	return fs
}

// retryAfter returns how long the key stays blocked because of too many recent failures, or 0.
// It counts failures only and does not know if the username exists.
func (t *throttle) retryAfter(key string) time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	fs := t.prune(key)
	if len(fs) < throttleMaxFailures {
		return 0
	}
	// The key opens when this failure leaves the window.
	return fs[len(fs)-throttleMaxFailures].Add(throttleWindow).Sub(t.now())
}

func (t *throttle) failure(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.prune(key)
	t.fail[key] = append(t.fail[key], t.now())
	if len(t.fail) > 10000 { // bound memory
		for k := range t.fail {
			t.prune(k)
		}
	}
}

func (t *throttle) reset(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.fail, key)
}
