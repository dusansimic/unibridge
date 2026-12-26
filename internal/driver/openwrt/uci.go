// SPDX-License-Identifier: BSD-2-Clause

package openwrt

import (
	"context"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// section is one section of a UCI config. A value of an option is a list with one entry.
type section struct {
	name, typ string
	opts      map[string][]string
}

// get returns the first value of the option, or "".
func (s *section) get(opt string) string {
	if s == nil || len(s.opts[opt]) == 0 {
		return ""
	}
	return s.opts[opt][0]
}

// devices are the radios of a wifi-iface section. netifd takes a list, and also one text with spaces.
func (s *section) devices() []string { return strings.Fields(strings.Join(s.opts["device"], " ")) }

// set writes one value, or removes the option when the value is empty.
func (s *section) set(opt, value string) {
	if value == "" {
		delete(s.opts, opt)
		return
	}
	s.opts[opt] = []string{value}
}

// uciConfig is a UCI config in the order of its sections.
type uciConfig []*section

func (c uciConfig) find(name string) *section {
	if i := slices.IndexFunc(c, func(s *section) bool { return s.name == name }); i >= 0 {
		return c[i]
	}
	return nil
}

func (c uciConfig) clone() uciConfig {
	out := make(uciConfig, len(c))
	for i, s := range c {
		out[i] = &section{name: s.name, typ: s.typ, opts: maps.Clone(s.opts)}
	}
	return out
}

// anonymous is the name that `uci -X` gives to a section without a name. It depends on the position of the section.
var anonymous = regexp.MustCompile(`^cfg[0-9a-f]{6}$`)

// equal reports whether two configs have the same sections with the same options in the same order.
func (c uciConfig) equal(o uciConfig) bool {
	return slices.EqualFunc(c, o, func(a, b *section) bool {
		return a.typ == b.typ && (a.name == b.name || anonymous.MatchString(a.name) && anonymous.MatchString(b.name)) &&
			maps.EqualFunc(a.opts, b.opts, slices.Equal[[]string])
	})
}

// errSyntax has no part of the input: it can have keys.
var errSyntax = errors.New("cannot read the output of uci show")

// parseShow reads the output of `uci -X show <pkg>`: lines "pkg.section=type" and "pkg.section.option='value'".
// A list is 'a' 'b'. A quote in a value is '\” and a value can have line ends.
func parseShow(pkg, s string) (uciConfig, error) {
	var out uciConfig
	for s != "" {
		key, rest, ok := strings.Cut(s, "=")
		parts := strings.Split(key, ".")
		if !ok || parts[0] != pkg || len(parts) < 2 || len(parts) > 3 || strings.Contains(key, "\n") {
			return nil, errSyntax
		}
		if len(parts) == 2 {
			typ, next, _ := strings.Cut(rest, "\n")
			out, s = append(out, &section{name: parts[1], typ: typ, opts: map[string][]string{}}), next
			continue
		}
		var values []string
		for {
			v, next, err := unquote(rest)
			if err != nil {
				return nil, err
			}
			values = append(values, v)
			if after, more := strings.CutPrefix(next, " "); more {
				rest = after
				continue
			}
			if next != "" && next[0] != '\n' {
				return nil, errSyntax
			}
			s = strings.TrimPrefix(next, "\n")
			break
		}
		sec := out.find(parts[1])
		if sec == nil {
			return nil, errSyntax
		}
		sec.opts[parts[2]] = values
	}
	return out, nil
}

// unquote reads one quoted value at the start of s and returns the rest.
func unquote(s string) (value, rest string, err error) {
	s, ok := strings.CutPrefix(s, "'")
	if !ok {
		return "", "", errSyntax
	}
	var b strings.Builder
	for {
		part, after, ok := strings.Cut(s, "'")
		if !ok {
			return "", "", errSyntax
		}
		b.WriteString(part)
		if s, ok = strings.CutPrefix(after, `\''`); !ok {
			return b.String(), after, nil
		}
		b.WriteByte('\'')
	}
}

// quote writes a value for `uci batch`.
func quote(v string) (string, error) {
	if strings.ContainsAny(v, "\n\r\x00") {
		return "", errors.New("a value has a line end or a zero byte")
	}
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'", nil
}

// batch returns the lines of `uci batch` that turn the sections of from into those of to. A new section goes to the end.
func batch(pkg string, from, to uciConfig) (string, error) {
	var b strings.Builder
	for _, s := range from {
		if to.find(s.name) == nil {
			b.WriteString("delete " + pkg + "." + s.name + "\n")
		}
	}
	for _, s := range to {
		old := from.find(s.name)
		key := pkg + "." + s.name
		if old == nil {
			b.WriteString("set " + key + "=" + s.typ + "\n")
			old = &section{}
		}
		for _, opt := range slices.Sorted(maps.Keys(old.opts)) {
			if _, ok := s.opts[opt]; !ok {
				b.WriteString("delete " + key + "." + opt + "\n")
			}
		}
		for _, opt := range slices.Sorted(maps.Keys(s.opts)) {
			values := s.opts[opt]
			if slices.Equal(values, old.opts[opt]) {
				continue
			}
			if len(values) != 1 {
				return "", errors.New("cannot write a list")
			}
			v, err := quote(values[0])
			if err != nil {
				return "", err
			}
			b.WriteString("set " + key + "." + opt + "=" + v + "\n")
		}
	}
	return b.String(), nil
}

// show reads a config. With a staging directory it includes the changes there. Without it, it includes the changes
// that other programs did not save yet.
func (t *Target) show(ctx context.Context, pkg, staging string) (uciConfig, string, error) {
	args := []string{"-X"}
	if staging != "" {
		args = append(args, "-t", staging)
	}
	out, err := t.run(ctx, "", "uci", append(args, "show", pkg)...)
	if err != nil {
		return nil, "", err
	}
	cfg, err := parseShow(pkg, string(out))
	if err != nil {
		return nil, "", err
	}
	for _, s := range cfg {
		for _, opt := range []string{"key", "key1", "key2", "key3", "key4", "sae_password", "password", "auth_secret", "acct_secret"} {
			for _, v := range s.opts[opt] {
				t.addSecret(v)
			}
		}
	}
	return cfg, string(out), nil
}
