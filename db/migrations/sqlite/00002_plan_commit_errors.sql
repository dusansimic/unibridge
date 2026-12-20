-- SPDX-License-Identifier: BSD-2-Clause
-- +goose Up
-- +goose StatementBegin
ALTER TABLE plans ADD COLUMN commit_errors TEXT NOT NULL DEFAULT '[]';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE plans DROP COLUMN commit_errors;
-- +goose StatementEnd
