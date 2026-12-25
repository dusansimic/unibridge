// SPDX-License-Identifier: BSD-2-Clause

package logging

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	if f, err := ParseFormat("JSON"); err != nil || f != JSON {
		t.Errorf("JSON: %v %v", f, err)
	}
	if v, err := ParseLevel("Warn"); err != nil || v != slog.LevelWarn {
		t.Errorf("Warn: %v %v", v, err)
	}
	for _, s := range []string{"", "xml", "warning", "info+1"} {
		if _, err := ParseFormat(s); err == nil {
			t.Errorf("format %q must fail", s)
		}
		if _, err := ParseLevel(s); err == nil {
			t.Errorf("level %q must fail", s)
		}
	}
}

func TestDefaultFormatWithoutTerminal(t *testing.T) {
	f, err := os.Create(t.TempDir() + "/log")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if got := DefaultFormat(f); got != JSON {
		t.Errorf("a file: %s", got)
	}
}

// Loggers that exist before the config is read must follow the new settings.
func TestSettingsReachExistingLoggers(t *testing.T) {
	var b bytes.Buffer
	l := New(&b)
	log := slog.New(l.Handler()).With("unit", "lab/1").WithGroup("g")
	log.Info("one", "a", 1)
	log.Debug("hidden")
	var line struct {
		Msg, Unit string
		G         struct{ A int }
	}
	if err := json.Unmarshal(b.Bytes(), &line); err != nil || line.Msg != "one" || line.Unit != "lab/1" || line.G.A != 1 {
		t.Fatalf("%q %+v %v", b.String(), line, err)
	}
	b.Reset()
	l.SetFormat(Text)
	l.SetLevel(slog.LevelDebug)
	log.Debug("two", "a", 2)
	if !strings.Contains(b.String(), "level=DEBUG msg=two unit=lab/1 g.a=2") {
		t.Fatalf("%q", b.String())
	}
	b.Reset()
	l.SetFormat("")
	l.SetLevel(slog.LevelWarn)
	log.Info("hidden")
	log.Warn("three")
	if !strings.HasPrefix(b.String(), "{") || strings.Contains(b.String(), "hidden") {
		t.Fatalf("%q", b.String())
	}
}

type payload struct {
	Password string
	N        int
}

func TestSecretsAreMasked(t *testing.T) {
	const long, quoted = "S3cret-long-value", `S3"p\w`
	var b bytes.Buffer
	l := New(&b)
	early := slog.New(l.Handler()).With("driver", "sim")
	l.AddEnv([]string{"SW_PASS=" + long, "HOME=/home/kept", "DRIVER_TOKEN= S3tok \n", "X_KEY="})
	l.AddSecrets(quoted, "S3 a&b", "abc")
	for _, format := range []Format{JSON, Text} {
		l.SetFormat(format)
		early.Info("msg "+long,
			"error", fmt.Errorf("login x%sx: %w", long, errors.New(`bad `+quoted)),
			"quoted", fmt.Sprintf("%q", quoted), "twice", fmt.Sprintf("%q", fmt.Sprintf("%q", quoted)),
			"url", "http://h/?q=S3+a%26b", "token", "S3attr", "tok", "is S3tok, ok", "raw", []byte(long),
			"list", []string{long, "kept"}, "marshaled", json.RawMessage(`{"text":"S3 a\u0026b"}`), "escaped", fmt.Sprintf("%q", "x\nS3tok"),
			"struct", payload{"S3field", 1}, "ptr", &payload{"S3field", 1},
			slog.Group("secret", "a", "S3group"), "abc", "abc /home/kept", "nilerr", error(nil), "d", time.Second)
	}
	if got := b.String(); strings.Contains(got, "S3") || strings.Count(got, "kept") != 4 || strings.Count(got, "abc /home") != 2 {
		t.Error(got)
	}
}

// The default password of a switch is "admin". It must not damage the normal lines.
func TestShortSecret(t *testing.T) {
	var b bytes.Buffer
	l := New(&b)
	l.AddSecrets("admin")
	log := slog.New(l.Handler())
	log.Info("admin server listening", "user", "admin", "text", "administrator: login admin/admin refused, admin.listen is wrong")
	got := b.String()
	if !strings.Contains(got, `"msg":"admin server listening","user":"admin","text":"administrator: login [redacted]/[redacted] refused, admin.listen is wrong"`) {
		t.Error(got)
	}
}

// A weak password can be the name of a secret. The name must stay, or the value after it is shown.
func TestSecretIsAName(t *testing.T) {
	var b bytes.Buffer
	l := New(&b)
	l.AddSecrets("password", "token")
	slog.New(l.Handler()).Info("x", "error", `login password refused, a_token: "S3", {"password":"S3"} "password_old" = 'S3' password=S3`)
	want := `login [redacted] refused, a_token: \"[redacted]\", {\"password\":\"[redacted]\"} \"password_old\" = '[redacted]' password=[redacted]`
	if got := b.String(); !strings.Contains(got, want) {
		t.Error(got)
	}
}

func TestStdWriter(t *testing.T) {
	var b bytes.Buffer
	_, _ = New(&b).StdWriter().Write([]byte("http: panic serving: token=S3\ngoroutine 1\n"))
	var line map[string]any
	if err := json.Unmarshal(b.Bytes(), &line); err != nil || line["level"] != "WARN" || strings.Contains(b.String(), "S3") {
		t.Errorf("%q %v", b.String(), err)
	}
}
