// SPDX-License-Identifier: BSD-2-Clause

// Package logging builds the slog handler of the unibridge binary.
//
// The binary installs one Log at its start, before it knows its config. The format and the level can change later,
// also for the loggers that exist already. Every line goes through internal/redact, and the known secrets of the
// config (AddSecrets) are masked wherever they are.
package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"

	"golang.org/x/term"

	"github.com/dusansimic/unibridge/internal/redact"
)

// Format is the form of the log lines.
type Format string

// The formats.
const (
	JSON Format = "json" // one JSON object for each line
	Text Format = "text" // key=value
)

// ParseFormat reads a format name.
func ParseFormat(s string) (Format, error) {
	switch f := Format(strings.ToLower(s)); f {
	case JSON, Text:
		return f, nil
	}
	return "", fmt.Errorf("%q must be json or text", s)
}

// ParseLevel reads a level name.
func ParseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return 0, fmt.Errorf("%q must be debug, info, warn or error", s)
}

// Log is a log output with a format and a level that can change.
type Log struct {
	format  atomic.Pointer[Format]
	level   slog.LevelVar
	secrets atomic.Pointer[secrets]
	handler slog.Handler
	def     Format
}

// New returns a Log that writes to w. The level is info, and the format is DefaultFormat.
func New(w io.Writer) *Log {
	l := &Log{def: DefaultFormat(w)}
	l.secrets.Store(&secrets{})
	l.SetFormat(l.def)
	opts := &slog.HandlerOptions{Level: &l.level, ReplaceAttr: l.mask}
	l.handler = &handler{l: l, json: slog.NewJSONHandler(w, opts), text: slog.NewTextHandler(w, opts)}
	return l
}

// DefaultFormat is text when w is a terminal, and JSON for everything else: a container log, the systemd journal,
// a file or a pipe.
func DefaultFormat(w io.Writer) Format {
	if f, ok := w.(*os.File); ok && term.IsTerminal(int(f.Fd())) { //nolint:gosec // fd fits int
		return Text
	}
	return JSON
}

// Handler returns the slog handler.
func (l *Log) Handler() slog.Handler { return l.handler }

// Format returns the format that is in use.
func (l *Log) Format() Format { return *l.format.Load() }

// SetFormat changes the format of all loggers. An empty format means the default.
func (l *Log) SetFormat(f Format) {
	if f == "" {
		f = l.def
	}
	l.format.Store(&f)
}

// SetLevel changes the level of all loggers.
func (l *Log) SetLevel(v slog.Level) { l.level.Set(v) }

// StdWriter is an output for the standard log package, which net/http uses for its errors.
func (l *Log) StdWriter() io.Writer { return stdWriter{slog.New(l.handler)} }

type stdWriter struct{ log *slog.Logger }

func (w stdWriter) Write(p []byte) (int, error) {
	w.log.Warn("library message", "text", string(bytes.TrimSpace(p)))
	return len(p), nil
}

// handler passes a record to the handler of the format that is in use now.
type handler struct {
	l          *Log
	json, text slog.Handler
}

func (h *handler) Enabled(_ context.Context, v slog.Level) bool { return v >= h.l.level.Level() }

func (h *handler) Handle(ctx context.Context, r slog.Record) error {
	if h.l.Format() == Text {
		return h.text.Handle(ctx, r)
	}
	return h.json.Handle(ctx, r)
}

// The format can still change, so the attributes go to both handlers.

func (h *handler) WithAttrs(as []slog.Attr) slog.Handler {
	return &handler{l: h.l, json: h.json.WithAttrs(as), text: h.text.WithAttrs(as)}
}

func (h *handler) WithGroup(name string) slog.Handler {
	return &handler{l: h.l, json: h.json.WithGroup(name), text: h.text.WithGroup(name)}
}

// names has the attributes with a name from the config or a constant. A short password can have the same text.
var names = map[string]bool{
	slog.MessageKey: true, "unit": true, "target": true, "driver": true, "kind": true, "user": true, "by": true, "model": true,
	"version": true, "commit": true, "record": true, "scenario": true, "state": true, "health": true,
}

// mask is the ReplaceAttr function of the handlers. slog calls it for each attribute that is not a group.
func (l *Log) mask(groups []string, a slog.Attr) slog.Attr {
	if len(groups) == 0 && (a.Key == slog.TimeKey || a.Key == slog.LevelKey) {
		return a
	}
	if slices.ContainsFunc(groups, redact.SecretName) || redact.SecretName(a.Key) {
		return slog.String(a.Key, redact.Mask)
	}
	s, ok := text(a.Value)
	if !ok {
		return a
	}
	return slog.String(a.Key, redact.Text(l.secrets.Load().mask(s, names[a.Key])))
}

// text returns a value as text, and false for a number, a bool or a time, which have no secret.
func text(v slog.Value) (string, bool) {
	switch v.Kind() {
	case slog.KindString:
		return v.String(), true
	case slog.KindAny:
	default:
		return "", false
	}
	switch x := v.Any().(type) {
	case nil:
		return "", false
	case error, fmt.Stringer:
		return fmt.Sprint(x), true // Sprint also survives a nil pointer
	case []byte:
		return string(x), true
	}
	switch k := reflect.TypeOf(v.Any()).Kind(); {
	case k == reflect.String:
		return reflect.ValueOf(v.Any()).String(), true
	case k <= reflect.Complex128: // bool and numbers
		return "", false
	}
	// JSON has the names of the fields, so redact.Text can find a secret by its name.
	if b, err := json.Marshal(v.Any()); err == nil {
		return string(b), true
	}
	return fmt.Sprintf("%+v", v.Any()), true
}
