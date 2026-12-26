-- SPDX-License-Identifier: BSD-2-Clause
-- +goose Up
-- +goose StatementBegin
-- The connection to the API of the UniFi Network application. No row: there is no connection.
CREATE TABLE controller_api (
    id          INTEGER PRIMARY KEY CHECK (id = 1),
    etag        TEXT    NOT NULL,
    url         TEXT    NOT NULL,
    site        TEXT    NOT NULL,
    -- '' when the certificate is checked with the CAs of the system.
    fingerprint TEXT    NOT NULL,
    -- Name of the environment variable with the API key, '' when the key is stored.
    key_env     TEXT    NOT NULL,
    -- Sealed API key, '' when key_env is set.
    key_sealed  TEXT    NOT NULL,
    updated_at  INTEGER NOT NULL,
    updated_by  TEXT    NOT NULL
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE controller_api;
-- +goose StatementEnd
