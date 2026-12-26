-- SPDX-License-Identifier: BSD-2-Clause
-- +goose Up
-- +goose StatementBegin
CREATE TABLE targets (
    name       TEXT    PRIMARY KEY,
    position   INTEGER NOT NULL,
    etag       TEXT    NOT NULL,
    -- protojson of unibridge.admin.v1.TargetSpec, never with a secret value.
    spec       TEXT    NOT NULL,
    -- Sealed map of the stored secret values, '' when there is none.
    secrets    TEXT    NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    updated_by TEXT    NOT NULL DEFAULT ''
);

-- One row after the import of the config file, or after the first create of a target.
CREATE TABLE target_import (
    id          INTEGER PRIMARY KEY CHECK (id = 1),
    imported_at INTEGER NOT NULL,
    -- '' when nothing came from a file.
    file_hash   TEXT    NOT NULL
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE target_import;
DROP TABLE targets;
-- +goose StatementEnd
