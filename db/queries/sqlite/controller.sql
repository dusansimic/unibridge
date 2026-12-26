-- SPDX-License-Identifier: BSD-2-Clause

-- name: GetControllerAPI :one
SELECT * FROM controller_api WHERE id = 1;

-- name: InsertControllerAPI :one
INSERT INTO controller_api (id, etag, url, site, fingerprint, key_env, key_sealed, updated_at, updated_by)
VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: UpdateControllerAPI :one
UPDATE controller_api
SET etag = ?, url = ?, site = ?, fingerprint = ?, key_env = ?, key_sealed = ?, updated_at = ?, updated_by = ?
WHERE id = 1
RETURNING *;

-- name: DeleteControllerAPI :execrows
DELETE FROM controller_api WHERE id = 1;
