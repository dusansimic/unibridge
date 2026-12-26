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
	"github.com/dusansimic/unibridge/internal/logging"
	"github.com/dusansimic/unibridge/internal/redact"
)

// Config is the root of the configuration file.
type Config struct {
	Controller Controller `yaml:"controller"`
	Admin      Admin      `yaml:"admin"`
	Database   Database   `yaml:"database"`
	Events     Events     `yaml:"events"`
	Debug      Debug      `yaml:"debug"`
	Log        Log        `yaml:"log"`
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

// Log configures the log output. An empty value means the default. The flags --log-format and --log-level and the
// environment variables UNIBRIDGE_LOG_FORMAT and UNIBRIDGE_LOG_LEVEL come before these values.
type Log struct {
	Format string `yaml:"format"` // json or text; default: text on a terminal, json for everything else
	Level  string `yaml:"level"`  // debug, info, warn or error; default info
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

	// OptionEnv maps an option with a secret name to the environment variable that gives its value.
	OptionEnv map[string]string `yaml:"-"`
	// SecretNames are options with a secret value and a name that does not show it. Their values are masked in errors.
	SecretNames []string `yaml:"-"`
	// Managed means that the target comes from the database. An error in it must not stop unibridge.
	Managed bool `yaml:"-"`
	// Problem is an error that was found while the target was loaded.
	Problem error `yaml:"-"`
}

// Credentials names environment variables that hold device credentials.
type Credentials struct {
	UsernameEnv string `yaml:"username_env"`
	PasswordEnv string `yaml:"password_env"`
	// Username and Password are stored values. They do not come from the file.
	Username string `yaml:"-"`
	Password string `yaml:"-"`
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

// Read returns the content of a config file for Parse and PeekLog. The file can be a named pipe, so read it only one time.
func Read(path string) ([]byte, error) {
	data, err := os.ReadFile(path) //nolint:gosec // path comes from the CLI
	if err != nil {
		return nil, fmt.Errorf("config: read %s: %w", path, err)
	}
	return data, nil
}

// Parse decodes YAML data with ${VAR} expansion, applies defaults and validates.
func Parse(data []byte, lookup Lookup) (*Config, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("config: parse yaml: %w", hideValues(err, true, nil))
	}
	if err := checkTags(&root); err != nil {
		return nil, err
	}
	raw := rawOptions(&root) // before the expansion changes the nodes
	missing := map[string]struct{}{}
	var fromEnv []string
	expandNode(&root, func(k string) (string, bool) {
		v, ok := lookup(k)
		fromEnv = append(fromEnv, v)
		return v, ok
	}, missing)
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
		return nil, fmt.Errorf("config: decode: %w", hideValues(err, hasAt(&root), fromEnv))
	}
	cfg.setOptionEnv(raw, lookup)
	cfg.applyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// rawOptions returns the options of each target before the expansion of ${VAR}. It decodes the document, so that
// aliases and merge keys work. It ignores errors: the decode of the expanded document reports them.
func rawOptions(root *yaml.Node) []map[string]string {
	var doc struct {
		Targets []struct {
			Options map[string]string `yaml:"options"`
		} `yaml:"targets"`
	}
	_ = root.Decode(&doc)
	out := make([]map[string]string, len(doc.Targets))
	for i := range doc.Targets {
		out[i] = doc.Targets[i].Options
	}
	return out
}

// setOptionEnv fills OptionEnv: an option with a secret name whose value in the file is only ${VAR}, or
// ${VAR:-default} when VAR is set.
func (c *Config) setOptionEnv(raw []map[string]string, lookup Lookup) {
	for i := range min(len(c.Targets), len(raw)) {
		t := &c.Targets[i]
		for k, v := range raw[i] {
			if _, ok := t.Options[k]; !ok || !redact.SecretName(k) {
				continue
			}
			m := varRe.FindStringSubmatch(v)
			if m == nil || m[0] != v {
				continue
			}
			if _, set := lookup(m[1]); !set {
				continue // the value is the default in the file
			}
			if t.OptionEnv == nil {
				t.OptionEnv = map[string]string{}
			}
			t.OptionEnv[k] = m[1]
		}
	}
}

// checkTags finds a plain value that starts with "!". YAML takes it as a tag, so the value is lost, and the decode error
// shows it. Only a tag of YAML itself that fits the value, such as !!str, is correct.
func checkTags(n *yaml.Node) error {
	ok := yamlTag.MatchString(n.ShortTag())
	switch n.Kind {
	case yaml.MappingNode:
		ok = n.ShortTag() == "!!map"
	case yaml.SequenceNode:
		ok = n.ShortTag() == "!!seq"
	}
	if n.Style&yaml.TaggedStyle != 0 && !ok {
		return fmt.Errorf("config: line %d: a value that starts with ! needs quotes", n.Line)
	}
	for _, c := range n.Content {
		if err := checkTags(c); err != nil {
			return err
		}
	}
	return nil
}

var (
	yamlTag    = regexp.MustCompile(`^!!(str|int|float|bool|null|timestamp|binary)$`)
	yamlForced = regexp.MustCompile("(?s)cannot decode !!\\w+ `.*` as a (!!\\w+)")
	yamlValue  = regexp.MustCompile("(?ms)`(.*?)` into (\\S+)$")
	yamlScalar = regexp.MustCompile(`^(u?int\d*|bool|time\.Duration)$`)
	yamlField  = regexp.MustCompile(`field .* not found in type config\.Credentials`)
	yamlName   = regexp.MustCompile(`(?s)field .*? not found in type (\S+)`)
	yamlTwice  = regexp.MustCompile(`(?s)mapping key .*? already defined at`)
	yamlAnchor = regexp.MustCompile(`(?s)unknown anchor '.*' referenced`)
)

// hasAt finds an "@" in the keys and values, and in a comment on the same line: a " #" in a password starts a comment.
func hasAt(n *yaml.Node) bool {
	s := n.Value + n.LineComment
	return strings.Contains(s, "@") || strings.Contains(s, "%40") || slices.ContainsFunc(n.Content, hasAt)
}

// hideValues removes the values from a YAML error that can be a secret in the wrong place: a value from the environment,
// a value where a list or an object must be, a field of credentials, a value that starts with "*"
// and, with hideNames, the names of unknown fields. The value of a number or a time stays.
func hideValues(err error, hideNames bool, fromEnv []string) error {
	// The names come first: a "`" in a name looks like the start of a value.
	s := yamlField.ReplaceAllLiteralString(err.Error(), "credentials can have only username_env and password_env")
	// In { address: https://a:x,y@host }, YAML cuts the value at the comma, and "y@host" is a field. The "@" can also be in
	// the value of that field, so no name is sure.
	if hideNames {
		const why = " (not shown because the config has an @; a value with a comma needs quotes)"
		s = yamlName.ReplaceAllString(s, "field "+redact.Mask+" not found in type $1"+why)
		s = yamlTwice.ReplaceAllLiteralString(s, "mapping key "+redact.Mask+why+" already defined at")
	}
	s = yamlValue.ReplaceAllStringFunc(s, func(m string) string {
		p := yamlValue.FindStringSubmatch(m)
		start := strings.TrimSuffix(p[1], "...") // yaml cuts a long value
		if yamlScalar.MatchString(p[2]) && !slices.ContainsFunc(fromEnv, func(v string) bool { return v != "" && strings.Contains(start, v[:min(len(v), 7)]) }) {
			return m
		}
		return "`" + redact.Mask + "` into " + p[2]
	})
	s = yamlForced.ReplaceAllString(s, "cannot decode `"+redact.Mask+"` as a $1")
	return errors.New(yamlAnchor.ReplaceAllLiteralString(s, "a value that starts with * needs quotes"))
}

// PeekLog returns only the log settings of config data, so that the error of a bad config gets the format that the file asks
// for. A setting that cannot be used is empty.
func PeekLog(data []byte) Log {
	var doc struct {
		Log struct{ Format, Level yaml.Node }
	}
	if yaml.Unmarshal(data, &doc) != nil {
		return Log{}
	}
	l := Log{}
	for _, f := range []struct {
		node  *yaml.Node
		out   *string
		check func(string) error
	}{
		{&doc.Log.Format, &l.Format, func(s string) error { _, err := logging.ParseFormat(s); return err }},
		{&doc.Log.Level, &l.Level, func(s string) error { _, err := logging.ParseLevel(s); return err }},
	} {
		expandNode(f.node, os.LookupEnv, map[string]struct{}{})
		if f.check(f.node.Value) == nil {
			*f.out = f.node.Value
		}
	}
	return l
}

// Secrets returns the secret values of the targets: the passwords (stored or from the environment) and the options such
// as token.
func (c *Config) Secrets(lookup Lookup) []string {
	var out []string
	for i := range c.Targets {
		t := &c.Targets[i]
		if v, ok := lookup(t.Credentials.PasswordEnv); ok {
			out = append(out, v)
		}
		if t.Credentials.Password != "" {
			out = append(out, t.Credentials.Password)
		}
		out = append(out, SecretOptions(t.Options)...)
	}
	return out
}

// SecretOptions returns the values of the driver options with a secret name.
func SecretOptions(options map[string]string) []string {
	var out []string
	for k, v := range options {
		if redact.SecretName(k) {
			out = append(out, v)
		}
	}
	return out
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
			name := sm[1]
			if !envNameRe.MatchString(name) { // see EnvNotSet
				name = fmt.Sprintf("the one in line %d (its name can be a secret, so it is not shown)", n.Line)
			}
			missing[name] = struct{}{}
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
		c.Targets[i].ApplyDefaults()
	}
}

// ApplyDefaults sets the default value of each field of the target that is not set.
func (t *Target) ApplyDefaults() {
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
	if c.Log.Format != "" {
		if _, err := logging.ParseFormat(c.Log.Format); err != nil {
			add("log.format: %v", err)
		}
	}
	if c.Log.Level != "" {
		if _, err := logging.ParseLevel(c.Log.Level); err != nil {
			add("log.level: %v", err)
		}
	}
	errs = append(errs, targetErrors(c.Targets)...)
	return errors.Join(errs...)
}

// ValidateTargets checks targets that have their defaults (see ApplyDefaults). The messages name a target by its
// position in ts, for example targets[0].name.
func ValidateTargets(ts []Target) error {
	return errors.Join(targetErrors(ts)...)
}

func targetErrors(ts []Target) []error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	seen := map[string]bool{}
	for i := range ts {
		t := &ts[i]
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
		if err := CheckAddress(t.Address); err != nil {
			add("%s.address %w. Use credentials.username_env and credentials.password_env", where, err)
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
	return errs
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

// CheckAddress refuses a driver address or an inform URL with user information, such as https://user:password@host. The
// address gets into errors and logs, and nothing takes credentials from it. The error does not show the address.
//
// It looks for the "@" and does not trust the parts of url.Parse: a password with a "/" moves the "@" into the path. So
// a URL path must have its "@" as %40. An "@" is normal only in the path or the abstract name of a unix socket.
func CheckAddress(addr string) error {
	if path, ok := strings.CutPrefix(addr, "unix://"); ok && path != "" && strings.ContainsRune("/.@", rune(path[0])) {
		return nil
	}
	if !strings.Contains(addr, "@") {
		if !strings.Contains(addr, "%40") {
			return nil
		}
		if u, err := url.Parse(addr); err == nil && u.Host != "" { // url.Parse refuses %40 in the host
			return nil
		}
		if _, err := netip.ParseAddr(addr); err == nil { // an IPv6 zone
			return nil
		}
	}
	return errors.New(`must not have a user name or a password (write an "@" in a URL path as %40)`)
}

// AddressSecrets returns the secret parts of a driver address, and the address itself, nil when it has none. The
// longest ones come first. An address with a user part never gets past CheckAddress, but it must not be shown either.
func AddressSecrets(addr string) []string {
	unix := strings.HasPrefix(addr, "unix:") // a socket path has no fields
	if CheckAddress(addr) == nil && (unix || redact.Text(addr) == addr) {
		return nil
	}
	out := []string{addr}
	rest := addr
	if _, s, ok := strings.Cut(addr, "://"); ok {
		rest = s
	}
	for _, at := range []string{"@", "%40"} {
		if i := strings.LastIndex(rest, at); i > 0 {
			out = append(out, rest[:i])
			if _, password, ok := strings.Cut(rest[:i], ":"); ok {
				out = append(out, password)
			}
		}
	}
	if u, err := url.Parse(addr); err == nil {
		if p, ok := u.User.Password(); ok {
			out = append(out, p) // decoded
		}
		for _, vs := range u.Query() {
			out = append(out, vs...)
		}
	}
	return slices.DeleteFunc(out, func(s string) bool { return s == "" })
}

func validateInformURL(raw string) error {
	if raw == "" {
		return errors.New("is required")
	}
	if err := CheckAddress(raw); err != nil {
		return err
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("is not a valid URL") // the cause has the URL, and a URL can have a password
	}
	if u.Scheme != "http" {
		return errors.New("must use the http scheme")
	}
	if _, err := netip.ParseAddr(u.Hostname()); err != nil {
		return errors.New("host must be an IP literal, not a hostname") // in http://user:1 #2@host, the host is the user name
	}
	return nil
}

var envNameRe = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

// ValidEnvName reports whether s has the usual form of the name of an environment variable.
func ValidEnvName(s string) bool { return envNameRe.MatchString(s) }

// EnvNotSet is the error for a missing environment variable. It shows only a usual name: a person can write the secret
// itself where the name must be.
func EnvNotSet(name string) error {
	if !envNameRe.MatchString(name) {
		return errors.New("the value is not the name of an environment variable that is set")
	}
	return fmt.Errorf("environment variable %s is not set", name)
}

// Resolve returns the credentials. An env name gives the value from the environment. Without an env name the result is
// the stored value.
func (cr Credentials) Resolve(lookup Lookup) (username, password string, err error) {
	get := func(name, stored string) (string, error) {
		if name == "" {
			return stored, nil
		}
		v, ok := lookup(name)
		if !ok {
			return "", EnvNotSet(name)
		}
		return v, nil
	}
	if username, err = get(cr.UsernameEnv, cr.Username); err != nil {
		return "", "", fmt.Errorf("%w (credentials.username_env)", err)
	}
	if password, err = get(cr.PasswordEnv, cr.Password); err != nil {
		return "", "", fmt.Errorf("%w (credentials.password_env)", err)
	}
	return username, password, nil
}

// UnitID returns the unit identifier "<target>/<index>".
func UnitID(target string, index int32) string {
	return fmt.Sprintf("%s/%d", target, index)
}

// GateEnabled reports the effective gate.enabled value.
func (g GateCfg) GateEnabled() bool { return g.Enabled == nil || *g.Enabled }
