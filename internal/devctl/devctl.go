// SPDX-License-Identifier: BSD-2-Clause

// Package devctl is a small fake UniFi controller for development, demos and UI tests.
// It is NOT for production: it keeps state in memory, and adopts every device that informs.
//
// It handles POST /inform for many devices. Each device is adopted after two informs on
// the default key (reply: setparam with a fresh authkey and AES-GCM). After adoption it
// pushes the scenario system_cfg once (an access point can have its own) and re-sends it
// until the device reports the pushed cfgversion, as a real controller does. GET /devctl/state shows the devices.
package devctl

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"oddparts.dev/unifi-emu/inform"

	devctldata "github.com/dusansimic/unibridge/testdata/devctl"
)

// Options configures the fake controller.
type Options struct {
	// Scenario is a built-in scenario name ("demo", "none"). Empty means "none".
	Scenario string
	// SystemCfg overrides Scenario with literal system_cfg text.
	SystemCfg string
	// Interval is the inform interval announced in noop replies (default 10s).
	Interval time.Duration
	// AdoptAfter is the number of default-key informs before a device is adopted (default 2).
	AdoptAfter int
	// InformURL is the URL announced as inform_url (default: derived from the request).
	InformURL string
	Logger    *slog.Logger
	Now       func() time.Time
}

// DeviceState is the JSON view of one device in GET /devctl/state.
type DeviceState struct {
	MAC             string    `json:"mac"`
	Model           string    `json:"model"`
	Hostname        string    `json:"hostname,omitempty"`
	Adopted         bool      `json:"adopted"`
	Informs         int       `json:"informs"`
	LastInform      time.Time `json:"last_inform"`
	LastCfgVersion  string    `json:"last_cfgversion"`
	PushedVersion   string    `json:"pushed_cfgversion,omitempty"`
	PushApplied     bool      `json:"push_applied"`
	LastPayloadKeys []string  `json:"last_payload_keys"`
	CommitErrors    any       `json:"commit_errors,omitempty"`
	Locating        bool      `json:"locating"`
	State           any       `json:"state,omitempty"`
}

type device struct {
	DeviceState
	key         string // key handed out; "" until the controller adopts the device
	defaultSeen int
	push        string // system_cfg to push
	pushVersion string
	forget      bool
}

// Server is the fake controller. Use Handler to serve it.
type Server struct {
	o   Options
	log *slog.Logger

	mu      sync.Mutex
	devices map[string]*device
	cfg     string // scenario system_cfg after comment stripping; "" = no push
	apCfg   string // the same for an access point; "" = cfg
}

// New creates a fake controller.
func New(o Options) (*Server, error) {
	if o.Interval <= 0 {
		o.Interval = 10 * time.Second
	}
	if o.AdoptAfter <= 0 {
		o.AdoptAfter = 2
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	cfg, apCfg := o.SystemCfg, ""
	if cfg == "" {
		name := o.Scenario
		if name == "" {
			name = "none"
		}
		b, err := fs.ReadFile(devctldata.FS, name+".cfg")
		if err != nil {
			return nil, fmt.Errorf("devctl: unknown scenario %q (built-in: %s)", name, strings.Join(Scenarios(), ", "))
		}
		cfg = string(b)
		if ap, err := fs.ReadFile(devctldata.FS, name+".ap"); err == nil {
			apCfg = string(ap)
		}
	}
	return &Server{o: o, log: o.Logger, devices: map[string]*device{}, cfg: stripComments(cfg), apCfg: stripComments(apCfg)}, nil
}

// Scenarios lists the built-in scenario names.
func Scenarios() []string {
	ents, _ := fs.ReadDir(devctldata.FS, ".")
	var out []string
	for _, e := range ents {
		if n, ok := strings.CutSuffix(e.Name(), ".cfg"); ok {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

func stripComments(s string) string {
	var b strings.Builder
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		b.WriteString(strings.TrimSpace(line))
		b.WriteByte('\n')
	}
	return b.String()
}

// Handler returns the HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /inform", s.handleInform)
	mux.HandleFunc("GET /devctl/state", s.handleState)
	mux.HandleFunc("POST /devctl/forget", s.handleForget)
	mux.HandleFunc("POST /devctl/push", s.handlePush)
	return mux
}

// States returns the device states sorted by MAC.
func (s *Server) States() []DeviceState {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]DeviceState, 0, len(s.devices))
	for _, d := range s.devices {
		st := d.DeviceState
		st.LastPayloadKeys = append([]string(nil), st.LastPayloadKeys...)
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MAC < out[j].MAC })
	return out
}

func (s *Server) handleState(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(s.States())
}

func normMAC(v string) (string, bool) {
	hw, err := net.ParseMAC(v)
	if err != nil || len(hw) != 6 {
		return "", false
	}
	return hw.String(), true
}

// handleForget makes the controller forget a device: POST /devctl/forget?mac=...
func (s *Server) handleForget(w http.ResponseWriter, r *http.Request) {
	mac, ok := normMAC(r.URL.Query().Get("mac"))
	s.mu.Lock()
	d := s.devices[mac]
	if ok && d != nil {
		d.forget = true
	}
	s.mu.Unlock()
	if !ok || d == nil {
		http.Error(w, "unknown device", http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// handlePush queues a custom system_cfg (the request body) for a device:
// POST /devctl/push?mac=... The push gets a new cfgversion.
func (s *Server) handlePush(w http.ResponseWriter, r *http.Request) {
	mac, ok := normMAC(r.URL.Query().Get("mac"))
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "read body", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	d := s.devices[mac]
	if ok && d != nil {
		d.push, d.pushVersion = stripComments(string(body)), randHex(8)
		d.PushedVersion, d.PushApplied = d.pushVersion, false
	}
	s.mu.Unlock()
	if !ok || d == nil {
		http.Error(w, "unknown device", http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) handleInform(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil || len(body) < 40 {
		http.Error(w, "bad inform", http.StatusBadRequest)
		return
	}
	var mac [6]byte
	copy(mac[:], body[8:14])
	macStr := net.HardwareAddr(mac[:]).String()
	gcm := binary.BigEndian.Uint16(body[14:16])&(1<<3) != 0

	s.mu.Lock()
	d := s.devices[macStr]
	if d == nil {
		d = &device{DeviceState: DeviceState{MAC: macStr}}
		s.devices[macStr] = d
	}
	keys := []string{}
	if d.key != "" {
		keys = append(keys, d.key)
	}
	keys = append(keys, inform.DefaultKey)
	var (
		pkt     *inform.Packet
		usedKey string
	)
	for _, k := range keys {
		if p, err := inform.Decode(body, k); err == nil {
			pkt, usedKey = p, k
			break
		}
	}
	if pkt == nil {
		s.mu.Unlock()
		http.Error(w, "undecryptable", http.StatusBadRequest)
		return
	}
	reply, status := s.answer(d, usedKey, pkt.Payload, r)
	s.mu.Unlock()

	if status != http.StatusOK || reply == "" {
		w.WriteHeader(status)
		return
	}
	out := &inform.Packet{MAC: mac, Payload: []byte(reply)}
	var enc []byte
	if gcm {
		enc, err = out.EncodeGCM(usedKey)
	} else {
		enc, err = out.Encode(usedKey)
	}
	if err != nil {
		http.Error(w, "encode reply", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/x-binary")
	_, _ = w.Write(enc)
}

var portRe = regexp.MustCompile(`^switch\.(?:port\.(\d+)\.|vlan\.\d+\.port\.(\d+)\.)`)

// filterPorts removes port lines for ports the device does not have.
func filterPorts(cfg string, ports int) string {
	if ports <= 0 {
		return cfg
	}
	var b strings.Builder
	for _, line := range strings.Split(cfg, "\n") {
		if line == "" {
			continue
		}
		if m := portRe.FindStringSubmatch(line); m != nil {
			n, _ := strconv.Atoi(m[1] + m[2])
			if n > ports {
				continue
			}
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

// answer decides the reply for one inform. Called with s.mu held.
func (s *Server) answer(d *device, usedKey string, payload []byte, r *http.Request) (string, int) {
	var f map[string]any
	if err := json.Unmarshal(payload, &f); err != nil {
		return "", http.StatusBadRequest
	}
	now := s.o.Now()
	d.Informs++
	d.LastInform = now
	d.Model, _ = f["model"].(string)
	d.Hostname, _ = f["hostname"].(string)
	d.LastCfgVersion, _ = f["cfgversion"].(string)
	d.Locating, _ = f["locating"].(bool)
	d.State = f["state"]
	d.CommitErrors = f["commit_errors"]
	d.LastPayloadKeys = d.LastPayloadKeys[:0]
	for k := range f {
		d.LastPayloadKeys = append(d.LastPayloadKeys, k)
	}
	sort.Strings(d.LastPayloadKeys)

	informURL := s.o.InformURL
	if informURL == "" {
		informURL = "http://" + r.Host + "/inform"
	}

	if d.forget {
		d.forget = false
		d.Adopted, d.key, d.defaultSeen, d.PushedVersion, d.PushApplied = false, "", 0, "", false
		d.push, d.pushVersion = "", ""
		s.log.Info("device forgotten", "mac", d.MAC)
		return `{"_type":"setdefault"}`, http.StatusOK
	}

	if usedKey == inform.DefaultKey && d.key == "" {
		d.defaultSeen++
		if d.defaultSeen < s.o.AdoptAfter {
			return "", http.StatusNotFound // not adopted: nothing queued, like a real controller
		}
		d.key = randHex(16)
		d.Adopted = true
		s.log.Info("adopting device", "mac", d.MAC, "model", d.Model)
		mgmt := fmt.Sprintf("capability=notif,fastapply-bg,notif-assoc-stat\ncfgversion=%s\nuse_aes_gcm=true\nauthkey=%s\ninform_url=%s\nled_enabled=true\n",
			randHex(8), d.key, informURL)
		b, _ := json.Marshal(map[string]any{"_type": "setparam", "mgmt_cfg": mgmt, "interval": int(s.o.Interval / time.Second)})
		return string(b), http.StatusOK
	}
	if usedKey == inform.DefaultKey {
		// The device missed the adoption reply and still uses the default key: repeat it.
		mgmt := fmt.Sprintf("cfgversion=%s\nuse_aes_gcm=true\nauthkey=%s\ninform_url=%s\n", randHex(8), d.key, informURL)
		b, _ := json.Marshal(map[string]any{"_type": "setparam", "mgmt_cfg": mgmt})
		return string(b), http.StatusOK
	}

	if d.push == "" && d.pushVersion == "" && s.cfg != "" {
		ports := 0
		if pt, ok := f["port_table"].([]any); ok {
			ports = len(pt)
		}
		// Only an access point reports radios.
		if radios, ok := f["radio_table"].([]any); ok && len(radios) > 0 && s.apCfg != "" {
			d.push = s.apCfg
		} else {
			d.push = filterPorts(s.cfg, ports)
		}
		d.pushVersion = randHex(8)
		d.PushedVersion = d.pushVersion
	}
	if d.pushVersion != "" {
		if d.LastCfgVersion == d.pushVersion {
			d.PushApplied = true
		} else {
			d.PushApplied = false
			mgmt := fmt.Sprintf("cfgversion=%s\nuse_aes_gcm=true\n", d.pushVersion)
			b, _ := json.Marshal(map[string]any{
				"_type": "setparam", "cfgversion": d.pushVersion, "system_cfg": d.push,
				"mgmt_cfg": mgmt, "blocked_sta": "", "interval": int(s.o.Interval / time.Second),
			})
			return string(b), http.StatusOK
		}
	}
	return fmt.Sprintf(`{"_type":"noop","interval":%d}`, int(s.o.Interval/time.Second)), http.StatusOK
}

// Serve serves the fake controller on ln until ctx ends or serving fails.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("devctl: shutdown: %w", err)
	}
	return nil
}
