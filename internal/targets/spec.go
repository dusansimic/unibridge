// SPDX-License-Identifier: BSD-2-Clause

package targets

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/dusansimic/unibridge/internal/config"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	"github.com/dusansimic/unibridge/internal/redact"
)

// The keys of the stored secret values. They are the field paths in the spec.
const (
	keyPassword = "password"
	keyAddress  = "address" // the whole address, when it holds a secret
	keyOption   = "secret_options."
)

// draft is a target in its stored form: the spec never has a secret value, the values are next to it.
type draft struct {
	spec   *adminv1.TargetSpec
	values map[string]string
}

// secretAddress reports whether a driver address holds a secret, for example a user and a password (user:pass@host).
// This is the only address check of this package.
func secretAddress(a string) bool {
	// The path of a unix socket has no user part.
	return !strings.HasPrefix(a, "unix:") && (strings.Contains(a, "@") || redact.Text(a) != a)
}

// maskAddress returns the address as the API and the database spec can show it.
func maskAddress(a string) string {
	if !secretAddress(a) {
		return a
	}
	if i := strings.LastIndexByte(a, '@'); i >= 0 {
		scheme := ""
		if j := strings.Index(a, "://"); j >= 0 && j < i {
			scheme = a[:j+3]
		}
		a = scheme + redact.Mask + a[i:]
	}
	return redact.Text(a)
}

// addressSecrets returns the secret parts of an address: the user part and its password.
func addressSecrets(a string) []string {
	if !secretAddress(a) {
		return nil
	}
	if _, rest, ok := strings.Cut(a, "://"); ok {
		a = rest
	}
	i := strings.LastIndexByte(a, '@')
	if i < 0 {
		return nil
	}
	user := a[:i]
	if _, password, ok := strings.Cut(user, ":"); ok {
		return []string{user, password}
	}
	return []string{user}
}

// fromFile returns the stored form of a target of the config file. The target has its defaults. A variable name stays a
// reference. A value that looks like a secret is stored sealed.
func fromFile(t *config.Target) draft {
	s := &adminv1.TargetSpec{
		Name: t.Name, Driver: t.Driver, Address: t.Address, UsernameEnv: t.Credentials.UsernameEnv,
	}
	values := map[string]string{}
	if t.Credentials.PasswordEnv != "" {
		s.Password = &adminv1.Secret{Env: t.Credentials.PasswordEnv}
	}
	secret := func(name string, v *adminv1.Secret) {
		if s.SecretOptions == nil {
			s.SecretOptions = map[string]*adminv1.Secret{}
		}
		s.SecretOptions[name] = v
	}
	for k, v := range t.Options {
		switch env := t.OptionEnv[k]; {
		case env != "":
			secret(k, &adminv1.Secret{Env: env})
		case redact.SecretName(k) || redact.Text(v) != v:
			secret(k, &adminv1.Secret{Stored: true})
			values[keyOption+k] = v
		default:
			if s.Options == nil {
				s.Options = map[string]string{}
			}
			s.Options[k] = v
		}
	}
	if secretAddress(t.Address) {
		values[keyAddress] = t.Address
		s.Address = maskAddress(t.Address)
	}
	canonical(s, t)
	return draft{spec: s, values: values}
}

// canonical writes the fields that have defaults from the config into the spec.
func canonical(s *adminv1.TargetSpec, t *config.Target) {
	s.Poll = durationpb.New(t.Poll)
	s.UnhealthyAfter = int32(t.UnhealthyAfter)
	s.Units = make([]*adminv1.UnitSpec, len(t.Units))
	for i := range t.Units {
		u := &t.Units[i]
		enabled := u.Gate.GateEnabled()
		s.Units[i] = &adminv1.UnitSpec{
			Index: u.Index, Model: u.Model, Mac: u.MAC, Serial: u.Serial,
			Ports: &adminv1.PortSpec{
				Uplink: u.Ports.Uplink, Protected: slices.Clone(u.Ports.Protected), Map: maps.Clone(u.Ports.Map),
			},
			Gate: &adminv1.GateSpec{
				Enabled: &enabled, MaxPorts: int32(u.Gate.MaxPorts), AutoApprove: slices.Clone(u.Gate.AutoApprove),
			},
		}
	}
}

// toConfig returns the config of a draft, with the defaults and the secrets. When a secret is missing, Problem says
// which one, and the config has all the rest. The field comes last in each message: after "password.env:" the log would
// mask the rest of the line as a secret.
func toConfig(d draft, lookup config.Lookup) config.Target {
	s := d.spec
	t := config.Target{
		Name: s.GetName(), Driver: s.GetDriver(), Address: s.GetAddress(), Options: maps.Clone(s.GetOptions()),
		Poll: s.GetPoll().AsDuration(), UnhealthyAfter: int(s.GetUnhealthyAfter()), Managed: true,
		Credentials: config.Credentials{
			Username: s.GetUsername(), UsernameEnv: s.GetUsernameEnv(), PasswordEnv: s.GetPassword().GetEnv(),
		},
	}
	for _, u := range s.GetUnits() {
		var enabled *bool
		if g := u.GetGate(); g != nil && g.Enabled != nil {
			v := g.GetEnabled()
			enabled = &v
		}
		var portMap map[int32]int32
		if len(u.GetPorts().GetMap()) > 0 {
			portMap = maps.Clone(u.GetPorts().GetMap())
		}
		t.Units = append(t.Units, config.Unit{
			Index: u.GetIndex(), Model: u.GetModel(), MAC: u.GetMac(), Serial: u.GetSerial(),
			Ports: config.Ports{
				Uplink: u.GetPorts().GetUplink(), Protected: slices.Clone(u.GetPorts().GetProtected()), Map: portMap,
			},
			Gate: config.GateCfg{
				Enabled: enabled, MaxPorts: int(u.GetGate().GetMaxPorts()),
				AutoApprove: slices.Clone(u.GetGate().GetAutoApprove()),
			},
		})
	}
	t.ApplyDefaults()

	var errs []error
	fromEnv := func(path, name string) (string, bool) {
		v, ok := lookup(name)
		if !ok {
			errs = append(errs, fmt.Errorf("%w (%s)", config.EnvNotSet(name), path))
		}
		return v, ok
	}
	stored := func(key string) string {
		v, ok := d.values[key]
		if !ok {
			errs = append(errs, fmt.Errorf("there is no stored value, enter it again (%s)", key))
		}
		return v
	}
	if name := s.GetUsernameEnv(); name != "" {
		fromEnv("username_env", name)
	}
	switch p := s.GetPassword(); {
	case p.GetEnv() != "":
		fromEnv("password.env", p.GetEnv())
	case p.GetStored():
		t.Credentials.Password = stored(keyPassword)
	}
	if v, ok := d.values[keyAddress]; ok {
		t.Address = v
	} else if strings.Contains(t.Address, redact.Mask) {
		errs = append(errs, errors.New("there is no stored value, enter it again (address)"))
	}
	for _, k := range slices.Sorted(maps.Keys(s.GetSecretOptions())) {
		if t.Options == nil {
			t.Options = map[string]string{}
		}
		t.SecretNames = append(t.SecretNames, k)
		if env := s.GetSecretOptions()[k].GetEnv(); env != "" {
			if t.OptionEnv == nil {
				t.OptionEnv = map[string]string{}
			}
			t.OptionEnv[k] = env
			t.Options[k], _ = fromEnv(keyOption+k, env)
			continue
		}
		t.Options[k] = stored(keyOption + k)
	}
	t.Problem = errors.Join(errs...)
	return t
}

// resolvedSecrets returns the secret values that the config uses.
func resolvedSecrets(t *config.Target, lookup config.Lookup) []string {
	c := config.Config{Targets: []config.Target{*t}}
	out := c.Secrets(lookup)
	for _, name := range t.SecretNames {
		out = append(out, t.Options[name])
	}
	return append(out, addressSecrets(t.Address)...)
}

func encodeSpec(s *adminv1.TargetSpec) (string, error) {
	b, err := protojson.Marshal(s)
	return string(b), err
}

func decodeSpec(s string) (*adminv1.TargetSpec, error) {
	out := &adminv1.TargetSpec{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(s), out); err != nil {
		return nil, err
	}
	return out, nil
}
