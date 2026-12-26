-- SPDX-License-Identifier: BSD-2-Clause

-- name: ListTargets :many
SELECT * FROM targets ORDER BY position, name;

-- name: GetTarget :one
SELECT * FROM targets WHERE name = ?;

-- name: NextTargetPosition :one
SELECT CAST(COALESCE(MAX(position), 0) + 1 AS INTEGER) FROM targets;

-- name: InsertTarget :one
INSERT INTO targets (name, position, etag, spec, secrets, created_at, updated_at, updated_by)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: UpdateTarget :one
UPDATE targets SET etag = ?, spec = ?, secrets = ?, updated_at = ?, updated_by = ? WHERE name = ?
RETURNING *;

-- name: DeleteTarget :execrows
DELETE FROM targets WHERE name = ?;

-- name: GetTargetImport :one
SELECT * FROM target_import WHERE id = 1;

-- name: InsertTargetImport :exec
INSERT INTO target_import (id, imported_at, file_hash) VALUES (1, ?, ?);

-- name: InsertTargetImportIfMissing :exec
INSERT INTO target_import (id, imported_at, file_hash) VALUES (1, ?, '')
ON CONFLICT (id) DO NOTHING;

-- name: ClearUnitFirstPush :exec
UPDATE units SET first_push_done = 0 WHERE id = ?;

-- name: ResetUnitAdoption :execrows
UPDATE units SET session_state = '', first_push_done = 0, adopted = NULL, inform_state = NULL WHERE id = ?;
