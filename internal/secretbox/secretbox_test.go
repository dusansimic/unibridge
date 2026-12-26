// SPDX-License-Identifier: BSD-2-Clause

package secretbox

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func newBox(t *testing.T) (*Box, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db.key")
	return New(path), path
}

func TestSealOpen(t *testing.T) {
	b, path := newBox(t)
	if _, err := os.Stat(path); err == nil {
		t.Fatal("New made a file")
	}
	if _, err := b.Open("a", "v1:AAAA"); !errors.Is(err, ErrNoKey) || !strings.Contains(err.Error(), path) {
		t.Fatalf("open without a key: %v", err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("Open made a key")
	}

	plain := []byte("fixture-plain-text")
	s1, err := b.Seal("target-a", plain)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := b.Seal("target-a", plain)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s1, "v1:") || s1 == s2 {
		t.Fatalf("sealed: %q %q", s1, s2)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(s1, "v1:"))
	if err != nil || bytes.Contains(raw, plain) {
		t.Fatalf("the sealed value holds the plain text: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", info, err)
	}
	key, _ := os.ReadFile(path)
	if k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(key))); err != nil || len(k) != 32 {
		t.Fatalf("key: %d %v", len(k), err)
	}
	if files, _ := os.ReadDir(filepath.Dir(path)); len(files) != 1 {
		t.Fatalf("temporary files stay: %v", files)
	}

	// Another box with the same file, as after a restart.
	for _, s := range []string{s1, s2} {
		got, err := New(path).Open("target-a", s)
		if err != nil || !bytes.Equal(got, plain) {
			t.Fatalf("open: %q %v", got, err)
		}
	}
	empty, err := b.Seal("a", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := b.Open("a", empty); err != nil || len(got) != 0 {
		t.Fatalf("empty value: %q %v", got, err)
	}

	changed := bytes.Clone(raw)
	changed[len(changed)-1] ^= 1
	for name, c := range map[string][2]string{
		"wrong aad":    {"target-b", s1},
		"changed data": {"target-a", "v1:" + base64.StdEncoding.EncodeToString(changed)},
		"short":        {"target-a", "v1:AAAA"},
		"not base64":   {"target-a", "v1:!!!"},
		"no version":   {"target-a", strings.TrimPrefix(s1, "v1:")},
		"empty":        {"target-a", ""},
	} {
		if _, err := b.Open(c[0], c[1]); !errors.Is(err, ErrOpen) {
			t.Errorf("%s: %v", name, err)
		}
	}
	other, _ := newBox(t)
	if _, err := other.Seal("x", plain); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Open("target-a", s1); !errors.Is(err, ErrOpen) {
		t.Errorf("wrong key: %v", err)
	}
}

func TestDamagedKey(t *testing.T) {
	for name, content := range map[string]string{
		"empty":      "",
		"short":      base64.StdEncoding.EncodeToString([]byte("fixture-short")),
		"not base64": "fixture-not-a-key!",
	} {
		b, path := newBox(t)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		_, sealErr := b.Seal("a", []byte("p"))
		_, openErr := b.Open("a", "v1:AAAA")
		for _, err := range []error{sealErr, openErr} {
			if err == nil || errors.Is(err, ErrNoKey) || errors.Is(err, ErrOpen) {
				t.Errorf("%s: %v", name, err)
			} else if content != "" && strings.Contains(err.Error(), content) {
				t.Errorf("%s: the error shows the file content", name)
			}
		}
		if got, _ := os.ReadFile(path); string(got) != content {
			t.Errorf("%s: the file was replaced", name)
		}
	}
}

func TestKeyCannotBeCreated(t *testing.T) {
	b := New(filepath.Join(t.TempDir(), "missing", "key"))
	if _, err := b.Seal("a", []byte("p")); err == nil {
		t.Fatal("want an error")
	}
}

// Boxes that seal at the same time must all use one key.
func TestConcurrentFirstSeal(t *testing.T) {
	_, path := newBox(t)
	sealed := make([]string, 16)
	var wg sync.WaitGroup
	for i := range sealed {
		wg.Go(func() {
			s, err := New(path).Seal("a", []byte("p"))
			if err != nil {
				t.Error(err)
			}
			sealed[i] = s
		})
	}
	wg.Wait()
	for _, s := range sealed {
		if got, err := New(path).Open("a", s); err != nil || string(got) != "p" {
			t.Fatalf("open: %q %v", got, err)
		}
	}
	if files, _ := os.ReadDir(filepath.Dir(path)); len(files) != 1 {
		t.Fatalf("temporary files stay: %v", files)
	}
}
