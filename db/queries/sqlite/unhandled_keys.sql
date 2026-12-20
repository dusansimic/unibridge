-- SPDX-License-Identifier: BSD-2-Clause

-- name: TouchUnhandledKey :exec
INSERT INTO unhandled_keys (unit_id, key, first_seen, last_seen, count)
VALUES (?, ?, ?, ?, 1)
ON CONFLICT (unit_id, key) DO UPDATE SET
    last_seen = excluded.last_seen,
    count     = unhandled_keys.count + 1;

-- name: ListUnhandledKeys :many
SELECT * FROM unhandled_keys
WHERE (CAST(sqlc.arg(unit_id) AS TEXT) = '' OR unit_id = sqlc.arg(unit_id))
ORDER BY unit_id, key;
