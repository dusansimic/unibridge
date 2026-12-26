// SPDX-License-Identifier: BSD-2-Clause

package admin

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/dusansimic/unibridge/internal/controller"
	"github.com/dusansimic/unibridge/internal/core"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	"github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1/adminv1connect"
	"github.com/dusansimic/unibridge/internal/seed"
	"github.com/dusansimic/unibridge/internal/store"
	"github.com/dusansimic/unibridge/internal/unifiapi"
)

// fakeSeeds returns err from each method and records the calls.
type fakeSeeds struct {
	err   error
	calls []string
}

func (f *fakeSeeds) Plan(_ context.Context, unit string, create []int32) (*adminv1.SeedPlan, error) {
	f.calls = append(f.calls, fmt.Sprint("plan ", unit, create))
	return &adminv1.SeedPlan{Digest: "d"}, f.err
}

func (f *fakeSeeds) Apply(_ context.Context, unit string, create []int32, digest, user string) (*adminv1.Seed, error) {
	f.calls = append(f.calls, fmt.Sprint("apply ", unit, create, " ", digest, " ", user))
	return &adminv1.Seed{Id: 1}, f.err
}

func (f *fakeSeeds) List(_ context.Context, unit string) ([]*adminv1.Seed, error) {
	f.calls = append(f.calls, "list "+unit)
	return []*adminv1.Seed{{Id: 1}}, f.err
}

func seedCalls(ctx context.Context, c adminv1connect.SeedServiceClient) map[string]error {
	_, plan := c.PlanSeed(ctx, connect.NewRequest(&adminv1.PlanSeedRequest{UnitId: "sw/1", CreateVlans: []int32{20}}))
	_, apply := c.ApplySeed(ctx, connect.NewRequest(&adminv1.ApplySeedRequest{UnitId: "sw/1", CreateVlans: []int32{20}, Digest: "d"}))
	_, list := c.ListSeeds(ctx, connect.NewRequest(&adminv1.ListSeedsRequest{UnitId: "sw/1"}))
	return map[string]error{"plan": plan, "apply": apply, "list": list}
}

func (e *env) seedClient(c *clients) adminv1connect.SeedServiceClient {
	return adminv1connect.NewSeedServiceClient(c.http, e.ts.URL)
}

func TestSeedNeedsAnAdmin(t *testing.T) {
	fake := &fakeSeeds{}
	e := newEnv(t, func(o *Options) { o.Seeds = fake })
	e.addUser("viewer", false)
	for name, c := range map[string]struct {
		client *clients
		code   connect.Code
	}{
		"signed out": {e.client(), connect.CodeUnauthenticated},
		"not admin":  {e.login("viewer"), connect.CodePermissionDenied},
	} {
		for method, err := range seedCalls(e.ctx, e.seedClient(c.client)) {
			if connect.CodeOf(err) != c.code {
				t.Errorf("%s %s: %v", name, method, err)
			}
		}
	}
	if len(fake.calls) != 0 {
		t.Fatalf("calls %v", fake.calls)
	}
	for method, err := range seedCalls(e.ctx, e.seedClient(e.login("admin"))) {
		if err != nil {
			t.Errorf("admin %s: %v", method, err)
		}
	}
	want := "plan sw/1[20]|apply sw/1[20] d admin|list sw/1"
	if got := strings.Join(fake.calls, "|"); got != want {
		t.Fatalf("calls %q", got)
	}
}

func TestSeedWithoutManager(t *testing.T) {
	e := newEnv(t, nil)
	for method, err := range seedCalls(e.ctx, e.seedClient(e.login("admin"))) {
		if connect.CodeOf(err) != connect.CodeUnimplemented {
			t.Errorf("%s: %v", method, err)
		}
	}
}

func TestSeedErrorCodes(t *testing.T) {
	fake := &fakeSeeds{}
	e := newEnv(t, func(o *Options) { o.Seeds = fake })
	c := e.seedClient(e.login("admin"))
	cases := []struct {
		err  error
		code connect.Code
		msg  string
	}{
		{seed.ErrStale, connect.CodeAborted, "make a new plan"},
		{seed.ErrNothing, connect.CodeFailedPrecondition, "nothing to write"},
		{&core.NotSeedableError{Reason: "the first push is on the device already"}, connect.CodeFailedPrecondition, "first push"},
		{fmt.Errorf("%w: environment variable X is not set", controller.ErrNoConnection), connect.CodeFailedPrecondition, "variable X"},
		{&unifiapi.Error{Kind: unifiapi.ErrDevice}, connect.CodeFailedPrecondition, "no adopted device"},
		{fmt.Errorf("core: unit: %w", store.ErrNotFound), connect.CodeNotFound, "unit not found"},
		{fmt.Errorf("seed: %w", context.Canceled), connect.CodeCanceled, "canceled"},
		{errors.New("disk /secret/path is full"), connect.CodeInternal, "internal error"},
	}
	for _, x := range cases {
		fake.err = x.err
		for method, err := range seedCalls(e.ctx, c) {
			if connect.CodeOf(err) != x.code || !strings.Contains(err.Error(), x.msg) || strings.Contains(err.Error(), "/secret/path") {
				t.Errorf("%s %v: %v", method, x.err, err)
			}
		}
	}
}
