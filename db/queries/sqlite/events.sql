-- SPDX-License-Identifier: BSD-2-Clause

-- name: InsertEvent :one
INSERT INTO events (unit_id, kind, message, data, at)
VALUES (?, ?, ?, ?, ?)
RETURNING *;

-- name: ListEvents :many
SELECT * FROM events
WHERE (CAST(sqlc.arg(unit_id) AS TEXT) = '' OR unit_id = sqlc.arg(unit_id))
  AND (CAST(sqlc.arg(before_id) AS INTEGER) = 0 OR id < sqlc.arg(before_id))
ORDER BY id DESC
LIMIT sqlc.arg(row_limit);

-- name: DeleteEventsOlderThan :execrows
DELETE FROM events WHERE at < ?;
