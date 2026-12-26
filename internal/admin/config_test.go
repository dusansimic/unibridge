// SPDX-License-Identifier: BSD-2-Clause

package admin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/dusansimic/unibridge/internal/core"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	"github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1/adminv1connect"
	"github.com/dusansimic/unibridge/internal/store"
	"github.com/dusansimic/unibridge/internal/targets"
)

// fakeConfig returns err from each method and records the user of the last write.
type fakeConfig struct {
	err       error
	calls     []string
	confirmed []bool // of each write
}

func (f *fakeConfig) call(s string) error {
	f.calls = append(f.calls, s)
	return f.err
}

func (f *fakeConfig) List(context.Context) ([]*adminv1.Target, adminv1.FileTargets, error) {
	return []*adminv1.Target{{Etag: "e1"}}, adminv1.FileTargets_FILE_TARGETS_IGNORED, f.call("list")
}

func (f *fakeConfig) Create(_ context.Context, spec *adminv1.TargetSpec, confirmed bool, user string) (*adminv1.Target, error) {
	f.confirmed = append(f.confirmed, confirmed)
	return &adminv1.Target{Spec: spec}, f.call("create " + spec.GetName() + " " + user)
}

func (f *fakeConfig) Update(_ context.Context, spec *adminv1.TargetSpec, etag string, confirmed bool, user string) (*adminv1.Target, error) {
	f.confirmed = append(f.confirmed, confirmed)
	return &adminv1.Target{Spec: spec}, f.call("update " + spec.GetName() + " " + etag + " " + user)
}

func (f *fakeConfig) Delete(_ context.Context, name, etag string, confirmed bool, user string) error {
	f.confirmed = append(f.confirmed, confirmed)
	return f.call("delete " + name + " " + etag + " " + user)
}

// configCalls calls each method of the ConfigService.
func configCalls(ctx context.Context, c adminv1connect.ConfigServiceClient) map[string]error {
	spec := &adminv1.TargetSpec{Name: "sw"}
	_, list := c.ListTargets(ctx, connect.NewRequest(&adminv1.ListTargetsRequest{}))
	_, create := c.CreateTarget(ctx, connect.NewRequest(&adminv1.CreateTargetRequest{Spec: spec, Confirmed: true}))
	_, update := c.UpdateTarget(ctx, connect.NewRequest(&adminv1.UpdateTargetRequest{Spec: spec, Etag: "e1", Confirmed: true}))
	_, del := c.DeleteTarget(ctx, connect.NewRequest(&adminv1.DeleteTargetRequest{Name: "sw", Etag: "e1", Confirmed: true}))
	_, options := c.GetConfigOptions(ctx, connect.NewRequest(&adminv1.GetConfigOptionsRequest{}))
	return map[string]error{"list": list, "create": create, "update": update, "delete": del, "options": options}
}

func (e *env) configClient(c *clients) adminv1connect.ConfigServiceClient {
	return adminv1connect.NewConfigServiceClient(c.http, e.ts.URL)
}

func TestConfigNeedsAnAdmin(t *testing.T) {
	fake := &fakeConfig{}
	e := newEnv(t, func(o *Options) { o.Config = fake })
	e.addUser("viewer", false)
	for name, c := range map[string]struct {
		client *clients
		code   connect.Code
	}{
		"signed out": {e.client(), connect.CodeUnauthenticated},
		"not admin":  {e.login("viewer"), connect.CodePermissionDenied},
	} {
		for method, err := range configCalls(e.ctx, e.configClient(c.client)) {
			if connect.CodeOf(err) != c.code {
				t.Errorf("%s %s: %v", name, method, err)
			}
		}
	}
	if len(fake.calls) != 0 {
		t.Fatalf("calls %v", fake.calls)
	}
	for method, err := range configCalls(e.ctx, e.configClient(e.login("admin"))) {
		if err != nil {
			t.Errorf("admin %s: %v", method, err)
		}
	}
	want := "list|create sw admin|update sw e1 admin|delete sw e1 admin"
	if got := strings.Join(fake.calls, "|"); got != want || !slices.Equal(fake.confirmed, []bool{true, true, true}) {
		t.Fatalf("calls %q %v", got, fake.confirmed)
	}
}

func TestConfigWithoutManager(t *testing.T) {
	e := newEnv(t, nil)
	for method, err := range configCalls(e.ctx, e.configClient(e.login("admin"))) {
		if connect.CodeOf(err) != connect.CodeUnimplemented {
			t.Errorf("%s: %v", method, err)
		}
	}
}

func TestConfigErrorCodes(t *testing.T) {
	fake := &fakeConfig{}
	e := newEnv(t, func(o *Options) { o.Config = fake })
	c := e.configClient(e.login("admin"))
	cases := []struct {
		err  error
		code connect.Code
		msg  string
	}{
		{&targets.InvalidError{}, connect.CodeInvalidArgument, ""},
		{fmt.Errorf("targets: %w", store.ErrStale), connect.CodeAborted, "someone else changed this target"},
		{targets.ErrExists, connect.CodeAlreadyExists, "exists already"},
		{fmt.Errorf("targets: %w", store.ErrNotFound), connect.CodeNotFound, "target not found"},
		{&targets.ConfirmError{Changes: []*adminv1.SafetyChange{{Field: "address"}}}, connect.CodeFailedPrecondition, "confirmed = true"},
		{fmt.Errorf("core: %w", core.ErrDriverStuck), connect.CodeDeadlineExceeded, "nothing was saved"},
		{fmt.Errorf("core: %w", core.ErrUnsaved), connect.CodeDeadlineExceeded, "is not saved yet"},
		{errors.New("disk /secret/path is full"), connect.CodeInternal, "internal error"},
	}
	for _, x := range cases {
		fake.err = x.err
		_, err := c.UpdateTarget(e.ctx, connect.NewRequest(&adminv1.UpdateTargetRequest{}))
		wantCode(t, err, x.code)
		if !strings.Contains(err.Error(), x.msg) || strings.Contains(err.Error(), "/secret/path") {
			t.Errorf("%v: %v", x.err, err)
		}
		if x.code != connect.CodeFailedPrecondition {
			continue
		}
		var ce *connect.Error
		if !errors.As(err, &ce) || len(ce.Details()) != 1 {
			t.Fatalf("details: %v", err)
		}
		detail, derr := ce.Details()[0].Value()
		required, ok := detail.(*adminv1.ConfirmationRequired)
		if derr != nil || !ok || required.GetChanges()[0].GetField() != "address" {
			t.Fatalf("detail %v %v", detail, derr)
		}
	}
}
