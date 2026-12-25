// SPDX-License-Identifier: BSD-2-Clause

package logging

import (
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dusansimic/unibridge/internal/redact"
)

const (
	// minSecret is the length of the shortest value that is masked. A shorter one is in too many normal texts.
	minSecret = 4
	// longSecret is the length from which a value is masked also inside a longer word, and in every attribute.
	longSecret = 8
)

// secretEnv finds the environment variables that hold a secret.
var secretEnv = regexp.MustCompile(`(?i)(pass|password|passwd|passphrase|token|secret|key|psk)$`)

// secrets has the known secret values, the longest first: one can be the start of another one.
type secrets struct{ values []string }

// AddSecrets masks these values in all lines from now on.
func (l *Log) AddSecrets(values ...string) {
	for {
		old := l.secrets.Load()
		n := &secrets{values: slices.Clone(old.values)}
		for _, v := range values {
			n.add(v)
			n.add(strings.TrimSpace(v))
		}
		slices.SortFunc(n.values, func(a, b string) int {
			if len(a) != len(b) {
				return len(b) - len(a)
			}
			return strings.Compare(a, b)
		})
		n.values = slices.Compact(n.values)
		if l.secrets.CompareAndSwap(old, n) {
			return
		}
	}
}

// AddEnv masks the values of the environment variables with a name such as OFFICE_SW_PASS or DRIVER_TOKEN. So these
// secrets are known before the config is read. environ has the form of os.Environ.
func (l *Log) AddEnv(environ []string) {
	var out []string
	for _, e := range environ {
		if k, v, ok := strings.Cut(e, "="); ok && secretEnv.MatchString(k) {
			out = append(out, v)
		}
	}
	l.AddSecrets(out...)
}

func (s *secrets) add(v string) {
	if len(v) < minSecret {
		return
	}
	quote := func(s string) string { q := strconv.Quote(s); return q[1 : len(q)-1] }
	js := v
	if b, err := json.Marshal(v); err == nil {
		js = string(b[1 : len(b)-1])
	}
	// An error can have the value quoted (one or two times), in JSON or as a part of a URL.
	s.values = append(s.values, v, quote(v), quote(quote(v)), js, quote(js), url.QueryEscape(v), url.PathEscape(v))
}

// mask replaces the known values. A short value counts only as a whole word, and not at all in a name: the default
// password of a switch is "admin", and "admin server listening" must stay as it is. The same is true for a password such as
// "password".
func (s *secrets) mask(text string, name bool) string {
	for _, v := range s.values {
		if len(v) >= longSecret && !labelRe.MatchString(v) {
			text = strings.ReplaceAll(text, v, redact.Mask)
		} else if !name {
			text = replaceWord(text, v)
		}
	}
	return text
}

func replaceWord(text, v string) string {
	var b strings.Builder
	for from := 0; ; {
		i := strings.Index(text[from:], v)
		if i < 0 {
			b.WriteString(text)
			return b.String()
		}
		i += from
		end := i + len(v)
		before, _ := utf8.DecodeLastRuneInString(text[:i])
		after, _ := utf8.DecodeRuneInString(text[end:])
		first, _ := utf8.DecodeRuneInString(v)
		last, _ := utf8.DecodeLastRuneInString(v)
		// The letter of an escape such as \n is not a part of a word. In "admin.listen" the word is a name.
		inBefore := word(before) && !escapeRe.MatchString(text[:i])
		inAfter := word(after) || dottedRe.MatchString(text[end:])
		// Without the name in "password=x", redact.Text cannot find the value.
		if labelRe.MatchString(v) && separatorRe.MatchString(text[end:]) {
			from = i + 1
			continue
		}
		if i > 0 && inBefore && word(first) || end < len(text) && inAfter && word(last) {
			from = i + 1
			continue
		}
		b.WriteString(text[:i])
		b.WriteString(redact.Mask)
		text, from = text[end:], 0
	}
}

var (
	escapeRe = regexp.MustCompile(`\\[nrt]$`)
	dottedRe = regexp.MustCompile(`^\.[a-z]`)

	// labelRe finds a weak secret that is also the name of a secret, and separatorRe finds the end of such a name.
	labelRe     = regexp.MustCompile(`(?i)^(passw(or)?d|pwd|pass|passphrase|psk|secret|token|cookie|credentials?|community|key|(auth|api)[_-]?key)$`)
	separatorRe = regexp.MustCompile(`^[\w.\-]*\\*["']?\s*[:=]`)
)

func word(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
