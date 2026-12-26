-- SPDX-License-Identifier: BSD-2-Clause
-- +goose Up
-- +goose StatementBegin
-- The writes to the controller that copied the port config of a device (a seed).
CREATE TABLE seeds (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    unit_id     TEXT    NOT NULL,
    status      TEXT    NOT NULL,
    created_by  TEXT    NOT NULL,
    created_at  INTEGER NOT NULL,
    finished_at INTEGER,
    error       TEXT    NOT NULL,
    -- protojson of each unibridge.admin.v1.SeedWrite, in order: the new networks, then the ports.
    writes      TEXT    NOT NULL,
    -- protojson of each unibridge.model.v1.Change that the admin saw.
    changes     TEXT    NOT NULL
);
CREATE INDEX seeds_unit ON seeds (unit_id, id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE seeds;
-- +goose StatementEnd
