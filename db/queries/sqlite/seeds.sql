-- SPDX-License-Identifier: BSD-2-Clause

-- name: CreateSeed :one
INSERT INTO seeds (unit_id, status, created_by, created_at, finished_at, error, writes, changes)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: UpdateSeed :execrows
UPDATE seeds SET status = ?, finished_at = ?, error = ?, writes = ? WHERE id = ?;

-- name: ListSeeds :many
SELECT * FROM seeds WHERE unit_id = ? ORDER BY id DESC LIMIT sqlc.arg(row_limit);

-- name: ListRunningSeeds :many
SELECT * FROM seeds WHERE status = 'running' ORDER BY id;
