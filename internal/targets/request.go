// SPDX-License-Identifier: BSD-2-Clause

package targets

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/config"
	"github.com/dusansimic/unibridge/internal/core"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	"github.com/dusansimic/unibridge/internal/redact"
)

const (
	// minSecretLen is the shortest value that is removed from an error.
	minSecretLen = 4
	// minGuessLen is the shortest value in a wrong field that is masked in the logs. A shorter one is often a normal word,
	// for example "true".
	minGuessLen = 8
)

// requestSecrets returns the secret values of a request, also those in a wrong place, and masks them in all logs from
// now on. It runs before anything else is done with the request.
func (m *Manager) requestSecrets(s *adminv1.TargetSpec) []string {
	out := []string{s.GetPassword().GetValue()}
	for _, v := range s.GetSecretOptions() {
		out = append(out, v.GetValue())
	}
	out = append(out, config.AddressSecrets(s.GetAddress())...)
	for k, v := range s.GetOptions() {
		if (redact.SecretName(k) || redact.Text(v) != v) && len(v) >= minGuessLen {
			out = append(out, v)
		}
	}
	out = slices.DeleteFunc(out, func(v string) bool { return v == "" || v == redact.Mask })
	m.addSecrets(out...)
	return out
}

// scrub removes the secret values from a text.
func scrub(s string, secrets []string) string {
	var forms []string
	for _, v := range secrets {
		if len(v) >= minSecretLen {
			forms = append(forms, redact.Forms(v)...)
		}
	}
	slices.SortFunc(forms, func(a, b string) int { return len(b) - len(a) }) // the longest first
	for _, v := range forms {
		s = strings.ReplaceAll(s, v, redact.Mask)
	}
	return s
}

// merged is a draft from a request, and which secrets got a new value.
type merged struct {
	draft
	newValue map[string]bool // by the key of the value
}

// merge applies the secret rules to the spec of a request. old is the stored target, nil for a new one.
func (m *Manager) merge(in *adminv1.TargetSpec, old *entry) (merged, error) {
	s := proto.CloneOf(in)
	out := merged{draft: draft{spec: s, values: map[string]string{}}, newValue: map[string]bool{}}
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	var oldSpec *adminv1.TargetSpec
	var oldValues map[string]string
	var openErr error
	if old != nil {
		oldSpec, oldValues, openErr = old.spec, old.values, old.openErr
	}

	// checkEnv checks a variable name. A name that did not change can have any form: a config file allows more names.
	// The errors never show a name with a strange form: a person can write the secret itself in that field.
	checkEnv := func(path, name, before string) {
		switch {
		case name != before && !config.ValidEnvName(name):
			add("%s: not the name of an environment variable (use A-Z, 0-9 and _)", path)
		default:
			if _, ok := m.lookup(name); !ok {
				add("%s: %w", path, config.EnvNotSet(name))
			}
		}
	}
	// secret applies the rules to one Secret. It returns what the spec keeps, nil for no secret.
	secret := func(path string, in, before *adminv1.Secret) *adminv1.Secret {
		switch {
		case in.GetValue() != "" && in.GetEnv() != "":
			add("%s: set a value or an environment variable, not both", path)
		case in.GetValue() != "":
			out.values[path] = in.GetValue()
			out.newValue[path] = true
			return &adminv1.Secret{Stored: true}
		case in.GetEnv() != "":
			checkEnv(path+".env", in.GetEnv(), before.GetEnv())
			return &adminv1.Secret{Env: in.GetEnv()}
		case in.GetStored():
			v, ok := oldValues[path]
			switch {
			case ok && before.GetStored():
				out.values[path] = v
			case openErr != nil && before.GetStored():
				add("%s: %w", path, openErr)
			default:
				add("%s: there is no stored value, enter the %s again", path, strings.TrimPrefix(path, keyOption))
			}
			return &adminv1.Secret{Stored: true}
		}
		return nil
	}

	if s.GetUsername() != "" && s.GetUsernameEnv() != "" {
		add("username: set username or username_env, not both")
	}
	if name := s.GetUsernameEnv(); name != "" {
		checkEnv("username_env", name, oldSpec.GetUsernameEnv())
	}
	s.Password = secret(keyPassword, s.GetPassword(), oldSpec.GetPassword())

	secretOptions := s.GetSecretOptions()
	s.SecretOptions = nil
	for _, k := range slices.Sorted(maps.Keys(secretOptions)) {
		if k == "" {
			add("secret_options: an option name must not be empty")
			continue
		}
		if _, ok := s.GetOptions()[k]; ok {
			add("secret_options.%s: the option is in options too", k)
		}
		if v := secret(keyOption+k, secretOptions[k], oldSpec.GetSecretOptions()[k]); v != nil {
			if s.SecretOptions == nil {
				s.SecretOptions = map[string]*adminv1.Secret{}
			}
			s.SecretOptions[k] = v
		}
	}
	for _, k := range slices.Sorted(maps.Keys(s.GetOptions())) {
		v := s.GetOptions()[k]
		switch {
		case k == "":
			add("options: an option name must not be empty")
		case redact.SecretName(k) || redact.Text(v) != v:
			add("options.%s: this looks like a secret, mark it as a secret", k)
		}
	}

	// A masked address that comes back unchanged keeps the stored one.
	sealed, hasSealed := oldValues[keyAddress]
	switch a := s.GetAddress(); {
	case hasSealed && a == maskAddress(sealed):
		out.values[keyAddress] = sealed
	case openErr != nil && a == oldSpec.GetAddress() && strings.Contains(a, redact.Mask):
		add("address: %w", openErr)
	case config.AddressSecrets(a) != nil:
		add("address: must not have a user name, a password or a token, use the username and password fields")
	}
	return out, errors.Join(errs...)
}

// validate checks the config of an edit as config, core.New and the port models do. The messages name the fields of this
// target.
func validate(t *config.Target) error {
	if err := config.ValidateTargets([]config.Target{*t}); err != nil {
		return trimTarget(err)
	}
	if t.Problem != nil {
		return t.Problem
	}
	if err := core.CheckTarget(t); err != nil {
		return err
	}
	return core.CheckTargetPorts(t)
}

// trimTarget removes the position of the target from the messages of config.ValidateTargets.
func trimTarget(err error) error {
	list := []error{err}
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		list = j.Unwrap()
	}
	out := make([]error, len(list))
	for i, e := range list {
		out[i] = errors.New(strings.TrimPrefix(e.Error(), "targets[0]."))
	}
	return errors.Join(out...)
}

// checkMACs refuses an explicit MAC that another unit has, also a unit of another target: the controller knows a device
// by its MAC. others are the other stored targets. known has the last MAC of each unit id: a unit with "auto" keeps it
// when its driver reports none.
func checkMACs(t *config.Target, others map[string]*adminv1.TargetSpec, known map[string]string) error {
	owner := map[string]string{} // MAC -> unit id
	auto := func(id string) {
		if mac, ok := explicitMAC(known[id]); ok {
			owner[mac] = id
		}
	}
	for i := range t.Units {
		if u := &t.Units[i]; u.MAC == config.Auto || u.MAC == "" {
			auto(config.UnitID(t.Name, u.Index))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(others)) {
		for i, u := range others[name].GetUnits() {
			index := u.GetIndex()
			if index == 0 {
				index = int32(i + 1)
			}
			id := config.UnitID(name, index)
			if mac, ok := explicitMAC(u.GetMac()); ok {
				owner[mac] = id
			} else {
				auto(id)
			}
		}
	}
	var errs []error
	for i := range t.Units {
		mac, ok := explicitMAC(t.Units[i].MAC)
		if !ok {
			continue
		}
		if other, dup := owner[mac]; dup {
			errs = append(errs, fmt.Errorf("units[%d].mac: unit %s has the MAC %s already", i, other, mac))
		}
		owner[mac] = config.UnitID(t.Name, t.Units[i].Index)
	}
	return errors.Join(errs...)
}

// explicitMAC returns the normal form of a MAC address, false for "auto" and for a wrong value.
func explicitMAC(s string) (string, bool) {
	hw, err := net.ParseMAC(s)
	if err != nil || len(hw) != 6 {
		return "", false
	}
	return hw.String(), true
}
