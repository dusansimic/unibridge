-- SPDX-License-Identifier: BSD-2-Clause
-- +goose Up
-- +goose StatementBegin
CREATE TABLE users (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    username      TEXT    NOT NULL UNIQUE,
    password_hash TEXT    NOT NULL,
    is_admin      INTEGER NOT NULL DEFAULT 0,
    created_at    INTEGER NOT NULL
);

CREATE TABLE sessions (
    id_hash      TEXT    PRIMARY KEY,
    user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at   INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL,
    user_agent   TEXT    NOT NULL DEFAULT '',
    ip           TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX sessions_user_id_idx ON sessions (user_id);
CREATE INDEX sessions_expires_at_idx ON sessions (expires_at);

CREATE TABLE units (
    id              TEXT    PRIMARY KEY,
    target          TEXT    NOT NULL,
    unit_idx        INTEGER NOT NULL,
    mac             TEXT    NOT NULL,
    serial          TEXT    NOT NULL,
    model           TEXT    NOT NULL,
    session_state   TEXT    NOT NULL DEFAULT '',
    healthy         INTEGER NOT NULL DEFAULT 0,
    last_inform_at  INTEGER,
    first_push_done INTEGER NOT NULL DEFAULT 0,
    adopted         INTEGER,
    inform_state    TEXT
);

CREATE TABLE plans (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    unit_id           TEXT    NOT NULL REFERENCES units (id) ON DELETE CASCADE,
    cfgversion        TEXT    NOT NULL,
    system_cfg_sha256 TEXT    NOT NULL,
    changes           TEXT    NOT NULL DEFAULT '[]',
    gate_reasons      TEXT    NOT NULL DEFAULT '[]',
    status            TEXT    NOT NULL,
    created_at        INTEGER NOT NULL,
    decided_by        TEXT    NOT NULL DEFAULT '',
    decided_at        INTEGER,
    result            TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX plans_unit_status_idx ON plans (unit_id, status);
CREATE INDEX plans_status_idx ON plans (status);

CREATE TABLE events (
    id      INTEGER PRIMARY KEY AUTOINCREMENT,
    unit_id TEXT    NOT NULL DEFAULT '',
    kind    TEXT    NOT NULL,
    message TEXT    NOT NULL DEFAULT '',
    data    TEXT    NOT NULL DEFAULT '{}',
    at      INTEGER NOT NULL
);
CREATE INDEX events_unit_id_idx ON events (unit_id, id);
CREATE INDEX events_at_idx ON events (at);

CREATE TABLE unhandled_keys (
    unit_id    TEXT    NOT NULL,
    key        TEXT    NOT NULL,
    first_seen INTEGER NOT NULL,
    last_seen  INTEGER NOT NULL,
    count      INTEGER NOT NULL DEFAULT 1,
    PRIMARY KEY (unit_id, key)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE unhandled_keys;
DROP TABLE events;
DROP TABLE plans;
DROP TABLE units;
DROP TABLE sessions;
DROP TABLE users;
-- +goose StatementEnd
