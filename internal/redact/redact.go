// SPDX-License-Identifier: BSD-2-Clause

// Package redact masks secrets in maps and system_cfg text.
// It is shared by logs, events, recorded fixtures and the admin API.
package redact

import (
	"strings"
)

// Mask replaces a secret value.
const Mask = "[redacted]"

// SecretKey reports whether a key (a plain name or a dotted path) holds a secret.
// Matching is case-insensitive. Masked: authkey, x_authkey, *password*, *passphrase*, *secret*, *.key (and "key"),
// *_key (not _default_key, a flag), a part of a path that is psk or ends in _psk, wpa* and wep* parts, sshd.auth.key.*
func SecretKey(key string) bool {
	k := strings.ToLower(key)
	last := k
	if i := strings.LastIndexByte(k, '.'); i >= 0 {
		last = k[i+1:]
	}
	switch {
	case last == "authkey", last == "x_authkey", last == "key":
		return true
	case strings.Contains(k, "password"), strings.Contains(k, "passphrase"), strings.Contains(k, "secret"):
		return true
	case strings.HasSuffix(last, "_key") && last != "_default_key":
		return true
	case hasWifiKeySegment(k):
		return true
	case strings.HasPrefix(k, "sshd.auth.key"), strings.Contains(k, ".sshd.auth.key"):
		return true
	case strings.HasSuffix(k, ".key"):
		return true
	}
	return false
}

// Map returns a deep copy of m with secret values masked.
// Nested maps and slices are copied. The input is not modified.
func Map(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	return redactMap(m, "")
}

func redactMap(m map[string]any, prefix string) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		path := k
		if prefix != "" {
			path = prefix + "." + k
		}
		if SecretKey(k) || SecretKey(path) {
			out[k] = Mask
			continue
		}
		out[k] = redactValue(v, path)
	}
	return out
}

func redactValue(v any, path string) any {
	switch x := v.(type) {
	case map[string]any:
		return redactMap(x, path)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = redactValue(e, path)
		}
		return out
	case []map[string]any:
		out := make([]map[string]any, len(x))
		for i, e := range x {
			out[i] = redactMap(e, path)
		}
		return out
	case []string:
		return append([]string(nil), x...)
	default:
		return v
	}
}

// SystemCfg masks the values of secret keys in system_cfg text (key=value lines).
// Other lines are kept unchanged.
func SystemCfg(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		trimmed := strings.TrimRight(line, "\r")
		eq := strings.IndexByte(trimmed, '=')
		if eq <= 0 {
			continue
		}
		if SecretKey(strings.TrimSpace(trimmed[:eq])) {
			suffix := line[len(trimmed):]
			lines[i] = trimmed[:eq+1] + Mask + suffix
		}
	}
	return strings.Join(lines, "\n")
}

// hasWifiKeySegment reports whether a part of the path names a Wi-Fi key.
func hasWifiKeySegment(k string) bool {
	for _, seg := range strings.Split(k, ".") {
		if strings.HasPrefix(seg, "wpa") || strings.HasPrefix(seg, "wep") || seg == "psk" || strings.HasSuffix(seg, "_psk") {
			return true
		}
	}
	return false
}
