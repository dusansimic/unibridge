// SPDX-License-Identifier: BSD-2-Clause

package auth

import (
	"strings"
	"testing"
)

// web/src/pages/login-page.test.tsx has the same cases for the web UI.
func TestNormalizeUsername(t *testing.T) {
	for in, want := range map[string]string{
		"admin":                       "admin",
		" \u00a0admin\t\u0085\n":      "admin",
		strings.Repeat("a", 64):       strings.Repeat("a", 64),
		strings.Repeat("a", 65):       "",
		strings.Repeat("š", 32):       strings.Repeat("š", 32),
		strings.Repeat("š", 32) + "a": "",
		strings.Repeat("😀", 16):       strings.Repeat("😀", 16),
		strings.Repeat("😀", 16) + "a": "",
		"":                            "",
		" \t":                         "",
		"two words":                   "",
		"tab\tname":                   "",
		"line\nbreak":                 "",
		"non\u00a0breaking":           "non\u00a0breaking",
		" " + strings.Repeat("a", 64): strings.Repeat("a", 64),
	} {
		got, err := NormalizeUsername(in)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("NormalizeUsername(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestValidatePassword(t *testing.T) {
	for in, ok := range map[string]bool{
		strings.Repeat("x", 7):        false,
		strings.Repeat("x", 8):        true,
		strings.Repeat("x", 256):      true,
		strings.Repeat("x", 257):      false,
		strings.Repeat("😀", 64):       true,
		strings.Repeat("😀", 64) + "x": false,
	} {
		if err := ValidatePassword(in); (err == nil) != ok {
			t.Errorf("ValidatePassword(%d bytes) = %v, want ok %v", len(in), err, ok)
		}
	}
}
