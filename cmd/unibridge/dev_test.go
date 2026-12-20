// SPDX-License-Identifier: BSD-2-Clause

package main

import (
	"context"
	"testing"
	"time"
)

func TestFakeControllerStartsAndStops(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- cmdDevFakeController(ctx, []string{"--listen", "127.0.0.1:0", "--scenario", "none"}) }()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("fake controller did not stop")
	}
}

func TestFakeControllerBadScenario(t *testing.T) {
	if err := cmdDevFakeController(t.Context(), []string{"--listen", "127.0.0.1:0", "--scenario", "no-such-scenario"}); err == nil {
		t.Fatal("want error")
	}
}
