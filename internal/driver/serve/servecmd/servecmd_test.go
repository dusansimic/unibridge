// SPDX-License-Identifier: BSD-2-Clause

package servecmd

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParsePorts(t *testing.T) {
	got, err := parsePorts("1, 2,3")
	if err != nil || !slices.Equal(got, []int32{1, 2, 3}) {
		t.Fatalf("%v %v", got, err)
	}
	if got, err := parsePorts(""); err != nil || got != nil {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := parsePorts("0"); err == nil {
		t.Fatal("port 0 must fail")
	}
}

func TestFileToken(t *testing.T) {
	name := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(name, []byte("  fixture-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := fileToken(name); err != nil || got != "fixture-token" {
		t.Errorf("got %q, %v", got, err)
	}
	// A token in the place of the file name does not come back in the error.
	if _, err := fileToken("fixture-token-by-mistake"); err == nil || strings.Contains(err.Error(), "by-mistake") {
		t.Errorf("error: %v", err)
	}
}
