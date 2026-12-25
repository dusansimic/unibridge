// SPDX-License-Identifier: BSD-2-Clause

package auth

import (
	"errors"
	"strings"
)

// Limits for new credentials, in bytes. The web UI has the same limits in web/src/lib/validation.ts and
// does not send a login outside them, so every way to create a user must check them.
const (
	MinPasswordLen = 8
	MaxPasswordLen = 256
	MaxUsernameLen = 64
)

// Errors for credentials outside the limits.
var (
	ErrInvalidUsername = errors.New("username must be 1 to 64 bytes without spaces, tabs or line breaks")
	ErrInvalidPassword = errors.New("password must be 8 to 256 bytes")
)

// NormalizeUsername removes the whitespace around name and checks the result.
func NormalizeUsername(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > MaxUsernameLen || strings.ContainsAny(name, " \t\r\n") {
		return "", ErrInvalidUsername
	}
	return name, nil
}

// ValidatePassword checks the length of a new password.
func ValidatePassword(password string) error {
	if len(password) < MinPasswordLen || len(password) > MaxPasswordLen {
		return ErrInvalidPassword
	}
	return nil
}
