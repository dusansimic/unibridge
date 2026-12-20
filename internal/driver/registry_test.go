// SPDX-License-Identifier: BSD-2-Clause

package driver

import (
	"context"
	"testing"
)

func nopFactory(context.Context, TargetConfig) (Target, error) { return nil, nil }

func TestRegistry(t *testing.T) {
	r := newRegistry()
	r.register("b", "second", nopFactory)
	r.register("a", "first", nopFactory)

	if _, err := r.lookup("a"); err != nil {
		t.Fatalf("lookup a: %v", err)
	}
	if _, err := r.lookup("zzz"); err == nil {
		t.Fatal("lookup of unknown driver must fail")
	}
	got := r.list()
	if len(got) != 2 || got[0].Name != "a" || got[1].Name != "b" || got[0].Description != "first" {
		t.Fatalf("list not sorted or wrong: %+v", got)
	}
}

func TestRegistryPanics(t *testing.T) {
	tests := []struct {
		name string
		fn   func(r *registry)
	}{
		{"duplicate", func(r *registry) { r.register("x", "", nopFactory); r.register("x", "", nopFactory) }},
		{"empty name", func(r *registry) { r.register("", "", nopFactory) }},
		{"nil factory", func(r *registry) { r.register("y", "", nil) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("expected panic")
				}
			}()
			tt.fn(newRegistry())
		})
	}
}

func TestDefaultRegistry(t *testing.T) {
	// The default registry works through the package-level functions.
	Register("registry-test", "test driver", nopFactory)
	if _, err := Lookup("registry-test"); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range List() {
		if d.Name == "registry-test" {
			found = true
		}
	}
	if !found {
		t.Fatal("driver missing from List")
	}
}
