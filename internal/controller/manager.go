// SPDX-License-Identifier: BSD-2-Clause

// Package controller owns the connection to the API of the UniFi Network application. There is none by default, and
// nothing connects by itself.
//
// The API key is never in a response, an event, a log or an error. A stored key is sealed in the database (see
// internal/secretbox). It goes only to the address, and through the certificate check, that it was saved with.
package controller

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/dusansimic/unibridge/internal/config"
	"github.com/dusansimic/unibridge/internal/core"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	"github.com/dusansimic/unibridge/internal/secretbox"
	"github.com/dusansimic/unibridge/internal/store"
	"github.com/dusansimic/unibridge/internal/unifiapi"
)

// keyAAD binds a sealed key to its use and to the address and the fingerprint of its row. So the key cannot be opened
// when somebody changes the row in the database to send it to another host.
func keyAAD(row store.Controller) string {
	return "controller-api-key\n" + row.URL + "\n" + row.Fingerprint
}

// InvalidError is a request that cannot be used. Its message has no secret value.
type InvalidError struct{ msg string }

func (e *InvalidError) Error() string { return e.msg }

// Options configures a Manager.
type Options struct {
	Store store.ControllerStore
	Box   *secretbox.Box
	// Lookup resolves environment variables. Nil means os.LookupEnv.
	Lookup config.Lookup
	// AddSecrets masks values in the logs.
	AddSecrets func(...string)
	// Publish sends a stored event to the subscribers. Nil: nobody gets it.
	Publish func(store.Event)
	Logger  *slog.Logger
}

// Manager owns the connection.
type Manager struct {
	o  Options
	mu sync.Mutex // one write at a time
}

// New returns a Manager.
func New(o Options) *Manager {
	if o.Lookup == nil {
		o.Lookup = os.LookupEnv
	}
	if o.AddSecrets == nil {
		o.AddSecrets = func(...string) {}
	}
	if o.Publish == nil {
		o.Publish = func(store.Event) {}
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	return &Manager{o: o}
}

// Load masks the API key of the stored connection in the logs. A problem with the connection is only logged: it must not
// stop unibridge.
func (m *Manager) Load(ctx context.Context) {
	row, ok, err := m.o.Store.GetController(ctx)
	if err == nil && ok {
		_, err = m.rowKey(row)
	}
	if err != nil {
		m.o.Logger.Warn("the connection to the controller API cannot be used", "error", err)
	}
}

// envKey returns the key from an environment variable.
func (m *Manager) envKey(name string) (string, error) {
	key, ok := m.o.Lookup(name)
	if !ok {
		return "", config.EnvNotSet(name)
	}
	m.o.AddSecrets(key)
	if err := unifiapi.CheckAPIKey(key); err != nil {
		return "", fmt.Errorf("environment variable %s has a wrong value: %w", name, err)
	}
	return key, nil
}

// rowKey returns the key of a stored connection, and masks it in the logs.
func (m *Manager) rowKey(row store.Controller) (string, error) {
	if row.KeyEnv != "" {
		return m.envKey(row.KeyEnv)
	}
	b, err := m.o.Box.Open(keyAAD(row), row.KeySealed)
	if err != nil {
		return "", fmt.Errorf("%w; enter the API key again", err)
	}
	m.o.AddSecrets(string(b))
	return string(b), nil
}

// toAPI returns a connection as the API shows it, without the key.
func (m *Manager) toAPI(row store.Controller) *adminv1.ControllerConnection {
	secret := &adminv1.Secret{Env: row.KeyEnv, Stored: row.KeyEnv == ""}
	out := &adminv1.ControllerConnection{
		Api:  &adminv1.ControllerApi{Url: row.URL, Site: row.Site, Fingerprint: row.Fingerprint, ApiKey: secret},
		Etag: row.ETag, UpdatedAt: timestamppb.New(row.UpdatedAt), UpdatedBy: row.UpdatedBy,
	}
	if _, err := m.rowKey(row); err != nil {
		out.Problem = err.Error()
	}
	return out
}

// Get returns the connection, nil when there is none.
func (m *Manager) Get(ctx context.Context) (*adminv1.ControllerConnection, error) {
	row, ok, err := m.o.Store.GetController(ctx)
	switch {
	case err != nil:
		return nil, fmt.Errorf("controller: %w", err)
	case !ok:
		return nil, nil
	}
	return m.toAPI(row), nil
}

// prepare checks the connection of a request and resolves its key. It returns the row to store, without the sealed
// value of a new key, and the config of a client.
//
// The key that is stored is used only with the address and the fingerprint that it has in the database. So it never goes
// to another host or through a weaker certificate check.
func (m *Manager) prepare(ctx context.Context, in *adminv1.ControllerApi) (store.Controller, unifiapi.Config, error) {
	secret := in.GetApiKey()
	value, env, stored := secret.GetValue(), secret.GetEnv(), secret.GetStored()
	m.o.AddSecrets(value) // before anything else is done with the request
	var row store.Controller
	var cfg unifiapi.Config
	if in == nil {
		return row, cfg, &InvalidError{msg: "api is required"}
	}

	var errs []string
	check := func(field string, err error) {
		if err != nil {
			errs = append(errs, field+": "+err.Error())
		}
	}
	var err error
	row.URL, err = unifiapi.NormalizeURL(in.GetUrl())
	check("url", err)
	row.Site, err = unifiapi.NormalizeSite(in.GetSite())
	check("site", err)
	row.Fingerprint, err = unifiapi.NormalizeFingerprint(in.GetFingerprint())
	check("fingerprint", err)
	addressOK := len(errs) == 0

	sources := 0
	for _, set := range []bool{value != "", env != "", stored} {
		if set {
			sources++
		}
	}
	var key string
	switch {
	case sources != 1:
		check("api_key", errors.New("set one of: a new value, an environment variable, or the stored value"))
	case value != "":
		check("api_key", unifiapi.CheckAPIKey(value))
		key = value
	case env != "":
		// A person can write the key itself here, so a wrong name is not in the error.
		if !config.ValidEnvName(env) {
			check("api_key.env", errors.New("not the name of an environment variable (use A-Z, 0-9 and _)"))
			break
		}
		row.KeyEnv = env
		key, err = m.envKey(env)
		check("api_key.env", err)
	case addressOK:
		old, ok, err := m.o.Store.GetController(ctx)
		switch {
		case err != nil:
			return row, cfg, fmt.Errorf("controller: %w", err)
		case !ok || old.KeySealed == "":
			check("api_key", errors.New("there is no stored value, enter the API key"))
		case row.URL != old.URL || row.Fingerprint != old.Fingerprint:
			check("api_key", errors.New("enter the API key again: the address or the certificate changed"))
		default:
			row.KeySealed = old.KeySealed
			key, err = m.rowKey(old)
			check("api_key", err)
		}
	}
	if len(errs) > 0 {
		return row, cfg, &InvalidError{msg: strings.Join(errs, "\n")}
	}
	cfg = unifiapi.Config{URL: row.URL, Site: row.Site, Fingerprint: row.Fingerprint, APIKey: key}
	return row, cfg, nil
}

// current checks that etag is the one of the stored connection, "" when there is none.
func (m *Manager) current(ctx context.Context, etag string) error {
	row, ok, err := m.o.Store.GetController(ctx)
	switch {
	case err != nil:
		return fmt.Errorf("controller: %w", err)
	case !ok && etag != "":
		return store.ErrNotFound
	case row.ETag != etag:
		return store.ErrStale
	}
	return nil
}

// event returns the event of a write. All users can read events, so it has only the name of the user.
func event(kind, user, did string) *store.Event {
	return &store.Event{
		Kind: kind, Message: fmt.Sprintf("connection to the controller API %s by %s", did, user),
		Data: map[string]any{"by": user},
	}
}

// Save creates (etag == "") or replaces the connection. It does not connect.
func (m *Manager) Save(ctx context.Context, in *adminv1.ControllerApi, etag, user string) (*adminv1.ControllerConnection, error) {
	m.o.AddSecrets(in.GetApiKey().GetValue()) // before anything else is done with the request
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx = context.WithoutCancel(ctx) // a closed browser must not stop an edit in the middle
	// The etag comes first: a change of another admin must not look like a problem of the key.
	if err := m.current(ctx, etag); err != nil {
		return nil, err
	}
	row, cfg, err := m.prepare(ctx, in)
	if err != nil {
		return nil, err
	}
	if in.GetApiKey().GetValue() != "" {
		if row.KeySealed, err = m.o.Box.Seal(keyAAD(row), []byte(cfg.APIKey)); err != nil {
			return nil, fmt.Errorf("controller: %w", err)
		}
	}
	row.UpdatedBy = user
	ev := event(core.EventControllerSaved, user, "saved")
	saved, err := m.o.Store.SaveController(ctx, row, etag, ev)
	if err != nil {
		return nil, fmt.Errorf("controller: %w", err)
	}
	m.o.Publish(*ev)
	return m.toAPI(saved), nil
}

// Delete removes the connection and the stored key.
func (m *Manager) Delete(ctx context.Context, etag, user string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	ev := event(core.EventControllerDeleted, user, "removed")
	if err := m.o.Store.DeleteController(ctx, etag, ev); err != nil {
		return fmt.Errorf("controller: %w", err)
	}
	m.o.Publish(*ev)
	return nil
}

// Test connects with the values of a request, also before they are saved. It only reads, and it changes nothing. The log
// says who sent a key to which address, because a test makes no event.
func (m *Manager) Test(ctx context.Context, in *adminv1.ControllerApi, user string) (unifiapi.Info, error) {
	row, cfg, err := m.prepare(ctx, in)
	if err != nil {
		return unifiapi.Info{}, err
	}
	client, err := unifiapi.New(cfg)
	if err != nil {
		return unifiapi.Info{}, fmt.Errorf("controller: %w", err) // prepare checked all values
	}
	m.o.Logger.Info("testing the connection to the controller API", "by", user, "url", cfg.URL, "site", cfg.Site, "key_env", row.KeyEnv)
	return client.Info(ctx)
}

// ErrNoConnection means that there is no connection to the controller API that can be used.
var ErrNoConnection = errors.New("there is no connection to the controller API that can be used")

// Client returns a client of the stored connection, and the etag of the connection.
func (m *Manager) Client(ctx context.Context) (*unifiapi.Client, string, error) {
	row, ok, err := m.o.Store.GetController(ctx)
	switch {
	case err != nil:
		return nil, "", fmt.Errorf("controller: %w", err)
	case !ok:
		return nil, "", ErrNoConnection
	}
	key, err := m.rowKey(row)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %w", ErrNoConnection, err)
	}
	client, err := unifiapi.New(unifiapi.Config{URL: row.URL, Site: row.Site, Fingerprint: row.Fingerprint, APIKey: key})
	if err != nil {
		return nil, "", fmt.Errorf("%w: %w", ErrNoConnection, err)
	}
	return client, row.ETag, nil
}

// Certificate reads the certificate of the console at url. It does not use the API key.
func (m *Manager) Certificate(ctx context.Context, url string) (unifiapi.Certificate, error) {
	address, err := unifiapi.NormalizeURL(url)
	if err != nil {
		return unifiapi.Certificate{}, &InvalidError{msg: "url: " + err.Error()}
	}
	return unifiapi.FetchCertificate(ctx, address)
}
