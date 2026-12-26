// SPDX-License-Identifier: BSD-2-Clause

package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"oddparts.dev/unifi-emu/inform"

	"github.com/dusansimic/unibridge/internal/devctl"
	"github.com/dusansimic/unibridge/internal/driver"
)

// syncBuffer is an output that a test can read while a process writes it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// binary returns the unibridge command (see runMainEnv) with a clean environment.
func binary(t *testing.T, env []string, args ...string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second) // a process must never stay behind
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, exe, args...) //nolint:gosec // this test binary
	// Without GOCOVERDIR, the Go runtime of a test binary with coverage writes a warning to stderr.
	cmd.Env = append([]string{runMainEnv + "=1", "PATH=" + os.Getenv("PATH"), "GOCOVERDIR=" + t.TempDir()}, env...)
	return cmd
}

// output runs unibridge until it ends.
func output(t *testing.T, env []string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	var out, errOut bytes.Buffer
	cmd := binary(t, env, args...)
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		t.Fatal(err)
	}
	return out.String(), errOut.String(), cmd.ProcessState.ExitCode()
}

// jsonLines fails when a line is not one JSON object with the fields of slog.
func jsonLines(t *testing.T, s string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("not a JSON object: %q: %v", line, err)
		}
		if m["time"] == nil || m["level"] == nil || m["msg"] == nil {
			t.Fatalf("a field is missing: %q", line)
		}
		out = append(out, m)
	}
	return out
}

func writeFile(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "unibridge.yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The order is flag, environment variable, config, default. An error before the config is read has the right format too.
func TestLogFormatOfErrors(t *testing.T) {
	t.Parallel()
	bad := func(log string) string { return writeFile(t, "log: "+log+"\ncontroller: { inform_url: nope }\n") }
	jsonEnv, textEnv := []string{logFormatEnv + "=json"}, []string{logFormatEnv + "=text"}
	missing := filepath.Join(t.TempDir(), "missing.yaml")
	for name, tt := range map[string]struct {
		env  []string
		args []string
		json bool
		want string
	}{
		"default without a terminal": {nil, []string{"run"}, true, "--config is required"},
		"missing file":               {nil, []string{"run", "--config", missing}, true, "no such file"},
		"flag":                       {jsonEnv, []string{"run", "--log-format", "text"}, false, "--config is required"},
		"environment":                {textEnv, []string{"run"}, false, "--config is required"},
		"empty environment":          {[]string{logFormatEnv + "="}, []string{"run"}, true, "--config is required"},
		"bad config that asks text":  {nil, []string{"run", "--config", bad("{ format: text }")}, false, "controller.inform_url"},
		"environment before config":  {jsonEnv, []string{"run", "--config", bad("{ format: text }")}, true, "controller.inform_url"},
		"bad format in the config":   {nil, []string{"run", "--config", bad("{ format: xml, level: loud }")}, true, "log.level"},
		"bad flag before the format": {nil, []string{"run", "--nope", "--log-format=text"}, false, "-nope"},
		"bad flag after the format":  {textEnv, []string{"run", "--log-format=json", "--nope"}, true, "-nope"},
		"bad format flag":            {textEnv, []string{"run", "--log-format", "xml"}, false, "--log-format"},
		"bad format environment":     {[]string{logFormatEnv + "=xml"}, []string{"run"}, true, logFormatEnv},
		"bad level flag":             {nil, []string{"run", "--log-level=loud"}, true, "--log-level"},
		"level error":                {nil, []string{"run", "--log-level=error"}, true, "--config is required"},
		"user":                       {nil, []string{"user", "create"}, true, "--config is required"},
		"db":                         {nil, []string{"db", "migrate"}, true, "--config is required"},
		"driver serve":               {nil, []string{"driver", "serve"}, true, "--driver and --listen"},
		"dev":                        {nil, []string{"dev", "fake-controller", "--scenario", "x"}, true, "unknown scenario"},
		"unknown command":            {nil, []string{"bogus"}, true, "unknown or missing command"},
	} {
		t.Run(name, func(t *testing.T) {
			stdout, stderr, code := output(t, tt.env, tt.args...)
			if stdout != "" || code == 0 || !strings.Contains(stderr, tt.want) {
				t.Fatalf("code %d, stdout %q, stderr %q", code, stdout, stderr)
			}
			if !tt.json {
				if !strings.Contains(stderr, "level=ERROR") || strings.Count(stderr, "\n") != 1 {
					t.Fatalf("not one text line: %q", stderr)
				}
				return
			}
			if l := jsonLines(t, stderr); len(l) != 1 || l[0]["level"] != "ERROR" {
				t.Fatalf("not one error: %q", stderr)
			}
		})
	}
	if _, stderr, code := output(t, textEnv, "bogus"); code != 2 || stderr != usage {
		t.Errorf("usage: %d %q", code, stderr)
	}
}

// The results go to stdout, without log lines, and the help of a command is not an error.
func TestResultsStayOnStdout(t *testing.T) {
	t.Parallel()
	cfg, _ := writeConfig(t)
	env := []string{logFormatEnv + "=json", logLevelEnv + "=debug"}
	for want, args := range map[string][]string{
		"unibridge dev":        {"--version"},
		"config ok":            {"config", "check", "--config", cfg},
		"is up to date":        {"db", "migrate", "--config", cfg},
		"Usage of db migrate:": {"db", "migrate", "-h"},
		"Usage:\n":             {"help"},
	} {
		stdout, stderr, code := output(t, env, args...)
		if code != 0 || stderr != "" || !strings.Contains(stdout, want) || strings.Contains(stdout, `"level"`) {
			t.Errorf("%v: code %d, stdout %q, stderr %q", args, code, stdout, stderr)
		}
	}
}

// A secret in the wrong place of the command line, the environment or the config must not be in the error.
func TestErrorsHaveNoSecret(t *testing.T) {
	t.Parallel()
	const unit = "\n    units: [{ model: US8 }]\n"
	head := "controller: { inform_url: http://127.0.0.1:8080/inform }\n"
	target := head + "targets:\n  - name: lab\n    driver: sim\n"
	env := []string{"SW_PASS=S3cretvalue", "SHORT_PASS=S3pw", "ODD=S3cretodd", "LINE=S3line\n", "ADDR=admin:S3cret@192.0.2.5"}
	db := "\ndatabase: { path: " + filepath.Join(t.TempDir(), "u.db") + " }\n"
	for name, args := range map[string][]string{
		"value in the name":  {"run", "--config", writeFile(t, target+"    credentials: { password_env: S3cret }"+unit+db)},
		"credentials scalar": {"run", "--config", writeFile(t, target+"    credentials: S3cret"+unit)},
		"credentials block":  {"run", "--config", writeFile(t, target+"    credentials: |\n      S3cret"+unit)},
		"credentials line":   {"run", "--config", writeFile(t, target+"    credentials: ${LINE}"+unit)},
		"number line":        {"run", "--config", writeFile(t, target+"    unhealthy_after: ${LINE}"+unit)},
		"credentials quote":  {"run", "--config", writeFile(t, target+"    credentials: 'S3cr`et'"+unit)},
		"credentials env":    {"run", "--config", writeFile(t, target+"    credentials: ${SW_PASS}"+unit)},
		"number from env":    {"run", "--config", writeFile(t, target+"    unhealthy_after: ${ODD}"+unit)},
		"anchor":             {"run", "--config", writeFile(t, target+"    options: { token: *S3cret }"+unit)},
		"tag":                {"config", "check", "--config", writeFile(t, target+"    options: { token: !S3cret }\n    poll: 0.1s"+unit)},
		"credentials tag":    {"run", "--config", writeFile(t, target+"    credentials: !S3cret"+unit)},
		"credentials tag 2":  {"run", "--config", writeFile(t, target+"    credentials: !!S3cret"+unit)},
		"credentials int":    {"run", "--config", writeFile(t, target+"    credentials: !!int S3cret"+unit)},
		"credentials map":    {"run", "--config", writeFile(t, target+"    credentials: !!map S3cret"+unit)},
		"options tag":        {"run", "--config", writeFile(t, target+"    options: !S3cret"+unit)},
		"url with a space":   {"run", "--config", writeFile(t, "controller: { inform_url: \"http://admin:S3 S3cret@10.0.0.1/inform\" }\n")},
		"url scheme":         {"run", "--config", writeFile(t, "controller: { inform_url: \"admin:S3 cret\" }\n")},
		"url":                {"run", "--config", writeFile(t, "controller: { inform_url: https://admin:S3cret@10.0.0.1/inform }\n")},
		"variable name":      {"run", "--config", writeFile(t, target+"    options: { token: \"${S3cret}\" }"+unit)},
		"credentials key":    {"run", "--config", writeFile(t, target+"    credentials: { admin, S3cret }"+unit)},
		"address comma":      {"run", "--config", writeFile(t, head+"targets: [{ name: lab, driver: remote, address: https://admin:pa,S3cret@192.0.2.5, units: [{ model: US8 }] }]\n")},
		"address commas":     {"run", "--config", writeFile(t, head+"targets: [{ name: lab, driver: remote, address: https://admin:pa,S3cret,x@192.0.2.5, units: [{ model: US8 }] }]\n")},
		"address comma key":  {"run", "--config", writeFile(t, head+"targets: [{ name: lab, driver: remote, address: https://admin:pa,S3cret: x@192.0.2.5, units: [{ model: US8 }] }]\n")},
		"address comma str":  {"config", "check", "--config", writeFile(t, head+"targets: [{ name: lab, driver: remote, address: https://admin:pa,\"S3cret\":x@192.0.2.5, units: [{ model: US8 }] }]\n")},
		"address comma dup":  {"run", "--config", writeFile(t, head+"targets: [{ name: lab, driver: remote, address: https://admin:pa,x,S3cret,S3cret,y@192.0.2.5, units: [{ model: US8 }] }]\n")},
		"address comma enc":  {"run", "--config", writeFile(t, head+"targets: [{ name: lab, driver: remote, address: https://admin:pa,S3cret%40192.0.2.5, units: [{ model: US8 }] }]\n")},
		"address comma #":    {"run", "--config", writeFile(t, head+"targets: [{ name: lab, driver: remote, address: https://admin:pa,S3cret #x@192.0.2.5\n  , units: [{ model: US8 }] }]\n")},
		"address comma tick": {"run", "--config", writeFile(t, head+"targets: [{ name: lab, driver: remote, address: https://admin:pa,S3b`cret@192.0.2.5, credentials: SW, units: [{ model: US8 }] }]\n")},
		"address key env":    {"run", "--config", writeFile(t, head+"targets: [{ name: lab, driver: remote, \"${ADDR}\", units: [{ model: US8 }] }]\n")},
		"url from env":       {"run", "--config", writeFile(t, "controller: { inform_url: \"${SHORT_PASS}\" }\n")},
		"option":             {"driver", "serve", "--driver", "sim", "--listen", "unix:///x", "--option", "S3cret"},
		"option value":       {"driver", "serve", "--driver", "sim", "--listen", "unix:///x", "--option", "token=S3cret", "--option", "ports=S3cret"},
		"token flag":         {"driver", "serve", "--driver", "sim", "--listen", ":0", "--token-env", "S3cret"},
		"password flag":      {"driver", "serve", "--password=S3cret"},
	} {
		_, stderr, code := output(t, env, args...)
		if code == 0 || strings.Contains(stderr, "S3") {
			t.Errorf("%s: code %d, %s", name, code, stderr)
		}
		jsonLines(t, stderr)
	}
	// An error about a normal value shows it.
	_, stderr, _ := output(t, env, "run", "--config", writeFile(t, target+"    poll: 15 s"+unit))
	if !strings.Contains(stderr, "15 s") {
		t.Errorf("the value is not in %s", stderr)
	}
}

// An address with credentials stops the start for each driver, and no part of them is in the output.
func TestAddressWithCredentials(t *testing.T) {
	t.Parallel()
	for _, d := range driver.List() {
		for _, addr := range []string{"https://S3user:S3cret@192.0.2.5", "S3user:S3@cr/et@192.0.2.5", "S3user:S3cret%40192.0.2.5"} {
			cfg := writeFile(t, fmt.Sprintf(`
controller: { inform_url: "http://127.0.0.1:8080/inform" }
admin: { listen: "127.0.0.1:0" }
database: { path: %q }
targets: [{ name: lab, driver: %s, address: %q, units: [{ model: US8 }] }]
`, filepath.Join(t.TempDir(), "u.db"), d.Name, addr))
			for _, format := range []string{"text", "json"} {
				for want, args := range map[string][]string{
					"targets[0].address must not have a user name or a password": {"run", "--config", cfg},
					"Use credentials.username_env and credentials.password_env":  {"config", "check", "--config", cfg},
					"Use --username-env and --password-env":                      {"driver", "serve", "--driver", d.Name, "--listen", "unix:///nonexistent/x", "--address", addr},
				} {
					stdout, stderr, code := output(t, []string{logFormatEnv + "=" + format, logLevelEnv + "=debug"}, args...)
					if code != 1 || !strings.Contains(stderr, want) || strings.Contains(stdout+stderr, "S3") || strings.Contains(stdout+stderr, "et@") {
						t.Errorf("%s %s %q %s: code %d, %s%s", d.Name, format, addr, args[0], code, stdout, stderr)
					}
					if format == "json" {
						jsonLines(t, stderr)
					} else if !strings.Contains(stderr, "level=ERROR") {
						t.Errorf("not text: %s", stderr)
					}
				}
			}
		}
	}
}

// The config can come from a named pipe, which gives its content only one time.
func TestBadConfigFromPipe(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	go func() {
		_ = os.WriteFile(path, []byte("log: { format: text }\ncontroller: { inform_url: nope }\n"), 0o600)
	}()
	_, stderr, code := output(t, nil, "run", "--config", path)
	if code != 1 || !strings.Contains(stderr, "level=ERROR") || !strings.Contains(stderr, "inform_url") {
		t.Errorf("code %d, %q", code, stderr)
	}
}

// net/http uses the log package. Its lines must have the format too.
func TestLibraryMessagesAreLogged(t *testing.T) {
	t.Parallel()
	ts := httptest.NewTLSServer(nil) // only for its certificate
	ts.Close()
	key, err := x509.MarshalPKCS8PrivateKey(ts.TLS.Certificates[0].PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	pemFile := writeFile(t, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw}))+
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})))
	addr := freeTCPAddr(t)
	log, stop := start(t, []string{"TOKEN=S3cret"}, "driver", "serve", "--driver", "sim", "--listen", addr,
		"--token-env", "TOKEN", "--tls-cert", pemFile, "--tls-key", pemFile)
	waitUntil(t, "the TLS error", func() bool {
		if c, err := net.Dial("tcp", addr); err == nil {
			_, _ = c.Write([]byte("GET / HTTP/1.0\r\n\r\n"))
			_ = c.Close()
		}
		return strings.Contains(log.String(), "TLS handshake error")
	})
	stop()
	for _, l := range jsonLines(t, log.String()) {
		if strings.Contains(fmt.Sprint(l), "TLS handshake error") && (l["msg"] != "library message" || l["level"] != "WARN") {
			t.Errorf("not a library message: %v", l)
		}
	}
}

// secretController is the fake controller with replies that have secrets. It keeps the inform key that it gives out.
type secretController struct {
	next http.Handler
	mu   sync.Mutex
	key  string // of the first adopted device
	bad  func(key string) (status int, body []byte)
	sent int
}

func (c *secretController) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	rec := httptest.NewRecorder()
	if c.key != "" && c.bad != nil {
		if status, body := c.bad(c.key); body != nil {
			c.sent++
			w.WriteHeader(status)
			_, _ = w.Write(body)
			return
		}
	}
	c.next.ServeHTTP(rec, r)
	if p, err := inform.Decode(rec.Body.Bytes(), inform.DefaultKey); err == nil && c.key == "" {
		if m := regexp.MustCompile(`authkey=([0-9a-f]{32})`).FindSubmatch(p.Payload); m != nil {
			c.key = string(m[1])
		}
	}
	w.WriteHeader(rec.Code)
	_, _ = w.Write(rec.Body.Bytes())
}

// start starts unibridge and returns its log. stop ends it with SIGTERM.
func start(t *testing.T, env []string, args ...string) (log *syncBuffer, stop func()) {
	t.Helper()
	log = &syncBuffer{}
	cmd := binary(t, env, args...)
	cmd.Stdout, cmd.Stderr = io.Discard, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	return log, func() {
		t.Helper()
		_ = cmd.Process.Signal(syscall.SIGTERM)
		if err := cmd.Wait(); err != nil {
			t.Errorf("%s: %v\n%s", args[0], err, log)
		}
	}
}

// The full binary at level debug: every type of secret is in the config or in a reply, and none is in the log.
func TestRunLogsJSONWithoutSecrets(t *testing.T) {
	t.Parallel()
	const (
		swPass, swShort = `S3cret "sw" pass`, "S3pw"
		envToken        = "S3cret-env-token"
		optToken        = "S3cret-opt-token"
		cfgSecret       = "S3cret-cfg-value"
	)
	// A driver server that puts the credentials of the caller into its error.
	driver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"code": "internal", "message": fmt.Sprintf("header %q, plain %s %s", r.Header.Get("Authorization"), swPass, swShort),
		})
	}))
	t.Cleanup(driver.Close)

	fake, err := devctl.New(devctl.Options{
		Interval: time.Second, AdoptAfter: 1, Logger: slog.New(slog.DiscardHandler),
		SystemCfg: "switch.managementvlan=1\nusers.1.name=admin\nusers.1.password=" + cfgSecret + "\nunifi.key=" + cfgSecret + "\nswitch.port.3.name=" + "printer\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	replies := []func(key string) (int, []byte){
		func(key string) (int, []byte) {
			b, _ := json.Marshal(map[string]any{"x_authkey": key, "n": 1})
			return http.StatusForbidden, b
		},
		func(key string) (int, []byte) { return http.StatusForbidden, []byte("wrong key " + key + ", kept") },
		func(string) (int, []byte) {
			return http.StatusForbidden, []byte("login admin/" + swShort + " with " + swPass + " or " + envToken)
		},
		// The cut of a long reply is in the key.
		func(key string) (int, []byte) {
			return http.StatusForbidden, []byte(strings.Repeat("x ", 120) + key)
		},
		func(string) (int, []byte) {
			return http.StatusForbidden, []byte("Set-Cookie: TOKEN=S3cookie; unifises=S3session")
		},
		func(key string) (int, []byte) { // an unknown request
			p := &inform.Packet{Payload: []byte(`{"_type":"cmd","cmd":"set token=S3cmd authkey=` + key + `"}`)}
			b, err := p.Encode(key)
			if err != nil {
				t.Error(err)
			}
			return http.StatusOK, b
		},
	}
	ctl := &secretController{next: fake.Handler()}
	srv := httptest.NewServer(ctl)
	t.Cleanup(srv.Close)

	cfg := writeFile(t, fmt.Sprintf(`
log: { format: json, level: debug }
controller: { inform_url: "%s/inform" }
admin: { listen: "127.0.0.1:0" }
database: { path: %q }
targets:
  - name: lab
    driver: sim
    options: { ports: "8", link_flap: "0" }
    credentials: { username_env: SW_USER, password_env: SW_LOGIN }
    poll: 1s
    units: [{ model: US8, gate: { enabled: false } }]
  - name: far
    driver: remote
    address: %s
    options: { token: %q }
    units: [{ model: US8 }]
  - name: far2
    driver: remote
    address: %s
    options: { token: "${DRIVER_TOKEN}" }
    credentials: { password_env: SHORT }
    units: [{ model: US8 }]
`, srv.URL, filepath.Join(t.TempDir(), "u.db"), driver.URL, optToken, driver.URL))
	log, stop := start(t, []string{"SW_USER=admin", "SW_LOGIN=" + swPass, "SHORT=" + swShort, "DRIVER_TOKEN=" + envToken}, "run", "--config", cfg)
	// After that the controller has also set the short inform interval.
	waitUntil(t, "the first push is applied", func() bool { st := fake.States(); return len(st) == 1 && st[0].PushApplied })
	ctl.mu.Lock()
	ctl.bad = func(key string) (int, []byte) {
		if ctl.sent >= len(replies) {
			return 0, nil
		}
		return replies[ctl.sent](key)
	}
	ctl.mu.Unlock()
	waitUntil(t, "the unknown request", func() bool { return strings.Contains(log.String(), "ignored controller request") })
	stop()

	out := log.String()
	lines := jsonLines(t, out)
	if ctl.key == "" || strings.Contains(out, ctl.key[:16]) {
		t.Errorf("the inform key %q is in the log", ctl.key)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "S3") {
			t.Errorf("a secret is in %s", line)
		}
	}
	// The paths with a secret must really be in the log, or this test proves nothing.
	find := func(msg, text string, attrs map[string]any) {
		t.Helper()
		if !slices.ContainsFunc(lines, func(l map[string]any) bool {
			for k, v := range attrs {
				if l[k] != v {
					return false
				}
			}
			return l["msg"] == msg && strings.Contains(fmt.Sprint(l["error"], l["text"], l["message"]), text)
		}) {
			t.Errorf("no line %q with %q and %v", msg, text, attrs)
		}
	}
	unit := map[string]any{"unit": "lab/1", "target": "lab", "driver": "sim"}
	find("ignored effect", "authkey=[redacted]", map[string]any{"unit": "lab/1", "level": "DEBUG"})
	find("ignored controller request", "token=[redacted]", unit)
	find("inform failed", "wrong key [redacted], kept", unit)
	find("inform failed", "login admin/[redacted] with [redacted] or [redacted]", unit)
	find("inform failed", "Set-Cookie: [redacted]", unit)
	find("event", "config push applied", map[string]any{"unit": "lab/1", "target": "lab", "driver": "sim", "plan_id": 1.0, "by": "auto"})
	find("target open failed, will retry", "header", map[string]any{"target": "far", "driver": "remote"})
	find("target open failed, will retry", "plain [redacted] [redacted]", map[string]any{"target": "far2", "driver": "remote"})
	find("admin server listening", "", nil)
}

func TestRunLogLevel(t *testing.T) {
	for level, want := range map[string]struct{ info, warn bool }{
		"info": {true, true}, "warn": {false, true}, "error": {false, false},
	} {
		t.Run(level, func(t *testing.T) {
			t.Parallel()
			var informs atomic.Int32 // for each process: a late inform of another one must not count
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				informs.Add(1)
				w.WriteHeader(http.StatusNotFound)
			}))
			t.Cleanup(srv.Close)
			cfg := writeFile(t, fmt.Sprintf(`
log: { level: %s }
controller: { inform_url: "%s/inform" }
admin: { listen: "127.0.0.1:0" }
database: { path: %q }
debug: { record_dir: %q }
targets: [{ name: lab, driver: sim, units: [{ model: US8 }] }]
`, level, srv.URL, filepath.Join(t.TempDir(), "u.db"), filepath.Join(t.TempDir(), "rec")))
			log, stop := start(t, nil, "run", "--config", cfg)
			waitUntil(t, "an inform", func() bool { return informs.Load() > 0 }) // after the lines of the start
			stop()
			if got := strings.Contains(log.String(), `"level":"INFO"`); got != want.info {
				t.Errorf("info lines: %v\n%s", got, log)
			}
			if got := strings.Contains(log.String(), `"level":"WARN"`); got != want.warn {
				t.Errorf("warn lines: %v\n%s", got, log)
			}
		})
	}
}
