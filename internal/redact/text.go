// SPDX-License-Identifier: BSD-2-Clause

package redact

import (
	"regexp"
	"strings"
)

var (
	// pairRe finds a name and its separator. A quoted name can have backslashes before the closing quote (JSON in a string).
	pairRe = regexp.MustCompile(`([\w.\-]+)(?:(\\*["'])\s*(?:=>|:=|=|:)\s*|[ \t]*(=>|:=|=|:)[ \t]*)`)
	// openRe finds the start of a quoted value.
	openRe = regexp.MustCompile(`^(\\*)(["'])`)

	// sysErrRe finds an error of the system. After the name of a file, as in "open driver_token: permission denied", it is
	// not a secret.
	sysErrRe = regexp.MustCompile(`^(?:(?:open|read|stat|write|bind) [^\s:]+: |bind: )?(?:no such file or directory|permission denied|` +
		`is a directory|not a directory|file exists|address already in use|read-only file system|input/output error)(?:[\r\n"'\\)]|$)`)

	secretWord = regexp.MustCompile(`(?i)passw|pwd|passphrase|psk|secret|token|cookie|credential|authorization|csrf|shadow|community|auth[_-]?key|api[_-]?key|private[_-]?key|[_-]pass$|^pass$|_key$`)

	hexRe      = regexp.MustCompile(`[0-9A-Fa-f]{32,}`)
	jwtRe      = regexp.MustCompile(`eyJ[\w-]+(?:\.[\w-]+)+`)
	bearerRe   = regexp.MustCompile(`(?i)\b(bearer[ \t]+)([^\s"',;\\]+)`)
	userinfoRe = regexp.MustCompile(`://\S*@`)
	pemRe      = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(?:-----END [A-Z ]*-----|\z)`)
	cryptRe    = regexp.MustCompile(`\$(?:argon2[a-z]*|[1-9][a-z]?|y)\$[^\s"',;]+`)
)

// Text masks what looks like a secret in free text, for example in an error or in a reply of the controller: the
// values of names such as password, token and authkey (key=value, JSON, also JSON in a quoted string), long hex strings
// (inform keys), bearer tokens, JWTs, private keys, password hashes and the user part of a URL.
//
// When a value has no clear end, Text masks the rest of the line: it is better to lose text than to show a part of a
// secret. It cannot find a secret in plain words. internal/logging also masks the known values.
func Text(s string) string {
	s = pemRe.ReplaceAllLiteralString(s, Mask)
	s = pairs(s)
	s = userinfoRe.ReplaceAllLiteralString(s, "://"+Mask+"@")
	s = jwtRe.ReplaceAllLiteralString(s, Mask)
	s = cryptRe.ReplaceAllLiteralString(s, Mask)
	s = bearerRe.ReplaceAllStringFunc(s, func(m string) string {
		p := bearerRe.FindStringSubmatch(m)
		if strings.EqualFold(p[2], "token") { // "missing or wrong bearer token"
			return m
		}
		return p[1] + Mask
	})
	return hexRe.ReplaceAllLiteralString(s, Mask)
}

// SecretName reports whether a name in a log line, an error or an environment holds a secret. It finds more names than
// SecretKey, for example token and cookie.
func SecretName(name string) bool { return secretWord.MatchString(name) || SecretKey(name) }

// pairs masks the values of the secret names.
func pairs(s string) string {
	var b strings.Builder
	for {
		m := pairRe.FindStringSubmatchIndex(s)
		if m == nil {
			b.WriteString(s)
			return b.String()
		}
		name, quoted := s[m[2]:m[3]], m[4] >= 0
		b.WriteString(s[:m[1]])
		// "key: text" in a sentence is not a secret, "key=text" is a line of system_cfg.
		colon := !quoted && s[m[6]:m[7]] == ":"
		sysErr := sysErrRe.MatchString(s[m[1]:])
		if sysErr || colon && !secretWord.MatchString(name) || !SecretName(name) {
			s = s[m[1]:]
			continue
		}
		s = s[m[1]:]
		if n := valueLen(s); n > 0 {
			b.WriteString(maskValue(s[:n]))
			s = s[n:]
		}
	}
}

// maskValue keeps the quotes, so that JSON stays JSON.
func maskValue(v string) string {
	o := openRe.FindString(v)
	switch {
	case o == "" || strings.HasSuffix(v[len(o):], o) && len(v) == 2*len(o):
		if o != "" {
			return v // an empty string
		}
		return Mask
	case strings.HasSuffix(v[len(o):], o):
		return o + Mask + o
	}
	return o + Mask
}

// valueLen returns the length of the value at the start of s.
func valueLen(s string) int {
	if o := openRe.FindStringSubmatch(s); o != nil {
		// In a string that is quoted n times, each quote has 2^n-1 backslashes, and a backslash of the value has 2^(n+1).
		depth, quote := len(o[1]), o[2][0]
		run := 0
		for i := len(o[0]); i < len(s); i++ {
			switch {
			case s[i] == '\\':
				run++
				continue
			case s[i] == quote && run >= depth && (run-depth)%(2*(depth+1)) == 0:
				return i + 1
			}
			run = 0
		}
		return len(s)
	}
	if s != "" && (s[0] == '{' || s[0] == '[' && !strings.HasPrefix(s, Mask)) {
		return len(s) // a list or an object
	}
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return i
	}
	return len(s)
}
