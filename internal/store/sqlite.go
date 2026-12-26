// SPDX-License-Identifier: BSD-2-Clause

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pressly/goose/v3"
	"google.golang.org/protobuf/encoding/protojson"
	_ "modernc.org/sqlite" // SQLite driver

	"github.com/dusansimic/unibridge/db"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
	"github.com/dusansimic/unibridge/internal/store/sqlitedb"
)

// SQLite is the SQLite implementation of Store.
// It uses one writer connection and a pool of reader connections.
type SQLite struct {
	path string
	wdb  *sql.DB
	rdb  *sql.DB
	wq   *sqlitedb.Queries
	rq   *sqlitedb.Queries
}

var _ Store = (*SQLite)(nil)

func dsn(path string, readOnly bool) string {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "synchronous(NORMAL)")
	if !readOnly {
		q.Add("_pragma", "journal_mode(WAL)")
		q.Add("_txlock", "immediate")
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}
	return u.String()
}

// OpenSQLite opens (creating if needed) the database at path and runs migrations.
func OpenSQLite(ctx context.Context, path string) (*SQLite, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("store: resolve path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o750); err != nil {
		return nil, fmt.Errorf("store: create directory: %w", err)
	}

	wdb, err := sql.Open("sqlite", dsn(abs, false))
	if err != nil {
		return nil, fmt.Errorf("store: open writer: %w", err)
	}
	wdb.SetMaxOpenConns(1)
	if err := wdb.PingContext(ctx); err != nil {
		_ = wdb.Close()
		return nil, fmt.Errorf("store: ping writer: %w", err)
	}
	if err := migrate(ctx, wdb); err != nil {
		_ = wdb.Close()
		return nil, err
	}

	rdb, err := sql.Open("sqlite", dsn(abs, true))
	if err != nil {
		_ = wdb.Close()
		return nil, fmt.Errorf("store: open reader: %w", err)
	}
	rdb.SetMaxOpenConns(8)
	if err := rdb.PingContext(ctx); err != nil {
		_ = wdb.Close()
		_ = rdb.Close()
		return nil, fmt.Errorf("store: ping reader: %w", err)
	}
	return &SQLite{path: abs, wdb: wdb, rdb: rdb, wq: sqlitedb.New(wdb), rq: sqlitedb.New(rdb)}, nil
}

func migrate(ctx context.Context, conn *sql.DB) error {
	sub, err := fs.Sub(db.SQLiteMigrations, "migrations/sqlite")
	if err != nil {
		return fmt.Errorf("store: migrations fs: %w", err)
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, conn, sub)
	if err != nil {
		return fmt.Errorf("store: goose provider: %w", err)
	}
	if _, err := p.Up(ctx); err != nil {
		return fmt.Errorf("store: migrate: %w", err)
	}
	return nil
}

// Close closes both connection pools.
func (s *SQLite) Close() error {
	return errors.Join(s.rdb.Close(), s.wdb.Close())
}

// Backup writes a consistent copy of the database with VACUUM INTO.
func (s *SQLite) Backup(ctx context.Context, dest string) error {
	abs, err := filepath.Abs(dest)
	if err != nil {
		return fmt.Errorf("store: resolve backup path: %w", err)
	}
	if _, err := os.Stat(abs); err == nil {
		return fmt.Errorf("store: backup destination %q already exists", abs)
	}
	if _, err := s.wdb.ExecContext(ctx, "VACUUM INTO ?", abs); err != nil {
		return fmt.Errorf("store: backup: %w", err)
	}
	return nil
}

// ---- helpers ----

func ms(t time.Time) int64 { return t.UnixMilli() }

func fromMs(v int64) time.Time { return time.UnixMilli(v) }

func nullMs(t time.Time) sql.NullInt64 {
	if t.IsZero() {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: ms(t), Valid: true}
}

func fromNullMs(v sql.NullInt64) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	return fromMs(v.Int64)
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func mapErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, sql.ErrNoRows):
		return ErrNotFound
	case strings.Contains(err.Error(), "UNIQUE constraint failed"):
		return fmt.Errorf("%w: %v", ErrConflict, err)
	default:
		return err
	}
}

func needRows(n int64, err error) error {
	if err != nil {
		return mapErr(err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- users ----

func toUser(r sqlitedb.User) User {
	return User{ID: r.ID, Username: r.Username, PasswordHash: r.PasswordHash, IsAdmin: r.IsAdmin != 0, CreatedAt: fromMs(r.CreatedAt)}
}

func (s *SQLite) CreateUser(ctx context.Context, username, passwordHash string, isAdmin bool) (User, error) {
	r, err := s.wq.CreateUser(ctx, sqlitedb.CreateUserParams{
		Username: username, PasswordHash: passwordHash, IsAdmin: b2i(isAdmin), CreatedAt: ms(time.Now()),
	})
	if err != nil {
		return User{}, fmt.Errorf("store: create user: %w", mapErr(err))
	}
	return toUser(r), nil
}

func (s *SQLite) GetUserByUsername(ctx context.Context, username string) (User, error) {
	r, err := s.rq.GetUserByUsername(ctx, username)
	if err != nil {
		return User{}, fmt.Errorf("store: get user: %w", mapErr(err))
	}
	return toUser(r), nil
}

func (s *SQLite) GetUserByID(ctx context.Context, id int64) (User, error) {
	r, err := s.rq.GetUserByID(ctx, id)
	if err != nil {
		return User{}, fmt.Errorf("store: get user: %w", mapErr(err))
	}
	return toUser(r), nil
}

func (s *SQLite) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.rq.ListUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: list users: %w", err)
	}
	out := make([]User, len(rows))
	for i, r := range rows {
		out[i] = toUser(r)
	}
	return out, nil
}

func (s *SQLite) DeleteUser(ctx context.Context, id int64) error {
	if err := needRows(s.wq.DeleteUser(ctx, id)); err != nil {
		return fmt.Errorf("store: delete user: %w", err)
	}
	return nil
}

func (s *SQLite) UpdateUserPassword(ctx context.Context, id int64, passwordHash string) error {
	if err := needRows(s.wq.UpdateUserPassword(ctx, sqlitedb.UpdateUserPasswordParams{PasswordHash: passwordHash, ID: id})); err != nil {
		return fmt.Errorf("store: update the password of a user: %w", err)
	}
	return nil
}

// ---- sessions ----

func toSession(r sqlitedb.Session) Session {
	return Session{
		IDHash: r.IDHash, UserID: r.UserID, CreatedAt: fromMs(r.CreatedAt), LastSeenAt: fromMs(r.LastSeenAt),
		ExpiresAt: fromMs(r.ExpiresAt), UserAgent: r.UserAgent, IP: r.Ip,
	}
}

func toSessions(rows []sqlitedb.Session) []Session {
	out := make([]Session, len(rows))
	for i, r := range rows {
		out[i] = toSession(r)
	}
	return out
}

func (s *SQLite) CreateSession(ctx context.Context, v Session) error {
	err := s.wq.CreateSession(ctx, sqlitedb.CreateSessionParams{
		IDHash: v.IDHash, UserID: v.UserID, CreatedAt: ms(v.CreatedAt), LastSeenAt: ms(v.LastSeenAt),
		ExpiresAt: ms(v.ExpiresAt), UserAgent: v.UserAgent, Ip: v.IP,
	})
	if err != nil {
		return fmt.Errorf("store: create session: %w", mapErr(err))
	}
	return nil
}

func (s *SQLite) GetSession(ctx context.Context, idHash string) (Session, error) {
	r, err := s.rq.GetSession(ctx, idHash)
	if err != nil {
		return Session{}, fmt.Errorf("store: get session: %w", mapErr(err))
	}
	return toSession(r), nil
}

func (s *SQLite) TouchSession(ctx context.Context, idHash string, now time.Time) error {
	if err := needRows(s.wq.TouchSession(ctx, sqlitedb.TouchSessionParams{LastSeenAt: ms(now), IDHash: idHash})); err != nil {
		return fmt.Errorf("store: touch session: %w", err)
	}
	return nil
}

func (s *SQLite) DeleteSession(ctx context.Context, idHash string) error {
	if err := needRows(s.wq.DeleteSession(ctx, idHash)); err != nil {
		return fmt.Errorf("store: delete session: %w", err)
	}
	return nil
}

func (s *SQLite) DeleteSessionsForUser(ctx context.Context, userID int64) error {
	if _, err := s.wq.DeleteSessionsForUser(ctx, userID); err != nil {
		return fmt.Errorf("store: delete user sessions: %w", err)
	}
	return nil
}

func (s *SQLite) ListSessions(ctx context.Context) ([]Session, error) {
	rows, err := s.rq.ListSessions(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: list sessions: %w", err)
	}
	return toSessions(rows), nil
}

func (s *SQLite) ListSessionsForUser(ctx context.Context, userID int64) ([]Session, error) {
	rows, err := s.rq.ListSessionsForUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("store: list user sessions: %w", err)
	}
	return toSessions(rows), nil
}

func (s *SQLite) DeleteExpiredSessions(ctx context.Context, now time.Time) (int64, error) {
	n, err := s.wq.DeleteExpiredSessions(ctx, ms(now))
	if err != nil {
		return 0, fmt.Errorf("store: delete expired sessions: %w", err)
	}
	return n, nil
}

// ---- units ----

func toUnit(r sqlitedb.Unit) Unit {
	u := Unit{
		ID: r.ID, Target: r.Target, Index: int32(r.UnitIdx), MAC: r.Mac, Serial: r.Serial, Model: r.Model,
		SessionState: r.SessionState, Healthy: r.Healthy != 0, LastInformAt: fromNullMs(r.LastInformAt),
		FirstPushDone: r.FirstPushDone != 0, InformState: r.InformState.String,
	}
	if r.Adopted.Valid {
		v := r.Adopted.Int64 != 0
		u.Adopted = &v
	}
	return u
}

func (s *SQLite) UpsertUnit(ctx context.Context, u Unit) error {
	err := s.wq.UpsertUnit(ctx, sqlitedb.UpsertUnitParams{
		ID: u.ID, Target: u.Target, UnitIdx: int64(u.Index), Mac: u.MAC, Serial: u.Serial, Model: u.Model,
	})
	if err != nil {
		return fmt.Errorf("store: upsert unit: %w", err)
	}
	return nil
}

func (s *SQLite) GetUnit(ctx context.Context, id string) (Unit, error) {
	r, err := s.rq.GetUnit(ctx, id)
	if err != nil {
		return Unit{}, fmt.Errorf("store: get unit: %w", mapErr(err))
	}
	return toUnit(r), nil
}

func (s *SQLite) ListUnits(ctx context.Context) ([]Unit, error) {
	rows, err := s.rq.ListUnits(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: list units: %w", err)
	}
	out := make([]Unit, len(rows))
	for i, r := range rows {
		out[i] = toUnit(r)
	}
	return out, nil
}

func (s *SQLite) SaveSessionState(ctx context.Context, id, stateJSON string) error {
	if err := needRows(s.wq.SaveUnitSessionState(ctx, sqlitedb.SaveUnitSessionStateParams{SessionState: stateJSON, ID: id})); err != nil {
		return fmt.Errorf("store: save session state: %w", err)
	}
	return nil
}

func (s *SQLite) SetHealth(ctx context.Context, id string, healthy bool, lastInform time.Time) error {
	err := needRows(s.wq.SetUnitHealth(ctx, sqlitedb.SetUnitHealthParams{Healthy: b2i(healthy), LastInformAt: nullMs(lastInform), ID: id}))
	if err != nil {
		return fmt.Errorf("store: set health: %w", err)
	}
	return nil
}

func (s *SQLite) SetRuntimeState(ctx context.Context, id string, firstPushDone bool, adopted *bool, informState string) error {
	var ad sql.NullInt64
	if adopted != nil {
		ad = sql.NullInt64{Int64: b2i(*adopted), Valid: true}
	}
	err := needRows(s.wq.SetUnitRuntime(ctx, sqlitedb.SetUnitRuntimeParams{
		FirstPushDone: b2i(firstPushDone), Adopted: ad,
		InformState: sql.NullString{String: informState, Valid: informState != ""}, ID: id,
	}))
	if err != nil {
		return fmt.Errorf("store: set runtime state: %w", err)
	}
	return nil
}

// ---- plans ----

func marshalChanges(changes []*modelv1.Change) (string, error) {
	raws := make([]json.RawMessage, 0, len(changes))
	for _, c := range changes {
		b, err := protojson.Marshal(c)
		if err != nil {
			return "", err
		}
		raws = append(raws, b)
	}
	b, err := json.Marshal(raws)
	return string(b), err
}

func unmarshalChanges(s string) ([]*modelv1.Change, error) {
	var raws []json.RawMessage
	if err := json.Unmarshal([]byte(s), &raws); err != nil {
		return nil, err
	}
	out := make([]*modelv1.Change, 0, len(raws))
	for _, r := range raws {
		c := &modelv1.Change{}
		if err := protojson.Unmarshal(r, c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

func marshalResult(r *modelv1.ApplyResult) (string, error) {
	if r == nil {
		return "", nil
	}
	b, err := protojson.Marshal(r)
	return string(b), err
}

func toPlan(r sqlitedb.Plan) (Plan, error) {
	changes, err := unmarshalChanges(r.Changes)
	if err != nil {
		return Plan{}, fmt.Errorf("store: decode plan changes: %w", err)
	}
	var reasons []string
	if err := json.Unmarshal([]byte(r.GateReasons), &reasons); err != nil {
		return Plan{}, fmt.Errorf("store: decode gate reasons: %w", err)
	}
	var result *modelv1.ApplyResult
	if r.Result != "" {
		result = &modelv1.ApplyResult{}
		if err := protojson.Unmarshal([]byte(r.Result), result); err != nil {
			return Plan{}, fmt.Errorf("store: decode plan result: %w", err)
		}
	}
	var commitErrs []CommitError
	if err := json.Unmarshal([]byte(r.CommitErrors), &commitErrs); err != nil {
		return Plan{}, fmt.Errorf("store: decode commit errors: %w", err)
	}
	return Plan{
		ID: r.ID, UnitID: r.UnitID, CfgVersion: r.Cfgversion, SystemCfgSHA256: r.SystemCfgSha256,
		Changes: changes, GateReasons: reasons, Status: PlanStatus(r.Status), CreatedAt: fromMs(r.CreatedAt),
		DecidedBy: r.DecidedBy, DecidedAt: fromNullMs(r.DecidedAt), Result: result, CommitErrors: commitErrs,
	}, nil
}

func marshalCommitErrors(errs []CommitError) (string, error) {
	if errs == nil {
		errs = []CommitError{}
	}
	b, err := json.Marshal(errs)
	return string(b), err
}

func (s *SQLite) SetPlanCommitErrors(ctx context.Context, id int64, errs []CommitError) error {
	v, err := marshalCommitErrors(errs)
	if err != nil {
		return fmt.Errorf("store: encode commit errors: %w", err)
	}
	if err := needRows(s.wq.SetPlanCommitErrors(ctx, sqlitedb.SetPlanCommitErrorsParams{CommitErrors: v, ID: id})); err != nil {
		return fmt.Errorf("store: set plan commit errors: %w", err)
	}
	return nil
}

func (s *SQLite) CreatePlan(ctx context.Context, p Plan) (Plan, error) {
	changes, err := marshalChanges(p.Changes)
	if err != nil {
		return Plan{}, fmt.Errorf("store: encode plan changes: %w", err)
	}
	reasons := p.GateReasons
	if reasons == nil {
		reasons = []string{}
	}
	rb, err := json.Marshal(reasons)
	if err != nil {
		return Plan{}, fmt.Errorf("store: encode gate reasons: %w", err)
	}
	result, err := marshalResult(p.Result)
	if err != nil {
		return Plan{}, fmt.Errorf("store: encode plan result: %w", err)
	}
	ce, err := marshalCommitErrors(p.CommitErrors)
	if err != nil {
		return Plan{}, fmt.Errorf("store: encode commit errors: %w", err)
	}
	created := p.CreatedAt
	if created.IsZero() {
		created = time.Now()
	}
	r, err := s.wq.CreatePlan(ctx, sqlitedb.CreatePlanParams{
		UnitID: p.UnitID, Cfgversion: p.CfgVersion, SystemCfgSha256: p.SystemCfgSHA256, Changes: changes,
		GateReasons: string(rb), Status: string(p.Status), CreatedAt: ms(created), DecidedBy: p.DecidedBy,
		DecidedAt: nullMs(p.DecidedAt), Result: result, CommitErrors: ce,
	})
	if err != nil {
		return Plan{}, fmt.Errorf("store: create plan: %w", mapErr(err))
	}
	return toPlan(r)
}

func (s *SQLite) GetPlan(ctx context.Context, id int64) (Plan, error) {
	r, err := s.rq.GetPlan(ctx, id)
	if err != nil {
		return Plan{}, fmt.Errorf("store: get plan: %w", mapErr(err))
	}
	return toPlan(r)
}

func (s *SQLite) ListPlans(ctx context.Context, f PlanFilter) ([]Plan, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.rq.ListPlans(ctx, sqlitedb.ListPlansParams{Status: string(f.Status), UnitID: f.UnitID, RowLimit: int64(limit)})
	if err != nil {
		return nil, fmt.Errorf("store: list plans: %w", err)
	}
	out := make([]Plan, 0, len(rows))
	for _, r := range rows {
		p, err := toPlan(r)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func (s *SQLite) SetPlanStatus(ctx context.Context, id int64, status PlanStatus, decidedBy string, result *modelv1.ApplyResult) error {
	res, err := marshalResult(result)
	if err != nil {
		return fmt.Errorf("store: encode plan result: %w", err)
	}
	err = needRows(s.wq.SetPlanStatus(ctx, sqlitedb.SetPlanStatusParams{
		Status: string(status), DecidedBy: decidedBy, DecidedAt: nullMs(time.Now()), Result: res, ID: id,
	}))
	if err != nil {
		return fmt.Errorf("store: set plan status: %w", err)
	}
	return nil
}

func (s *SQLite) SupersedeHeld(ctx context.Context, unitID string) (int64, error) {
	n, err := s.wq.SupersedeHeldPlans(ctx, sqlitedb.SupersedeHeldPlansParams{
		DecidedAt: nullMs(time.Now()), UnitID: unitID,
	})
	if err != nil {
		return 0, fmt.Errorf("store: supersede held plans: %w", err)
	}
	return n, nil
}

// ---- events ----

func toEvent(r sqlitedb.Event) (Event, error) {
	var data map[string]any
	if r.Data != "" {
		if err := json.Unmarshal([]byte(r.Data), &data); err != nil {
			return Event{}, fmt.Errorf("store: decode event data: %w", err)
		}
	}
	return Event{ID: r.ID, UnitID: r.UnitID, Kind: r.Kind, Message: r.Message, Data: data, At: fromMs(r.At)}, nil
}

func (s *SQLite) InsertEvent(ctx context.Context, e Event) (Event, error) {
	return insertEvent(ctx, s.wq, e)
}

func insertEvent(ctx context.Context, q *sqlitedb.Queries, e Event) (Event, error) {
	data := e.Data
	if data == nil {
		data = map[string]any{}
	}
	b, err := json.Marshal(data)
	if err != nil {
		return Event{}, fmt.Errorf("store: encode event data: %w", err)
	}
	at := e.At
	if at.IsZero() {
		at = time.Now()
	}
	r, err := q.InsertEvent(ctx, sqlitedb.InsertEventParams{UnitID: e.UnitID, Kind: e.Kind, Message: e.Message, Data: string(b), At: ms(at)})
	if err != nil {
		return Event{}, fmt.Errorf("store: insert event: %w", err)
	}
	return toEvent(r)
}

func (s *SQLite) ListEvents(ctx context.Context, unitID string, limit int, beforeID int64) ([]Event, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.rq.ListEvents(ctx, sqlitedb.ListEventsParams{UnitID: unitID, BeforeID: beforeID, RowLimit: int64(limit)})
	if err != nil {
		return nil, fmt.Errorf("store: list events: %w", err)
	}
	out := make([]Event, 0, len(rows))
	for _, r := range rows {
		e, err := toEvent(r)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

func (s *SQLite) DeleteEventsOlderThan(ctx context.Context, t time.Time) (int64, error) {
	n, err := s.wq.DeleteEventsOlderThan(ctx, ms(t))
	if err != nil {
		return 0, fmt.Errorf("store: delete old events: %w", err)
	}
	return n, nil
}

// ---- unhandled keys ----

func (s *SQLite) TouchUnhandledKey(ctx context.Context, unitID, key string, now time.Time) error {
	err := s.wq.TouchUnhandledKey(ctx, sqlitedb.TouchUnhandledKeyParams{UnitID: unitID, Key: key, FirstSeen: ms(now), LastSeen: ms(now)})
	if err != nil {
		return fmt.Errorf("store: touch unhandled key: %w", err)
	}
	return nil
}

func (s *SQLite) ListUnhandledKeys(ctx context.Context, unitID string) ([]UnhandledKey, error) {
	rows, err := s.rq.ListUnhandledKeys(ctx, unitID)
	if err != nil {
		return nil, fmt.Errorf("store: list unhandled keys: %w", err)
	}
	out := make([]UnhandledKey, len(rows))
	for i, r := range rows {
		out[i] = UnhandledKey{UnitID: r.UnitID, Key: r.Key, FirstSeen: fromMs(r.FirstSeen), LastSeen: fromMs(r.LastSeen), Count: r.Count}
	}
	return out, nil
}
