// SPDX-License-Identifier: BSD-2-Clause

package driver

import (
	"fmt"
	"sort"
	"sync"
)

// Registered describes a registered driver.
type Registered struct {
	Name        string
	Description string
}

type entry struct {
	desc    string
	factory Factory
}

type registry struct {
	mu      sync.RWMutex
	entries map[string]entry
}

func newRegistry() *registry { return &registry{entries: map[string]entry{}} }

func (r *registry) register(name, description string, f Factory) {
	if name == "" || f == nil {
		panic("driver: Register needs a name and a factory")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.entries[name]; dup {
		panic(fmt.Sprintf("driver: duplicate registration of %q", name))
	}
	r.entries[name] = entry{desc: description, factory: f}
}

func (r *registry) lookup(name string) (Factory, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.entries[name]
	if !ok {
		return nil, fmt.Errorf("driver: unknown driver %q", name)
	}
	return e.factory, nil
}

func (r *registry) list() []Registered {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Registered, 0, len(r.entries))
	for n, e := range r.entries {
		out = append(out, Registered{Name: n, Description: e.desc})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// defaultRegistry is the only global mutable state: drivers register from init().
var defaultRegistry = newRegistry()

// Register adds a driver. It panics on a duplicate name. Call it from init().
func Register(name, description string, f Factory) { defaultRegistry.register(name, description, f) }

// Lookup returns the factory of a registered driver.
func Lookup(name string) (Factory, error) { return defaultRegistry.lookup(name) }

// List returns all registered drivers sorted by name.
func List() []Registered { return defaultRegistry.list() }
