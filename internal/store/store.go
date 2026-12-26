// SPDX-License-Identifier: BSD-2-Clause

// Package store persists unibridge runtime state.
package store

import (
	"context"
	"errors"
	"time"

	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

var (
	// ErrNotFound is returned when a row does not exist.
	ErrNotFound = errors.New("store: not found")
	// ErrConflict is returned when a unique constraint is violated.
	ErrConflict = errors.New("store: conflict")
	// ErrStale is returned when a row changed since the caller read it (its etag).
	ErrStale = errors.New("store: stale")
)

// User is an admin UI account.
type User struct {
	ID           int64
	Username     string
	PasswordHash string
	IsAdmin      bool
	CreatedAt    time.Time
}

// Session is a login session. IDHash is the SHA-256 (hex) of the cookie value.
type Session struct {
	IDHash     string
	UserID     int64
	CreatedAt  time.Time
	LastSeenAt time.Time
	ExpiresAt  time.Time
	UserAgent  string
	IP         string
}

// Unit is the persisted state of a UniFi unit.
type Unit struct {
	ID            string // "<target>/<index>"
	Target        string
	Index         int32
	MAC           string
	Serial        string
	Model         string
	SessionState  string // JSON from unifi-emu
	Healthy       bool
	LastInformAt  time.Time // zero when never
	FirstPushDone bool
	Adopted       *bool // nil when unknown
	InformState   string
}

// PlanStatus is the lifecycle state of a plan.
type PlanStatus string

// Plan statuses.
const (
	PlanHeld        PlanStatus = "held"
	PlanApplied     PlanStatus = "applied"
	PlanFailed      PlanStatus = "failed"
	PlanSuperseded  PlanStatus = "superseded"
	PlanAutoApplied PlanStatus = "auto_applied"
)

// CommitError is a rejected or failed system_cfg key, reported to the controller in commit_errors.
type CommitError struct {
	Key     string
	Message string
}

// Plan records a computed change set for a config push.
type Plan struct {
	ID              int64
	UnitID          string
	CfgVersion      string
	SystemCfgSHA256 string
	Changes         []*modelv1.Change
	GateReasons     []string
	Status          PlanStatus
	CreatedAt       time.Time
	DecidedBy       string
	DecidedAt       time.Time // zero when undecided
	Result          *modelv1.ApplyResult
	CommitErrors    []CommitError
}

// PlanFilter selects plans. Zero values match everything. Limit 0 means 100.
type PlanFilter struct {
	Status PlanStatus
	UnitID string
	Limit  int
}

// Event is a persisted runtime event.
type Event struct {
	ID      int64
	UnitID  string
	Kind    string
	Message string
	Data    map[string]any
	At      time.Time
}

// UnhandledKey counts system_cfg keys that no class module handles.
type UnhandledKey struct {
	UnitID    string
	Key       string
	FirstSeen time.Time
	LastSeen  time.Time
	Count     int64
}

// Target is the stored config of a target.
type Target struct {
	Name     string
	Position int64
	// ETag changes with each write.
	ETag string
	// Spec is the protojson of admin.v1.TargetSpec, never with a secret value.
	Spec string
	// Secrets is the sealed map of the stored secret values, "" when there is none.
	Secrets   string
	CreatedAt time.Time
	UpdatedAt time.Time
	UpdatedBy string
}

// TargetImport records that the database owns the targets now.
type TargetImport struct {
	At time.Time
	// FileHash is the hash of the imported targets of the config file, "" when nothing came from a file.
	FileHash string
}

// Controller is the stored connection to the API of the UniFi Network application.
type Controller struct {
	// ETag changes with each write.
	ETag        string
	URL         string
	Site        string
	Fingerprint string // "" when the certificate is checked with the CAs of the system
	KeyEnv      string // the variable with the API key, "" when the key is stored
	KeySealed   string // the sealed API key, "" when KeyEnv is set
	UpdatedAt   time.Time
	UpdatedBy   string
}

// SeedStatus is the state of a seed.
type SeedStatus string

// Seed statuses.
const (
	SeedRunning     SeedStatus = "running"
	SeedApplied     SeedStatus = "applied"
	SeedFailed      SeedStatus = "failed"      // at least one write is not done; some can be
	SeedInterrupted SeedStatus = "interrupted" // unibridge stopped during the seed
)

// Seed is one copy of the port config of a device into the controller.
type Seed struct {
	ID         int64
	UnitID     string
	Status     SeedStatus
	CreatedBy  string
	CreatedAt  time.Time
	FinishedAt time.Time // zero while it runs
	Error      string
	Writes     []*adminv1.SeedWrite
	Changes    []*modelv1.Change // what the admin saw
}

// UnitReset changes unit state in the same transaction as a target write. Unit ids without a row are ignored.
type UnitReset struct {
	FirstPush []string // unit ids: clear first_push_done, so the gate holds the next push
	DropHeld  []string // unit ids: mark the held plans as superseded
}

// UserStore manages users.
type UserStore interface {
	CreateUser(ctx context.Context, username, passwordHash string, isAdmin bool) (User, error)
	GetUserByUsername(ctx context.Context, username string) (User, error)
	GetUserByID(ctx context.Context, id int64) (User, error)
	ListUsers(ctx context.Context) ([]User, error)
	DeleteUser(ctx context.Context, id int64) error
	UpdateUserPassword(ctx context.Context, id int64, passwordHash string) error
}

// SessionStore manages login sessions.
type SessionStore interface {
	CreateSession(ctx context.Context, s Session) error
	GetSession(ctx context.Context, idHash string) (Session, error)
	TouchSession(ctx context.Context, idHash string, now time.Time) error
	DeleteSession(ctx context.Context, idHash string) error
	DeleteSessionsForUser(ctx context.Context, userID int64) error
	ListSessions(ctx context.Context) ([]Session, error)
	ListSessionsForUser(ctx context.Context, userID int64) ([]Session, error)
	DeleteExpiredSessions(ctx context.Context, now time.Time) (int64, error)
}

// UnitStore manages units.
type UnitStore interface {
	// UpsertUnit inserts or updates the identity fields (target, index, mac, serial, model).
	UpsertUnit(ctx context.Context, u Unit) error
	GetUnit(ctx context.Context, id string) (Unit, error)
	ListUnits(ctx context.Context) ([]Unit, error)
	SaveSessionState(ctx context.Context, id, stateJSON string) error
	// SetHealth stores health; a zero lastInform keeps the stored value.
	SetHealth(ctx context.Context, id string, healthy bool, lastInform time.Time) error
	SetRuntimeState(ctx context.Context, id string, firstPushDone bool, adopted *bool, informState string) error
}

// PlanStore manages plans.
type PlanStore interface {
	CreatePlan(ctx context.Context, p Plan) (Plan, error)
	GetPlan(ctx context.Context, id int64) (Plan, error)
	ListPlans(ctx context.Context, f PlanFilter) ([]Plan, error)
	SetPlanStatus(ctx context.Context, id int64, status PlanStatus, decidedBy string, result *modelv1.ApplyResult) error
	// SetPlanCommitErrors replaces the commit errors of a plan.
	SetPlanCommitErrors(ctx context.Context, id int64, errs []CommitError) error
	// SupersedeHeld marks all held plans of a unit as superseded and returns their count.
	SupersedeHeld(ctx context.Context, unitID string) (int64, error)
}

// EventStore manages events.
type EventStore interface {
	InsertEvent(ctx context.Context, e Event) (Event, error)
	// ListEvents returns newest first. Empty unitID matches all; beforeID 0 means no bound.
	ListEvents(ctx context.Context, unitID string, limit int, beforeID int64) ([]Event, error)
	DeleteEventsOlderThan(ctx context.Context, t time.Time) (int64, error)
}

// UnhandledKeyStore manages unhandled key counters.
type UnhandledKeyStore interface {
	TouchUnhandledKey(ctx context.Context, unitID, key string, now time.Time) error
	ListUnhandledKeys(ctx context.Context, unitID string) ([]UnhandledKey, error)
}

// TargetStore manages the targets and their import from the config file.
type TargetStore interface {
	// ListTargets returns the targets by position, then name.
	ListTargets(ctx context.Context) ([]Target, error)
	GetTarget(ctx context.Context, name string) (Target, error)
	// GetTargetImport returns false when no import and no create happened yet.
	GetTargetImport(ctx context.Context) (TargetImport, bool, error)
	// ImportTargets stores the targets in one transaction, in the given order. It takes Name, Spec, Secrets and
	// UpdatedBy. ErrConflict when an import exists already. evs are as in SaveTarget.
	ImportTargets(ctx context.Context, ts []Target, fileHash string, evs ...*Event) error
	// SaveTarget creates (expect == "") or replaces (expect is the current etag) a target and applies r in the same
	// transaction. It takes Name, Spec, Secrets and UpdatedBy, and returns the stored row. A replace gives ErrNotFound
	// when the target is missing and ErrStale when the etag differs. A create gives ErrConflict when the name exists.
	// evs are written in the same transaction and get their ID and time.
	SaveTarget(ctx context.Context, t Target, expect string, r UnitReset, evs ...*Event) (Target, error)
	// DeleteTarget removes a target, applies r and writes evs in the same transaction. The unit rows stay. It gives
	// ErrNotFound and ErrStale as SaveTarget does.
	DeleteTarget(ctx context.Context, name, expect string, r UnitReset, evs ...*Event) error
	// ResetAdoption clears the session state, the first-push mark and the adoption of a unit.
	ResetAdoption(ctx context.Context, unitID string) error
}

// ControllerStore manages the one connection to the controller API.
type ControllerStore interface {
	// GetController returns false when there is no connection.
	GetController(ctx context.Context) (Controller, bool, error)
	// SaveController creates (expect == "") or replaces (expect is the current etag) the connection, and returns the
	// stored row. A create gives ErrStale when there is a connection already. A replace gives ErrNotFound when there is
	// none and ErrStale when the etag differs. evs are written in the same transaction and get their ID and time.
	SaveController(ctx context.Context, c Controller, expect string, evs ...*Event) (Controller, error)
	// DeleteController removes the connection and writes evs in the same transaction. It gives ErrNotFound and ErrStale
	// as SaveController does.
	DeleteController(ctx context.Context, expect string, evs ...*Event) error
}

// SeedStore manages the seeds.
type SeedStore interface {
	CreateSeed(ctx context.Context, s Seed) (Seed, error)
	// UpdateSeed saves the status, the end time, the error and the writes. evs are written in the same transaction and
	// get their ID and time.
	UpdateSeed(ctx context.Context, s Seed, evs ...*Event) error
	// ListSeeds returns the last 100 seeds of a unit, the newest first.
	ListSeeds(ctx context.Context, unitID string) ([]Seed, error)
	ListRunningSeeds(ctx context.Context) ([]Seed, error)
}

// Store is the full persistence interface.
type Store interface {
	UserStore
	SessionStore
	UnitStore
	PlanStore
	EventStore
	UnhandledKeyStore
	TargetStore
	ControllerStore
	SeedStore

	// Backup writes a consistent copy of the database to dest, which must not exist.
	Backup(ctx context.Context, dest string) error
	Close() error
}
