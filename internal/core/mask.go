// SPDX-License-Identifier: BSD-2-Clause

package core

import (
	"cmp"
	"slices"
	"strings"

	"github.com/dusansimic/unibridge/internal/config"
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
	slices.SortFunc(out, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	return out
}

// mask removes the secrets of the target from a text of the driver.
func (t *targetRT) mask(s string) string {
	for _, v := range t.secrets {
		s = strings.ReplaceAll(s, v, redact.Mask)
	}
	return s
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
