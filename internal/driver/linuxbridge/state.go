// SPDX-License-Identifier: BSD-2-Clause

package linuxbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

// stateFile keeps the port settings, which the kernel loses at a reboot. It has only what UniFi
// asked for and what the port then had, so a restore never brings back anything else.
type stateFile struct {
	Version int    `json:"v"`
	Bridge  string `json:"bridge"`
	// BootID and BridgeIndex name the bridge that had all these settings in effect.
	BootID      string               `json:"boot_id"`
	BridgeIndex int                  `json:"bridge_index"`
	Ports       map[string]savedPort `json:"ports"`
}

type savedPort struct {
	Enabled *bool       `json:"enabled,omitempty"` // nil: UniFi did not set it
	VLANs   *savedVLANs `json:"vlans,omitempty"`   // nil: UniFi did not set them
}

type savedVLANs struct {
	PVID     int32   `json:"pvid"` // 0: none
	Untagged []int32 `json:"untagged"`
	Tagged   []int32 `json:"tagged"`
}

func toSaved(vlans map[int32]vlanFlags) *savedVLANs {
	s := &savedVLANs{PVID: pvidOf(vlans), Untagged: []int32{}, Tagged: []int32{}}
	for _, id := range slices.Sorted(maps.Keys(vlans)) {
		if vlans[id].untagged {
			s.Untagged = append(s.Untagged, id)
		} else {
			s.Tagged = append(s.Tagged, id)
		}
	}
	return s
}

func (s savedPort) want() portWant {
	w := portWant{enabled: s.Enabled}
	if s.VLANs == nil {
		return w
	}
	w.vlans = map[int32]vlanFlags{}
	for _, id := range s.VLANs.Untagged {
		w.vlans[id] = vlanFlags{untagged: true, pvid: id == s.VLANs.PVID}
	}
	for _, id := range s.VLANs.Tagged {
		w.vlans[id] = vlanFlags{pvid: id == s.VLANs.PVID}
	}
	return w
}

func (s savedPort) valid() bool {
	if s.VLANs == nil {
		return true
	}
	v := s.want().vlans
	for id := range v {
		if id < 1 || id > maxVLANID {
			return false
		}
	}
	_, carried := v[s.VLANs.PVID]
	return s.VLANs.PVID == 0 || carried
}

// inEffect tells if p has the saved settings.
func (s savedPort) inEffect(p *portState) bool {
	w := s.want()
	return (w.enabled == nil || *w.enabled == p.up) && (w.vlans == nil || maps.Equal(w.vlans, p.vlans))
}

// load reads the state file. A missing file gives an empty state.
func (t *Target) load() (stateFile, error) {
	var f stateFile
	data, err := os.ReadFile(t.stateFile)
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &f)
	}
	switch {
	case err != nil:
	case f.Version != 1:
		err = fmt.Errorf("unknown version %d", f.Version)
	case f.Bridge != t.bridge:
		err = fmt.Errorf("it is for the bridge %q", f.Bridge)
	default:
		for name, p := range f.Ports {
			if !p.valid() {
				err = fmt.Errorf("the VLANs of %s are not valid", name)
			}
		}
	}
	if err != nil {
		return f, fmt.Errorf("state file %s: %w; delete the file to start without saved settings", t.stateFile, err)
	}
	return f, nil
}

// restore writes the saved settings again when the kernel lost them: after a reboot or when the
// bridge was made again. A restart of the process alone never writes.
func (t *Target) restore(ctx context.Context, st *bridgeState) error {
	probe, err := os.CreateTemp(filepath.Dir(t.stateFile), ".linux-bridge-*")
	if err != nil {
		return fmt.Errorf("the directory of state_file is not writable: %w", err)
	}
	_ = probe.Close()
	_ = os.Remove(probe.Name())
	f, err := t.load()
	if err != nil {
		return err
	}
	t.saved = stateFile{Version: 1, Bridge: t.bridge, BootID: f.BootID, BridgeIndex: f.BridgeIndex, Ports: map[string]savedPort{}}
	want := map[int32]portWant{}
	failed := map[int32]*portError{}
	for i, name := range t.ports {
		n := int32(i + 1)
		if s, ok := f.Ports[name]; ok && !t.protected[n] {
			t.saved.Ports[name] = s
			want[n], failed[n] = s.want(), &portError{}
		}
	}
	boot, err := t.k.bootID()
	if err != nil {
		return err
	}
	if f.Version == 0 || f.BootID == boot && f.BridgeIndex == st.index {
		return nil
	}

	writes := t.write(ctx, st, want, failed)
	after, err := t.readState(context.WithoutCancel(ctx))
	if err != nil {
		return fmt.Errorf("read the bridge after the restore: %w", err)
	}
	bad := 0
	for n, e := range failed {
		if p := t.port(after, n); !t.saved.Ports[p.name].inEffect(p) {
			bad++
			t.log.Error("restoring a port failed, the next start tries again", "port", n, "interface", p.name,
				"error", errors.Join(e.vlan, e.enable))
		}
	}
	t.log.Info("restored the saved port settings", "writes", writes, "failed_ports", bad)
	if err := t.save(after); err != nil {
		t.log.Error("saving the state file failed", "error", err)
	}
	return nil
}

// record updates the saved settings from the ports of the newest UniFi config, and writes the
// file when something is new. A port that is not in the config any more is dropped. A setting that
// is not in effect yet, or that the config does not have, keeps its older value. An
// empty membership (all VLANs blocked) is such a case: the kernel port gets no write then either.
func (t *Target) record(st *bridgeState, ports map[int32]*modelv1.PortConfig) error {
	if t.stateFile == "" {
		return nil
	}
	saved := map[string]savedPort{}
	for _, n := range t.managed(ports) {
		p, pc := t.port(st, n), ports[n]
		e := t.saved.Ports[p.name]
		if vlansMatch(p.vlans, pc) {
			e.VLANs = toSaved(p.vlans)
		}
		if pc.Enabled != nil && pc.GetEnabled() == p.up {
			e.Enabled = pc.Enabled
		}
		if e != (savedPort{}) {
			saved[p.name] = e
		}
	}
	t.saved.Ports = saved
	return t.save(st)
}

// vlansMatch tells if a port has the membership of pc, and its PVID when pc has one.
func vlansMatch(have map[int32]vlanFlags, pc *modelv1.PortConfig) bool {
	id, managed := desiredPVID(pc)
	return membershipMatches(have, pc) && (!managed || pvidOf(have) == id)
}

func membershipMatches(have map[int32]vlanFlags, pc *modelv1.PortConfig) bool {
	want, err := wantVLANs(nil, pc, scope{membership: true})
	return err == nil && maps.EqualFunc(have, want, func(a, b vlanFlags) bool { return a.untagged == b.untagged })
}

// save writes the state file when it is not up to date. While a saved setting is not in effect,
// the file keeps the old boot id, so the next start restores it.
func (t *Target) save(st *bridgeState) error {
	all := true
	for name, e := range t.saved.Ports {
		all = all && e.inEffect(st.members[name])
	}
	if all {
		boot, err := t.k.bootID()
		if err != nil {
			return err
		}
		t.saved.BootID, t.saved.BridgeIndex = boot, st.index
	}
	data, err := json.Marshal(t.saved)
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(t.stateFile); err == nil && bytes.Equal(old, data) {
		return nil
	}
	return writeFile(t.stateFile, data)
}

// writeFile replaces path in one step, with mode 0600.
func writeFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".linux-bridge-*") // mode 0600
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }() // does nothing after the rename
	_, werr := f.Write(data)
	if err := errors.Join(werr, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
