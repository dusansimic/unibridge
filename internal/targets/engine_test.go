// SPDX-License-Identifier: BSD-2-Clause

package targets_test

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/admin"
	"github.com/dusansimic/unibridge/internal/admin/auth"
	"github.com/dusansimic/unibridge/internal/config"
	"github.com/dusansimic/unibridge/internal/core"
	"github.com/dusansimic/unibridge/internal/devctl"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	"github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1/adminv1connect"
	"github.com/dusansimic/unibridge/internal/secretbox"
	"github.com/dusansimic/unibridge/internal/store"
	"github.com/dusansimic/unibridge/internal/targets"
	devctldata "github.com/dusansimic/unibridge/testdata/devctl"
)

// syncBuffer is a log buffer that the goroutines of the engine can share. The logger does not mask: the code must not
// give a secret to it at all.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) Bytes() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return bytes.Clone(s.b.Bytes())
}

// recorder keeps the body of each response of the admin API.
type recorder struct{ all *syncBuffer }

func (r recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if err != nil {
		return nil, err
	}
	_, _ = r.all.Write(b)
	res.Body = io.NopCloser(bytes.NewReader(b))
	return res, nil
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

// TestEditAdoptedTarget runs the fake controller, the engine, the sim driver, the manager and the admin API together. An
// edit of a protected port of an adopted unit keeps the adoption and holds the next push. No secret value is in a
// response, a log, an event or a database file.
func TestEditAdoptedTarget(t *testing.T) {
	ctx := t.Context()
	const password, token, newPassword = "first-password-zq81", "first-token-zq82", "second-password-zq83"
	const userName, userPassword = "admin", "correct horse battery"

	ctl, err := devctl.New(devctl.Options{Scenario: "demo", Interval: 10 * time.Millisecond, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	ctlServer := httptest.NewServer(ctl.Handler())
	t.Cleanup(ctlServer.Close)

	logs, responses := &syncBuffer{}, &syncBuffer{}
	log := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	path := filepath.Join(t.TempDir(), "u.db")
	st, err := store.OpenSQLite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	manager := targets.New(targets.Options{Store: st, Box: secretbox.New(path + ".key"), Logger: log})
	cfg := &config.Config{Controller: config.Controller{InformURL: ctlServer.URL + "/inform", ForgetAfter: 5}}
	if cfg.Targets, err = manager.Load(ctx, nil); err != nil {
		t.Fatal(err)
	}
	eng, err := core.New(ctx, cfg, st, log, core.WithInformInterval(15*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	manager.Start(eng)
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); _ = eng.Run(runCtx) }()
	t.Cleanup(func() { stop(); _ = eng.Close(); <-done })

	adm, err := admin.New(admin.Options{
		Store: st, Runtime: eng, Config: manager, Logger: log,
		WebFS: fs.FS(fstest.MapFS{"index.html": {Data: []byte("spa")}}),
	})
	if err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer(adm.Handler())
	t.Cleanup(api.Close)
	hash, err := auth.Hash(userPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateUser(ctx, userName, hash, true); err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	hc := &http.Client{Jar: jar, Transport: recorder{responses}}
	if _, err := adminv1connect.NewAuthServiceClient(hc, api.URL).Login(ctx,
		connect.NewRequest(&adminv1.LoginRequest{Username: userName, Password: userPassword})); err != nil {
		t.Fatal(err)
	}
	// JSON without compression, so that the recorded responses have readable text.
	plain := []connect.ClientOption{connect.WithProtoJSON(), connect.WithAcceptCompression("gzip", nil, nil)}
	conf := adminv1connect.NewConfigServiceClient(hc, api.URL, plain...)
	events := adminv1connect.NewEventServiceClient(hc, api.URL, plain...)

	created, err := conf.CreateTarget(ctx, connect.NewRequest(&adminv1.CreateTargetRequest{Spec: &adminv1.TargetSpec{
		Name: "lab", Driver: "sim", Password: &adminv1.Secret{Value: password},
		Options:       map[string]string{"link_flap": "0"},
		SecretOptions: map[string]*adminv1.Secret{"token": {Value: token}},
		Units:         []*adminv1.UnitSpec{{Index: 1, Model: "US8"}},
	}}))
	if err != nil {
		t.Fatal(err)
	}

	held := func() []store.Plan {
		p, err := st.ListPlans(ctx, store.PlanFilter{Status: store.PlanHeld, UnitID: "lab/1"})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	waitFor(t, "the held first push", func() bool { return len(held()) == 1 })
	if err := eng.ApprovePlan(ctx, held()[0].ID, userName); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the applied push", func() bool { s := ctl.States(); return len(s) == 1 && s[0].PushApplied })
	before, err := st.GetUnit(ctx, "lab/1")
	if err != nil || !before.FirstPushDone || before.SessionState == "" {
		t.Fatalf("%+v %v", before, err)
	}

	next := proto.CloneOf(created.Msg.GetTarget().GetSpec())
	next.Units[0].Ports.Protected = []int32{1, 3}
	update := &adminv1.UpdateTargetRequest{Spec: next, Etag: created.Msg.GetTarget().GetEtag()}
	if _, err := conf.UpdateTarget(ctx, connect.NewRequest(update)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("want failed_precondition: %v", err)
	}
	update.Confirmed = true
	updated, err := conf.UpdateTarget(ctx, connect.NewRequest(update))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the unit after the edit", func() bool {
		u, ok := eng.Unit("lab/1")
		return ok && u.Inform == core.InformConnected && u.Adopted && slices.Equal(u.PortMap.Protected, []int32{1, 3})
	})
	after, err := st.GetUnit(ctx, "lab/1")
	if err != nil || after.SessionState == "" || after.FirstPushDone || after.Adopted == nil || !*after.Adopted || after.MAC != before.MAC {
		t.Fatalf("%+v %v", after, err)
	}
	demo, err := fs.ReadFile(devctldata.FS, "demo.cfg")
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.Post(ctlServer.URL+"/devctl/push?mac="+ctl.States()[0].MAC, "text/plain", bytes.NewReader(demo))
	if err != nil || res.StatusCode != http.StatusAccepted {
		t.Fatalf("push: %v %v", res, err)
	}
	_ = res.Body.Close()
	waitFor(t, "the next push held", func() bool { p := held(); return len(p) == 1 && slices.Contains(p[0].GateReasons, "first-push") })
	if got := ctl.States(); len(got) != 1 || !got[0].Adopted {
		t.Fatalf("controller %+v", got)
	}

	next = proto.CloneOf(updated.Msg.GetTarget().GetSpec())
	next.Password = &adminv1.Secret{Value: newPassword}
	updated, err = conf.UpdateTarget(ctx, connect.NewRequest(&adminv1.UpdateTargetRequest{Spec: next, Etag: updated.Msg.GetTarget().GetEtag()}))
	if err != nil {
		t.Fatal(err)
	}
	// A refused request with the secrets in wrong places.
	bad := proto.CloneOf(updated.Msg.GetTarget().GetSpec())
	bad.Password = &adminv1.Secret{Value: newPassword}
	bad.Units[0].Model = newPassword
	bad.Options["token"] = token
	_, err = conf.UpdateTarget(ctx, connect.NewRequest(&adminv1.UpdateTargetRequest{Spec: bad, Etag: updated.Msg.GetTarget().GetEtag()}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("want invalid_argument: %v", err)
	}
	if _, err := conf.ListTargets(ctx, connect.NewRequest(&adminv1.ListTargetsRequest{})); err != nil {
		t.Fatal(err)
	}
	ev, err := events.ListEvents(ctx, connect.NewRequest(&adminv1.ListEventsRequest{Limit: 500}))
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, x := range ev.Msg.GetEvents() {
		kinds[x.GetKind()]++
	}
	if kinds[core.EventConfigCreated] != 1 || kinds[core.EventConfigUpdated] != 2 {
		t.Fatalf("events %v", kinds)
	}

	places := map[string][]byte{"responses": responses.Bytes(), "logs": logs.Bytes()}
	for _, name := range []string{path, path + "-wal"} {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		places[filepath.Base(name)] = b
	}
	stored := append(slices.Clone(places["u.db"]), places["u.db-wal"]...)
	if !bytes.Contains(places["responses"], []byte(`"lab"`)) || !bytes.Contains(stored, []byte("link_flap")) {
		t.Fatal("the places to search are not the right ones")
	}
	for place, b := range places {
		for _, secret := range []string{password, token, newPassword} {
			if strings.Contains(string(b), secret) {
				t.Errorf("%s has a secret value", place)
			}
		}
	}
}
