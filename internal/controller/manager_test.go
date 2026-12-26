// SPDX-License-Identifier: BSD-2-Clause

package controller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/dusansimic/unibridge/internal/core"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	"github.com/dusansimic/unibridge/internal/logging"
	"github.com/dusansimic/unibridge/internal/secretbox"
	"github.com/dusansimic/unibridge/internal/store"
	"github.com/dusansimic/unibridge/internal/unifiapi"
)

const testKey = "Test0Key1abcdefgh"

type console struct {
	url, fingerprint string
	requests         atomic.Int32
}

// newConsole starts a fake console that accepts only key.
func newConsole(t *testing.T, key string) *console {
	t.Helper()
	c := &console{}
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.requests.Add(1)
		switch {
		case r.Header.Get("X-API-KEY") != key:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"code":401}}`)
		case strings.HasSuffix(r.URL.Path, "/sysinfo"):
			_, _ = io.WriteString(w, `{"meta":{"rc":"ok"},"data":[{"version":"11.1.61"}]}`)
		default:
			_, _ = io.WriteString(w, `{"meta":{"rc":"ok"},"data":[{"name":"default","desc":"Default"}]}`)
		}
	}))
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.StartTLS()
	t.Cleanup(s.Close)
	sum := sha256.Sum256(s.Certificate().Raw)
	c.url, c.fingerprint = s.URL, hex.EncodeToString(sum[:])
	return c
}

type env struct {
	t         *testing.T
	ctx       context.Context
	dir       string
	st        *store.SQLite
	m         *Manager
	vars      map[string]string
	masked    []string
	published []store.Event
	log       bytes.Buffer
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, ctx: context.Background(), dir: t.TempDir(), vars: map[string]string{}}
	st, err := store.OpenSQLite(e.ctx, filepath.Join(e.dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	e.st = st
	e.m = New(Options{
		Store:      st,
		Box:        secretbox.New(filepath.Join(e.dir, "t.db.key")),
		Lookup:     func(name string) (string, bool) { v, ok := e.vars[name]; return v, ok },
		AddSecrets: func(v ...string) { e.masked = append(e.masked, v...) },
		Publish:    func(ev store.Event) { e.published = append(e.published, ev) },
		Logger:     slog.New(slog.NewTextHandler(&e.log, nil)),
	})
	return e
}

func api(c *console, key string) *adminv1.ControllerApi {
	return &adminv1.ControllerApi{Url: c.url, Fingerprint: c.fingerprint, ApiKey: &adminv1.Secret{Value: key}}
}

func withStored(a *adminv1.ControllerApi) *adminv1.ControllerApi {
	a.ApiKey = &adminv1.Secret{Stored: true}
	return a
}

func (e *env) save(a *adminv1.ControllerApi, etag string) *adminv1.ControllerConnection {
	e.t.Helper()
	out, err := e.m.Save(e.ctx, a, etag, "alice")
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *env) get() *adminv1.ControllerConnection {
	e.t.Helper()
	out, err := e.m.Get(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

// noKey fails when the key is in what anybody can see: the database files, the events, the log and the given values.
func (e *env) noKey(key string, values ...any) {
	e.t.Helper()
	all := e.log.String() + fmt.Sprint(values...)
	files, err := filepath.Glob(filepath.Join(e.dir, "t.db*"))
	if err != nil || len(files) == 0 {
		e.t.Fatal("no database files", err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, ".key") {
			continue
		}
		b, err := os.ReadFile(f) //nolint:gosec // a file of the test
		if err != nil {
			e.t.Fatal(err)
		}
		all += string(b)
	}
	evs, err := e.st.ListEvents(e.ctx, "", 100, 0)
	if err != nil {
		e.t.Fatal(err)
	}
	all += fmt.Sprint(evs, e.published)
	if strings.Contains(all, key) {
		e.t.Fatal("the API key is visible")
	}
}

func wantInvalid(t *testing.T, err error, contains string) {
	t.Helper()
	var invalid *InvalidError
	if !errors.As(err, &invalid) || !strings.Contains(err.Error(), contains) {
		t.Fatalf("want an InvalidError with %q, got %v", contains, err)
	}
}

func TestSaveGetDelete(t *testing.T) {
	e := newEnv(t)
	c := newConsole(t, testKey)
	if got := e.get(); got != nil {
		t.Fatalf("no connection: %v", got)
	}
	in := api(c, testKey)
	in.Url += "/"
	in.Fingerprint = strings.ToUpper(in.Fingerprint)
	saved := e.save(in, "")
	if !slices.Contains(e.masked, testKey) {
		t.Fatal("the key is not masked")
	}
	got := e.get()
	for _, v := range []*adminv1.ControllerConnection{saved, got} {
		a := v.GetApi()
		if a.GetUrl() != c.url || a.GetSite() != "default" || a.GetFingerprint() != c.fingerprint || !a.GetApiKey().GetStored() ||
			a.GetApiKey().GetValue() != "" || a.GetApiKey().GetEnv() != "" || v.GetEtag() == "" || v.GetUpdatedBy() != "alice" ||
			v.GetUpdatedAt() == nil || v.GetProblem() != "" {
			t.Fatalf("%v", v)
		}
	}
	if c.requests.Load() != 0 {
		t.Fatal("Save and Get must not connect")
	}
	if err := e.m.Delete(e.ctx, "old", "alice"); !errors.Is(err, store.ErrStale) {
		t.Fatalf("delete with an old etag: %v", err)
	}
	if err := e.m.Delete(e.ctx, saved.GetEtag(), "bob"); err != nil {
		t.Fatal(err)
	}
	if row, ok, err := e.st.GetController(e.ctx); ok || err != nil {
		t.Fatalf("after delete: %+v %v", row, err)
	}

	// The events have only the name of the user: all users can read them.
	want := []string{"controller.saved connection to the controller API saved by alice", "controller.deleted connection to the controller API removed by bob"}
	var events []string
	for _, ev := range e.published {
		events = append(events, ev.Kind+" "+ev.Message)
		if ev.UnitID != "" || len(ev.Data) != 1 || ev.ID == 0 {
			t.Errorf("event %+v", ev)
		}
		if s := ev.Message + fmt.Sprint(ev.Data); strings.Contains(s, "127.0.0.1") || strings.Contains(s, c.fingerprint) {
			t.Errorf("the event has the address: %q", s)
		}
	}
	if !slices.Equal(events, want) || e.published[0].Kind != core.EventControllerSaved {
		t.Fatalf("events %q", events)
	}
	e.noKey(testKey, saved, got)
}

func TestEtag(t *testing.T) {
	e := newEnv(t)
	c := newConsole(t, testKey)
	_, err := e.m.Save(e.ctx, api(c, testKey), "gone", "alice")
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("replace nothing: %v", err)
	}
	first := e.save(api(c, testKey), "")
	second := e.save(withStored(api(c, "")), first.GetEtag())
	if first.GetEtag() == second.GetEtag() {
		t.Fatal("the etag did not change")
	}
	for _, etag := range []string{"", first.GetEtag()} {
		// Stale comes first, also when the request has an error too.
		if _, err := e.m.Save(e.ctx, &adminv1.ControllerApi{}, etag, "alice"); !errors.Is(err, store.ErrStale) {
			t.Errorf("etag %q: %v", etag, err)
		}
	}
	if len(e.published) != 2 {
		t.Fatalf("events %v", e.published)
	}
}

func TestInvalid(t *testing.T) {
	e := newEnv(t)
	c := newConsole(t, testKey)
	e.vars["SHORT"] = "abc"
	secret := func(s *adminv1.Secret) *adminv1.ControllerApi {
		a := api(c, "")
		a.ApiKey = s
		return a
	}
	bad := api(c, testKey)
	bad.Url, bad.Site, bad.Fingerprint = "http://192.0.2.1", "a/b", "12"
	for name, x := range map[string]struct {
		in   *adminv1.ControllerApi
		want string
	}{
		"nil":             {nil, "api is required"},
		"fields":          {bad, "url: "},
		"no key":          {secret(nil), "api_key: set one of"},
		"two sources":     {secret(&adminv1.Secret{Value: testKey, Stored: true}), "api_key: set one of"},
		"env and value":   {secret(&adminv1.Secret{Value: testKey, Env: "UNIFI_KEY"}), "api_key: set one of"},
		"short":           {secret(&adminv1.Secret{Value: "abc1234"}), "api_key: an API key has 8"},
		"header":          {secret(&adminv1.Secret{Value: "abcdefgh\r\nX: y"}), "api_key: "},
		"nothing stored":  {secret(&adminv1.Secret{Stored: true}), "there is no stored value"},
		"env not set":     {secret(&adminv1.Secret{Env: "UNIFI_KEY"}), "api_key.env: environment variable UNIFI_KEY is not set"},
		"env short value": {secret(&adminv1.Secret{Env: "SHORT"}), "api_key.env: environment variable SHORT"},
		"key as env name": {secret(&adminv1.Secret{Env: testKey}), "api_key.env: not the name"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := e.m.Save(e.ctx, x.in, "", "alice")
			wantInvalid(t, err, x.want)
			_, terr := e.m.Test(e.ctx, x.in, "alice")
			wantInvalid(t, terr, x.want)
			if strings.Contains(err.Error(), testKey) {
				t.Fatalf("the error has the key: %v", err)
			}
		})
	}
	for _, field := range []string{"url: ", "site: ", "fingerprint: "} {
		_, err := e.m.Save(e.ctx, bad, "", "alice")
		wantInvalid(t, err, field)
	}
	if e.get() != nil || len(e.published) != 0 || c.requests.Load() != 0 {
		t.Fatal("something happened")
	}
}

// The stored key must not go to another host or through another certificate check.
func TestStoredKey(t *testing.T) {
	e := newEnv(t)
	c, other := newConsole(t, testKey), newConsole(t, testKey)
	saved := e.save(api(c, testKey), "")

	moved := withStored(api(c, ""))
	moved.Url = other.url
	unpinned := withStored(api(c, ""))
	unpinned.Fingerprint = ""
	repinned := withStored(api(c, ""))
	repinned.Fingerprint = strings.Repeat("00", 32)
	otherName := withStored(api(c, ""))
	otherName.Url = strings.Replace(c.url, "127.0.0.1", "localhost", 1)
	for name, in := range map[string]*adminv1.ControllerApi{
		"address": moved, "no pin": unpinned, "other pin": repinned, "other name of the host": otherName,
	} {
		t.Run(name, func(t *testing.T) {
			const want = "enter the API key again: the address or the certificate changed"
			_, err := e.m.Test(e.ctx, in, "alice")
			wantInvalid(t, err, want)
			_, err = e.m.Save(e.ctx, in, saved.GetEtag(), "alice")
			wantInvalid(t, err, want)
		})
	}
	if c.requests.Load() != 0 || other.requests.Load() != 0 {
		t.Fatal("a request was sent")
	}

	// The same address in another form, and another site, keep the key.
	same := withStored(api(c, ""))
	same.Url += "/"
	same.Fingerprint = strings.ToUpper(same.Fingerprint)
	if _, err := e.m.Test(e.ctx, same, "alice"); err != nil {
		t.Fatal(err)
	}
	same.Site = "lab"
	saved = e.save(same, saved.GetEtag())
	if saved.GetApi().GetSite() != "lab" || saved.GetProblem() != "" {
		t.Fatalf("%v", saved)
	}
	same.Site = ""
	if _, err := e.m.Test(e.ctx, same, "alice"); err != nil || c.requests.Load() == 0 {
		t.Fatalf("the kept key: %v", err)
	}

	// Without the key file the stored key cannot be used.
	if err := os.Remove(filepath.Join(e.dir, "t.db.key")); err != nil {
		t.Fatal(err)
	}
	if p := e.get().GetProblem(); !strings.Contains(p, "key file is missing") || !strings.Contains(p, "enter the API key again") {
		t.Fatalf("problem %q", p)
	}
	_, err := e.m.Save(e.ctx, same, saved.GetEtag(), "alice")
	wantInvalid(t, err, "api_key: ")
	e.save(api(c, testKey), saved.GetEtag())
	if p := e.get().GetProblem(); p != "" {
		t.Fatalf("problem after a new key: %q", p)
	}
}

func TestEnvKey(t *testing.T) {
	e := newEnv(t)
	c := newConsole(t, testKey)
	in := api(c, "")
	in.ApiKey = &adminv1.Secret{Env: "UNIFI_KEY"}
	e.vars["UNIFI_KEY"] = testKey
	saved := e.save(in, "")
	row, _, err := e.st.GetController(e.ctx)
	if err != nil || row.KeyEnv != "UNIFI_KEY" || row.KeySealed != "" {
		t.Fatalf("row %+v %v", row, err)
	}
	if saved.GetApi().GetApiKey().GetEnv() != "UNIFI_KEY" || saved.GetApi().GetApiKey().GetStored() {
		t.Fatalf("%v", saved)
	}
	if info, err := e.m.Test(e.ctx, in, "alice"); err != nil || info.Version != "11.1.61" {
		t.Fatalf("%+v %v", info, err)
	}
	// There is no stored key to keep.
	_, err = e.m.Test(e.ctx, withStored(api(c, "")), "alice")
	wantInvalid(t, err, "there is no stored value")

	// The next start masks the key.
	e.masked = nil
	e.log.Reset()
	e.m.Load(e.ctx)
	if !slices.Contains(e.masked, testKey) || e.log.Len() != 0 {
		t.Fatalf("masked %d, log %s", len(e.masked), e.log.String())
	}
	// The log handler masks what comes after "KEY:", so the reason must not be there.
	e.vars["UNIFI_KEY"] = "short"
	var out bytes.Buffer
	logs := logging.New(&out)
	m := New(Options{Store: e.st, Box: e.m.o.Box, Lookup: e.m.o.Lookup, Logger: slog.New(logs.Handler())})
	m.Load(e.ctx)
	if !strings.Contains(out.String(), "an API key has 8 characters or more") {
		t.Fatalf("log %s", out.String())
	}
	delete(e.vars, "UNIFI_KEY")
	if p := e.get().GetProblem(); p != "environment variable UNIFI_KEY is not set" {
		t.Fatalf("problem %q", p)
	}
	e.m.Load(e.ctx) // only a warning
	if !strings.Contains(e.log.String(), "UNIFI_KEY is not set") {
		t.Fatalf("log %s", e.log.String())
	}
	e.noKey(testKey, saved)
}

func TestLoadMasksTheStoredKey(t *testing.T) {
	e := newEnv(t)
	e.m.Load(e.ctx) // no connection: nothing
	if len(e.masked) != 0 || e.log.Len() != 0 {
		t.Fatal("something happened without a connection")
	}
	e.save(api(newConsole(t, testKey), testKey), "")
	e.masked = nil
	e.m.Load(e.ctx)
	if !slices.Contains(e.masked, testKey) {
		t.Fatal("not masked")
	}
}

func TestTestChangesNothing(t *testing.T) {
	e := newEnv(t)
	c := newConsole(t, testKey)
	info, err := e.m.Test(e.ctx, api(c, testKey), "alice")
	if err != nil || info != (unifiapi.Info{Version: "11.1.61", SiteName: "Default"}) || !slices.Contains(e.masked, testKey) {
		t.Fatalf("%+v %v", info, err)
	}
	_, err = e.m.Test(e.ctx, api(c, "Wrong0Key1abcdefgh"), "alice")
	if !errors.Is(err, unifiapi.ErrKeyRefused) || strings.Contains(err.Error(), "Wrong0Key") {
		t.Fatalf("wrong key: %v", err)
	}
	if e.get() != nil || len(e.published) != 0 {
		t.Fatal("Test changed something")
	}
	if l := e.log.String(); !strings.Contains(l, "by=alice url="+c.url) || strings.Contains(l, testKey) || strings.Contains(l, "Wrong0Key") {
		t.Fatalf("log %s", l)
	}
}

func TestCertificate(t *testing.T) {
	e := newEnv(t)
	c := newConsole(t, testKey)
	cert, err := e.m.Certificate(e.ctx, c.url)
	if err != nil || cert.Fingerprint != c.fingerprint || cert.Trusted || c.requests.Load() != 0 {
		t.Fatalf("%+v %v", cert, err)
	}
	_, err = e.m.Certificate(e.ctx, "https://admin:hunter22@192.0.2.1")
	wantInvalid(t, err, "url: ")
	if strings.Contains(err.Error(), "hunter22") {
		t.Fatalf("%v", err)
	}
}

// A row that somebody changed in the database must not send the key to another host or through a weaker certificate check.
func TestSealedKeyIsBoundToItsAddress(t *testing.T) {
	for name, change := range map[string]func(row *store.Controller, other *console){
		"address and fingerprint": func(row *store.Controller, o *console) { row.URL, row.Fingerprint = o.url, o.fingerprint },
		"address":                 func(row *store.Controller, o *console) { row.URL = o.url },
		"fingerprint":             func(row *store.Controller, _ *console) { row.Fingerprint = strings.Repeat("ab", 32) },
		"no fingerprint":          func(row *store.Controller, _ *console) { row.Fingerprint = "" },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			c, other := newConsole(t, testKey), newConsole(t, testKey)
			saved := e.save(api(c, testKey), "")
			row, _, err := e.st.GetController(e.ctx)
			if err != nil {
				t.Fatal(err)
			}
			change(&row, other)
			if _, err := e.st.SaveController(e.ctx, row, saved.GetEtag()); err != nil {
				t.Fatal(err)
			}
			_, err = e.m.Test(e.ctx, &adminv1.ControllerApi{
				Url: row.URL, Site: row.Site, Fingerprint: row.Fingerprint, ApiKey: &adminv1.Secret{Stored: true},
			}, "alice")
			wantInvalid(t, err, "cannot open")
			if _, _, err := e.m.Client(e.ctx); !errors.Is(err, ErrNoConnection) {
				t.Fatalf("Client: %v", err)
			}
			if n := c.requests.Load() + other.requests.Load(); n != 0 {
				t.Fatalf("%d requests", n)
			}
		})
	}
}

// A sealed value of another use does not open as the API key.
func TestSealedKeyHasItsOwnUse(t *testing.T) {
	e := newEnv(t)
	sealed, err := e.m.o.Box.Seal("unibridge.target/sw", []byte(testKey))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.SaveController(e.ctx, store.Controller{URL: "https://192.0.2.1", Site: "default", KeySealed: sealed}, ""); err != nil {
		t.Fatal(err)
	}
	if p := e.get().GetProblem(); !strings.Contains(p, "cannot open") {
		t.Fatalf("problem %q", p)
	}
	if b, err := protojson.Marshal(e.get()); err != nil || strings.Contains(string(b), sealed) {
		t.Fatalf("the response has the sealed value: %s %v", b, err)
	}
}

// Client is for the calls of the seed: it gives the etag of the connection, or ErrNoConnection.
func TestClient(t *testing.T) {
	e := newEnv(t)
	if _, _, err := e.m.Client(e.ctx); !errors.Is(err, ErrNoConnection) {
		t.Fatal(err)
	}
	c := newConsole(t, testKey)
	in := api(c, "")
	in.ApiKey = &adminv1.Secret{Env: "UNIFI_KEY"}
	e.vars["UNIFI_KEY"] = testKey
	saved := e.save(in, "")
	client, etag, err := e.m.Client(e.ctx)
	if err != nil || etag != saved.GetEtag() || client.URL() != c.url || client.Site() != "default" || c.requests.Load() != 0 {
		t.Fatal(client, etag, err)
	}
	delete(e.vars, "UNIFI_KEY")
	if _, _, err := e.m.Client(e.ctx); !errors.Is(err, ErrNoConnection) || !strings.Contains(err.Error(), "UNIFI_KEY") {
		t.Fatal(err)
	}
}
