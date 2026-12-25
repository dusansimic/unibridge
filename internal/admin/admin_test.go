// SPDX-License-Identifier: BSD-2-Clause

package admin

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"connectrpc.com/connect"

	"github.com/dusansimic/unibridge/internal/admin/auth"
	"github.com/dusansimic/unibridge/internal/class"
	"github.com/dusansimic/unibridge/internal/core"
	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	"github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1/adminv1connect"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/store"
)

type fakeRuntime struct {
	mu         sync.Mutex
	units      []core.UnitStatus
	approveErr error
	approved   []int64
	approvedBy string
	st         store.Store
	subs       map[chan core.Event]struct{}
	unsubbed   chan struct{}
}

func newFakeRuntime(st store.Store) *fakeRuntime {
	return &fakeRuntime{st: st, subs: map[chan core.Event]struct{}{}, unsubbed: make(chan struct{}, 4)}
}

func (f *fakeRuntime) Units() []core.UnitStatus { return f.units }
func (f *fakeRuntime) Unit(id string) (core.UnitStatus, bool) {
	for _, u := range f.units {
		if u.ID == id {
			return u, true
		}
	}
	return core.UnitStatus{}, false
}

func (f *fakeRuntime) ApprovePlan(ctx context.Context, id int64, user string) error {
	f.mu.Lock()
	f.approved = append(f.approved, id)
	f.approvedBy = user
	err := f.approveErr
	f.mu.Unlock()
	if err != nil {
		return err
	}
	return f.st.SetPlanStatus(ctx, id, store.PlanApplied, user, &modelv1.ApplyResult{})
}

func (f *fakeRuntime) Subscribe() (<-chan core.Event, func()) {
	ch := make(chan core.Event, 8)
	f.mu.Lock()
	f.subs[ch] = struct{}{}
	f.mu.Unlock()
	return ch, func() {
		f.mu.Lock()
		delete(f.subs, ch)
		f.mu.Unlock()
		f.unsubbed <- struct{}{}
	}
}

func (f *fakeRuntime) publish(e core.Event) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for ch := range f.subs {
		ch <- e
	}
}

func (f *fakeRuntime) subscribers() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.subs)
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type env struct {
	t     *testing.T
	st    *store.SQLite
	rt    *fakeRuntime
	clk   *clock
	srv   *Server
	ts    *httptest.Server
	ctx   context.Context
	admin store.User
}

const testPW = "correct horse battery"

var (
	hashOnce sync.Once
	testHash string
)

func pwHash(t *testing.T) string {
	t.Helper()
	hashOnce.Do(func() { testHash, _ = auth.Hash(testPW) })
	return testHash
}

func newEnv(t *testing.T, mod func(*Options)) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.OpenSQLite(ctx, t.TempDir()+"/t.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	rt := newFakeRuntime(st)
	clk := &clock{t: time.Now().Truncate(time.Millisecond)}
	opts := Options{Store: st, Runtime: rt, Now: clk.Now, Version: "v-test", WebFS: fstest.MapFS{
		"index.html":      {Data: []byte("<html>spa</html>")},
		"assets/app-1.js": {Data: []byte("console.log(1)")},
	}}
	if mod != nil {
		mod(&opts)
	}
	srv, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	e := &env{t: t, st: st, rt: rt, clk: clk, srv: srv, ts: ts, ctx: ctx}
	e.admin = e.addUser("admin", true)
	return e
}

func (e *env) addUser(name string, admin bool) store.User {
	e.t.Helper()
	u, err := e.st.CreateUser(e.ctx, name, pwHash(e.t), admin)
	if err != nil {
		e.t.Fatal(err)
	}
	return u
}

type clients struct {
	http   *http.Client
	auth   adminv1connect.AuthServiceClient
	users  adminv1connect.UserServiceClient
	units  adminv1connect.UnitServiceClient
	plans  adminv1connect.PlanServiceClient
	events adminv1connect.EventServiceClient
}

func (e *env) client() *clients {
	jar, _ := cookiejar.New(nil)
	hc := &http.Client{Jar: jar}
	u := e.ts.URL
	return &clients{
		http: hc, auth: adminv1connect.NewAuthServiceClient(hc, u), users: adminv1connect.NewUserServiceClient(hc, u),
		units: adminv1connect.NewUnitServiceClient(hc, u), plans: adminv1connect.NewPlanServiceClient(hc, u),
		events: adminv1connect.NewEventServiceClient(hc, u),
	}
}

func (e *env) login(name string) *clients {
	e.t.Helper()
	c := e.client()
	if _, err := c.auth.Login(e.ctx, connect.NewRequest(&adminv1.LoginRequest{Username: name, Password: testPW})); err != nil {
		e.t.Fatalf("login %s: %v", name, err)
	}
	return c
}

func wantCode(t *testing.T, err error, code connect.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("want %v, got nil error", code)
	}
	if got := connect.CodeOf(err); got != code {
		t.Fatalf("want %v, got %v (%v)", code, got, err)
	}
}

func TestLoginMeLogout(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.SecureCookies = true })
	c := e.client()

	_, err := c.auth.Me(e.ctx, connect.NewRequest(&adminv1.MeRequest{}))
	wantCode(t, err, connect.CodeUnauthenticated)

	_, err = c.auth.Login(e.ctx, connect.NewRequest(&adminv1.LoginRequest{Username: "admin", Password: "nope"}))
	wantCode(t, err, connect.CodeUnauthenticated)
	_, err = c.auth.Login(e.ctx, connect.NewRequest(&adminv1.LoginRequest{Username: "ghost", Password: testPW}))
	wantCode(t, err, connect.CodeUnauthenticated)

	resp, err := c.auth.Login(e.ctx, connect.NewRequest(&adminv1.LoginRequest{Username: "admin", Password: testPW}))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Msg.User.Username != "admin" || !resp.Msg.User.IsAdmin {
		t.Fatalf("bad user %v", resp.Msg.User)
	}
	cookies := (&http.Response{Header: resp.Header()}).Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies: %v", cookies)
	}
	ck := cookies[0]
	if ck.Name != "ub_session" || !ck.HttpOnly || !ck.Secure || ck.SameSite != http.SameSiteStrictMode || ck.Path != "/" ||
		ck.MaxAge != int(DefaultSessionTTL.Seconds()) {
		t.Fatalf("bad cookie %+v", ck)
	}
	// Only the hash is stored.
	sessions, _ := e.st.ListSessions(e.ctx)
	if len(sessions) != 1 || sessions[0].IDHash == ck.Value || sessions[0].IDHash != hashID(ck.Value) {
		t.Fatalf("session storage: %+v", sessions)
	}

	// Secure cookie is not stored by a jar over plain http; send it by hand.
	hc := &http.Client{}
	me := adminv1connect.NewAuthServiceClient(hc, e.ts.URL, connect.WithInterceptors(cookieInterceptor(ck.Name+"="+ck.Value)))
	m, err := me.Me(e.ctx, connect.NewRequest(&adminv1.MeRequest{}))
	if err != nil || m.Msg.User.Username != "admin" {
		t.Fatalf("me: %v %v", m, err)
	}
	if _, err := me.Logout(e.ctx, connect.NewRequest(&adminv1.LogoutRequest{})); err != nil {
		t.Fatal(err)
	}
	_, err = me.Me(e.ctx, connect.NewRequest(&adminv1.MeRequest{}))
	wantCode(t, err, connect.CodeUnauthenticated)
	if s, _ := e.st.ListSessions(e.ctx); len(s) != 0 {
		t.Fatalf("session not deleted: %v", s)
	}
}

func cookieInterceptor(cookie string) connect.Interceptor {
	return connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			req.Header().Set("Cookie", cookie)
			return next(ctx, req)
		}
	})
}

func TestLogoutClearsCookie(t *testing.T) {
	e := newEnv(t, nil)
	c := e.login("admin")
	resp, err := c.auth.Logout(e.ctx, connect.NewRequest(&adminv1.LogoutRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	cs := (&http.Response{Header: resp.Header()}).Cookies()
	if len(cs) != 1 || cs[0].MaxAge >= 0 {
		t.Fatalf("cookie not cleared: %v", cs)
	}
}

func TestSessionExpiry(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.SessionTTL = 2 * time.Hour; o.IdleTTL = time.Hour })
	c := e.login("admin")
	me := func() error {
		_, err := c.auth.Me(e.ctx, connect.NewRequest(&adminv1.MeRequest{}))
		return err
	}
	// Activity keeps the session alive past the idle limit.
	for range 3 {
		e.clk.Advance(50 * time.Minute)
		if err := me(); err != nil {
			// third step crosses the absolute limit (150 min > 120)
			wantCode(t, err, connect.CodeUnauthenticated)
			if e.clk.Now().Sub(e.admin.CreatedAt) < 2*time.Hour {
				t.Fatal("expired too early")
			}
			return
		}
	}
	t.Fatal("absolute expiry not enforced")
}

func TestIdleExpiry(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.IdleTTL = time.Hour })
	c := e.login("admin")
	e.clk.Advance(61 * time.Minute)
	_, err := c.auth.Me(e.ctx, connect.NewRequest(&adminv1.MeRequest{}))
	wantCode(t, err, connect.CodeUnauthenticated)
	if s, _ := e.st.ListSessions(e.ctx); len(s) != 0 {
		t.Fatal("expired session not deleted")
	}
}

func TestTouchRateLimited(t *testing.T) {
	e := newEnv(t, nil)
	c := e.login("admin")
	me := func() {
		if _, err := c.auth.Me(e.ctx, connect.NewRequest(&adminv1.MeRequest{})); err != nil {
			t.Fatal(err)
		}
	}
	seen := func() time.Time {
		s, _ := e.st.ListSessions(e.ctx)
		return s[0].LastSeenAt
	}
	first := seen()
	e.clk.Advance(30 * time.Second)
	me()
	if !seen().Equal(first) {
		t.Fatal("touched within a minute")
	}
	e.clk.Advance(40 * time.Second)
	me()
	if !seen().After(first) {
		t.Fatal("not touched after a minute")
	}
}

func TestLoginThrottle(t *testing.T) {
	e := newEnv(t, nil)
	c := e.client()
	bad := func(user, pw string) error {
		_, err := c.auth.Login(e.ctx, connect.NewRequest(&adminv1.LoginRequest{Username: user, Password: pw}))
		return err
	}
	for range 5 {
		wantCode(t, bad("admin", "wrong"), connect.CodeUnauthenticated)
	}
	wantCode(t, bad("admin", testPW), connect.CodeResourceExhausted) // even the right password is blocked
	// An unknown username gets the same answers, so they do not tell if a username exists.
	e.clk.Advance(100*time.Second + time.Millisecond)
	for range 5 {
		wantCode(t, bad("ghost", "wrong"), connect.CodeUnauthenticated)
	}
	e.clk.Advance(100 * time.Second)
	retryAfter := func(user string) string {
		t.Helper()
		err := bad(user, testPW)
		wantCode(t, err, connect.CodeResourceExhausted)
		var ce *connect.Error
		if !errors.As(err, &ce) || ce.Message() != "too many failed logins, try again later" {
			t.Fatalf("%s: %v", user, err)
		}
		return ce.Meta().Get("Retry-After")
	}
	if got := retryAfter("admin"); got != "700" { // 699.999 s, rounded up
		t.Fatalf("admin Retry-After = %q", got)
	}
	if got := retryAfter("ghost"); got != "800" {
		t.Fatalf("ghost Retry-After = %q", got)
	}
	// Other username is not affected.
	e.addUser("other", false)
	if err := bad("other", testPW); err != nil {
		t.Fatal(err)
	}
	// Blocked until the window ends, then open. Blocked tries do not make the wait longer.
	e.clk.Advance(699 * time.Second)
	if got := retryAfter("admin"); got != "1" {
		t.Fatalf("last second Retry-After = %q", got)
	}
	e.clk.Advance(time.Second)
	if err := bad("admin", testPW); err != nil {
		t.Fatalf("after window: %v", err)
	}
}

func TestAuthRequired(t *testing.T) {
	e := newEnv(t, nil)
	c := e.client()
	_, err := c.units.ListUnits(e.ctx, connect.NewRequest(&adminv1.ListUnitsRequest{}))
	wantCode(t, err, connect.CodeUnauthenticated)
	_, err = c.plans.ListPlans(e.ctx, connect.NewRequest(&adminv1.ListPlansRequest{}))
	wantCode(t, err, connect.CodeUnauthenticated)
	_, err = c.events.ListEvents(e.ctx, connect.NewRequest(&adminv1.ListEventsRequest{}))
	wantCode(t, err, connect.CodeUnauthenticated)
	st, err := c.events.WatchEvents(e.ctx, connect.NewRequest(&adminv1.WatchEventsRequest{}))
	if err == nil {
		st.Receive()
		err = st.Err()
		_ = st.Close()
	}
	wantCode(t, err, connect.CodeUnauthenticated)
}

func TestAuthz(t *testing.T) {
	e := newEnv(t, nil)
	bob := e.addUser("bob", false)
	adm := e.login("admin")
	usr := e.login("bob")

	_, err := usr.users.ListUsers(e.ctx, connect.NewRequest(&adminv1.ListUsersRequest{}))
	wantCode(t, err, connect.CodePermissionDenied)
	_, err = usr.users.CreateUser(e.ctx, connect.NewRequest(&adminv1.CreateUserRequest{Username: "x", Password: "longenough1"}))
	wantCode(t, err, connect.CodePermissionDenied)
	_, err = usr.users.DeleteUser(e.ctx, connect.NewRequest(&adminv1.DeleteUserRequest{Id: e.admin.ID}))
	wantCode(t, err, connect.CodePermissionDenied)
	_, err = usr.users.ListSessions(e.ctx, connect.NewRequest(&adminv1.ListSessionsRequest{UserId: e.admin.ID}))
	wantCode(t, err, connect.CodePermissionDenied)

	_, err = usr.users.ListSessions(e.ctx, connect.NewRequest(&adminv1.ListSessionsRequest{AllUsers: true}))
	wantCode(t, err, connect.CodePermissionDenied)

	// Own sessions are fine.
	ls, err := usr.users.ListSessions(e.ctx, connect.NewRequest(&adminv1.ListSessionsRequest{}))
	if err != nil || len(ls.Msg.Sessions) != 1 || !ls.Msg.Sessions[0].Current || ls.Msg.Sessions[0].Username != "bob" {
		t.Fatalf("own sessions: %v %v", ls, err)
	}
	// Non-admin cannot revoke an admin session.
	als, err := adm.users.ListSessions(e.ctx, connect.NewRequest(&adminv1.ListSessionsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	_, err = usr.users.RevokeSession(e.ctx, connect.NewRequest(&adminv1.RevokeSessionRequest{Id: als.Msg.Sessions[0].Id}))
	wantCode(t, err, connect.CodeNotFound)

	// The admin sees the sessions of all users, with user names.
	all, err := adm.users.ListSessions(e.ctx, connect.NewRequest(&adminv1.ListSessionsRequest{AllUsers: true}))
	if err != nil || len(all.Msg.Sessions) != 2 {
		t.Fatalf("all users: %v %v", all, err)
	}
	seen := map[string]bool{}
	for _, s := range all.Msg.Sessions {
		seen[s.Username] = true
		if s.Current != (s.Username == "admin") {
			t.Fatalf("current flag wrong: %v", s)
		}
	}
	if !seen["admin"] || !seen["bob"] {
		t.Fatalf("missing users: %v", seen)
	}
	_, err = adm.users.ListSessions(e.ctx, connect.NewRequest(&adminv1.ListSessionsRequest{AllUsers: true, UserId: bob.ID}))
	wantCode(t, err, connect.CodeInvalidArgument)

	// Admin CRUD.
	cu, err := adm.users.CreateUser(e.ctx, connect.NewRequest(&adminv1.CreateUserRequest{Username: "carol", Password: "longenough1"}))
	if err != nil || cu.Msg.User.IsAdmin {
		t.Fatalf("create: %v %v", cu, err)
	}
	_, err = adm.users.CreateUser(e.ctx, connect.NewRequest(&adminv1.CreateUserRequest{Username: "carol", Password: "longenough1"}))
	wantCode(t, err, connect.CodeAlreadyExists)
	_, err = adm.users.CreateUser(e.ctx, connect.NewRequest(&adminv1.CreateUserRequest{Username: "dave", Password: "short"}))
	wantCode(t, err, connect.CodeInvalidArgument)
	lu, err := adm.users.ListUsers(e.ctx, connect.NewRequest(&adminv1.ListUsersRequest{}))
	if err != nil || len(lu.Msg.Users) != 3 {
		t.Fatalf("list users: %v %v", lu, err)
	}
	// Admin lists and revokes bob's session; bob is then signed out.
	bs, err := adm.users.ListSessions(e.ctx, connect.NewRequest(&adminv1.ListSessionsRequest{UserId: bob.ID}))
	if err != nil || len(bs.Msg.Sessions) != 1 || bs.Msg.Sessions[0].Current {
		t.Fatalf("admin list: %v %v", bs, err)
	}
	if _, err := adm.users.RevokeSession(e.ctx, connect.NewRequest(&adminv1.RevokeSessionRequest{Id: bs.Msg.Sessions[0].Id})); err != nil {
		t.Fatal(err)
	}
	_, err = usr.auth.Me(e.ctx, connect.NewRequest(&adminv1.MeRequest{}))
	wantCode(t, err, connect.CodeUnauthenticated)
	// Deleting a normal user works.
	if _, err := adm.users.DeleteUser(e.ctx, connect.NewRequest(&adminv1.DeleteUserRequest{Id: cu.Msg.User.Id})); err != nil {
		t.Fatal(err)
	}
}

func TestLastAdminProtection(t *testing.T) {
	e := newEnv(t, nil)
	adm := e.login("admin")
	_, err := adm.users.DeleteUser(e.ctx, connect.NewRequest(&adminv1.DeleteUserRequest{Id: e.admin.ID}))
	wantCode(t, err, connect.CodeFailedPrecondition)

	e.addUser("admin2", true)
	if _, err := adm.users.DeleteUser(e.ctx, connect.NewRequest(&adminv1.DeleteUserRequest{Id: e.admin.ID})); err != nil {
		t.Fatalf("delete self with another admin: %v", err)
	}
	// Own session is gone with the user.
	_, err = adm.auth.Me(e.ctx, connect.NewRequest(&adminv1.MeRequest{}))
	wantCode(t, err, connect.CodeUnauthenticated)
	// Now admin2 is the last one.
	a2 := e.login("admin2")
	u2, _ := e.st.GetUserByUsername(e.ctx, "admin2")
	_, err = a2.users.DeleteUser(e.ctx, connect.NewRequest(&adminv1.DeleteUserRequest{Id: u2.ID}))
	wantCode(t, err, connect.CodeFailedPrecondition)
}

func TestChangePassword(t *testing.T) {
	e := newEnv(t, nil)
	e.addUser("bob", false)
	c1 := e.login("bob")
	c2 := e.login("bob") // second session
	change := func(c *clients, old, nw string) error {
		_, err := c.users.ChangePassword(e.ctx, connect.NewRequest(&adminv1.ChangePasswordRequest{OldPassword: old, NewPassword: nw}))
		return err
	}
	wantCode(t, change(c1, "wrong", "brand new pass"), connect.CodeInvalidArgument)
	wantCode(t, change(c1, testPW, "short"), connect.CodeInvalidArgument)
	if err := change(c1, testPW, "brand new pass"); err != nil {
		t.Fatal(err)
	}
	// Current session survives, the other is revoked.
	if _, err := c1.auth.Me(e.ctx, connect.NewRequest(&adminv1.MeRequest{})); err != nil {
		t.Fatalf("current session lost: %v", err)
	}
	_, err := c2.auth.Me(e.ctx, connect.NewRequest(&adminv1.MeRequest{}))
	wantCode(t, err, connect.CodeUnauthenticated)
	// Login with the new password.
	c3 := e.client()
	if _, err := c3.auth.Login(e.ctx, connect.NewRequest(&adminv1.LoginRequest{Username: "bob", Password: "brand new pass"})); err != nil {
		t.Fatal(err)
	}
	if _, err := e.client().auth.Login(e.ctx, connect.NewRequest(&adminv1.LoginRequest{Username: "bob", Password: testPW})); err == nil {
		t.Fatal("old password still works")
	}
	// Non-admin cannot change others; admin can without old password.
	bob, _ := e.st.GetUserByUsername(e.ctx, "bob")
	_, err = c1.users.ChangePassword(e.ctx, connect.NewRequest(&adminv1.ChangePasswordRequest{UserId: e.admin.ID, NewPassword: "whatever long"}))
	wantCode(t, err, connect.CodePermissionDenied)
	adm := e.login("admin")
	if _, err := adm.users.ChangePassword(e.ctx, connect.NewRequest(&adminv1.ChangePasswordRequest{UserId: bob.ID, NewPassword: "reset by admin"})); err != nil {
		t.Fatal(err)
	}
}

func TestListUnitsMapping(t *testing.T) {
	e := newEnv(t, nil)
	now := time.Now()
	e.rt.units = []core.UnitStatus{{
		ID: "sw/0", Name: "switch", Target: "sw", Driver: "sim", Model: "US8", ModelDisplay: "UniFi Switch 8",
		MAC: "02:00:00:00:00:01", Serial: "020000000001", Health: core.HealthHealthy, Inform: core.InformConnected,
		Adopted: true, LastInform: now, LastError: "boom",
		SwitchInfo: &modelv1.SwitchInfo{PortCount: 8}, Snapshot: &modelv1.SwitchSnapshot{Ports: []*modelv1.PortState{{Index: 1, LinkUp: true}}},
		PortMap: class.PortMap{ProfilePorts: 8, Uplink: 8, Protected: []int32{1}}, HeldPlanID: 7, ControllerURL: "http://c",
	}, {ID: "sw/1", Health: core.HealthUnhealthy, Inform: core.InformPaused}}
	c := e.login("admin")
	l, err := c.units.ListUnits(e.ctx, connect.NewRequest(&adminv1.ListUnitsRequest{}))
	if err != nil || len(l.Msg.Units) != 2 {
		t.Fatalf("%v %v", l, err)
	}
	u := l.Msg.Units[0]
	if u.Id != "sw/0" || u.Health != adminv1.UnitHealth_UNIT_HEALTH_HEALTHY || u.InformState != adminv1.InformState_INFORM_STATE_CONNECTED ||
		!u.Adopted || u.LastInform == nil || u.LastCollect != nil || u.LastError != "boom" || u.SwitchInfo.PortCount != 8 ||
		len(u.Snapshot.Ports) != 1 || u.PortMap.Uplink != 8 || u.PortMap.ProfilePortCount != 8 || len(u.PortMap.Protected) != 1 ||
		u.HeldPlanId != 7 || u.ControllerUrl != "http://c" || u.ModelDisplay != "UniFi Switch 8" || u.Serial != "020000000001" {
		t.Fatalf("bad mapping: %v", u)
	}
	if l.Msg.Units[1].Health != adminv1.UnitHealth_UNIT_HEALTH_UNHEALTHY || l.Msg.Units[1].InformState != adminv1.InformState_INFORM_STATE_PAUSED {
		t.Fatal("bad second unit")
	}
	g, err := c.units.GetUnit(e.ctx, connect.NewRequest(&adminv1.GetUnitRequest{Id: "sw/0"}))
	if err != nil || g.Msg.Unit.Id != "sw/0" {
		t.Fatal(err)
	}
	_, err = c.units.GetUnit(e.ctx, connect.NewRequest(&adminv1.GetUnitRequest{Id: "nope"}))
	wantCode(t, err, connect.CodeNotFound)

	if err := e.st.TouchUnhandledKey(e.ctx, "sw/0", "foo.bar", now); err != nil {
		t.Fatal(err)
	}
	k, err := c.units.ListUnhandledKeys(e.ctx, connect.NewRequest(&adminv1.ListUnhandledKeysRequest{}))
	if err != nil || len(k.Msg.Keys) != 1 || k.Msg.Keys[0].Key != "foo.bar" || k.Msg.Keys[0].Count != 1 {
		t.Fatalf("%v %v", k, err)
	}
}

func (e *env) heldPlan(unit string) store.Plan {
	e.t.Helper()
	if err := e.st.UpsertUnit(e.ctx, store.Unit{ID: unit, Target: "sw", Model: "US8"}); err != nil {
		e.t.Fatal(err)
	}
	p, err := e.st.CreatePlan(e.ctx, store.Plan{
		UnitID: unit, CfgVersion: "abc", Status: store.PlanHeld, GateReasons: []string{"first-push"},
		Changes:      []*modelv1.Change{{Kind: modelv1.ChangeKind_CHANGE_KIND_VLAN_CREATE, Vlan: 10}},
		CommitErrors: []store.CommitError{{Key: "switch.port.1.pvid", Message: "protected port"}},
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

func TestPlans(t *testing.T) {
	e := newEnv(t, nil)
	p := e.heldPlan("sw/0")
	c := e.login("admin")

	l, err := c.plans.ListPlans(e.ctx, connect.NewRequest(&adminv1.ListPlansRequest{Status: adminv1.PlanStatus_PLAN_STATUS_HELD, UnitId: "sw/0"}))
	if err != nil || len(l.Msg.Plans) != 1 || l.Msg.Plans[0].Id != p.ID || len(l.Msg.Plans[0].Changes) != 1 || l.Msg.Plans[0].GateReasons[0] != "first-push" {
		t.Fatalf("%v %v", l, err)
	}
	if ce := l.Msg.Plans[0].CommitErrors; len(ce) != 1 || ce[0].Key != "switch.port.1.pvid" || ce[0].Message != "protected port" {
		t.Fatalf("commit errors not mapped: %v", ce)
	}
	if err != nil {
		t.Fatalf("%v %v", l, err)
	}
	l, _ = c.plans.ListPlans(e.ctx, connect.NewRequest(&adminv1.ListPlansRequest{Status: adminv1.PlanStatus_PLAN_STATUS_APPLIED}))
	if len(l.Msg.Plans) != 0 {
		t.Fatal("filter ignored")
	}
	_, err = c.plans.GetPlan(e.ctx, connect.NewRequest(&adminv1.GetPlanRequest{Id: 999}))
	wantCode(t, err, connect.CodeNotFound)

	// Runtime failure maps to an error and leaves the plan held.
	e.rt.approveErr = errors.New("device unreachable")
	_, err = c.plans.ApprovePlan(e.ctx, connect.NewRequest(&adminv1.ApprovePlanRequest{Id: p.ID}))
	wantCode(t, err, connect.CodeInternal)
	e.rt.approveErr = fmtWrap(store.ErrNotFound)
	_, err = c.plans.ApprovePlan(e.ctx, connect.NewRequest(&adminv1.ApprovePlanRequest{Id: p.ID}))
	wantCode(t, err, connect.CodeNotFound)
	e.rt.approveErr = nil

	_, err = c.plans.ApprovePlan(e.ctx, connect.NewRequest(&adminv1.ApprovePlanRequest{Id: 999}))
	wantCode(t, err, connect.CodeNotFound)

	a, err := c.plans.ApprovePlan(e.ctx, connect.NewRequest(&adminv1.ApprovePlanRequest{Id: p.ID}))
	if err != nil {
		t.Fatal(err)
	}
	if a.Msg.Plan.Status != adminv1.PlanStatus_PLAN_STATUS_APPLIED || a.Msg.Plan.DecidedBy != "admin" || a.Msg.Plan.DecidedAt == nil {
		t.Fatalf("plan: %v", a.Msg.Plan)
	}
	if e.rt.approvedBy != "admin" {
		t.Fatal("runtime did not get the username")
	}
	// Already applied.
	_, err = c.plans.ApprovePlan(e.ctx, connect.NewRequest(&adminv1.ApprovePlanRequest{Id: p.ID}))
	wantCode(t, err, connect.CodeFailedPrecondition)
}

func fmtWrap(err error) error { return errors.Join(errors.New("wrapped"), err) }

func TestEvents(t *testing.T) {
	e := newEnv(t, nil)
	for i := range 5 {
		if _, err := e.st.InsertEvent(e.ctx, store.Event{
			UnitID: "sw/0", Kind: "error", Message: "m", At: time.Now(),
			Data: map[string]any{"n": i, "wpa_psk": "secret", "list": []string{"a"}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	c := e.login("admin")
	l, err := c.events.ListEvents(e.ctx, connect.NewRequest(&adminv1.ListEventsRequest{}))
	if err != nil || len(l.Msg.Events) != 5 {
		t.Fatalf("%v %v", l, err)
	}
	if v := l.Msg.Events[0].Data.Fields["wpa_psk"].GetStringValue(); v == "secret" || v == "" {
		t.Fatalf("secret not redacted: %q", v)
	}
	l2, _ := c.events.ListEvents(e.ctx, connect.NewRequest(&adminv1.ListEventsRequest{Limit: 2, BeforeId: l.Msg.Events[0].Id}))
	if len(l2.Msg.Events) != 2 || l2.Msg.Events[0].Id >= l.Msg.Events[0].Id {
		t.Fatalf("paging: %v", l2.Msg.Events)
	}
	_, err = c.events.ListEvents(e.ctx, connect.NewRequest(&adminv1.ListEventsRequest{Limit: -1}))
	wantCode(t, err, connect.CodeInvalidArgument)
}

func TestWatchEvents(t *testing.T) {
	e := newEnv(t, nil)
	c := e.login("admin")
	ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
	defer cancel()
	st, err := c.events.WatchEvents(ctx, connect.NewRequest(&adminv1.WatchEventsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if !st.Receive() || st.Msg().Event != nil {
		t.Fatalf("want ready message: %v", st.Err())
	}
	if e.rt.subscribers() != 1 {
		t.Fatal("no subscriber")
	}
	e.rt.publish(core.Event{
		ID: 1, UnitID: "sw/0", Kind: core.EventPlanHeld, Message: "held", At: time.Now(),
		Data: map[string]any{"plan": int64(3), "password": "hunter2", "ports": []int32{1, 2}},
	})
	if !st.Receive() {
		t.Fatalf("receive: %v", st.Err())
	}
	ev := st.Msg().Event
	if ev.Id != 1 || ev.Kind != core.EventPlanHeld || ev.Data.Fields["plan"].GetNumberValue() != 3 {
		t.Fatalf("event: %v", ev)
	}
	if ev.Data.Fields["password"].GetStringValue() == "hunter2" {
		t.Fatal("secret leaked")
	}
	cancel()
	select {
	case <-e.rt.unsubbed:
	case <-time.After(5 * time.Second):
		t.Fatal("not unsubscribed")
	}
}

func get(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func TestSPAAndHealth(t *testing.T) {
	e := newEnv(t, nil)
	r, body := get(t, e.ts.URL+"/healthz")
	if r.StatusCode != 200 || !strings.Contains(body, "ok v-test") {
		t.Fatalf("healthz: %d %q", r.StatusCode, body)
	}
	r, body = get(t, e.ts.URL+"/units/sw/0") // client-side route
	if r.StatusCode != 200 || !strings.Contains(body, "spa") || r.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("fallback: %d %q %v", r.StatusCode, body, r.Header)
	}
	r, body = get(t, e.ts.URL+"/")
	if r.StatusCode != 200 || !strings.Contains(body, "spa") {
		t.Fatalf("root: %d", r.StatusCode)
	}
	r, body = get(t, e.ts.URL+"/assets/app-1.js")
	if r.StatusCode != 200 || !strings.Contains(r.Header.Get("Cache-Control"), "immutable") || !strings.Contains(body, "console") {
		t.Fatalf("asset: %d %v", r.StatusCode, r.Header)
	}
	if r, _ = get(t, e.ts.URL+"/assets/missing.js"); r.StatusCode != 404 {
		t.Fatalf("missing asset: %d", r.StatusCode)
	}
	if r, _ = get(t, e.ts.URL+"/unibridge.admin.v1.Nope/Foo"); r.StatusCode != 404 {
		t.Fatalf("unknown api path: %d", r.StatusCode)
	}
	h := r.Header
	if !strings.Contains(h.Get("Content-Security-Policy"), "default-src 'self'") ||
		!strings.Contains(h.Get("Content-Security-Policy"), "frame-ancestors 'none'") ||
		h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Referrer-Policy") == "" {
		t.Fatalf("security headers: %v", h)
	}
}

func TestNoIndexPlaceholder(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.WebFS = fstest.MapFS{".gitkeep": {}} })
	r, body := get(t, e.ts.URL+"/anything")
	if !strings.Contains(body, "not built") || !strings.Contains(r.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("%d %q", r.StatusCode, body)
	}
	var _ fs.FS = fstest.MapFS{}
}

func TestCSRFGuards(t *testing.T) {
	e := newEnv(t, nil)
	post := func(ct, origin string, extra map[string]string) int {
		req, _ := http.NewRequest(http.MethodPost, e.ts.URL+adminv1connect.AuthServiceMeProcedure, strings.NewReader("{}"))
		req.Header.Set("Content-Type", ct)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		for k, v := range extra {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	if c := post("application/json", "https://evil.example", nil); c != http.StatusForbidden {
		t.Fatalf("cross-origin: %d", c)
	}
	if c := post("text/plain", "", nil); c != http.StatusForbidden {
		t.Fatalf("form post: %d", c)
	}
	// Same-origin JSON gets through the guard (and is rejected by auth, not CSRF).
	if c := post("application/json", e.ts.URL, map[string]string{"Connect-Protocol-Version": "1"}); c != http.StatusUnauthorized {
		t.Fatalf("same-origin: %d", c)
	}
}

func TestNewValidation(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Fatal("want error")
	}
}
