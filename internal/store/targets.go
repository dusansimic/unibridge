// SPDX-License-Identifier: BSD-2-Clause

package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/dusansimic/unibridge/internal/store/sqlitedb"
)

func toTarget(r sqlitedb.Target) Target {
	return Target{
		Name: r.Name, Position: r.Position, ETag: r.Etag, Spec: r.Spec, Secrets: r.Secrets,
		CreatedAt: fromMs(r.CreatedAt), UpdatedAt: fromMs(r.UpdatedAt), UpdatedBy: r.UpdatedBy,
	}
}

// newETag returns 16 random hex characters.
func newETag() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b) // never fails
	return hex.EncodeToString(b)
}

// inTx runs fn in one transaction on the writer. An error of fn rolls it back.
func (s *SQLite) inTx(ctx context.Context, fn func(q *sqlitedb.Queries) error) error {
	tx, err := s.wdb.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // does nothing after a commit
	if err := fn(s.wq.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit()
}

func insertTarget(ctx context.Context, q *sqlitedb.Queries, t Target, now time.Time) (sqlitedb.Target, error) {
	pos, err := q.NextTargetPosition(ctx)
	if err != nil {
		return sqlitedb.Target{}, err
	}
	r, err := q.InsertTarget(ctx, sqlitedb.InsertTargetParams{
		Name: t.Name, Position: pos, Etag: newETag(), Spec: t.Spec, Secrets: t.Secrets,
		CreatedAt: ms(now), UpdatedAt: ms(now), UpdatedBy: t.UpdatedBy,
	})
	return r, mapErr(err)
}

// checkETag checks that the target exists and that its etag is expect.
func checkETag(ctx context.Context, q *sqlitedb.Queries, name, expect string) error {
	r, err := q.GetTarget(ctx, name)
	if err != nil {
		return mapErr(err)
	}
	if r.Etag != expect {
		return ErrStale
	}
	return nil
}

func resetUnits(ctx context.Context, q *sqlitedb.Queries, r UnitReset, now time.Time) error {
	for _, id := range r.FirstPush {
		if err := q.ClearUnitFirstPush(ctx, id); err != nil {
			return fmt.Errorf("clear the first push of %s: %w", id, err)
		}
	}
	for _, id := range r.DropHeld {
		if _, err := q.SupersedeHeldPlans(ctx, sqlitedb.SupersedeHeldPlansParams{DecidedAt: nullMs(now), UnitID: id}); err != nil {
			return fmt.Errorf("supersede the held plans of %s: %w", id, err)
		}
	}
	return nil
}

// insertEvents writes the events and gives them their ID and time.
func insertEvents(ctx context.Context, q *sqlitedb.Queries, evs []*Event) error {
	for _, e := range evs {
		saved, err := insertEvent(ctx, q, *e)
		if err != nil {
			return err
		}
		e.ID, e.At = saved.ID, saved.At
	}
	return nil
}

func (s *SQLite) ListTargets(ctx context.Context) ([]Target, error) {
	rows, err := s.rq.ListTargets(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: list targets: %w", err)
	}
	out := make([]Target, len(rows))
	for i, r := range rows {
		out[i] = toTarget(r)
	}
	return out, nil
}

func (s *SQLite) GetTarget(ctx context.Context, name string) (Target, error) {
	r, err := s.rq.GetTarget(ctx, name)
	if err != nil {
		return Target{}, fmt.Errorf("store: get target: %w", mapErr(err))
	}
	return toTarget(r), nil
}

func (s *SQLite) GetTargetImport(ctx context.Context) (TargetImport, bool, error) {
	r, err := s.rq.GetTargetImport(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return TargetImport{}, false, nil
	}
	if err != nil {
		return TargetImport{}, false, fmt.Errorf("store: get target import: %w", err)
	}
	return TargetImport{At: fromMs(r.ImportedAt), FileHash: r.FileHash}, true, nil
}

func (s *SQLite) ImportTargets(ctx context.Context, ts []Target, fileHash string, evs ...*Event) error {
	now := time.Now()
	err := s.inTx(ctx, func(q *sqlitedb.Queries) error {
		if err := q.InsertTargetImport(ctx, sqlitedb.InsertTargetImportParams{ImportedAt: ms(now), FileHash: fileHash}); err != nil {
			return mapErr(err)
		}
		for _, t := range ts {
			if _, err := insertTarget(ctx, q, t, now); err != nil {
				return fmt.Errorf("target %s: %w", t.Name, err)
			}
		}
		return insertEvents(ctx, q, evs)
	})
	if err != nil {
		return fmt.Errorf("store: import targets: %w", err)
	}
	return nil
}

func (s *SQLite) SaveTarget(ctx context.Context, t Target, expect string, r UnitReset, evs ...*Event) (Target, error) {
	now := time.Now()
	var row sqlitedb.Target
	err := s.inTx(ctx, func(q *sqlitedb.Queries) error {
		var err error
		if expect == "" {
			if row, err = insertTarget(ctx, q, t, now); err != nil {
				return err
			}
			if err := q.InsertTargetImportIfMissing(ctx, ms(now)); err != nil {
				return err
			}
		} else {
			if err := checkETag(ctx, q, t.Name, expect); err != nil {
				return err
			}
			row, err = q.UpdateTarget(ctx, sqlitedb.UpdateTargetParams{
				Etag: newETag(), Spec: t.Spec, Secrets: t.Secrets, UpdatedAt: ms(now), UpdatedBy: t.UpdatedBy, Name: t.Name,
			})
			if err != nil {
				return mapErr(err)
			}
		}
		if err := resetUnits(ctx, q, r, now); err != nil {
			return err
		}
		return insertEvents(ctx, q, evs)
	})
	if err != nil {
		return Target{}, fmt.Errorf("store: save target: %w", err)
	}
	return toTarget(row), nil
}

func (s *SQLite) DeleteTarget(ctx context.Context, name, expect string, r UnitReset, evs ...*Event) error {
	err := s.inTx(ctx, func(q *sqlitedb.Queries) error {
		if err := checkETag(ctx, q, name, expect); err != nil {
			return err
		}
		if err := needRows(q.DeleteTarget(ctx, name)); err != nil {
			return err
		}
		if err := resetUnits(ctx, q, r, time.Now()); err != nil {
			return err
		}
		return insertEvents(ctx, q, evs)
	})
	if err != nil {
		return fmt.Errorf("store: delete target: %w", err)
	}
	return nil
}

func (s *SQLite) ResetAdoption(ctx context.Context, unitID string) error {
	if err := needRows(s.wq.ResetUnitAdoption(ctx, unitID)); err != nil {
		return fmt.Errorf("store: reset adoption: %w", err)
	}
	return nil
}
