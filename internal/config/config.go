// SPDX-License-Identifier: BSD-2-Clause

// Package config loads and validates the unibridge YAML configuration.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/dusansimic/unibridge/internal/gate"
)

// Config is the root of the configuration file.
type Config struct {
	Controller Controller `yaml:"controller"`
	Admin      Admin      `yaml:"admin"`
	Database   Database   `yaml:"database"`
	Events     Events     `yaml:"events"`
	Debug      Debug      `yaml:"debug"`
	Targets    []Target   `yaml:"targets"`
}

// Controller describes the UniFi controller.
type Controller struct {
	// InformURL is the inform endpoint. The host must be an IP literal.
	InformURL string `yaml:"inform_url"`
	// ForgetAfter is the number of HTTP 400 replies in a row after which an adopted unit
	// counts as forgotten and goes back to pending adoption.
	ForgetAfter int `yaml:"forget_after"`
}

// Admin configures the admin API and UI.
type Admin struct {
	Listen     string        `yaml:"listen"`
	SessionTTL time.Duration `yaml:"session_ttl"`
	IdleTTL    time.Duration `yaml:"idle_ttl"`
	// SecureCookies sets the Secure flag on the session cookie. Turn it on when a
	// TLS proxy serves the admin UI. Default false.
	SecureCookies bool `yaml:"secure_cookies"`
}

// Database configures storage.
type Database struct {
	Path string `yaml:"path"`
}

// Events configures event retention.
type Events struct {
	Retention time.Duration `yaml:"retention"`
}

// Debug configures tools for development. All are off by default.
type Debug struct {
	// RecordDir is where each inform round trip is saved as a redacted file. Empty means off.
	RecordDir string `yaml:"record_dir"`
}

// Target is a managed device (or driver endpoint) with one or more units.
type Target struct {
	Name           string            `yaml:"name"`
	Driver         string            `yaml:"driver"`
	Address        string            `yaml:"address"`
	Credentials    Credentials       `yaml:"credentials"`
	Options        map[string]string `yaml:"options"`
	Poll           time.Duration     `yaml:"poll"`
	UnhealthyAfter int               `yaml:"unhealthy_after"`
	Units          []Unit            `yaml:"units"`
}

// Credentials names environment variables that hold device credentials.
type Credentials struct {
	UsernameEnv string `yaml:"username_env"`
	PasswordEnv string `yaml:"password_env"`
}

// Unit is one UniFi device presented for a target.
type Unit struct {
	Index  int32   `yaml:"index"`
	Model  string  `yaml:"model"`
	MAC    string  `yaml:"mac"`    // "auto" or a MAC address
	Serial string  `yaml:"serial"` // "auto" or at most 12 characters
	Ports  Ports   `yaml:"ports"`
	Gate   GateCfg `yaml:"gate"`
}

// Ports maps UniFi ports to device ports.
type Ports struct {
	Uplink    int32           `yaml:"uplink"`    // default 1
	Protected []int32         `yaml:"protected"` // the uplink is always added; default [uplink]
	Map       map[int32]int32 `yaml:"map"`       // UniFi port -> device port
}

// DefaultUplink is the uplink port when ports.uplink is not set.
const DefaultUplink int32 = 1

// UplinkPort returns the uplink port, DefaultUplink when unset.
func (p Ports) UplinkPort() int32 {
	if p.Uplink == 0 {
		return DefaultUplink
	}
	return p.Uplink
}

// EffectiveProtected returns the protected UniFi ports: the listed ones plus the uplink,
// which is always protected. Without a list it is just the uplink. The result is sorted
// and has no duplicates.
func (p Ports) EffectiveProtected() []int32 {
	out := append([]int32{p.UplinkPort()}, p.Protected...)
	slices.Sort(out)
	return slices.Compact(out)
}

// GateCfg configures the safety gate of a unit.
type GateCfg struct {
	Enabled     *bool    `yaml:"enabled"`
	MaxPorts    int      `yaml:"max_ports"`
	AutoApprove []string `yaml:"auto_approve"`
}

// Defaults.
const (
	DefaultListen         = "127.0.0.1:8088"
	DefaultSessionTTL     = 7 * 24 * time.Hour
	DefaultIdleTTL        = 24 * time.Hour
	DefaultDatabasePath   = "unibridge.db"
	DefaultEventRetention = 30 * 24 * time.Hour
	DefaultPoll           = 15 * time.Second
	DefaultUnhealthyAfter = 3
	DefaultForgetAfter    = 5
	DefaultModel          = "US8"
	DefaultMaxPorts       = 2
	Auto                  = "auto"
	MaxSerialLen          = 12
)

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// Lookup resolves an environment variable.
type Lookup func(key string) (string, bool)

// Load reads, expands, defaults and validates the file at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path) //nolint:gosec // path comes from the CLI
	if err != nil {
		return nil, fmt.Errorf("config: read %s: %w", path, err)
	}
	return Parse(data, os.LookupEnv)
}

// Parse decodes YAML data with ${VAR} expansion, applies defaults and validates.
func Parse(data []byte, lookup Lookup) (*Config, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("config: parse yaml: %w", err)
	}
	missing := map[string]struct{}{}
	expandNode(&root, lookup, missing)
	if len(missing) > 0 {
		names := make([]string, 0, len(missing))
		for k := range missing {
			names = append(names, k)
		}
		sort.Strings(names)
		return nil, fmt.Errorf("config: undefined environment variables: %s", strings.Join(names, ", "))
	}
	expanded, err := yaml.Marshal(&root)
	if err != nil {
		return nil, fmt.Errorf("config: re-encode yaml: %w", err)
	}
	var cfg Config
	dec := yaml.NewDecoder(bytes.NewReader(expanded))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("config: decode: %w", err)
	}
	cfg.applyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

var varRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}`)

func expandNode(n *yaml.Node, lookup Lookup, missing map[string]struct{}) {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!str" && strings.Contains(n.Value, "${") {
		plain := n.Style == 0
		n.Value = varRe.ReplaceAllStringFunc(n.Value, func(m string) string {
			sm := varRe.FindStringSubmatch(m)
			if v, ok := lookup(sm[1]); ok {
				return v
			}
			if strings.Contains(m, ":-") {
				return sm[2]
			}
			missing[sm[1]] = struct{}{}
			return ""
		})
		switch {
		case !plain:
			// Quoted in the source: stays a string.
		case n.Value == "" || strings.ContainsAny(n.Value, ":#{}[],&*!|>'\"%@`") || strings.TrimSpace(n.Value) != n.Value:
			n.Style = yaml.DoubleQuotedStyle
		default:
			// Plain scalar: let YAML resolve the type again (for example 8080 as an int).
			n.Tag = ""
		}
		return
	}
	for _, c := range n.Content {
		expandNode(c, lookup, missing)
	}
}

func (c *Config) applyDefaults() {
	if c.Admin.Listen == "" {
		c.Admin.Listen = DefaultListen
	}
	if c.Admin.SessionTTL == 0 {
		c.Admin.SessionTTL = DefaultSessionTTL
	}
	if c.Admin.IdleTTL == 0 {
		c.Admin.IdleTTL = DefaultIdleTTL
	}
	if c.Database.Path == "" {
		c.Database.Path = DefaultDatabasePath
	}
	if c.Controller.ForgetAfter == 0 {
		c.Controller.ForgetAfter = DefaultForgetAfter
	}
	if c.Events.Retention == 0 {
		c.Events.Retention = DefaultEventRetention
	}
	for i := range c.Targets {
		t := &c.Targets[i]
		if t.Poll == 0 {
			t.Poll = DefaultPoll
		}
		if t.UnhealthyAfter == 0 {
			t.UnhealthyAfter = DefaultUnhealthyAfter
		}
		for j := range t.Units {
			u := &t.Units[j]
			if u.Index == 0 {
				u.Index = int32(j + 1)
			}
			if u.Model == "" {
				u.Model = DefaultModel
			}
			u.Ports.Uplink = u.Ports.UplinkPort()
			u.Ports.Protected = u.Ports.EffectiveProtected()
			if u.MAC == "" {
				u.MAC = Auto
			}
			if u.Serial == "" {
				u.Serial = Auto
			}
			if u.Gate.Enabled == nil {
				v := true
				u.Gate.Enabled = &v
			}
			if u.Gate.MaxPorts == 0 {
				u.Gate.MaxPorts = DefaultMaxPorts
			}
		}
	}
}

// Validate checks the config. It is called by Parse after defaults.
func (c *Config) Validate() error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if err := validateInformURL(c.Controller.InformURL); err != nil {
		add("controller.inform_url: %v", err)
	}
	if c.Controller.ForgetAfter < 2 {
		add("controller.forget_after must be at least 2: one HTTP 400 does not prove a forget")
	}
	if _, _, err := net.SplitHostPort(c.Admin.Listen); err != nil {
		add("admin.listen: %q is not host:port", c.Admin.Listen)
	}
	if c.Admin.SessionTTL < 0 || c.Admin.IdleTTL < 0 {
		add("admin: session_ttl and idle_ttl must be positive")
	}
	if c.Admin.IdleTTL > c.Admin.SessionTTL {
		add("admin.idle_ttl must not exceed admin.session_ttl")
	}
	seen := map[string]bool{}
	for i := range c.Targets {
		t := &c.Targets[i]
		where := fmt.Sprintf("targets[%d]", i)
		if !nameRe.MatchString(t.Name) {
			add("%s.name %q must match %s", where, t.Name, nameRe)
		} else if seen[t.Name] {
			add("%s.name %q is not unique", where, t.Name)
		}
		seen[t.Name] = true
		if t.Driver == "" {
			add("%s.driver is required", where)
		}
		if t.Poll < time.Second {
			add("%s.poll must be at least 1s", where)
		}
		if t.UnhealthyAfter < 1 {
			add("%s.unhealthy_after must be at least 1", where)
		}
		if len(t.Units) == 0 {
			add("%s.units must not be empty", where)
		}
		idx := map[int32]bool{}
		for j := range t.Units {
			errs = append(errs, validateUnit(fmt.Sprintf("%s.units[%d]", where, j), &t.Units[j], idx)...)
		}
	}
	return errors.Join(errs...)
}

func validateUnit(where string, u *Unit, seen map[int32]bool) []error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if u.Index < 0 {
		add("%s.index must be positive", where)
	}
	if seen[u.Index] {
		add("%s.index %d is not unique within the target", where, u.Index)
	}
	seen[u.Index] = true
	if u.MAC != Auto {
		if hw, err := net.ParseMAC(u.MAC); err != nil || len(hw) != 6 {
			add("%s.mac %q must be \"auto\" or a MAC address", where, u.MAC)
		}
	}
	if u.Serial != Auto && (len(u.Serial) == 0 || len(u.Serial) > MaxSerialLen) {
		add("%s.serial must be \"auto\" or 1 to %d characters", where, MaxSerialLen)
	}
	if u.Ports.Uplink < 0 {
		add("%s.ports.uplink must not be negative", where)
	}
	for _, p := range u.Ports.Protected {
		if p < 1 {
			add("%s.ports.protected: invalid port %d", where, p)
		}
	}
	for k, v := range u.Ports.Map {
		if k < 1 || v < 1 {
			add("%s.ports.map: invalid entry %d: %d", where, k, v)
		}
	}
	if u.Gate.MaxPorts < 1 {
		add("%s.gate.max_ports must be at least 1", where)
	}
	for _, r := range u.Gate.AutoApprove {
		switch gate.Rule(r) {
		case gate.FirstPush, gate.WideChange, gate.MgmtPath, gate.VLANRemoval:
		default:
			add("%s.gate.auto_approve: unknown rule %q", where, r)
		}
	}
	return errs
}

func validateInformURL(raw string) error {
	if raw == "" {
		return errors.New("is required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if u.Scheme != "http" {
		return fmt.Errorf("%q must use the http scheme", raw)
	}
	if _, err := netip.ParseAddr(u.Hostname()); err != nil {
		return fmt.Errorf("host %q must be an IP literal, not a hostname", u.Hostname())
	}
	return nil
}

// Resolve returns the credentials from the environment. Empty env names give empty values.
func (cr Credentials) Resolve(lookup Lookup) (username, password string, err error) {
	get := func(name string) (string, error) {
		if name == "" {
			return "", nil
		}
		v, ok := lookup(name)
		if !ok {
			return "", fmt.Errorf("environment variable %s is not set", name)
		}
		return v, nil
	}
	if username, err = get(cr.UsernameEnv); err != nil {
		return "", "", err
	}
	if password, err = get(cr.PasswordEnv); err != nil {
		return "", "", err
	}
	return username, password, nil
}

// UnitID returns the unit identifier "<target>/<index>".
func UnitID(target string, index int32) string {
	return fmt.Sprintf("%s/%d", target, index)
}

// GateEnabled reports the effective gate.enabled value.
func (g GateCfg) GateEnabled() bool { return g.Enabled == nil || *g.Enabled }
