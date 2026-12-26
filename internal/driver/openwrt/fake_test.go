// SPDX-License-Identifier: BSD-2-Clause

package openwrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dusansimic/unibridge/internal/driver"
)

func testdata(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name)) //nolint:gosec // test data
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func write(t *testing.T, root, name, content string) {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// How the fake runs a radio or a WLAN, see fake.fault.
const (
	faultNoBSS = "no hostapd object" // a bad channel: netifd says up, no WLAN runs
	faultRetry = "retry failed"      // a bad htmode: the radio is down
	faultDFS   = "dfs"               // hostapd looks for radar: no ubus object, only the control socket
	faultACS   = "acs"               // hostapd looks for a channel for some time, also without a ubus object
	faultOpen  = "runs open"
)

type call struct {
	stdin, line string
}

type fakeBSS struct {
	section, ifname, ssid, status, keyMgmt string
}

type fakeRadio struct {
	up, disabled, retry bool
	bss                 []fakeBSS
	noBSS               bool
}

// fake is an OpenWrt device: uci with staging directories, netifd and hostapd.
type fake struct {
	t      *testing.T
	mu     sync.Mutex
	root   string
	config uciConfig // committed
	staged map[string]uciConfig
	radios map[string]*fakeRadio
	calls  []call

	pending int // status calls after a reload that answer "pending"
	left    int
	acs     int // status calls until ACS ends
	// How many there are after a reload.
	acsPolls int
	// fault says what is wrong with a radio section or a WLAN section with the current config.
	fault    func(s *section) string
	stuck    bool   // netifd answers a reload, but does nothing
	drop     string // uci batch ignores a line with this text
	fail     string // a command line with this text fails
	failText string
	onCall   func(line string) // runs before each command, without the lock
}

func newFake(t *testing.T) *fake {
	t.Helper()
	root := t.TempDir()
	cfg, err := parseShow("wireless", testdata(t, "uci-wireless.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// A second radio, which is off.
	cfg = slices.Insert(cfg, 1, &section{name: "radio1", typ: "wifi-device", opts: map[string][]string{
		"type": {"mac80211"}, "path": {"virtual/mac80211_hwsim/hwsim1"}, "band": {"5g"}, "channel": {"36"},
		"htmode": {"HE80"}, "country": {"US"}, "disabled": {"1"},
	}})
	f := &fake{t: t, root: root, config: cfg, staged: map[string]uciConfig{}, fault: func(*section) string { return "" }, pending: 2, acsPolls: 30}
	write(t, root, "etc/board.json", testdata(t, "board.json"))
	write(t, root, "etc/openwrt_release", testdata(t, "openwrt_release"))
	write(t, root, "sys/class/net/br-lan/address", "52:54:00:12:34:56\n")
	for i := range 2 {
		hw := fmt.Sprintf("sys/devices/virtual/mac80211_hwsim/hwsim%d", i)
		if err := os.MkdirAll(filepath.Join(root, hw), 0o700); err != nil {
			t.Fatal(err)
		}
		phy := fmt.Sprintf("sys/class/ieee80211/phy%d", i)
		write(t, root, phy+"/macaddress", fmt.Sprintf("02:00:00:00:0%d:00\n", i))
		if err := os.Symlink(filepath.Join(root, hw), filepath.Join(root, phy, "device")); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "tmp/.uci"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.reload()
	f.left = 0
	return f
}

// openTarget opens the driver on the fake with short limits.
func openTarget(t *testing.T, f *fake, options map[string]string) *Target {
	t.Helper()
	if options == nil {
		options = map[string]string{"networks": "0=lan", "mgmt_wlan": "none"}
	}
	tg, err := open(t.Context(), driver.TargetConfig{Name: "ap", Driver: Name, Options: options}, f, f.root)
	if err != nil {
		t.Fatal(err)
	}
	tg.control = f.control
	tg.poll, tg.waitLimit, tg.total = time.Millisecond, time.Second, 3*time.Second
	return tg
}

// reload is what netifd and hostapd do after `ubus call network reload`.
func (f *fake) reload() {
	f.radios = map[string]*fakeRadio{}
	f.left = f.pending
	n := 0
	for _, dev := range f.config {
		if dev.typ != "wifi-device" {
			continue
		}
		phy := fmt.Sprintf("phy%d", n)
		n++
		r := &fakeRadio{up: true, disabled: uciBool(dev.get("disabled"))}
		f.radios[dev.name] = r
		fault := f.fault(dev)
		if fault == faultRetry {
			r.up, r.retry = false, !r.disabled
		}
		r.noBSS = fault == faultNoBSS
		conf := "driver=nl80211\n"
		for _, s := range f.config {
			if s.typ != "wifi-iface" || !slices.Contains(s.devices(), dev.name) || uciBool(s.get("disabled")) || r.disabled || !r.up {
				continue
			}
			b := fakeBSS{section: s.name, ifname: fmt.Sprintf("%s-ap%d", phy, len(r.bss)), ssid: s.get("ssid"), status: enabled}
			b.keyMgmt = map[string]string{"psk2+ccmp": "WPA-PSK", "sae-mixed": "SAE WPA-PSK WPA-PSK-SHA256", "sae": "SAE"}[s.get("encryption")]
			switch fault {
			case faultDFS:
				b.status = "DFS"
			case faultACS:
				b.status, f.acs = "ACS", f.acsPolls
			}
			if f.fault(s) == faultOpen {
				b.keyMgmt = ""
			}
			r.bss = append(r.bss, b)
			wpa := "wpa=0\n"
			if b.keyMgmt != "" {
				wpa = "wpa=2\nwpa_key_mgmt=" + b.keyMgmt + "\n"
			}
			conf += "interface=" + b.ifname + "\nssid2=\"x\"\n" + wpa
			for i, name := range []string{"rx_bytes", "tx_bytes", "rx_packets", "tx_packets"} {
				write(f.t, f.root, "sys/class/net/"+b.ifname+"/statistics/"+name, fmt.Sprintf("%d\n", 100*(i+1)))
			}
		}
		write(f.t, f.root, "var/run/hostapd-"+phy+".conf", conf)
	}
}

// control is the control socket of hostapd.
func (f *fake) control(_ context.Context, ifname string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	b := f.bss(ifname)
	if b == nil {
		return ""
	}
	state := b.status
	if state == "ACS" {
		if f.acs--; f.acs <= 0 {
			b.status = enabled
		}
	}
	return state
}

func (f *fake) bss(ifname string) *fakeBSS {
	for _, r := range f.radios {
		for i := range r.bss {
			if r.bss[i].ifname == ifname && !r.noBSS {
				return &r.bss[i]
			}
		}
	}
	return nil
}

func (f *fake) statusJSON() []byte {
	pending := f.left > 0
	if pending {
		f.left--
	}
	out := map[string]any{}
	for name, r := range f.radios {
		var ifaces []any
		for _, b := range r.bss {
			s := f.config.find(b.section)
			ifaces = append(ifaces, map[string]any{
				"section": b.section, "ifname": b.ifname,
				"config": map[string]any{"mode": s.get("mode"), "ssid": b.ssid, "key": s.get("key")},
			})
		}
		out[name] = map[string]any{"up": r.up, "pending": pending, "disabled": r.disabled, "retry_setup_failed": r.retry, "interfaces": ifaces}
	}
	data, err := json.Marshal(out)
	if err != nil {
		f.t.Error(err)
	}
	return data
}

func show(cfg uciConfig) []byte {
	var b strings.Builder
	for _, s := range cfg {
		b.WriteString("wireless." + s.name + "=" + s.typ + "\n")
		for _, opt := range slices.Sorted(maps.Keys(s.opts)) {
			b.WriteString("wireless." + s.name + "." + opt + "=")
			for i, v := range s.opts[opt] {
				if i > 0 {
					b.WriteByte(' ')
				}
				b.WriteString("'" + strings.ReplaceAll(v, "'", `'\''`) + "'")
			}
			b.WriteByte('\n')
		}
	}
	return []byte(b.String())
}

// batch runs `uci batch` on a copy of the config. As uci, it goes on after a bad line.
func (f *fake) batch(cfg uciConfig, lines string) uciConfig {
	for line := range strings.Lines(lines) {
		line = strings.TrimSuffix(line, "\n")
		if f.drop != "" && strings.Contains(line, f.drop) {
			continue
		}
		cmd, arg, _ := strings.Cut(line, " ")
		key, value, hasValue := strings.Cut(arg, "=")
		parts := strings.Split(key, ".")
		s := cfg.find(parts[1])
		switch {
		case cmd == "delete" && len(parts) == 2:
			cfg = slices.DeleteFunc(cfg, func(s *section) bool { return s.name == parts[1] })
		case cmd == "delete" && s != nil:
			delete(s.opts, parts[2])
		case cmd == "set" && hasValue && len(parts) == 2 && s == nil:
			cfg = append(cfg, &section{name: parts[1], typ: value, opts: map[string][]string{}})
		case cmd == "set" && hasValue && len(parts) == 3 && s != nil:
			v, rest, err := unquote(value)
			if err != nil || rest != "" {
				f.t.Errorf("bad quoting in a batch line for %s", key)
			}
			s.opts[parts[2]] = []string{v}
		default:
			f.t.Errorf("unexpected batch line %q", line)
		}
	}
	return cfg
}

func (f *fake) run(ctx context.Context, stdin, name string, args ...string) ([]byte, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	if f.onCall != nil {
		f.onCall(line)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call{stdin, line})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.fail != "" && strings.Contains(line, f.fail) {
		return nil, errors.New("exit status 1" + f.failText)
	}
	switch name {
	case "uci":
		return f.uci(stdin, args)
	case "ubus":
		return f.ubus(args)
	case "hostapd":
		return nil, nil
	case "iw":
		switch strings.Join(append(args[:1], args[2:]...), " ") {
		case "phy info":
			return []byte(testdata(f.t, "phy_info.txt")), nil
		case "dev info":
			return []byte(testdata(f.t, "dev_info.txt")), nil
		case "dev survey dump":
			return []byte(testdata(f.t, "survey_dump.txt")), nil
		case "dev station dump":
			return []byte(testdata(f.t, "station_dump.txt")), nil
		}
	}
	return nil, fmt.Errorf("unexpected command %q", line)
}

func (f *fake) uci(stdin string, args []string) ([]byte, error) {
	dir := ""
	var rest []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-X", "-q":
		case "-t":
			i++
			dir = args[i]
		default:
			rest = append(rest, args[i])
		}
	}
	switch strings.Join(rest, " ") {
	case "show network":
		return []byte(testdata(f.t, "uci-network.txt")), nil
	case "show wireless":
		if staged, ok := f.staged[dir]; ok {
			return show(staged), nil
		}
		return show(f.config), nil
	case "batch":
		if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
			f.t.Errorf("the staging directory must exist with mode 0700: %v", err)
		}
		f.staged[dir] = f.batch(f.config.clone(), stdin)
		return nil, nil
	case "commit wireless":
		if staged, ok := f.staged[dir]; ok {
			f.config = staged
			f.rename()
			delete(f.staged, dir)
		}
		return nil, nil
	}
	return nil, fmt.Errorf("unexpected uci command %q", rest)
}

func (f *fake) ubus(args []string) ([]byte, error) {
	if args[0] == "-S" {
		args = args[1:]
	}
	object, method := args[1], args[2]
	switch {
	case object == "network" && method == "reload":
		if !f.stuck {
			f.reload()
		}
		return nil, nil
	case object == "network.wireless" && method == "status":
		return f.statusJSON(), nil
	case strings.HasPrefix(object, "hostapd."):
		b := f.bss(strings.TrimPrefix(object, "hostapd."))
		if b == nil || b.status != enabled {
			return nil, errors.New("exit status 4: Command failed: Not found")
		}
		if method == "get_status" {
			return json.Marshal(map[string]any{
				"status": b.status, "ssid": b.ssid, "bssid": "02:00:00:00:00:00",
				"airtime": map[string]any{"time": 120, "utilization": 51},
			})
		}
		if b.ssid == "ub-test" {
			return []byte(testdata(f.t, "get_clients.json")), nil
		}
		return []byte(`{"clients":{}}`), nil
	}
	return nil, fmt.Errorf("unexpected ubus call %q", args)
}

// rename gives the sections without a name the names of their positions, as uci does when it reads the file.
func (f *fake) rename() {
	for i, s := range f.config {
		if anonymous.MatchString(s.name) {
			s.name = fmt.Sprintf("cfg%02x%s", i+1, s.name[5:])
		}
	}
}

// writes counts the calls that can change the device.
func (f *fake) writes() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasSuffix(c.line, " batch") || strings.HasSuffix(c.line, " commit wireless") || strings.HasSuffix(c.line, " reload") {
			n++
		}
	}
	return n
}

func (f *fake) section(name string) *section {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.config.find(name)
}
