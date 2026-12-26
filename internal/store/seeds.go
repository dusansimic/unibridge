// SPDX-License-Identifier: BSD-2-Clause

package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	adminv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/admin/v1"
	"github.com/dusansimic/unibridge/internal/store/sqlitedb"
)

const seedLimit = 100

func marshalWrites(writes []*adminv1.SeedWrite) (string, error) {
	raws := make([]json.RawMessage, 0, len(writes))
	for _, w := range writes {
		b, err := protojson.Marshal(w)
		if err != nil {
			return "", err
		}
		raws = append(raws, b)
	}
	b, err := json.Marshal(raws)
	return string(b), err
}

func toSeed(r sqlitedb.Seed) (Seed, error) {
	var raws []json.RawMessage
	if err := json.Unmarshal([]byte(r.Writes), &raws); err != nil {
		return Seed{}, fmt.Errorf("store: decode seed writes: %w", err)
	}
	writes := make([]*adminv1.SeedWrite, 0, len(raws))
	for _, raw := range raws {
		w := &adminv1.SeedWrite{}
		if err := protojson.Unmarshal(raw, w); err != nil {
			return Seed{}, fmt.Errorf("store: decode seed write: %w", err)
		}
		writes = append(writes, w)
	}
	changes, err := unmarshalChanges(r.Changes)
	if err != nil {
		return Seed{}, fmt.Errorf("store: decode seed changes: %w", err)
	}
	return Seed{
		ID: r.ID, UnitID: r.UnitID, Status: SeedStatus(r.Status), CreatedBy: r.CreatedBy, CreatedAt: fromMs(r.CreatedAt),
		FinishedAt: fromNullMs(r.FinishedAt), Error: r.Error, Writes: writes, Changes: changes,
	}, nil
}

func toSeeds(rows []sqlitedb.Seed) ([]Seed, error) {
	out := make([]Seed, 0, len(rows))
	for _, r := range rows {
		s, err := toSeed(r)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

func (s *SQLite) CreateSeed(ctx context.Context, in Seed) (Seed, error) {
	writes, err := marshalWrites(in.Writes)
	if err != nil {
		return Seed{}, fmt.Errorf("store: encode seed writes: %w", err)
	}
	changes, err := marshalChanges(in.Changes)
	if err != nil {
		return Seed{}, fmt.Errorf("store: encode seed changes: %w", err)
	}
	if in.CreatedAt.IsZero() {
		in.CreatedAt = time.Now()
	}
	row, err := s.wq.CreateSeed(ctx, sqlitedb.CreateSeedParams{
		UnitID: in.UnitID, Status: string(in.Status), CreatedBy: in.CreatedBy, CreatedAt: ms(in.CreatedAt),
		FinishedAt: nullMs(in.FinishedAt), Error: in.Error, Writes: writes, Changes: changes,
	})
	if err != nil {
		return Seed{}, fmt.Errorf("store: create seed: %w", mapErr(err))
	}
	return toSeed(row)
}

func (s *SQLite) UpdateSeed(ctx context.Context, in Seed, evs ...*Event) error {
	writes, err := marshalWrites(in.Writes)
	if err != nil {
		return fmt.Errorf("store: encode seed writes: %w", err)
	}
	err = s.inTx(ctx, func(q *sqlitedb.Queries) error {
		if err := needRows(q.UpdateSeed(ctx, sqlitedb.UpdateSeedParams{
			Status: string(in.Status), FinishedAt: nullMs(in.FinishedAt), Error: in.Error, Writes: writes, ID: in.ID,
		})); err != nil {
			return err
		}
		return insertEvents(ctx, q, evs)
	})
	if err != nil {
		return fmt.Errorf("store: update seed: %w", err)
	}
	return nil
}

func (s *SQLite) ListSeeds(ctx context.Context, unitID string) ([]Seed, error) {
	rows, err := s.rq.ListSeeds(ctx, sqlitedb.ListSeedsParams{UnitID: unitID, RowLimit: seedLimit})
	if err != nil {
		return nil, fmt.Errorf("store: list seeds: %w", err)
	}
	return toSeeds(rows)
}

func (s *SQLite) ListRunningSeeds(ctx context.Context) ([]Seed, error) {
	rows, err := s.rq.ListRunningSeeds(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: list running seeds: %w", err)
	}
	return toSeeds(rows)
}
