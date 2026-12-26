// SPDX-License-Identifier: BSD-2-Clause

package core

import (
	"cmp"
	"slices"
	"strings"
	"sync"

	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/config"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/redact"
)

// minSecretLen is the shortest value that is masked. A shorter one would mask parts of normal words.
const minSecretLen = 4

// secretValues returns the secrets of a target in all their forms, the longest first, so that a secret inside another one leaves no part.
func secretValues(tc *config.Target, password string) []string {
	all := append(config.SecretOptions(tc.Options), password)
	for name := range tc.OptionEnv {
		all = append(all, tc.Options[name])
	}
	for _, name := range tc.SecretNames {
		all = append(all, tc.Options[name])
	}
	all = append(all, config.AddressSecrets(tc.Address)...)
	all = slices.DeleteFunc(all, func(s string) bool { return len(s) < minSecretLen })
	var out []string
	for _, v := range all {
		out = append(out, redact.Forms(v)...)
	}
	slices.SortFunc(out, longestFirst)
	return out
}

func longestFirst(a, b string) int { return cmp.Or(cmp.Compare(len(b), len(a)), strings.Compare(a, b)) }

// pushSecrets are the passphrases of the Wi-Fi pushes of this process, in all their forms. A driver has them, so they
// are masked in each text that comes from a driver, also after a later push.
type pushSecrets struct {
	mu     sync.RWMutex
	values []string
}

// addPushSecrets masks the Wi-Fi keys and RADIUS secrets of a push from now on: in the texts of the drivers and in the
// log. cfg does not have the keys of the WLANs that the parser refuses, but the device can still have such a WLAN.
func (e *Engine) addPushSecrets(raw string, cfg *modelv1.WirelessConfig) {
	var keys []string
	for line := range strings.Lines(raw) {
		k, v, _ := strings.Cut(strings.TrimRight(line, "\r\n"), "=")
		if name := k[strings.LastIndexByte(k, '.')+1:]; (name == "psk" || name == "secret") && len(v) >= minSecretLen {
			keys = append(keys, v)
		}
	}
	for _, w := range cfg.GetWlans() {
		if k := w.GetPassphrase(); k != "" {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)
	if len(keys) == 0 {
		return
	}
	e.pushed.mu.Lock()
	for _, k := range keys {
		e.pushed.values = append(e.pushed.values, redact.Forms(k)...)
	}
	slices.Sort(e.pushed.values)
	e.pushed.values = slices.Compact(e.pushed.values)
	e.pushed.mu.Unlock()
	if e.tun.addSecrets != nil {
		e.tun.addSecrets(keys...)
	}
}

// mask removes the secrets of the target and the passphrases of the pushes from a text of the driver.
func (t *targetRT) mask(s string) string {
	t.e.pushed.mu.RLock()
	all := slices.Concat(t.secrets, t.e.pushed.values)
	t.e.pushed.mu.RUnlock()
	slices.SortFunc(all, longestFirst)
	for _, v := range all {
		s = strings.ReplaceAll(s, v, redact.Mask)
	}
	return s
}

// maskChanges returns copies of the changes without secrets: they are stored and shown. A change of a passphrase has no
// values: the mask knows only the keys of the pushes, and not an older one that is on the device.
func (t *targetRT) maskChanges(changes []*modelv1.Change) []*modelv1.Change {
	out := make([]*modelv1.Change, len(changes))
	for i, c := range changes {
		c = proto.CloneOf(c)
		c.Field, c.OldValue, c.NewValue = t.mask(c.Field), t.mask(c.OldValue), t.mask(c.NewValue)
		if c.Kind == modelv1.ChangeKind_CHANGE_KIND_WLAN_PASSPHRASE {
			c.OldValue, c.NewValue = "", ""
		}
		for j, tag := range c.Tags {
			c.Tags[j] = t.mask(tag)
		}
		out[i] = c
	}
	return out
}

// maskErr is mask for an error of the driver: the text goes to LastError, the events, the log and the API. The result
// still matches the same errors.
func (t *targetRT) maskErr(err error) error {
	if err == nil {
		return nil
	}
	if msg := t.mask(err.Error()); msg != err.Error() {
		return &maskedError{msg: msg, err: err}
	}
	return err
}

type maskedError struct {
	msg string
	err error
}

func (e *maskedError) Error() string { return e.msg }
func (e *maskedError) Unwrap() error { return e.err }
