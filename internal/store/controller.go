// SPDX-License-Identifier: BSD-2-Clause

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/dusansimic/unibridge/internal/store/sqlitedb"
)

func toController(r sqlitedb.ControllerApi) Controller {
	return Controller{
		ETag: r.Etag, URL: r.Url, Site: r.Site, Fingerprint: r.Fingerprint, KeyEnv: r.KeyEnv, KeySealed: r.KeySealed,
		UpdatedAt: fromMs(r.UpdatedAt), UpdatedBy: r.UpdatedBy,
	}
}

// checkControllerETag checks that the connection exists and that its etag is expect.
func checkControllerETag(ctx context.Context, q *sqlitedb.Queries, expect string) error {
	r, err := q.GetControllerAPI(ctx)
	if err != nil {
		return mapErr(err)
	}
	if r.Etag != expect {
		return ErrStale
	}
	return nil
}

func (s *SQLite) GetController(ctx context.Context) (Controller, bool, error) {
	r, err := s.rq.GetControllerAPI(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return Controller{}, false, nil
	}
	if err != nil {
		return Controller{}, false, fmt.Errorf("store: get controller: %w", err)
	}
	return toController(r), true, nil
}

func (s *SQLite) SaveController(ctx context.Context, c Controller, expect string, evs ...*Event) (Controller, error) {
	now := ms(time.Now())
	var row sqlitedb.ControllerApi
	err := s.inTx(ctx, func(q *sqlitedb.Queries) error {
		var err error
		if expect == "" {
			row, err = q.InsertControllerAPI(ctx, sqlitedb.InsertControllerAPIParams{
				Etag: newETag(), Url: c.URL, Site: c.Site, Fingerprint: c.Fingerprint, KeyEnv: c.KeyEnv, KeySealed: c.KeySealed,
				UpdatedAt: now, UpdatedBy: c.UpdatedBy,
			})
			if err = mapErr(err); errors.Is(err, ErrConflict) {
				return ErrStale // there is a row now
			}
		} else {
			if err := checkControllerETag(ctx, q, expect); err != nil {
				return err
			}
			row, err = q.UpdateControllerAPI(ctx, sqlitedb.UpdateControllerAPIParams{
				Etag: newETag(), Url: c.URL, Site: c.Site, Fingerprint: c.Fingerprint, KeyEnv: c.KeyEnv, KeySealed: c.KeySealed,
				UpdatedAt: now, UpdatedBy: c.UpdatedBy,
			})
		}
		if err != nil {
			return mapErr(err)
		}
		return insertEvents(ctx, q, evs)
	})
	if err != nil {
		return Controller{}, fmt.Errorf("store: save controller: %w", err)
	}
	return toController(row), nil
}

func (s *SQLite) DeleteController(ctx context.Context, expect string, evs ...*Event) error {
	err := s.inTx(ctx, func(q *sqlitedb.Queries) error {
		if err := checkControllerETag(ctx, q, expect); err != nil {
			return err
		}
		if err := needRows(q.DeleteControllerAPI(ctx)); err != nil {
			return err
		}
		return insertEvents(ctx, q, evs)
	})
	if err != nil {
		return fmt.Errorf("store: delete controller: %w", err)
	}
	return nil
}
