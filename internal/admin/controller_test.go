// SPDX-License-Identifier: BSD-2-Clause

package admin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/dusansimic/unibridge/internal/controller"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	"github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1/adminv1connect"
	"github.com/dusansimic/unibridge/internal/secretbox"
	"github.com/dusansimic/unibridge/internal/store"
	"github.com/dusansimic/unibridge/internal/unifiapi"
)

// fakeController returns err from each method and records the calls.
type fakeController struct {
	err   error
	calls []string
}

func (f *fakeController) call(s string) error {
	f.calls = append(f.calls, s)
	return f.err
}

func (f *fakeController) Get(context.Context) (*adminv1.ControllerConnection, error) {
	return &adminv1.ControllerConnection{Etag: "e1"}, f.call("get")
}

func (f *fakeController) Save(_ context.Context, api *adminv1.ControllerApi, etag, user string) (*adminv1.ControllerConnection, error) {
	return &adminv1.ControllerConnection{Api: api}, f.call("save " + etag + " " + user)
}

func (f *fakeController) Delete(_ context.Context, etag, user string) error {
	return f.call("delete " + etag + " " + user)
}

func (f *fakeController) Test(context.Context, *adminv1.ControllerApi, string) (unifiapi.Info, error) {
	return unifiapi.Info{Version: "v", SiteName: "n"}, f.call("test")
}

func (f *fakeController) Certificate(_ context.Context, url string) (unifiapi.Certificate, error) {
	return unifiapi.Certificate{Fingerprint: "ab", Trusted: true}, f.call("certificate " + url)
}

func (e *env) controllerClient(c *clients) adminv1connect.ControllerServiceClient {
	return adminv1connect.NewControllerServiceClient(c.http, e.ts.URL)
}

// controllerCalls calls each method of the ControllerService.
func controllerCalls(ctx context.Context, c adminv1connect.ControllerServiceClient) map[string]error {
	_, get := c.GetController(ctx, connect.NewRequest(&adminv1.GetControllerRequest{}))
	_, save := c.SaveController(ctx, connect.NewRequest(&adminv1.SaveControllerRequest{Etag: "e1"}))
	_, del := c.DeleteController(ctx, connect.NewRequest(&adminv1.DeleteControllerRequest{Etag: "e1"}))
	_, test := c.TestController(ctx, connect.NewRequest(&adminv1.TestControllerRequest{}))
	_, cert := c.GetControllerCertificate(ctx, connect.NewRequest(&adminv1.GetControllerCertificateRequest{Url: "u"}))
	return map[string]error{"get": get, "save": save, "delete": del, "test": test, "certificate": cert}
}

func TestControllerNeedsAnAdmin(t *testing.T) {
	fake := &fakeController{}
	e := newEnv(t, func(o *Options) { o.Controller = fake })
	e.addUser("viewer", false)
	for name, c := range map[string]struct {
		client *clients
		code   connect.Code
	}{
		"signed out": {e.client(), connect.CodeUnauthenticated},
		"not admin":  {e.login("viewer"), connect.CodePermissionDenied},
	} {
		for method, err := range controllerCalls(e.ctx, e.controllerClient(c.client)) {
			if connect.CodeOf(err) != c.code {
				t.Errorf("%s %s: %v", name, method, err)
			}
		}
	}
	if len(fake.calls) != 0 {
		t.Fatalf("calls %v", fake.calls)
	}
	for method, err := range controllerCalls(e.ctx, e.controllerClient(e.login("admin"))) {
		if err != nil {
			t.Errorf("admin %s: %v", method, err)
		}
	}
	want := "get|save e1 admin|delete e1 admin|test|certificate u"
	if got := strings.Join(fake.calls, "|"); got != want {
		t.Fatalf("calls %q", got)
	}
}

func TestControllerWithoutManager(t *testing.T) {
	e := newEnv(t, nil)
	for method, err := range controllerCalls(e.ctx, e.controllerClient(e.login("admin"))) {
		if connect.CodeOf(err) != connect.CodeUnimplemented {
			t.Errorf("%s: %v", method, err)
		}
	}
}

func TestControllerErrorCodes(t *testing.T) {
	fake := &fakeController{}
	e := newEnv(t, func(o *Options) { o.Controller = fake })
	c := e.controllerClient(e.login("admin"))
	cases := []struct {
		err  error
		code connect.Code
		msg  string
	}{
		{&controller.InvalidError{}, connect.CodeInvalidArgument, ""},
		{fmt.Errorf("controller: %w", store.ErrStale), connect.CodeAborted, "someone else changed the connection, load it again"},
		{fmt.Errorf("controller: %w", store.ErrNotFound), connect.CodeNotFound, "there is no connection"},
		{&unifiapi.Error{Kind: unifiapi.ErrKeyRefused}, connect.CodeFailedPrecondition, "refused the API key"},
		{&unifiapi.Error{Kind: unifiapi.ErrConnect}, connect.CodeFailedPrecondition, "cannot connect"},
		{fmt.Errorf("unifiapi: %w", context.Canceled), connect.CodeCanceled, "canceled"},
		{errors.New("disk /secret/path is full"), connect.CodeInternal, "internal error"},
	}
	for _, x := range cases {
		fake.err = x.err
		for method, err := range controllerCalls(e.ctx, c) {
			if connect.CodeOf(err) != x.code || !strings.Contains(err.Error(), x.msg) || strings.Contains(err.Error(), "/secret/path") {
				t.Errorf("%s %v: %v", method, x.err, err)
			}
		}
	}
}

// With the real manager, no response and no error has the API key.
func TestControllerNeverReturnsTheKey(t *testing.T) {
	const key = "Test0Key1abcdefgh"
	console := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"meta":{"rc":"error","msg":"`+r.Header.Get("X-API-KEY")+`"}}`)
	}))
	defer console.Close()
	var logs strings.Builder
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	e := newEnv(t, func(o *Options) {
		o.Controller = controller.New(controller.Options{Store: o.Store, Box: secretbox.New(t.TempDir() + "/key"), Logger: logger})
		o.Logger = logger
	})
	c := e.controllerClient(e.login("admin"))
	var out strings.Builder
	add := func(msg proto.Message, err error) {
		if err != nil {
			out.WriteString(err.Error())
			return
		}
		b, merr := protojson.Marshal(msg)
		if merr != nil {
			t.Fatal(merr)
		}
		out.Write(b)
	}
	cert, err := c.GetControllerCertificate(e.ctx, connect.NewRequest(&adminv1.GetControllerCertificateRequest{Url: console.URL}))
	if err != nil {
		t.Fatal(err)
	}
	api := &adminv1.ControllerApi{Url: console.URL, Fingerprint: cert.Msg.GetFingerprint(), ApiKey: &adminv1.Secret{Value: key}}
	saved, err := c.SaveController(e.ctx, connect.NewRequest(&adminv1.SaveControllerRequest{Api: api}))
	if err != nil {
		t.Fatal(err)
	}
	add(saved.Msg, nil)
	got, err := c.GetController(e.ctx, connect.NewRequest(&adminv1.GetControllerRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	add(got.Msg, nil)
	_, err = c.TestController(e.ctx, connect.NewRequest(&adminv1.TestControllerRequest{Api: api}))
	wantCode(t, err, connect.CodeFailedPrecondition)
	add(nil, err)
	list, err := e.login("admin").events.ListEvents(e.ctx, connect.NewRequest(&adminv1.ListEventsRequest{}))
	if err != nil || len(list.Msg.GetEvents()) != 1 {
		t.Fatal(list, err)
	}
	add(list.Msg, nil)
	if strings.Contains(out.String()+logs.String(), key) {
		t.Fatalf("the key is visible:\n%s\n%s", out.String(), logs.String())
	}
}
