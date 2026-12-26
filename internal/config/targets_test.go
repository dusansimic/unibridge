// SPDX-License-Identifier: BSD-2-Clause

package config

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestParseOptionEnv(t *testing.T) {
	env := map[string]string{"TOKEN": "t-value", "EMPTY": "", "HOST": "h"}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	cfg, err := Parse([]byte(`
controller: {inform_url: "http://192.0.2.1:8080/inform"}
targets:
  - name: plain
    driver: remote
    options: &opts
      token: ${TOKEN}
      api_key: "${TOKEN:-fallback}"
      password: ${EMPTY:-fallback}
      secret: ${UNSET:-fallback}
      client_secret: literal
      cookie: pre-${TOKEN}
      auth_token: ${TOKEN}${HOST}
      host: ${HOST}
    units: [{}]
  - name: alias
    driver: remote
    options: *opts
    units: [{}]
  - name: merge
    driver: remote
    options:
      <<: *opts
      token: literal
    units: [{}]
  - name: none
    driver: remote
    units: [{}]
`), lookup)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"token": "TOKEN", "api_key": "TOKEN", "password": "EMPTY"}
	for _, i := range []int{0, 1} {
		if got := cfg.Targets[i].OptionEnv; !maps.Equal(got, want) {
			t.Errorf("target %d: %v", i, got)
		}
	}
	// The value of the file replaces the merged one, so it is not a reference.
	delete(want, "token")
	if got := cfg.Targets[2].OptionEnv; !maps.Equal(got, want) {
		t.Errorf("merge: %v", got)
	}
	if got := cfg.Targets[3].OptionEnv; got != nil {
		t.Errorf("no options: %v", got)
	}
	o := cfg.Targets[0].Options
	if o["token"] != "t-value" || o["secret"] != "fallback" || o["cookie"] != "pre-t-value" {
		t.Errorf("options keep the expanded values: %v", o)
	}
}

func TestStoredCredentials(t *testing.T) {
	lookup := func(k string) (string, bool) {
		if k == "SET" {
			return "from-env", true
		}
		return "", false
	}
	for _, c := range []struct {
		in         Credentials
		user, pass string
		fail       bool
	}{
		{in: Credentials{}},
		{in: Credentials{Username: "u", Password: "p"}, user: "u", pass: "p"},
		{in: Credentials{UsernameEnv: "SET", Username: "u", PasswordEnv: "SET", Password: "p"}, user: "from-env", pass: "from-env"},
		{in: Credentials{PasswordEnv: "UNSET", Password: "p"}, fail: true},
	} {
		user, pass, err := c.in.Resolve(lookup)
		if user != c.user || pass != c.pass || (err != nil) != c.fail {
			t.Errorf("%+v: %q %q %v", c.in, user, pass, err)
		}
	}
	cfg := Config{Targets: []Target{{Credentials: Credentials{Password: "stored-pass"}}, {}}}
	if got := cfg.Secrets(lookup); !slices.Equal(got, []string{"stored-pass"}) {
		t.Errorf("Secrets: %v", got)
	}
}

func TestStoredFieldsNotInFile(t *testing.T) {
	for _, field := range []string{"credentials: {password: x}", "credentials: {username: x}", "managed: true", "optionenv: {}", "problem: x"} {
		_, err := Parse([]byte(`
controller: {inform_url: "http://192.0.2.1:8080/inform"}
targets: [{name: a, driver: sim, units: [{}], `+field+`}]
`), func(string) (string, bool) { return "", false })
		if err == nil {
			t.Errorf("%s: want an error", field)
		}
	}
}

func TestValidateTargets(t *testing.T) {
	ts := []Target{{Name: "a", Driver: "sim", Units: []Unit{{}}}}
	ts[0].ApplyDefaults()
	if err := ValidateTargets(ts); err != nil {
		t.Fatal(err)
	}
	if ts[0].Poll != DefaultPoll || ts[0].Units[0].Index != 1 || !slices.Equal(ts[0].Units[0].Ports.Protected, []int32{1}) {
		t.Fatalf("defaults: %+v", ts[0])
	}
	ts = append(ts, ts[0])
	err := ValidateTargets(ts)
	if err == nil || !strings.Contains(err.Error(), `targets[1].name "a" is not unique`) {
		t.Fatalf("duplicate: %v", err)
	}
	for name, ok := range map[string]bool{"A_1": true, "_X": true, "a": false, "1A": false, "A-B": false, "": false} {
		if ValidEnvName(name) != ok {
			t.Errorf("ValidEnvName(%q) = %v", name, !ok)
		}
	}
}
