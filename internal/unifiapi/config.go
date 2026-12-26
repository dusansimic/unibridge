// SPDX-License-Identifier: BSD-2-Clause

// Package unifiapi is a client of the classic API of the UniFi Network application on a UniFi OS console. It uses an
// API key.
//
// The key is never in an error and never in a formatted or logged value. A response body is never in an error.
package unifiapi

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
)

// DefaultSite is the short name of the first site of a console.
const DefaultSite = "default"

// minKeyLen is the length of the shortest API key. The logs cannot mask a shorter value in all places.
const minKeyLen = 8

var siteRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// Config is the connection to one site of a console.
type Config struct {
	URL  string // https://host[:port]
	Site string // short name, DefaultSite when empty
	// Fingerprint is the SHA-256 of the certificate of the console, in hex. Empty: the certificate must be valid for the
	// CAs of the system.
	Fingerprint string
	APIKey      string `json:"-"` // JSON does not use the methods below
}

// A Config has the key, so no format shows its fields.

func (c Config) String() string             { return "unifiapi.Config" }
func (c Config) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, c.String()) }
func (c Config) LogValue() slog.Value       { return slog.StringValue(c.String()) }

// NormalizeURL checks the address of a console and returns it as "https://host[:port]". Its errors never repeat the
// address: it can have a password.
func NormalizeURL(s string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(s))
	switch {
	case err != nil:
		return "", errors.New("not a valid address")
	case u.Scheme != "https":
		return "", errors.New("the address must start with https://")
	case u.User != nil:
		return "", errors.New("the address must not have a user name or a password")
	case u.Hostname() == "" || u.Opaque != "":
		return "", errors.New("the address needs a host name")
	case u.Path != "" && u.Path != "/":
		return "", errors.New("the address must not have a path")
	case u.RawQuery != "" || u.ForceQuery:
		return "", errors.New("the address must not have a query")
	case strings.Contains(s, "#"):
		return "", errors.New("the address must not have a fragment")
	}
	out := url.URL{Scheme: "https", Host: strings.TrimSuffix(u.Host, ":")}
	return out.String(), nil
}

// NormalizeFingerprint returns a SHA-256 fingerprint as 64 lower case hex characters. It accepts ":" between them. An
// empty value stays empty.
func NormalizeFingerprint(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	out := strings.ToLower(strings.ReplaceAll(s, ":", ""))
	if b, err := hex.DecodeString(out); err != nil || len(b) != sha256.Size {
		return "", errors.New("not a SHA-256 fingerprint: it needs 64 hex characters")
	}
	return out, nil
}

// NormalizeSite checks the short name of a site. An empty name is DefaultSite.
func NormalizeSite(s string) (string, error) {
	if s == "" {
		return DefaultSite, nil
	}
	if !siteRe.MatchString(s) {
		return "", errors.New(`not a site name: use the short name, with A-Z, a-z, 0-9, "_" and "-"`)
	}
	return s, nil
}

// CheckAPIKey checks that a value can be an API key: it goes into an HTTP header. Its errors do not repeat the value.
func CheckAPIKey(key string) error {
	if len(key) < minKeyLen {
		return fmt.Errorf("an API key has %d characters or more", minKeyLen)
	}
	for i := range len(key) {
		if key[i] <= ' ' || key[i] > '~' {
			return errors.New("the API key has a space or another character that cannot be in it")
		}
	}
	return nil
}
