// SPDX-License-Identifier: BSD-2-Clause

package core_test

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"oddparts.dev/unifi-emu/inform"
)

// lockedBuffer is a log target that a test can read while the engine writes.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

const recordWarning = "the record mode is on"

func TestRecordMode(t *testing.T) {
	h := newHarness(t)
	h.cfg.Debug.RecordDir = filepath.Join(h.dir, "record")
	log := &lockedBuffer{}
	h.log = slog.NewTextHandler(log, nil)
	h.launch()
	h.waitConnected()
	h.ctl.push("v1", demoCfg(t))
	waitFor(t, "held plan", func() bool { return h.unit().HeldPlanID != 0 })
	h.shutdown()

	if !strings.Contains(log.String(), "level=WARN msg=\""+recordWarning) {
		t.Error("no warning at start")
	}
	files, err := filepath.Glob(filepath.Join(h.cfg.Debug.RecordDir, "lab-1", "*-setparam.json"))
	if err != nil || len(files) < 2 {
		t.Fatalf("recorded pushes: %v %v", files, err)
	}
	mac := h.unit().MAC
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{testKey, inform.DefaultKey, mac} {
			if bytes.Contains(b, []byte(secret)) {
				t.Errorf("%s has %q", f, secret)
			}
		}
	}
}

// A record directory that cannot be used must not disturb the unit.
func TestRecordModeWithUnusableDirectory(t *testing.T) {
	h := newHarness(t)
	h.cfg.Debug.RecordDir = filepath.Join(h.dir, "file")
	if err := os.WriteFile(h.cfg.Debug.RecordDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	h.launch()
	h.waitConnected()
	n := h.ctl.Count()
	waitFor(t, "more informs", func() bool { return h.ctl.Count() > n+5 })
}

func TestRecordModeIsOffByDefault(t *testing.T) {
	h := newHarness(t)
	log := &lockedBuffer{}
	h.log = slog.NewTextHandler(log, nil)
	t.Chdir(h.dir)
	h.launch()
	h.waitConnected()
	h.shutdown()
	if strings.Contains(log.String(), recordWarning) {
		t.Error("the record mode is on")
	}
	entries, err := os.ReadDir(h.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "u.db") {
			t.Errorf("unexpected file %s", e.Name())
		}
	}
}
